package worktree

import (
	"runtime"
	"slices"
	"testing"
)

func TestGitArgsWithPlatformDefaults(t *testing.T) {
	args := gitArgsWithPlatformDefaults("status", "--porcelain")
	if runtime.GOOS == "windows" {
		want := []string{"-c", "core.longpaths=true", "status", "--porcelain"}
		if !slices.Equal(args, want) {
			t.Fatalf("got %v, want %v", args, want)
		}
		return
	}
	want := []string{"status", "--porcelain"}
	if !slices.Equal(args, want) {
		t.Fatalf("got %v, want %v", args, want)
	}
}
