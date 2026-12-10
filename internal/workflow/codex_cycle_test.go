package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestWindowsBatchCheckOnlyAcceptsDiscoveredScriptShape(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path semantics")
	}
	root := `C:\Windows`
	npm := `C:\Program Files\nodejs\npm.cmd`
	argv := []string{"npm", "run", "test"}
	got, err := windowsBatchCheckArgv(root, npm, argv)
	want := []string{filepath.Join(root, "System32", "cmd.exe"), "/d", "/v:off", "/c", "call", npm, "run", "test"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("unexpected package launcher: %v %v", got, err)
	}
	for _, invalid := range []string{`C:\tool&other\npm.cmd`, `C:\%TEMP%\npm.cmd`, `C:\tool\npm.bat`} {
		if _, err := windowsBatchCheckArgv(root, invalid, argv); err == nil {
			t.Fatalf("unsafe shim path accepted: %s", invalid)
		}
	}
	if _, err := windowsBatchCheckArgv(root, npm, []string{"npm", "run", "test & echo unsafe"}); err == nil {
		t.Fatal("non-discovered script token accepted")
	}
}

func TestNativeCodexAcceptsOnlyThePinnedStandaloneDestination(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path semantics")
	}
	home := `C:\Users\fixture`
	entry := filepath.Join(home, "AppData", "Local", "Programs", "OpenAI", "Codex", "bin", "codex.exe")
	release := filepath.Join(home, ".codex", "packages", "standalone", "releases", "0.170.0-x86_64-pc-windows-msvc", "bin", "codex.exe")
	for _, candidate := range []struct {
		path string
		want bool
	}{
		{entry, true},
		{release, true},
		{strings.Replace(release, "0.170.0", "0.170.1", 1), true},
		{strings.Replace(release, "0.170.0", "0.169.9", 1), false},
		{filepath.Join(home, ".codex", "packages", "standalone", "releases", "current", "bin", "codex.exe"), false},
		{filepath.Join(home, "project", "codex.exe"), false},
	} {
		if got := supportedNativeCodexPath(home, entry, candidate.path); got != candidate.want {
			t.Errorf("path %q: accepted=%v, want %v", candidate.path, got, candidate.want)
		}
	}
}

func TestCodexWorkspaceSetupPreservesExistingProjectFiles(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	write(t, root, "AGENTS.md", "# Existing project rules\n")
	args := []string{"setup", "--host", "codex", "--scope", "workspace"}
	invoke(t, root, 0, args...)
	invoke(t, root, 0, args...)
	name, p, err := loadProfile(root, "-")
	if err != nil || name == "" || p.Roles["worker"].Effort != "medium" {
		t.Fatalf("missing default worker profile: %s %+v %v", name, p, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil || !bytes.HasPrefix(data, []byte("# Existing project rules\n")) ||
		bytes.Count(data, []byte("<!-- gasperai:codex -->")) != 1 {
		t.Fatalf("existing guide not preserved or duplicated: %v %s", err, data)
	}
	for _, want := range []string{
		"Subordinate Worker or Role invocation (Inner Loop)",
		"Interactive Orchestrator session (Outer Loop)",
		"--use-chatgpt",
		"Workspace Harness Precedence",
		"gasperai memorin recent",
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Fatalf("expected AGENTS.md to contain %q, got:\n%s", want, data)
		}
	}
	root = t.TempDir()
	write(t, root, "AGENTS.md", "<!-- gentle-ai:orchestrator -->\nExisting controller\n")
	invoke(t, root, 1, args...)
	if _, err := os.Stat(filepath.Join(root, "gasperai.json")); !os.IsNotExist(err) {
		t.Fatalf("conflicting setup changed project: %v", err)
	}
}

func TestLiveWorkerRefusesBeforeClaimWithoutExplicitConsent(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare")
	var out, stderr bytes.Buffer
	code := run(root, []string{"worker", "stock"}, &out, &stderr)
	if code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "--use-chatgpt") {
		t.Fatalf("expected explicit opt-in error: %d %q %q", code, &out, &stderr)
	}
	if _, err := os.Stat(filepath.Join(fixtureTaskDir(t, root, "stock"), "work")); !os.IsNotExist(err) {
		t.Fatalf("worker reserved an unauthorized attempt: %v", err)
	}
}

func TestVerifyRecordsUnavailableIsolatedRunnerAndRetries(t *testing.T) {
	if testing.Short() {
		t.Skip("runs an offline subprocess")
	}
	root := fixture(t)
	write(t, root, "gasperai.json", codexSetupConfig)
	write(t, root, "stock.txt", "1")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Check stock", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	dir := fixtureTaskDir(t, root, "stock")
	execute := func(context.Context, string, workerHandoff, string) (roleResult, error) {
		return roleResult{Message: "Fixture completed."}, nil
	}
	if err := runWorkerAttempt(context.Background(), root, dir, []string{"--check", "Makefile:test"}, &codexLiveRoute, execute, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	installInventoryCheckFixture(t)
	unavailable := errors.New("fixture runner unavailable")
	var launches int
	sandbox := func(ctx context.Context, _, _ string, argv []string) (*exec.Cmd, error) {
		launches++
		if launches == 2 {
			return nil, unavailable
		}
		return exec.CommandContext(ctx, argv[0], argv[1:]...), nil
	}
	verify := []string{"Makefile:test", "stock.txt"}
	var out, stderr bytes.Buffer
	if code, err := runVerifyUsing(root, dir, verify, &out, &stderr, sandbox); code != 0 || err != nil {
		t.Fatalf("initial isolated pass: %d %v %s", code, err, &stderr)
	}
	if code, err := runVerifyUsing(root, dir, append([]string{"--fresh"}, verify...), &out, &stderr, sandbox); code != 1 || !errors.Is(err, unavailable) {
		t.Fatalf("could not distinguish runner error: %d %v", code, err)
	}
	var resumed struct{ Checks []checkResult }
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "stock"), &resumed); err != nil || len(resumed.Checks) != 2 {
		t.Fatalf("resume must show both attempts: %+v (%v)", resumed.Checks, err)
	}
	failed := slices.IndexFunc(resumed.Checks, func(result checkResult) bool {
		return result.ExitCode == nil && result.Isolation == liveCodexIsolation &&
			result.Error == "isolated check could not start"
	})
	if failed < 0 {
		t.Fatalf("no distinct failed-to-start receipt: %+v", resumed.Checks)
	}
	out.Reset()
	if code, err := runVerifyUsing(root, dir, verify, &out, &stderr, sandbox); code != 0 || err != nil ||
		launches != 3 || strings.Contains(out.String(), "Reused passing check") {
		t.Fatalf("verify should run again instead of returning the earlier pass: %d %v launches=%d, %s", code, err, launches, &out)
	}
	out.Reset()
	if code, err := runVerifyUsing(root, dir, verify, &out, &stderr, sandbox); code != 0 || err != nil ||
		launches != 3 || !strings.Contains(out.String(), "Reused passing check") {
		t.Fatalf("verify should reuse the recovered pass: %d %v launches=%d, %s", code, err, launches, &out)
	}
}

func TestLiveWorkerPersistsPinnedAssignmentWithSandboxAndNoFallback(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", codexSetupConfig)
	write(t, root, "stock.txt", "0")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	dir := fixtureTaskDir(t, root, "stock")
	var launches int
	execute := func(_ context.Context, _ string, assignment workerHandoff, prompt string) (roleResult, error) {
		launches++
		argv, err := liveWorkerArgs(assignment)
		if err != nil {
			return roleResult{}, err
		}
		rendered := strings.Join(argv, " ")
		wantFlags := []string{"--model gpt-6.2-sol", "--sandbox workspace-write", "--ignore-user-config", `forced_login_method="chatgpt"`}
		if runtime.GOOS == "windows" {
			wantFlags = append(wantFlags, `windows.sandbox="elevated"`)
		}
		for _, s := range wantFlags {
			if !strings.Contains(rendered, s) {
				t.Errorf("missing %q in %s", s, rendered)
			}
		}
		if !strings.Contains(prompt, "Stock equals one") {
			t.Errorf("missing acceptance criterion: %s", prompt)
		}
		write(t, root, "stock.txt", "1")
		return roleResult{Message: "Restored stock."}, nil
	}
	var first, second bytes.Buffer
	selected := []string{"--check", "Makefile:test"}
	for _, out := range []*bytes.Buffer{&first, &second} {
		if err := runWorkerAttempt(context.Background(), root, dir, selected, &codexLiveRoute, execute, out); err != nil {
			t.Fatal(err)
		}
	}
	if launches != 1 || !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatalf("unexpected replay: %d %q %q", launches, &first, &second)
	}
	installInventoryCheckFixture(t)
	verify := []string{"Makefile:test", "stock.txt"}
	command := func(ctx context.Context, _ string, _ string, argv []string) (*exec.Cmd, error) {
		return exec.CommandContext(ctx, argv[0], argv[1:]...), nil
	}
	// An identical non-sandboxed success must never count as sandbox evidence.
	invoke(t, root, 0, "check", "stock", "Makefile", "stock.txt", "--", "make", "-f", "Makefile", "test")
	for _, step := range []struct {
		want   int
		reused bool
	}{{0, false}, {0, true}, {7, false}} {
		if step.reused {
			write(t, root, "README.md", "A change unrelated to inventory")
		}
		if step.want == 7 {
			write(t, root, "stock.txt", "0")
		}
		var stdout, stderr bytes.Buffer
		selected := sandboxCheckCommand(command)
		if step.reused {
			selected = func(context.Context, string, string, []string) (*exec.Cmd, error) {
				return nil, errors.New("the native executable is unavailable")
			}
		}
		code, err := runVerifyUsing(root, dir, verify, &stdout, &stderr, selected)
		if err != nil || code != step.want || strings.Contains(stdout.String(), "Reused passing check") != step.reused {
			t.Fatalf("verify got %d %v %q %q (want %+v)", code, err, &stdout, &stderr, step)
		}
	}
	evidence, err := readCheckEvidence(dir)
	if err != nil || len(evidence) != 3 {
		t.Fatalf("expected three actual checks and no duplicate evidence: %v %+v", err, evidence)
	}
	var isolated int
	for _, result := range evidence {
		if result.Isolation == liveCodexIsolation {
			isolated++
		}
	}
	if isolated != 2 {
		t.Fatalf("unexpected isolation evidence: %+v", evidence)
	}
	write(t, root, "Makefile", "test:\n\tmodified test recipe\n")
	var stdout, stderr bytes.Buffer
	if code, err := runVerifyUsing(root, dir, verify, &stdout, &stderr, command); code != 1 ||
		err == nil || !strings.Contains(err.Error(), "changed since worker dispatch") {
		t.Fatalf("edited recipe must not validate the worker: %d %v %q", code, err, &stdout)
	}
}
