package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestEncodeAndDecodeAntigravityStream(t *testing.T) {
	encoded, err := encodeAntigravityStreamInput("Check stream\nline 2")
	if err != nil {
		t.Fatalf("encodeAntigravityStreamInput failed: %v", err)
	}
	if !bytes.HasSuffix(encoded, []byte("\n")) {
		t.Fatalf("expected trailing newline in encoded stream input: %q", encoded)
	}
	var sent struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(encoded), &sent); err != nil ||
		sent.Event != "user" || sent.Message.Content != "Check stream\nline 2" {
		t.Fatalf("unexpected encoded input %q (%v)", encoded, err)
	}

	tests := []struct {
		name      string
		raw       string
		wantMsg   string
		wantInTok *int64
		wantErr   string
	}{
		{
			name: "stream-json with init, step_update, blank lines, and result",
			raw: strings.Join([]string{
				`{"event":"init","session_id":"s1"}`,
				"",
				`{"event":"step_update","step":"reading files"}`,
				`{"event":"result","result":{"status":"SUCCESS","response":"All checks green.","usage":{"input_tokens":21,"output_tokens":9,"thinking_tokens":3,"cache_read_tokens":4}}}`,
			}, "\n"),
			wantMsg:   "All checks green.",
			wantInTok: int64Ptr(21),
		},
		{
			name:    "stream-json error status includes result.error",
			raw:     `{"event":"init"}` + "\n" + `{"event":"result","result":{"status":"ERROR","error":"quota exhausted","response":""}}`,
			wantErr: "quota exhausted",
		},
		{
			name:    "stream-json error event without result",
			raw:     `{"event":"init"}` + "\n" + `{"event":"error","error":"permission denied"}`,
			wantErr: "permission denied",
		},
		{
			name:    "stream-json missing result event",
			raw:     `{"event":"init"}` + "\n" + `{"event":"step_update","step":"thinking"}`,
			wantErr: "without result event",
		},
		{
			name:    "corrupted stream-json line after init",
			raw:     `{"event":"init"}` + "\n" + `{broken`,
			wantErr: "invalid Antigravity stream-json event",
		},
		{
			name:    "single-object JSON fallback",
			raw:     `{"status":"SUCCESS","response":"Fallback works.","usage":{"input_tokens":5,"output_tokens":2}}`,
			wantMsg: "Fallback works.",
		},
		{
			name:    "pretty-printed single-object JSON fallback",
			raw:     "{\n  \"status\": \"SUCCESS\",\n  \"response\": \"Pretty fallback.\"\n}",
			wantMsg: "Pretty fallback.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeAntigravityStreamOutput([]byte(tc.raw))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected decode error: %v", err)
			}
			if got.Message != tc.wantMsg {
				t.Fatalf("message = %q, want %q", got.Message, tc.wantMsg)
			}
			if tc.wantInTok != nil && (got.Usage == nil || got.Usage.InputTokens == nil || *got.Usage.InputTokens != *tc.wantInTok) {
				t.Fatalf("usage = %+v, want input_tokens=%d", got.Usage, *tc.wantInTok)
			}
		})
	}
}

func int64Ptr(v int64) *int64 { return &v }

func TestBuildAntigravityCommandOmitsEmptyModeAndRaisesLimit(t *testing.T) {
	readOnly := buildAntigravityCommand("gemini-4-neon-high", "high", "")
	if slices.Contains(readOnly, "--mode") {
		t.Fatalf("empty mode should omit --mode flag, got %v", readOnly)
	}
	want := []string{
		"agy", "--model", "gemini-4-neon-high", "--effort", "high",
		"--sandbox", "--disable-slash-commands",
		"--input-format", "stream-json", "--output-format", "stream-json", "--print-timeout", "0s",
	}
	if !slices.Equal(readOnly, want) {
		t.Fatalf("readOnly argv = %v, want %v", readOnly, want)
	}

	handoff := workerHandoff{
		Model:  "gemini-4-hydrogen-high",
		Checks: []declaredCheck{{Source: "go.mod#go.test"}},
	}
	if _, err := antigravityWorkerArgs(handoff, strings.Repeat("p", 120000)); err != nil {
		t.Fatalf("120KB prompt should be accepted under 256KB stdin limit: %v", err)
	}
}

func TestSubprocessIdleTimeoutHeartbeatsAndBoundedStderr(t *testing.T) {
	if testing.Short() {
		t.Skip("runs offline subprocess fixtures")
	}
	root := fixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("antigravity idle timeout captures stderr", func(t *testing.T) {
		proc := antigravityProcess{
			executable:  exe,
			dir:         root,
			prefix:      []string{"-test.run=^TestRuntimeStreamSubprocessFixture$", "--", "agy-idle-hang"},
			idleTimeout: 120 * time.Millisecond,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := proc.runPrompt(ctx, buildAntigravityCommand("gemini-4-neon-high", "", ""), "ping")
		if err == nil || !strings.Contains(err.Error(), "idle timeout") || !strings.Contains(err.Error(), "stderr: waiting on upstream") {
			t.Fatalf("expected idle timeout with stderr snippet, got %v", err)
		}
	})

	t.Run("antigravity active heartbeats survive past idle timeout", func(t *testing.T) {
		proc := antigravityProcess{
			executable:  exe,
			dir:         root,
			prefix:      []string{"-test.run=^TestRuntimeStreamSubprocessFixture$", "--", "agy-heartbeat"},
			idleTimeout: 200 * time.Millisecond,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		res, err := proc.runPrompt(ctx, buildAntigravityCommand("gemini-4-neon-high", "", ""), "ping")
		if err != nil {
			t.Fatalf("heartbeat stream failed: %v", err)
		}
		if res.Message != "Survived heartbeats." {
			t.Fatalf("unexpected message: %q", res.Message)
		}
	})

	t.Run("antigravity failure bounds large stderr", func(t *testing.T) {
		proc := antigravityProcess{
			executable:  exe,
			dir:         root,
			prefix:      []string{"-test.run=^TestRuntimeStreamSubprocessFixture$", "--", "agy-stderr-bounded"},
			idleTimeout: time.Second,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := proc.runPrompt(ctx, buildAntigravityCommand("gemini-4-neon-high", "", ""), "ping")
		if err == nil || !strings.Contains(err.Error(), "stderr:") || !strings.Contains(err.Error(), "(truncated)") {
			t.Fatalf("expected bounded truncated stderr error, got %v", err)
		}
		if len(err.Error()) > maxRoleStderr+512 {
			t.Fatalf("error exceeded bounded stderr limit: len=%d", len(err.Error()))
		}
	})

	t.Run("codex idle timeout captures stderr", func(t *testing.T) {
		proc := codexProcess{
			executable:  exe,
			dir:         root,
			prefix:      []string{"-test.run=^TestRuntimeStreamSubprocessFixture$", "--", "codex-idle-hang"},
			idleTimeout: 120 * time.Millisecond,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := proc.runPrompt(ctx, []string{"codex", "exec", "-"}, "ping")
		if err == nil || !strings.Contains(err.Error(), "idle timeout") || !strings.Contains(err.Error(), "stderr: codex stalled") {
			t.Fatalf("expected codex idle timeout with stderr, got %v", err)
		}
	})

	t.Run("codex active heartbeats survive past idle timeout", func(t *testing.T) {
		proc := codexProcess{
			executable:  exe,
			dir:         root,
			prefix:      []string{"-test.run=^TestRuntimeStreamSubprocessFixture$", "--", "codex-heartbeat"},
			idleTimeout: 200 * time.Millisecond,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		res, err := proc.runPrompt(ctx, []string{"codex", "exec", "-"}, "ping")
		if err != nil {
			t.Fatalf("codex heartbeat stream failed: %v", err)
		}
		if res.Message != "Codex survived heartbeats." {
			t.Fatalf("unexpected codex message: %q", res.Message)
		}
	})

	t.Run("codex failure bounds large stderr", func(t *testing.T) {
		proc := codexProcess{
			executable:  exe,
			dir:         root,
			prefix:      []string{"-test.run=^TestRuntimeStreamSubprocessFixture$", "--", "codex-stderr-bounded"},
			idleTimeout: time.Second,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := proc.runPrompt(ctx, []string{"codex", "exec", "-"}, "ping")
		if err == nil || !strings.Contains(err.Error(), "stderr:") || !strings.Contains(err.Error(), "(truncated)") {
			t.Fatalf("expected bounded truncated codex stderr error, got %v", err)
		}
		if len(err.Error()) > maxRoleStderr+512 {
			t.Fatalf("codex error exceeded bounded stderr limit: len=%d", len(err.Error()))
		}
	})
}

func TestRuntimeStreamSubprocessFixture(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i == -1 || len(os.Args) <= i+1 {
		return
	}
	mode := os.Args[i+1]
	switch mode {
	case "agy-idle-hang":
		fmt.Fprintln(os.Stderr, "waiting on upstream")
		time.Sleep(5 * time.Second)
		os.Exit(0)
	case "agy-heartbeat":
		for tick := 0; tick < 6; tick++ {
			time.Sleep(50 * time.Millisecond)
			fmt.Printf(`{"event":"step_update","step":"tick-%d"}`+"\n", tick)
		}
		fmt.Println(`{"event":"result","result":{"status":"SUCCESS","response":"Survived heartbeats."}}`)
		os.Exit(0)
	case "agy-stderr-bounded":
		fmt.Fprint(os.Stderr, strings.Repeat("E", maxRoleStderr+2048))
		os.Exit(1)
	case "codex-idle-hang":
		fmt.Fprintln(os.Stderr, "codex stalled")
		time.Sleep(5 * time.Second)
		os.Exit(0)
	case "codex-heartbeat":
		for tick := 0; tick < 6; tick++ {
			time.Sleep(50 * time.Millisecond)
			fmt.Printf(`{"type":"item.started","item":{"id":"%d"}}`+"\n", tick)
		}
		fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"Codex survived heartbeats."}}`)
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":3}}`)
		os.Exit(0)
	case "codex-stderr-bounded":
		fmt.Fprint(os.Stderr, strings.Repeat("C", maxRoleStderr+2048))
		os.Exit(1)
	}
}

func TestFairShareWaterFillingExcerpts(t *testing.T) {
	if reviewExcerptBudget != 160000 || researchExcerptBudget != 64000 {
		t.Fatalf("expected 160000/64000 excerpt budgets, got review=%d research=%d", reviewExcerptBudget, researchExcerptBudget)
	}

	t.Run("large first file does not starve small or third files", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "a_large.go", strings.Repeat("A", 50000))
		write(t, root, "b_small.go", strings.Repeat("B", 2000))
		write(t, root, "c_large.go", strings.Repeat("C", 40000))

		excerpts := readReviewExcerpts(root, []reviewFile{
			{Path: "a_large.go", Hash: "ha"},
			{Path: "b_small.go", Hash: "hb"},
			{Path: "c_large.go", Hash: "hc"},
		}, 64000)

		if len(excerpts) != 3 {
			t.Fatalf("expected 3 excerpts, got %d", len(excerpts))
		}
		if len(excerpts[0].Content) != 31000 || !excerpts[0].Truncated {
			t.Fatalf("a_large.go: len=%d truncated=%v, want len=31000 truncated=true", len(excerpts[0].Content), excerpts[0].Truncated)
		}
		if len(excerpts[1].Content) != 2000 || excerpts[1].Truncated {
			t.Fatalf("b_small.go starved or truncated: len=%d truncated=%v, want len=2000 truncated=false", len(excerpts[1].Content), excerpts[1].Truncated)
		}
		if len(excerpts[2].Content) != 31000 || !excerpts[2].Truncated {
			t.Fatalf("c_large.go: len=%d truncated=%v, want len=31000 truncated=true", len(excerpts[2].Content), excerpts[2].Truncated)
		}
	})

	t.Run("readReferenceExcerpts allocates fairly and preserves UTF-8 boundaries", func(t *testing.T) {
		root := t.TempDir()
		// 4-byte emoji repeated 100 times = 400 bytes
		write(t, root, "big_utf8.txt", strings.Repeat("🚀", 100))
		write(t, root, "tiny.txt", "ok")

		excerpts := readReferenceExcerpts(root, []changeReference{
			{Path: "big_utf8.txt", Reason: "first"},
			{Path: "tiny.txt", Reason: "second"},
		}, 10) // small gets 2 bytes, remaining 8 bytes for big_utf8.txt (2 emojis)

		if excerpts[1].Content != "ok" || excerpts[1].Truncated {
			t.Fatalf("tiny.txt = %+v, want untruncated %q", excerpts[1], "ok")
		}
		if !utf8.ValidString(excerpts[0].Content) || len(excerpts[0].Content) != 8 || !excerpts[0].Truncated {
			t.Fatalf("big_utf8.txt = %+v, want 8 valid UTF-8 bytes and truncated=true", excerpts[0])
		}
	})

	t.Run("all files under budget are never truncated", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "one.go", "package one\n")
		write(t, root, "two.go", "package two\n")

		excerpts := readReviewExcerpts(root, []reviewFile{
			{Path: "one.go", Hash: "h1"},
			{Path: "two.go", Hash: "h2"},
		}, reviewExcerptBudget)
		for i, ex := range excerpts {
			if ex.Truncated || ex.Content == "" {
				t.Fatalf("excerpt %d unexpectedly truncated or empty: %+v", i, ex)
			}
		}
	})
}

func TestHighRiskReviewParallelExecutionAndPartialPersistence(t *testing.T) {
	t.Run("judge_a and judge_b execute concurrently across barrier", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "inventory.go", "package inventory\n")
		invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Review candidate")
		id := reviewCommand(t, root, "freeze", "high", "inventory.go")["candidate"].(string)
		dir := fixtureTaskDir(t, root, "stock")

		var arrived atomic.Int32
		bothReady := make(chan struct{})
		var closeOnce sync.Once
		var out bytes.Buffer

		err := runLocalReviewWith(root, dir, []string{"run", id, "--use-antigravity"}, &out, func(name string, _ role, _ string) (roleResult, error) {
			if arrived.Add(1) == 2 {
				closeOnce.Do(func() { close(bothReady) })
			}
			select {
			case <-bothReady:
			case <-time.After(2 * time.Second):
				return roleResult{}, fmt.Errorf("%s timed out waiting for peer judge (sequential execution detected)", name)
			}
			return roleResult{Message: fmt.Sprintf("APPROVE: %s verified concurrency.", name)}, nil
		})
		if err != nil {
			t.Fatalf("concurrent review failed: %v", err)
		}
		var receipt reviewReceipt
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || receipt.Outcome != "approved" || !receipt.CurrentApproval || len(receipt.Judgments) != 2 {
			t.Fatalf("unexpected receipt: %s (%v)", out.String(), err)
		}
	})

	t.Run("persists valid judgment when peer judge fails and skips completed judge on retry", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "inventory.go", "package inventory\n")
		invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Review candidate")
		id := reviewCommand(t, root, "freeze", "high", "inventory.go")["candidate"].(string)
		dir := fixtureTaskDir(t, root, "stock")

		var out bytes.Buffer
		err := runLocalReviewWith(root, dir, []string{"run", id, "--use-antigravity"}, &out, func(name string, _ role, _ string) (roleResult, error) {
			if name == "judge_a" {
				return roleResult{Message: "APPROVE: Invariants hold."}, nil
			}
			return roleResult{}, errors.New("429 quota exhausted")
		})
		if err == nil || !strings.Contains(err.Error(), "judge_b") || !strings.Contains(err.Error(), "429 quota exhausted") {
			t.Fatalf("expected judge_b failure, got %v", err)
		}
		if out.Len() != 0 {
			t.Fatalf("failed review run should not emit partial receipt to stdout: %s", out.String())
		}

		// Verify judge_a was persisted on disk despite judge_b failure.
		status := reviewCommand(t, root, "status", id)
		if status["outcome"] != "pending" || status["received_judgments"] != float64(1) {
			t.Fatalf("expected 1 persisted judgment after partial failure, got %v", status)
		}
		if _, err := os.Stat(filepath.Join(dir, "reviews", id, "judgments", "judge_a.json")); err != nil {
			t.Fatalf("expected judge_a.json on disk: %v", err)
		}

		// Retrying dispatches only judge_b and completes the dual review.
		var retried []string
		out.Reset()
		err = runLocalReviewWith(root, dir, []string{"run", id, "--use-antigravity"}, &out, func(name string, _ role, _ string) (roleResult, error) {
			retried = append(retried, name)
			return roleResult{Message: "APPROVE: Verified on retry."}, nil
		})
		if err != nil {
			t.Fatalf("retry review failed: %v", err)
		}
		if !slices.Equal(retried, []string{"judge_b"}) {
			t.Fatalf("expected only judge_b on retry, got %v", retried)
		}
		var receipt reviewReceipt
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || receipt.Outcome != "approved" || !receipt.CurrentApproval {
			t.Fatalf("unexpected completed receipt after retry: %s (%v)", out.String(), err)
		}
	})
}
