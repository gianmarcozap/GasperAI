package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNamedGatesUseTaskWorktreeAndCommittedDiff(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(dir, name, contents string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	call := func(dir string, want int, args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := Run(dir, args, &out, &errOut); code != want {
			t.Fatalf("%v exit=%d want=%d stdout=%s stderr=%s", args, code, want, &out, &errOut)
		}
		return out.String() + errOut.String()
	}
	git(root, "init", "-b", "main")
	git(root, "config", "user.name", "GasperAI Test")
	git(root, "config", "user.email", "test@gasperai.local")
	write(root, "gasperai.json", `{"default_profile":"codex","profiles":{"codex":{"host":"codex","roles":{"orchestrator":{"model":"codex-model"},"worker":{"model":"codex-model"}}}}}`)
	git(root, "add", ".")
	git(root, "commit", "-m", "create main")
	git(root, "switch", "-c", "integration")
	write(root, "migrations/000 legacy index.sql", "CREATE INDEX legacy ON sample (id);\n")
	write(root, "frontend/package.json", `{"name":"fixture","scripts":{"build":"echo base"}}`)
	write(root, "frontend/tsconfig.json", `{}`)
	write(root, "frontend/src/legacy.test.ts", `vi.mock("./api")`)
	git(root, "add", ".")
	git(root, "commit", "-m", "add existing migration on task base")
	call(root, 0, "start", "scoped", "-", "Audit exact task", "Verify", "--worktree")
	var state struct {
		Task struct {
			Worktree string `json:"worktree_path"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(call(root, 0, "resume", "scoped")), &state); err != nil {
		t.Fatal(err)
	}
	task := state.Task.Worktree
	if task == "" {
		t.Fatal("task worktree was not reported")
	}
	t.Cleanup(func() {
		var errOut bytes.Buffer
		if code := Run(root, []string{"finish", "scoped", "--discard"}, io.Discard, &errOut); code != 0 {
			t.Errorf("cleanup: %s", &errOut)
		}
	})
	write(task, "migrations/001 create index.sql", "CREATE INDEX fixture ON sample (id);\n")
	write(task, "frontend/package.json", `{"name":"fixture","scripts":{"build":"echo task"}}`)
	write(task, "frontend/tsconfig.json", `{}`)
	write(task, "frontend/task-checkout.marker", "task\n")
	write(task, "frontend/src/fixture.test.ts", `vi.mock("./api")`)
	git(task, "add", ".")
	git(task, "commit", "-m", "commit task changes")

	// Install fake npm/npx shims that fail unless run inside the task checkout's frontend dir.
	fakeBin := t.TempDir()
	traceFile := filepath.Join(t.TempDir(), "fe-trace.log")
	t.Setenv("GASPERAI_FE_TRACE", traceFile)
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tool := range []string{"npm", "npx"} {
		if runtime.GOOS == "windows" {
			shim := "@echo off\r\nif not exist task-checkout.marker exit /b 1\r\necho " + tool + ":%CD%>>\"%GASPERAI_FE_TRACE%\"\r\nexit /b 0\r\n"
			write(fakeBin, tool+".cmd", shim)
		} else {
			shim := "#!/bin/sh\n[ -f task-checkout.marker ] || exit 1\nprintf '%s:%s\\n' '" + tool + "' \"$PWD\" >> \"$GASPERAI_FE_TRACE\"\n"
			path := filepath.Join(fakeBin, tool)
			if err := os.WriteFile(path, []byte(shim), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}

	wantFeDir, err := filepath.EvalSymlinks(filepath.Join(task, "frontend"))
	if err != nil {
		wantFeDir = filepath.Join(task, "frontend")
	}
	for _, dir := range []string{root, task} {
		_ = os.Remove(traceFile)
		if out := call(dir, 1, "backend", "check", "scoped", "--only", "db", "--changed-only"); !strings.Contains(out, "001 create index.sql") || strings.Contains(out, "000 legacy index.sql") {
			t.Fatalf("gate did not compare the committed migration against integration: %s", out)
		}
		out := call(dir, 0, "frontend", "check", "scoped", "--changed-only")
		if !strings.Contains(out, "frontend/src/fixture.test.ts") || strings.Contains(out, "frontend/src/legacy.test.ts") || !strings.Contains(out, `"tsc"`) || !strings.Contains(out, `"build"`) {
			t.Fatalf("frontend did not run tsc, build, and task diff: %s", out)
		}
		trace, err := os.ReadFile(traceFile)
		if err != nil {
			t.Fatalf("missing frontend tool trace: %v", err)
		}
		seenNPM, seenNPX := false, false
		for _, line := range strings.Split(strings.TrimSpace(string(trace)), "\n") {
			tool, cwd, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok {
				continue
			}
			gotDir, err := filepath.EvalSymlinks(cwd)
			if err != nil {
				gotDir = cwd
			}
			if !strings.EqualFold(filepath.Clean(gotDir), filepath.Clean(wantFeDir)) {
				t.Fatalf("%s ran in %q, want task checkout %q", tool, gotDir, wantFeDir)
			}
			if tool == "npm" {
				seenNPM = true
			}
			if tool == "npx" {
				seenNPX = true
			}
		}
		if !seenNPM || !seenNPX {
			t.Fatalf("expected both npm (build) and npx (typecheck) in task checkout, got trace:\n%s", trace)
		}
	}
	// Advance to a fresh commit with no clean frontend receipt and verify a dirty run leaves frontend stale (no receipt written).
	write(task, "frontend/src/extra.tsx", "export const Extra = () => null;\n")
	git(task, "add", "frontend/src/extra.tsx")
	git(task, "commit", "-m", "add extra frontend component")
	write(task, "frontend/dirty.tmp", "wip\n")
	call(task, 0, "frontend", "check", "scoped", "--changed-only")
	if err := os.Remove(filepath.Join(task, "frontend", "dirty.tmp")); err != nil {
		t.Fatal(err)
	}
	var resumed struct {
		Delivery struct {
			Requirements []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"requirements"`
		} `json:"delivery"`
	}
	if err := json.Unmarshal([]byte(call(root, 0, "resume", "scoped")), &resumed); err != nil {
		t.Fatal(err)
	}
	feStatus := ""
	for _, req := range resumed.Delivery.Requirements {
		if req.Name == "frontend" {
			feStatus = req.Status
		}
	}
	if feStatus != "stale" {
		t.Fatalf("dirty frontend check recorded a delivery PASS receipt: frontend=%q reqs=%+v", feStatus, resumed.Delivery.Requirements)
	}
	if out := call(root, 0, "backend", "check", "--base", "integration", "--only", "db", "--changed-only"); !strings.Contains(out, "SKIPPED") {
		t.Fatalf("standalone gate should report no scanned files: %s", out)
	}
	if out := call(root, 1, "backend", "check", "unknown"); !strings.Contains(out, "not found") {
		t.Fatalf("invalid task silently fell back: %s", out)
	}
	git(task, "switch", "--detach")
	if out := call(root, 1, "frontend", "check", "scoped"); !strings.Contains(out, "requires its worktree branch") {
		t.Fatalf("detached checkout silently fell back: %s", out)
	}

	// Task started from a linked worktree must still resolve from its assigned task checkout.
	originWT := filepath.Join(t.TempDir(), "linked-origin")
	git(root, "worktree", "add", "-b", "origin-branch", originWT, "integration")
	t.Cleanup(func() {
		git(root, "worktree", "remove", "--force", originWT)
	})
	call(originWT, 0, "start", "from-linked", "-", "Audit from linked worktree", "Verify", "--worktree")
	var linkedState struct {
		Task struct {
			Worktree string `json:"worktree_path"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(call(originWT, 0, "resume", "from-linked")), &linkedState); err != nil {
		t.Fatal(err)
	}
	linkedTask := linkedState.Task.Worktree
	if linkedTask == "" {
		t.Fatal("linked-origin task worktree was not reported")
	}
	t.Cleanup(func() {
		var errOut bytes.Buffer
		if code := Run(originWT, []string{"finish", "from-linked", "--discard"}, io.Discard, &errOut); code != 0 {
			t.Errorf("linked cleanup: %s", &errOut)
		}
	})
	write(linkedTask, "migrations/002 linked index.sql", "CREATE INDEX linked_idx ON sample (id);\n")
	git(linkedTask, "add", "migrations/002 linked index.sql")
	git(linkedTask, "commit", "-m", "commit linked task migration")
	if out := call(linkedTask, 1, "backend", "check", "from-linked", "--only", "db", "--changed-only"); !strings.Contains(out, "002 linked index.sql") || strings.Contains(out, "000 legacy index.sql") {
		t.Fatalf("gate from linked-origin task checkout did not resolve task record: %s", out)
	}
}
