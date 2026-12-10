package workflow

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateNewWorkspacesKeepSeparateTasksOutsideTheRepo(t *testing.T) {
	first, second := fixture(t), fixture(t)
	base := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", base)
	invoke(t, first, 0, "start", "stock", "-", "First workspace", "Prepare")
	invoke(t, second, 0, "start", "stock", "-", "Second workspace", "Prepare")
	for _, tc := range []struct{ root, objective string }{{first, "First workspace"}, {second, "Second workspace"}} {
		if _, err := os.Stat(filepath.Join(tc.root, ".gasperai")); !os.IsNotExist(err) {
			t.Fatalf("new state appeared inside the workspace: %v", err)
		}
		if output := invoke(t, tc.root, 0, "resume", "stock"); !bytes.Contains(output, []byte(tc.objective)) {
			t.Fatalf("resumed wrong workspace: %s", output)
		}
	}
	records, err := filepath.Glob(filepath.Join(base, "workspaces", "*", "tasks", "stock", "task.json"))
	if err != nil || len(records) != 2 {
		t.Fatalf("want two distinct external task records, got %v (%v)", records, err)
	}
}

func TestStateRejectsBaseInsideWorkspaceBeforeWriting(t *testing.T) {
	root := fixture(t)
	base := filepath.Join(root, "unsafe-state")
	t.Setenv("GASPERAI_STATE_DIR", base)
	var out, stderr bytes.Buffer
	if code := run(root, []string{"start", "stock", "-", "Restore stock", "Prepare"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "outside the workspace") {
		t.Fatalf("expected isolation error, got %d: %s", code, &stderr)
	}
	for _, path := range []string{base, filepath.Join(root, ".gasperai")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("rejected state path was created: %s (%v)", path, err)
		}
	}
}

func TestStateLegacyTaskRemainsReadableWithoutMoving(t *testing.T) {
	root := fixture(t)
	base := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", base)
	legacy := seedLegacyTask(t, root)
	path := filepath.Join(legacy, "task.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if output := invoke(t, root, 0, "resume", "stock"); !bytes.Contains(output, []byte("Legacy inventory")) {
		t.Fatalf("legacy task was not found: %s", output)
	}
	invoke(t, root, 1, "start", "stock", "-", "Overwrite", "Prepare")
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("legacy record was replaced or moved: %v", err)
	}
	if entries, err := os.ReadDir(base); err != nil || len(entries) != 0 {
		t.Fatalf("legacy task should not create external state: %v %v", entries, err)
	}
}

func TestStateWorkerRejectsLegacyWorkspaceState(t *testing.T) {
	root := fixture(t)
	legacy := seedLegacyTask(t, root)
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	var out bytes.Buffer
	process := codexProcess{dir: root, executable: filepath.Join(root, "must-not-launch")}
	err := runPreparedWorker(context.Background(), legacy, nil, process, &out)
	if err == nil || !strings.Contains(err.Error(), "outside the worker workspace") || out.Len() != 0 {
		t.Fatalf("expected pre-launch isolation error, got %v %s", err, &out)
	}
	if _, err := os.Stat(filepath.Join(legacy, "work")); !os.IsNotExist(err) {
		t.Fatalf("unsafe worker left an attempt marker: %v", err)
	}
}

func TestStateRejectsWorkspaceAliasBeforeWriting(t *testing.T) {
	root := fixture(t)
	base := t.TempDir()
	link := filepath.Join(base, "workspace-link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("workspace directory symlinks are not available: %v", err)
	}
	t.Setenv("GASPERAI_STATE_DIR", filepath.Join(link, "unsafe-state"))
	var out, stderr bytes.Buffer
	if code := run(root, []string{"start", "stock", "-", "Restore stock", "Prepare"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "outside the workspace") {
		t.Fatalf("expected canonical-path isolation error, got %d: %s", code, &stderr)
	}
	if _, err := os.Stat(filepath.Join(root, "unsafe-state")); !os.IsNotExist(err) {
		t.Fatalf("aliased workspace state path was created: %v", err)
	}
}

func seedLegacyTask(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, ".gasperai", "tasks", "stock")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "task.json", `{"id":"stock","objective":"Legacy inventory","next_step":"Prepare","profile_name":"balanced","profile":{"host":"codex","roles":{"worker":{"model":"gpt-6.2-sol"}}}}`)
	return dir
}
