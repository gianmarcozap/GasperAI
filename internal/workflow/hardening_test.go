package workflow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRenameWithRetryTransientWindowsLock(t *testing.T) {
	origRename := renameFileFn
	origSleep := renameRetrySleep
	origForce := forceRenameRetryForTest
	t.Cleanup(func() {
		renameFileFn = origRename
		renameRetrySleep = origSleep
		forceRenameRetryForTest = origForce
	})

	forceRenameRetryForTest = true
	var sleeps []time.Duration
	renameRetrySleep = func(d time.Duration) { sleeps = append(sleeps, d) }

	t.Run("retries transient sharing violation and succeeds", func(t *testing.T) {
		sleeps = nil
		attempts := 0
		renameFileFn = func(_, _ string) error {
			attempts++
			if attempts < 3 {
				return &os.LinkError{Op: "rename", Err: syscall.Errno(32)}
			}
			return nil
		}
		if err := renameWithRetry("a", "b"); err != nil {
			t.Fatalf("expected eventual success, got %v", err)
		}
		if attempts != 3 || len(sleeps) != 2 {
			t.Fatalf("attempts=%d sleeps=%d, want 3 and 2", attempts, len(sleeps))
		}
	})

	t.Run("fails fast on non-transient error", func(t *testing.T) {
		sleeps = nil
		attempts := 0
		sentinel := errors.New("invalid cross-device link")
		renameFileFn = func(_, _ string) error {
			attempts++
			return sentinel
		}
		err := renameWithRetry("a", "b")
		if !errors.Is(err, sentinel) {
			t.Fatalf("err=%v, want %v", err, sentinel)
		}
		if attempts != 1 || len(sleeps) != 0 {
			t.Fatalf("expected fast fail without retry, attempts=%d sleeps=%d", attempts, len(sleeps))
		}
	})
}

func TestPreflightVerifyInputs(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ok.go"), []byte("package ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := preflightVerifyInputs(root, []string{"ok.go"}); err != nil {
		t.Fatalf("expected valid input to pass: %v", err)
	}

	err := preflightVerifyInputs(root, []string{"ok.go", "missing_a.go", "missing_b.go"})
	if err == nil || !strings.Contains(err.Error(), "missing verify inputs") ||
		!strings.Contains(err.Error(), "missing_a.go") || !strings.Contains(err.Error(), "missing_b.go") {
		t.Fatalf("expected aggregated missing verify inputs error, got %v", err)
	}

	err = preflightVerifyInputs(root, []string{"../escape.go"})
	if err == nil || !strings.Contains(err.Error(), "relative workspace file") {
		t.Fatalf("expected relative workspace file error, got %v", err)
	}

	err = preflightVerifyInputs(root, []string{"subdir"})
	if err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected regular file error, got %v", err)
	}
}

func TestFreezeReviewFilesRejectsOversizedSingleFile(t *testing.T) {
	root := t.TempDir()
	oversized := bytes.Repeat([]byte("a"), maxReviewSingleFileBytes+1)
	if err := os.WriteFile(filepath.Join(root, "bundle.js"), oversized, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := freezeReviewFiles(root, []string{"bundle.js"})
	if err == nil || !strings.Contains(err.Error(), "single-file read limit") {
		t.Fatalf("expected single-file read limit error, got %v", err)
	}
}

func TestControlledEngineeringPreservesReplyLanguageAnchor(t *testing.T) {
	base := "<!-- gasperai:antigravity -->\n## GasperAI\n<!-- /gasperai:antigravity -->\n"
	out := applyProfileDirectivesBlock(base, "gasperai:antigravity", profile{
		Host:                  hostAntigravity,
		ControlledEngineering: true,
	})
	ceIdx := strings.Index(out, "Controlled Engineering & Less Braking")
	langIdx := strings.Index(out, "Always reply in the user's language")
	if ceIdx < 0 || langIdx < 0 || langIdx <= ceIdx {
		t.Fatalf("expected language anchor after Controlled Engineering directive, got:\n%s", out)
	}
}
