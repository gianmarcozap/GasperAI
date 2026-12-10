package workflow

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initWorkflowGitRepo(t *testing.T) string {
	t.Helper()
	root := fixture(t)
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run(root, "init", "-b", "main")
	run(root, "config", "user.email", "test@gasperai.local")
	run(root, "config", "user.name", "GasperAI Test")
	write(t, root, "app.txt", "v1\n")
	write(t, root, "go.mod", "module example.invalid/fixture\n\ngo 1.25\n")
	write(t, root, "fixture.go", "package fixture\n")
	write(t, root, ".gitignore", "gasper/changes/\n")
	run(root, "add", "app.txt", "gasperai.json", "go.mod", "fixture.go", ".gitignore")
	run(root, "commit", "-m", "init")
	return root
}

func TestWorktreeTaskLifecycleAndRouteIsolation(t *testing.T) {
	root := initWorkflowGitRepo(t)

	// Clean repo + small change -> route suggests "inline".
	invoke(t, root, 0, "start", "small-fix", "-", "Tweak color", "Edit CSS")
	var smallPlan routePlan
	if err := json.Unmarshal(invoke(t, root, 0, "route", "small-fix", "--kind", "change"), &smallPlan); err != nil {
		t.Fatal(err)
	}
	if smallPlan.Isolation != "inline" {
		t.Fatalf("clean small task isolation = %q, want inline", smallPlan.Isolation)
	}

	// Dirty repo -> route suggests "worktree".
	write(t, root, "wip.txt", "uncommitted\n")
	var dirtyPlan routePlan
	if err := json.Unmarshal(invoke(t, root, 0, "route", "small-fix", "--kind", "change"), &dirtyPlan); err != nil {
		t.Fatal(err)
	}
	if dirtyPlan.Isolation != "worktree" {
		t.Fatalf("dirty repo task isolation = %q, want worktree", dirtyPlan.Isolation)
	}
	if err := os.Remove(filepath.Join(root, "wip.txt")); err != nil {
		t.Fatal(err)
	}

	// Start isolated worktree task.
	startOut := string(invoke(t, root, 0, "start", "wt-feat", "-", "Add isolated feature", "Implement", "--worktree"))
	if !strings.Contains(startOut, "gasper/wt-feat") {
		t.Fatalf("expected worktree branch in start output: %s", startOut)
	}
	dir := fixtureTaskDir(t, root, "wt-feat")
	var rec taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.WorktreePath == "" || rec.WorktreeBranch != "gasper/wt-feat" {
		t.Fatalf("missing worktree fields in task.json: %+v", rec)
	}

	// Edit & commit inside worktree, verify base repo untouched until finish --merge.
	write(t, rec.WorktreePath, "app.txt", "v2\n")
	write(t, rec.WorktreePath, "fixture_test.go", `package fixture
import ("os"; "testing")
func TestFixture(t *testing.T) {
	if os.Getenv("GASPERAI_MERGE_FIXTURE_FAIL") != "" { t.Fatal("fixture failure") }
}
`)
	if base, _ := os.ReadFile(filepath.Join(root, "app.txt")); string(base) != "v1\n" {
		t.Fatalf("base repo modified before merge: %q", base)
	}
	for _, gitArgs := range [][]string{{"add", "app.txt", "fixture_test.go"}, {"commit", "-m", "feat: v2"}} {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = rec.WorktreePath
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", gitArgs, err, out)
		}
	}

	// Merge requires checks and review on the exact committed worktree.
	invoke(t, root, 1, "finish", "wt-feat", "--merge")
	invoke(t, root, 0, "prepare", "wt-feat", "--accept", "Go test passes", "--script", "go", "test")
	invoke(t, rec.WorktreePath, 0, "verify", "wt-feat", "--locked", "go.mod#go.test", "fixture.go")
	invoke(t, root, 1, "finish", "wt-feat", "--merge")
	approveFixture(t, root, "wt-feat", "standard", "app.txt", "fixture_test.go")
	gitTaskFixture(t, rec.WorktreePath, "commit", "--allow-empty", "-m", "replace reviewed candidate")
	var staleState struct {
		Delivery deliveryReport `json:"delivery"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "wt-feat"), &staleState); err != nil {
		t.Fatal(err)
	}
	if staleState.Delivery.Candidate == "" || staleState.Delivery.Status != "blocked" || !hasDeliveryNext(staleState.Delivery, "go.mod#go.test", "stale", "gasperai verify wt-feat --locked") {
		t.Fatalf("stale resume did not report candidate and rerun guidance: %+v", staleState.Delivery)
	}
	assertDeliveryRefused(t, root, "go.mod#go.test stale", "finish", "wt-feat", "--merge")
	approveFixture(t, root, "wt-feat", "standard", "app.txt", "fixture_test.go")
	t.Setenv("GASPERAI_MERGE_FIXTURE_FAIL", "yes")
	invoke(t, root, 1, "verify", "wt-feat", "--locked", "--env", "GASPERAI_MERGE_FIXTURE_FAIL", "go.mod#go.test", "fixture_test.go")
	assertDeliveryRefused(t, root, "go.mod#go.test failed", "finish", "wt-feat", "--merge")
	t.Setenv("GASPERAI_MERGE_FIXTURE_FAIL", "")
	invoke(t, root, 0, "verify", "wt-feat", "--locked", "go.mod#go.test", "fixture_test.go")
	finishOut := invoke(t, root, 0, "finish", "wt-feat", "--merge")
	if !strings.Contains(string(finishOut), `"merged": true`) || !strings.Contains(string(finishOut), `"removed": true`) {
		t.Fatalf("unexpected finish output: %s", finishOut)
	}
	if base, _ := os.ReadFile(filepath.Join(root, "app.txt")); strings.TrimSpace(string(base)) != "v2" {
		t.Fatalf("base repo did not receive merged content: %q", base)
	}

	var state struct {
		Delivery deliveryReport `json:"delivery"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "wt-feat"), &state); err != nil {
		t.Fatal(err)
	}
	if state.Delivery.Status != "merged" || state.Delivery.Candidate == "" {
		t.Fatalf("finished task could not resume as merged: %+v", state.Delivery)
	}
}

func assertDeliveryRefused(t *testing.T, root, reason string, args ...string) {
	t.Helper()
	var stderr bytes.Buffer
	if code := run(root, args, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), reason) {
		t.Fatalf("%v exit=%d, expected refusal %q: %s", args, code, reason, &stderr)
	}
}
