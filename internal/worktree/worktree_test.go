package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gianmarcozap/GasperAI/internal/state"
)

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv(state.StateDirEnv, t.TempDir())
	if _, err := runGit(root, "init", "-b", "main"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if _, err := runGit(root, "config", "user.email", "test@gasperai.local"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(root, "config", "user.name", "GasperAI Test"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(root, "add", "README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(root, "commit", "-m", "init"); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWorktreeCreateAndMerge(t *testing.T) {
	root := initTempGitRepo(t)
	info, err := Create(root, "add-feature")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if info.Branch != "gasper/add-feature" || info.BaseBranch != "main" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if state.WithinDirectory(root, info.Path) {
		t.Fatalf("worktree path %q must be outside workspace %q", info.Path, root)
	}

	// Edit inside worktree without touching main repo.
	if err := os.WriteFile(filepath.Join(info.Path, "feature.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "feature.txt")); !os.IsNotExist(err) {
		t.Fatalf("worktree edit leaked into base workspace: %v", err)
	}

	// Merge must refuse uncommitted worktree changes.
	if _, err := Finish(root, "add-feature", info.Path, info.Branch, info.BaseBranch, "merge", "", nil); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("expected uncommitted error, got %v", err)
	}

	// Commit inside worktree and merge back.
	if _, err := runGit(info.Path, "add", "feature.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(info.Path, "commit", "-m", "feat: add feature"); err != nil {
		t.Fatal(err)
	}

	res, err := Finish(root, "add-feature", info.Path, info.Branch, info.BaseBranch, "merge", "", nil)
	if err != nil {
		t.Fatalf("Finish merge failed: %v", err)
	}
	if !res.Merged || !res.Removed {
		t.Fatalf("unexpected finish result: %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(root, "feature.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "hello" {
		t.Fatalf("merged file missing or wrong: %q (%v)", data, err)
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree directory should be removed: %v", err)
	}
}

func TestWorktreeDiscardAndErrors(t *testing.T) {
	// Non-git dir rejected.
	nonGit := t.TempDir()
	t.Setenv(state.StateDirEnv, t.TempDir())
	if _, err := Create(nonGit, "no-git"); err == nil || !strings.Contains(err.Error(), "git repository") {
		t.Fatalf("expected non-git error, got %v", err)
	}

	root := initTempGitRepo(t)
	info, err := Create(root, "throwaway")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info.Path, "temp.txt"), []byte("discard me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Finish(root, "throwaway", info.Path, info.Branch, info.BaseBranch, "discard", "", nil)
	if err != nil || res.Merged || !res.Removed {
		t.Fatalf("discard failed: res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Fatalf("discarded worktree still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "temp.txt")); !os.IsNotExist(err) {
		t.Fatalf("discarded file leaked into base repo: %v", err)
	}
}
