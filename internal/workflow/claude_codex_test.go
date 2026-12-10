package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClaudeStreamDecoderAndCommandBuilder(t *testing.T) {
	t.Run("decodes stream-json result with usage", func(t *testing.T) {
		raw := strings.Join([]string{
			`{"type":"system","subtype":"init"}`,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"Working"}]}}`,
			`{"type":"result","subtype":"success","is_error":false,"result":"APPROVE: Verified all criteria.","usage":{"input_tokens":120,"cache_read_input_tokens":40,"output_tokens":15}}`,
		}, "\n") + "\n"
		res, err := decodeClaudeStreamOutput([]byte(raw))
		if err != nil {
			t.Fatalf("decodeClaudeStreamOutput failed: %v", err)
		}
		if res.Message != "APPROVE: Verified all criteria." {
			t.Fatalf("unexpected message: %q", res.Message)
		}
		if res.Usage == nil || *res.Usage.InputTokens != 120 || *res.Usage.CachedInputTokens != 40 || *res.Usage.OutputTokens != 15 {
			t.Fatalf("unexpected usage: %+v", res.Usage)
		}
	})

	t.Run("rejects error result event", func(t *testing.T) {
		raw := `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"permission denied"}` + "\n"
		if _, err := decodeClaudeStreamOutput([]byte(raw)); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("expected error result failure, got %v", err)
		}
	})

	t.Run("builds read-only vs accept-edits commands", func(t *testing.T) {
		ro := buildClaudeCommand("sonnet", "medium", "")
		if !slices.Contains(ro, "dontAsk") || !slices.Contains(ro, "Read,Glob,Grep") || !slices.Contains(ro, "--effort") {
			t.Fatalf("unexpected read-only claude argv: %v", ro)
		}
		rw := buildClaudeCommand("opus", "high", "accept-edits")
		if !slices.Contains(rw, "acceptEdits") || !slices.Contains(rw, "Read,Edit,Write,Glob,Grep") {
			t.Fatalf("unexpected accept-edits claude argv: %v", rw)
		}
	})
}

func TestClaudeWorkspaceSetupAndSync(t *testing.T) {
	root := fixture(t)
	if err := os.Remove(filepath.Join(root, "gasperai.json")); err != nil {
		t.Fatalf("remove fixture config: %v", err)
	}
	invoke(t, root, 0, "setup", "--host", "claude", "--scope", "workspace")

	claudeMD, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil || !strings.Contains(string(claudeMD), "<!-- gasperai:claude -->") {
		t.Fatalf("expected CLAUDE.md with gasperai:claude marker: err=%v", err)
	}

	raw := invoke(t, root, 0, "sync")
	var res syncResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("invalid sync JSON: %v", err)
	}
	if res.Host != hostClaude || res.DefaultProfile != "claude" {
		t.Fatalf("unexpected sync result: %+v", res)
	}
	if !slices.Contains(res.Updated, ".claude/skills/gasperai-profile/SKILL.md") {
		t.Fatalf("expected .claude skill update, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "skills", "gasperai-profile", "SKILL.md")); err != nil {
		t.Fatalf("missing .claude profile skill: %v", err)
	}
}

func TestMultiHostLiveFlagForCodexAndClaude(t *testing.T) {
	t.Run("codex and claude review run accept --live and host flags", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			config string
			flag   string
		}{
			{"codex_live", codexSetupConfig, "--live"},
			{"codex_flag", codexSetupConfig, "--use-codex"},
			{"claude_live", claudeSetupConfig, "--live"},
			{"claude_flag", claudeSetupConfig, "--use-claude"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := fixture(t)
				write(t, root, "gasperai.json", tc.config)
				write(t, root, "app.go", "package app\n")
				invoke(t, root, 0, "start", "stock", "-", "Review feature", "Run judges")
				id := reviewCommand(t, root, "freeze", "high", "app.go")["candidate"].(string)
				dir := fixtureTaskDir(t, root, "stock")
				var out bytes.Buffer
				err := runLocalReviewWith(root, dir, []string{"run", id, tc.flag}, &out, func(roleName string, _ role, _ string) (roleResult, error) {
					return roleResult{Message: "APPROVE: " + roleName + " verified app.go"}, nil
				})
				if err != nil {
					t.Fatalf("review run %s failed: %v", tc.flag, err)
				}
				var receipt reviewReceipt
				if err := json.Unmarshal(out.Bytes(), &receipt); err != nil {
					t.Fatalf("decode receipt: %v", err)
				}
				if receipt.Outcome != "approved" || receipt.ReceivedJudgments != 2 {
					t.Fatalf("unexpected high-risk receipt: %+v", receipt)
				}
			})
		}
	})

	t.Run("codex and claude research accept --live and host flags", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			config string
			flag   string
		}{
			{"codex", codexSetupConfig, "--use-codex"},
			{"claude", claudeSetupConfig, "--live"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := fixture(t)
				write(t, root, "gasperai.json", tc.config)
				invoke(t, root, 0, "start", "res-task", "-", "Investigate auth", "Research")
				dir := fixtureTaskDir(t, root, "res-task")
				var out bytes.Buffer
				err := runResearchWith(root, dir, []string{tc.flag, "--question", "Where is auth?"}, &out, func(_ role, _ string) (roleResult, error) {
					return roleResult{Message: "Auth is in auth.go:10"}, nil
				})
				if err != nil {
					t.Fatalf("research %s failed: %v", tc.flag, err)
				}
				if !strings.Contains(out.String(), "auth.go:10") {
					t.Fatalf("unexpected research output: %s", out.String())
				}
			})
		}
	})

	t.Run("codex command omits forced_login_method when OPENAI_API_KEY is set", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "")
		t.Setenv("CODEX_API_KEY", "")
		t.Setenv("CODEX_ACCESS_TOKEN", "")
		subArgv := buildCodexRoleCommand("gpt-6.2-sol", "medium", "read-only")
		if !slices.Contains(subArgv, `forced_login_method="chatgpt"`) {
			t.Fatalf("expected chatgpt login method when no API key is set: %v", subArgv)
		}

		t.Setenv("OPENAI_API_KEY", "sk-test")
		apiArgv := buildCodexRoleCommand("gpt-6.2-sol", "medium", "read-only")
		if slices.Contains(apiArgv, `forced_login_method="chatgpt"`) {
			t.Fatalf("must omit forced_login_method when OPENAI_API_KEY is set: %v", apiArgv)
		}
	})
}
