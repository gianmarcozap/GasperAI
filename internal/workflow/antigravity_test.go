package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAntigravityProfileAndHandoff(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", `{
		"default_profile": "agy",
		"profiles": {
			"agy": {
				"host": "antigravity",
				"roles": {
					"orchestrator": {"model": "claude-opus-5-5-medium"},
					"worker": {"model": "claude-opus-5-5-medium"}
				}
			},
			"unsupported": {
				"host": "unknown-host",
				"roles": {
					"orchestrator": {"model": "unknown-pro"},
					"worker": {"model": "unknown-fast"}
				}
			}
		}
	}`)
	write(t, root, "Makefile", "test:\n\tgo test ./...\n")
	write(t, root, "catalog.json", `{"models":[{"slug":"claude-opus-5-5-medium","supported_reasoning_levels":[{"effort":"medium"}]}]}`)

	var out, stderr bytes.Buffer
	if code := run(root, []string{"start", "t1-bad", "unsupported", "Obj", "Next"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "supported host") {
		t.Fatalf("expected unsupported host rejection, got code=%d stderr=%q", code, &stderr)
	}

	invoke(t, root, 0, "start", "t1-agy", "-", "Build feature", "Prepare change")
	invoke(t, root, 0, "prepare", "t1-agy", "--accept", "Feature works")

	raw := invoke(t, root, 0, "handoff", "t1-agy", "--check", "Makefile:test")
	var got handoffOutput
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("invalid handoff: %s (%v)", raw, err)
	}
	if got.Host != "antigravity" || got.Profile != "agy" || got.Model != "claude-opus-5-5-medium" || got.Effort != "" {
		t.Fatalf("unexpected antigravity handoff: %+v", got)
	}

	assertHandoffErrorFor(t, root, "t1-agy", "--catalog validates Codex model catalogs only", "handoff", "t1-agy", "--catalog", "catalog.json")
}

func TestAntigravityWorkspaceSetup(t *testing.T) {
	agyArgs := []string{"setup", "--host", "antigravity", "--scope", "workspace"}
	codexArgs := []string{"setup", "--host", "codex", "--scope", "workspace"}

	t.Run("fresh and idempotent", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("APPDATA", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		out := invoke(t, root, 0, agyArgs...)
		if !strings.Contains(string(out), "Antigravity workspace is configured. Global configuration was not modified.") {
			t.Fatalf("unexpected setup output: %s", out)
		}
		invoke(t, root, 0, agyArgs...)
		name, p, err := loadProfile(root, "-")
		if err != nil || name != "antigravity" || p.Host != "antigravity" ||
			p.Roles["orchestrator"].Model != "gemini-4-argon-high" ||
			p.Roles["researcher"].Model != "gemini-3.8-flash-high" ||
			p.Roles["worker"].Model != "gemini-4-hydrogen-high" ||
			p.Roles["reviewer"].Model != "gemini-4-neon-medium" ||
			p.Roles["judge_a"].Model != "gemini-4-argon-high" ||
			p.Roles["judge_b"].Model != "gemini-4-neon-high" ||
			p.Roles["worker"].Effort != "" {
			t.Fatalf("unexpected antigravity default profile: %s %+v %v", name, p, err)
		}
		if _, noArgon, err := loadProfile(root, "antigravity-no-argon"); err != nil ||
			noArgon.Roles["orchestrator"].Model != "gemini-4-neon-high" ||
			noArgon.Roles["judge_a"].Model != "gemini-4-neon-high" ||
			noArgon.Roles["judge_b"].Model != "gemini-4-hydrogen-high" {
			t.Fatalf("unexpected antigravity-no-argon profile: %+v (%v)", noArgon, err)
		}
		if _, hydro, err := loadProfile(root, "antigravity-hydrogen"); err != nil ||
			hydro.Roles["orchestrator"].Model != "gemini-4-hydrogen-high" ||
			hydro.Roles["judge_b"].Model != "gemini-3.8-flash-high" {
			t.Fatalf("unexpected antigravity-hydrogen profile: %+v (%v)", hydro, err)
		}
		guide, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil || bytes.Count(guide, []byte("<!-- gasperai:antigravity -->")) != 1 {
			t.Fatalf("expected single antigravity block: %v %s", err, guide)
		}
		for _, want := range []string{
			"Subordinate Worker or Role invocation (Inner Loop)",
			"Interactive Orchestrator session (Outer Loop)",
			"Assignment JSON:",
			"gasperai verify <id> --locked",
			"--use-antigravity",
			"Workspace Harness Precedence",
			"gasperai memorin recent",
			"gasperai memorin checkpoint <id>",
			"gasperai research <id> --use-antigravity",
			"gasperai review <id> run <candidate> --use-antigravity",
			"gasperai switch-profile <id> antigravity-no-argon",
		} {
			if !bytes.Contains(guide, []byte(want)) {
				t.Fatalf("expected AGENTS.md to contain %q, got:\n%s", want, guide)
			}
		}
	})

	t.Run("preserves existing AGENTS.md as prefix", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "AGENTS.md", "# Existing project rules\n")
		invoke(t, root, 0, agyArgs...)
		guide, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil || !bytes.HasPrefix(guide, []byte("# Existing project rules\n")) ||
			bytes.Count(guide, []byte("<!-- gasperai:antigravity -->")) != 1 {
			t.Fatalf("existing guide not preserved: %v %s", err, guide)
		}
	})

	t.Run("after codex setup fails without modifying files", func(t *testing.T) {
		root := t.TempDir()
		invoke(t, root, 0, codexArgs...)
		beforeCfg, err := os.ReadFile(filepath.Join(root, "gasperai.json"))
		if err != nil {
			t.Fatal(err)
		}
		beforeGuide, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		if code := run(root, agyArgs, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "no antigravity profile") {
			t.Fatalf("expected missing antigravity profile refusal: code=%d stderr=%q", code, &stderr)
		}
		afterCfg, err := os.ReadFile(filepath.Join(root, "gasperai.json"))
		if err != nil || !bytes.Equal(beforeCfg, afterCfg) {
			t.Fatalf("gasperai.json was modified: %v", err)
		}
		afterGuide, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil || !bytes.Equal(beforeGuide, afterGuide) {
			t.Fatalf("AGENTS.md was modified: %v", err)
		}
	})

	t.Run("refuses gentle-ai marker", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "AGENTS.md", "<!-- gentle-ai:orchestrator -->\nExisting controller\n")
		invoke(t, root, 1, agyArgs...)
		if _, err := os.Stat(filepath.Join(root, "gasperai.json")); !os.IsNotExist(err) {
			t.Fatalf("conflicting setup created gasperai.json: %v", err)
		}
	})

	t.Run("coexists with codex block when antigravity profile exists", func(t *testing.T) {
		root := t.TempDir()
		invoke(t, root, 0, codexArgs...)
		write(t, root, "gasperai.json", `{
			"default_profile": "codex",
			"profiles": {
				"codex": {"host": "codex", "roles": {"orchestrator": {"model": "gpt-6.2-sol", "effort": "medium"}, "worker": {"model": "gpt-6.2-sol", "effort": "medium"}}},
				"antigravity": {"host": "antigravity", "roles": {"orchestrator": {"model": "claude-opus-5-5-medium"}, "worker": {"model": "claude-opus-5-5-medium"}}}
			}
		}`)
		invoke(t, root, 0, agyArgs...)
		invoke(t, root, 0, agyArgs...)
		guide, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil ||
			bytes.Count(guide, []byte("<!-- gasperai:codex -->")) != 1 ||
			bytes.Count(guide, []byte("<!-- gasperai:antigravity -->")) != 1 {
			t.Fatalf("expected both host blocks once: %v %s", err, guide)
		}
	})
}

func assertHandoffErrorFor(t *testing.T, root, id, want string, args ...string) {
	t.Helper()
	var out, stderr bytes.Buffer
	if code := run(root, args, &out, &stderr); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), want) {
		t.Fatalf("expected error %q for %v, got code=%d stdout=%q stderr=%q", want, args, code, &out, &stderr)
	}
}

func TestAntigravityWorkerArgs(t *testing.T) {
	if maxAntigravityPrompt != 256000 {
		t.Fatalf("maxAntigravityPrompt = %d, want 256000", maxAntigravityPrompt)
	}
	base := workerHandoff{
		Model:  "claude-opus-5-5-medium",
		Checks: []declaredCheck{{Source: "Makefile:test", Argv: []string{"make", "-f", "Makefile", "test"}}},
	}
	got, err := antigravityWorkerArgs(base, "Implement fix")
	want := []string{
		"agy", "--model", "claude-opus-5-5-medium",
		"--mode", "accept-edits", "--sandbox", "--disable-slash-commands",
		"--input-format", "stream-json", "--output-format", "stream-json", "--print-timeout", "0s",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("unexpected argv without effort: got=%v want=%v err=%v", got, want, err)
	}

	withEffort := base
	withEffort.Effort = "high"
	got, err = antigravityWorkerArgs(withEffort, strings.Repeat("a", 40000))
	wantEffort := []string{
		"agy", "--model", "claude-opus-5-5-medium", "--effort", "high",
		"--mode", "accept-edits", "--sandbox", "--disable-slash-commands",
		"--input-format", "stream-json", "--output-format", "stream-json", "--print-timeout", "0s",
	}
	if err != nil || !slices.Equal(got, wantEffort) {
		t.Fatalf("unexpected argv with effort: got=%v want=%v err=%v", got, wantEffort, err)
	}

	for _, tc := range []struct {
		name    string
		handoff workerHandoff
		prompt  string
	}{
		{"bad effort", workerHandoff{Model: "claude-opus-5-5-medium", Effort: "ultra", Checks: base.Checks}, "hi"},
		{"bad model", workerHandoff{Model: "bad model!", Checks: base.Checks}, "hi"},
		{"no checks", workerHandoff{Model: "claude-opus-5-5-medium"}, "hi"},
		{"empty prompt", base, ""},
		{"oversized prompt", base, strings.Repeat("a", maxAntigravityPrompt+1)},
	} {
		if _, err := antigravityWorkerArgs(tc.handoff, tc.prompt); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestDecodeAntigravityResult(t *testing.T) {
	raw := []byte(`{"conversation_id":"c1","status":"SUCCESS","response":"Done.","duration_seconds":1.2,"num_turns":1,"usage":{"input_tokens":10,"output_tokens":20,"thinking_tokens":5,"cache_read_tokens":3,"total_tokens":38}}`)
	res, err := decodeAntigravityResult(raw)
	if err != nil {
		t.Fatalf("unexpected decode error: %v", err)
	}
	if res.Message != "Done." || res.Usage == nil ||
		*res.Usage.InputTokens != 10 || *res.Usage.OutputTokens != 20 ||
		*res.Usage.ReasoningOutputTokens != 5 || *res.Usage.CachedInputTokens != 3 {
		t.Fatalf("unexpected decoded result: %+v %+v", res, res.Usage)
	}

	noUsage, err := decodeAntigravityResult([]byte(`{"status":"success","response":"Ok."}`))
	if err != nil || noUsage.Message != "Ok." || noUsage.Usage != nil {
		t.Fatalf("expected nil usage when omitted: %+v %v", noUsage, err)
	}

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"error status", `{"status":"ERROR","response":"fail"}`, `status "ERROR"`},
		{"empty response", `{"status":"SUCCESS","response":"   "}`, "without a response"},
		{"invalid json", `{not-json`, "invalid Antigravity JSON"},
		{"trailing data", `{"status":"SUCCESS","response":"Ok."} trailing`, "invalid Antigravity JSON"},
	} {
		if _, err := decodeAntigravityResult([]byte(tc.raw)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestAntigravityProcessRunPrompt(t *testing.T) {
	if testing.Short() {
		t.Skip("runs an offline subprocess")
	}
	root := fixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	process := antigravityProcess{
		executable: exe,
		dir:        root,
		prefix:     []string{"-test.run=^TestOfflineAntigravityFixture$", "--"},
	}
	argv, err := antigravityWorkerArgs(workerHandoff{
		Model:  "claude-opus-5-5-medium",
		Effort: "high",
		Checks: []declaredCheck{{Source: "Makefile:test"}},
	}, "Restore stock once")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := process.runPrompt(ctx, argv, "Restore stock once")
	if err != nil {
		t.Fatalf("runPrompt failed: %v", err)
	}
	if res.Message != "Implemented via Antigravity." || res.Usage == nil || *res.Usage.InputTokens != 15 || *res.Usage.ReasoningOutputTokens != 4 {
		t.Fatalf("unexpected runPrompt result: %+v %+v", res, res.Usage)
	}
}

func TestOfflineAntigravityFixture(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i == -1 {
		return
	}
	args := os.Args[i+1:]
	if len(args) == 0 || args[0] != "--model" || !slices.Contains(args, "--sandbox") ||
		!slices.Contains(args, "--input-format") || !slices.Contains(args, "--output-format") ||
		!slices.Contains(args, "stream-json") || !slices.Contains(args, "--print-timeout") ||
		!slices.Contains(args, "0s") {
		os.Exit(2)
	}
	rawInput, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(3)
	}
	var msg struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(rawInput), &msg); err != nil ||
		msg.Event != "user" || msg.Message.Content != "Restore stock once" {
		os.Exit(4)
	}
	fmt.Println(`{"event":"init","session_id":"s1"}`)
	fmt.Println(`{"event":"step_update","step":"thinking"}`)
	fmt.Println(`{"event":"result","result":{"status":"SUCCESS","response":"Implemented via Antigravity.","usage":{"input_tokens":15,"output_tokens":7,"thinking_tokens":4,"cache_read_tokens":2}}}`)
	os.Exit(0)
}

func TestAntigravityWorkerConsentAndLiveRoute(t *testing.T) {
	t.Run("missing consent flag mentions both hosts", func(t *testing.T) {
		root := fixture(t)
		invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare")
		var out, stderr bytes.Buffer
		if code := run(root, []string{"worker", "stock"}, &out, &stderr); code != 1 ||
			!strings.Contains(stderr.String(), "--use-chatgpt") ||
			!strings.Contains(stderr.String(), "--use-antigravity") {
			t.Fatalf("unexpected missing consent error: code=%d stderr=%q", code, &stderr)
		}
	})

	t.Run("consent mismatch fails before claiming work", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "Makefile", "test:\n\tgo test ./...\n")
		// Codex task with --use-antigravity
		invoke(t, root, 0, "start", "codex-task", "-", "Obj", "Next")
		invoke(t, root, 0, "prepare", "codex-task", "--accept", "ok")
		var out, stderr bytes.Buffer
		if code := run(root, []string{"worker", "codex-task", "--use-antigravity", "--check", "Makefile:test"}, &out, &stderr); code != 1 ||
			!strings.Contains(stderr.String(), `task host is "codex"; use --use-codex, --use-chatgpt, or --live`) {
			t.Fatalf("expected codex consent mismatch, got code=%d stderr=%q", code, &stderr)
		}
		if _, err := os.Stat(filepath.Join(fixtureTaskDir(t, root, "codex-task"), "work")); !os.IsNotExist(err) {
			t.Fatalf("mismatch claimed work: %v", err)
		}

		// Antigravity task with --use-chatgpt
		write(t, root, "gasperai.json", antigravitySetupConfig)
		invoke(t, root, 0, "start", "agy-task", "-", "Obj", "Next")
		invoke(t, root, 0, "prepare", "agy-task", "--accept", "ok")
		out.Reset()
		stderr.Reset()
		if code := run(root, []string{"worker", "agy-task", "--use-chatgpt", "--check", "Makefile:test"}, &out, &stderr); code != 1 ||
			!strings.Contains(stderr.String(), `task host is "antigravity"; use --use-antigravity`) {
			t.Fatalf("expected antigravity consent mismatch, got code=%d stderr=%q", code, &stderr)
		}
		if _, err := os.Stat(filepath.Join(fixtureTaskDir(t, root, "agy-task"), "work")); !os.IsNotExist(err) {
			t.Fatalf("mismatch claimed work: %v", err)
		}
	})

	t.Run("antigravityLiveRoute pins isolation and declarations", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "Makefile", "test:\n\tstock check\n")
		invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Implement")
		invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
		dir := fixtureTaskDir(t, root, "stock")
		var out bytes.Buffer
		err := runWorkerAttempt(context.Background(), root, dir, []string{"--check", "Makefile:test"}, &antigravityLiveRoute, func(_ context.Context, _ string, assignment workerHandoff, prompt string) (roleResult, error) {
			if _, err := antigravityWorkerArgs(assignment, prompt); err != nil {
				t.Fatalf("invalid antigravity args: %v", err)
			}
			return roleResult{Message: "Done."}, nil
		}, &out)
		if err != nil {
			t.Fatalf("antigravityLiveRoute failed: %v", err)
		}
		report, err := readWork(dir)
		if err != nil || report == nil || report.Isolation != liveAntigravityIsolation || report.Declarations["Makefile"] == "" {
			t.Fatalf("unexpected work report: %+v (%v)", report, err)
		}
	})

	t.Run("oversized prompt fails before claiming work", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "Makefile", "test:\n\tstock check\n")
		invoke(t, root, 0, "start", "huge", "-", "Restore stock", "Implement")
		invoke(t, root, 0, "prepare", "huge", "--accept", strings.Repeat("x", maxAntigravityPrompt))
		dir := fixtureTaskDir(t, root, "huge")
		var out bytes.Buffer
		err := runWorkerAttempt(context.Background(), root, dir, []string{"--check", "Makefile:test"}, &antigravityLiveRoute, func(context.Context, string, workerHandoff, string) (roleResult, error) {
			t.Fatal("oversized prompt must not execute worker")
			return roleResult{}, nil
		}, &out)
		if err == nil {
			t.Fatal("expected oversized prompt error")
		}
		if _, err := os.Stat(filepath.Join(dir, "work")); !os.IsNotExist(err) {
			t.Fatalf("oversized prompt claimed work: %v", err)
		}
	})

	t.Run("nativeAntigravity allows API key env vars alongside subscription auth", func(t *testing.T) {
		root := fixture(t)
		t.Setenv("GEMINI_API_KEY", "test-api-key")
		// Should not fail with a credential override refusal error.
		if _, err := nativeAntigravity(context.Background(), root); err != nil && strings.Contains(err.Error(), "credential override") {
			t.Fatalf("nativeAntigravity must allow API key auth, got %v", err)
		}
	})
}

func TestAntigravityVerifyRunsOnHostAndKeepsEvidenceIdentity(t *testing.T) {
	if testing.Short() {
		t.Skip("runs an offline subprocess")
	}
	root := fixture(t)
	write(t, root, "gasperai.json", antigravitySetupConfig)
	write(t, root, "stock.txt", "1")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Check stock", "Verify")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	dir := fixtureTaskDir(t, root, "stock")
	execute := func(context.Context, string, workerHandoff, string) (roleResult, error) {
		return roleResult{Message: "Fixture completed."}, nil
	}
	if err := runWorkerAttempt(context.Background(), root, dir, []string{"--check", "Makefile:test"}, &antigravityLiveRoute, execute, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	installInventoryCheckFixture(t)
	neverSandbox := func(context.Context, string, string, []string) (*exec.Cmd, error) {
		t.Fatal("verify for Antigravity task must not invoke Codex sandbox")
		return nil, nil
	}
	verify := []string{"Makefile:test", "stock.txt"}
	var out, stderr bytes.Buffer
	if code, err := runVerifyUsing(root, dir, verify, &out, &stderr, neverSandbox); code != 0 || err != nil {
		t.Fatalf("initial antigravity host verify failed: %d %v %s", code, err, &stderr)
	}
	evidence, err := readCheckEvidence(dir)
	if err != nil || len(evidence) != 1 || evidence[0].Isolation != liveAntigravityIsolation {
		t.Fatalf("expected antigravity isolation receipt, got %+v (%v)", evidence, err)
	}
	out.Reset()
	if code, err := runVerifyUsing(root, dir, verify, &out, &stderr, neverSandbox); code != 0 || err != nil ||
		!strings.Contains(out.String(), "Reused passing check") {
		t.Fatalf("second verify should reuse pass: %d %v %s", code, err, &out)
	}
	out.Reset()
	if code, err := runVerifyUsing(root, dir, append([]string{"--fresh"}, verify...), &out, &stderr, neverSandbox); code != 0 || err != nil ||
		strings.Contains(out.String(), "Reused passing check") {
		t.Fatalf("--fresh verify should rerun on host: %d %v %s", code, err, &out)
	}
	evidence, err = readCheckEvidence(dir)
	if err != nil || len(evidence) != 2 {
		t.Fatalf("expected 2 evidence entries after --fresh, got %d (%v)", len(evidence), err)
	}
	write(t, root, "Makefile", "test:\n\tmodified recipe\n")
	if code, err := runVerifyUsing(root, dir, verify, &out, &stderr, neverSandbox); code != 1 ||
		err == nil || !strings.Contains(err.Error(), "changed since worker dispatch") {
		t.Fatalf("edited declaration must be refused: %d %v", code, err)
	}
}

func TestSwitchTaskProfileUpdatesRolesAndPreservesTaskState(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", `{
  "default_profile": "antigravity",
  "profiles": {
    "antigravity": {"host": "antigravity", "roles": {"orchestrator": {"model": "gemini-4-argon-high"}, "researcher": {"model": "gemini-3.8-flash-high"}, "worker": {"model": "gemini-4-hydrogen-high"}, "reviewer": {"model": "gemini-4-neon-medium"}, "judge_a": {"model": "gemini-4-argon-high"}, "judge_b": {"model": "gemini-4-neon-high"}}},
    "antigravity-no-argon": {"host": "antigravity", "roles": {"orchestrator": {"model": "gemini-4-neon-high"}, "researcher": {"model": "gemini-3.8-flash-high"}, "worker": {"model": "gemini-4-hydrogen-high"}, "reviewer": {"model": "gemini-4-neon-medium"}, "judge_a": {"model": "gemini-4-neon-high"}, "judge_b": {"model": "gemini-4-hydrogen-high"}}},
    "antigravity-hydrogen": {"host": "antigravity", "roles": {"orchestrator": {"model": "gemini-4-hydrogen-high"}, "researcher": {"model": "gemini-3.8-flash-high"}, "worker": {"model": "gemini-4-hydrogen-high"}, "reviewer": {"model": "gemini-4-hydrogen-medium"}, "judge_a": {"model": "gemini-4-hydrogen-high"}, "judge_b": {"model": "gemini-3.8-flash-high"}}},
    "codex": {"host": "codex", "roles": {"orchestrator": {"model": "gpt-6.2-sol", "effort": "medium"}, "worker": {"model": "gpt-6.2-sol", "effort": "medium"}}}
  }
}`)
	invoke(t, root, 0, "setup", "--host", "antigravity", "--scope", "workspace")
	invoke(t, root, 0, "start", "quota", "-", "Continue under quota", "Switch profile")
	invoke(t, root, 0, "prepare", "quota", "--accept", "Criteria preserved")

	raw := invoke(t, root, 0, "switch-profile", "quota", "antigravity-no-argon")
	var switched taskRecord
	if err := json.Unmarshal(raw, &switched); err != nil || switched.ProfileName != "antigravity-no-argon" ||
		switched.Profile.Roles["judge_a"].Model != "gemini-4-neon-high" ||
		switched.Profile.Roles["judge_b"].Model != "gemini-4-hydrogen-high" {
		t.Fatalf("unexpected switched profile: %s (%v)", raw, err)
	}

	invoke(t, root, 0, "switch-profile", "quota", "antigravity-hydrogen")
	resumed := invoke(t, root, 0, "resume", "quota")
	if !bytes.Contains(resumed, []byte(`"profile_name": "antigravity-hydrogen"`)) || !bytes.Contains(resumed, []byte("Criteria preserved")) {
		t.Fatalf("switch-profile did not preserve preparation or update resume: %s", resumed)
	}

	var out, stderr bytes.Buffer
	if code := run(root, []string{"switch-profile", "quota", "codex"}, &out, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "cannot switch task host") {
		t.Fatalf("expected cross-host switch refusal, got code=%d stderr=%q", code, &stderr)
	}
}
