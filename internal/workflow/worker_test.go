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
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPreparedWorkerAndRunnerEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("uses offline worker and check subprocesses")
	}
	root := fixture(t)
	write(t, root, "stock.txt", "0")
	write(t, root, "--", "A plain file, not a command delimiter")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Change the inventory fixture")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one", "--preserve", "Do not edit other files", "--ref", "stock.txt", "Inventory fixture")
	dir := fixtureTaskDir(t, root, "stock")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installInventoryCheckFixture(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	process := codexProcess{executable: exe, dir: root, prefix: []string{"-test.run=^TestInventoryWorkflowFixture$", "--", "worker"}}
	var first, again bytes.Buffer
	selected := []string{"--check", "Makefile:test"}
	if err := runPreparedWorker(ctx, dir, selected, process, &first); err != nil {
		t.Fatal(err)
	}
	if err := runPreparedWorker(ctx, dir, selected, codexProcess{}, &again); err != nil || !bytes.Equal(first.Bytes(), again.Bytes()) {
		t.Fatalf("worker restarted or changed its saved result: %v, %s", err, &again)
	}
	payload, err := os.ReadFile(filepath.Join(root, "stock.txt"))
	if err != nil || string(payload) != "1" {
		t.Fatalf("fixture worker did not write expected stock: %s (%v)", payload, err)
	}
	verify := []string{"verify", "stock", "Makefile:test", "stock.txt", "--"}
	invoke(t, root, 0, verify...)
	if output := invoke(t, root, 0, verify...); !bytes.Contains(output, []byte("Reused passing check")) {
		t.Fatalf("unchanged check was not reused: %s", output)
	}
	write(t, root, "Makefile", "test:\n\tstock check\n# Changed declaration file\n")
	if output := invoke(t, root, 0, verify...); bytes.Contains(output, []byte("Reused passing check")) {
		t.Fatalf("check was reused after its declaration file changed: %s", output)
	}
	write(t, root, "stock.txt", "0")
	invoke(t, root, 7, verify...)

	var resumed struct {
		Work struct {
			Status string
			Result *roleResult
		}
		Checks []struct {
			ExitCode int `json:"exit_code"`
		}
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "stock"), &resumed); err != nil ||
		resumed.Work.Status != "completed" || resumed.Work.Result == nil || resumed.Work.Result.Message != "Restored stock." || len(resumed.Checks) != 3 {
		t.Fatalf("missing worker result or check evidence: %+v (%v)", resumed, err)
	}
}

func TestPreparedWorkerDoesNotRelaunchUnknownAttempt(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	dir := fixtureTaskDir(t, root, "stock")
	if err := os.Mkdir(filepath.Join(dir, "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := runPreparedWorker(context.Background(), dir, nil, codexProcess{executable: filepath.Join(root, "does-not-exist")}, &out)
	if err == nil || !strings.Contains(err.Error(), "will not be relaunched") || !bytes.Contains(out.Bytes(), []byte("in_progress_or_unknown")) {
		t.Fatalf("unknown attempt was not preserved: %v %s", err, &out)
	}
	if _, err := os.Stat(filepath.Join(dir, "work", "report.json")); !os.IsNotExist(err) {
		t.Fatalf("unknown attempt was overwritten: %v", err)
	}
}

func installInventoryCheckFixture(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	name := "make"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	write(t, bin, "check.go", `package main
import "os"
func main() {
  if len(os.Args) != 4 || os.Args[1] != "-f" || os.Args[2] != "Makefile" || os.Args[3] != "test" {
    os.Exit(2)
  }
  if os.Getenv("GASPER_TEST_STOCK_CHECK") == "fail" {
    os.Exit(45)
  }
  content, err := os.ReadFile("stock.txt")
  if err != nil || string(content) != "1" {
    os.Exit(7)
  }
}
`)
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(bin, name), filepath.Join(bin, "check.go"))
	cmd.Dir = bin
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build local check fixture: %v: %s", err, output)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestVerifyFreshReplacesCachedPassWithObservedFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture subprocess")
	}
	root := fixture(t)
	write(t, root, "stock.txt", "1")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Verify stock", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	installInventoryCheckFixture(t)
	t.Setenv("GASPER_TEST_STOCK_CHECK", "pass")
	invoke(t, root, 0, "verify", "stock", "Makefile:test", "stock.txt")

	t.Setenv("GASPER_TEST_STOCK_CHECK", "fail")
	if out := invoke(t, root, 0, "verify", "stock", "Makefile:test", "stock.txt"); !bytes.Contains(out, []byte("Reused passing check")) {
		t.Fatalf("ordinary verify should reuse the pass for unchanged files: %s", out)
	}
	if out := invoke(t, root, 45, "verify", "stock", "--fresh", "Makefile:test", "stock.txt"); bytes.Contains(out, []byte("Reused passing check")) {
		t.Fatalf("fresh verification reused prior evidence: %s", out)
	}
	results, err := readCheckEvidence(fixtureTaskDir(t, root, "stock"))
	if err != nil || len(results) != 2 {
		t.Fatalf("want one pass and one fresh failure in evidence, got %d (%v)", len(results), err)
	}
	for _, result := range results {
		if result.ExitCode == nil || (*result.ExitCode != 0 && *result.ExitCode != 45) || !result.InputsStable {
			t.Fatalf("unexpected check evidence: %+v", result)
		}
	}
	if hasReusablePass(results, results[0].Argv, results[0].Inputs, nil) {
		t.Fatal("fresh failure did not supersede the cached pass")
	}
	invoke(t, root, 45, "verify", "stock", "Makefile:test", "stock.txt")
}

func TestVerifyRejectsUndeclaredCheck(t *testing.T) {
	root := fixture(t)
	write(t, root, "stock.txt", "1")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	var out, stderr bytes.Buffer
	if code := run(root, []string{"verify", "stock", "Makefile:test", "stock.txt"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "not declared") {
		t.Fatalf("verify should reject undeclared check: %d, %s", code, &stderr)
	}
	if _, err := os.Stat(filepath.Join(fixtureTaskDir(t, root, "stock"), "checks")); !os.IsNotExist(err) {
		t.Fatalf("verify created evidence for an undeclared check: %v", err)
	}
}

func TestVerifyDoesNotReuseAnOlderPassAfterFailure(t *testing.T) {
	passed, failed := 0, 7
	argv := []string{"go", "test", "./..."}
	inputs := map[string]string{"stock.go": "candidate"}
	now := time.Now()
	older := checkResult{Argv: argv, Inputs: inputs, StartedAt: now, InputsStable: true, ExitCode: &passed}
	later := checkResult{Argv: argv, Inputs: inputs, StartedAt: now.Add(time.Second), InputsStable: true, ExitCode: &failed}
	if !hasReusablePass([]checkResult{older}, argv, inputs, nil) || hasReusablePass([]checkResult{later, older}, argv, inputs, nil) {
		t.Fatal("reuse must reflect the latest matching attempt")
	}
}

func TestVerifyRejectsChangedDeclaration(t *testing.T) {
	root := fixture(t)
	write(t, root, "stock.txt", "1")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	write(t, root, "Makefile", "build:\n\tstock build\n")
	var out, stderr bytes.Buffer
	if code := run(root, []string{"verify", "stock", "Makefile:test", "stock.txt"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "declaration changed") {
		t.Fatalf("verify must reject a missing live declaration before launching: %d %s", code, &stderr)
	}
	if _, err := os.Stat(filepath.Join(fixtureTaskDir(t, root, "stock"), "checks")); !os.IsNotExist(err) {
		t.Fatalf("changed declaration created check evidence: %v", err)
	}
}

func TestVerifySupportsRegisteredPackageScriptAndRejectsRemoval(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture subprocess")
	}
	root := fixture(t)
	write(t, root, "stock.txt", "1")
	write(t, root, "package.json", `{"scripts":{"test:contract":"stock check"}}`)
	invoke(t, root, 0, "start", "stock", "-", "Validate contract", "Verify")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Contract passes", "--script", "npm", "test:contract")

	bin := t.TempDir()
	write(t, bin, "npm.go", `package main
import "os"
func main() {
	if len(os.Args) != 3 || os.Args[1] != "run" || os.Args[2] != "test:contract" {
		os.Exit(2)
	}
}
`)
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(bin, "npm.exe"), filepath.Join(bin, "npm.go"))
	cmd.Dir = bin
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build npm fixture: %v: %s", err, out)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	invoke(t, root, 0, "verify", "stock", "package.json#scripts.test:contract", "stock.txt")
	if out := invoke(t, root, 0, "verify", "stock", "package.json#scripts.test:contract", "stock.txt"); !bytes.Contains(out, []byte("Reused passing check")) {
		t.Fatalf("expected reused check: %s", out)
	}
	write(t, root, "package.json", `{"scripts":{"other":"node other.js"}}`)
	var out, stderr bytes.Buffer
	if code := run(root, []string{"verify", "stock", "package.json#scripts.test:contract", "stock.txt"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "declaration changed") {
		t.Fatalf("expected declaration changed error after script removal, got code=%d stderr=%q", code, &stderr)
	}
}

func TestVerifyInvalidatesCachedPassWhenDeclaredEnvChangesWithoutStoringRawValues(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture subprocess")
	}
	root := fixture(t)
	write(t, root, "stock.txt", "1")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Verify env dependency", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	installInventoryCheckFixture(t)

	t.Setenv("GASPER_TEST_STOCK_CHECK", "pass-secret-token")
	invoke(t, root, 0, "verify", "stock", "--env", "GASPER_TEST_STOCK_CHECK", "Makefile:test", "stock.txt")

	if out := invoke(t, root, 0, "verify", "stock", "--env", "GASPER_TEST_STOCK_CHECK", "Makefile:test", "stock.txt"); !bytes.Contains(out, []byte("Reused passing check")) {
		t.Fatalf("expected reuse while env is unchanged: %s", out)
	}

	// Ensure raw env value is never persisted in check receipts or resume output.
	resumedPass := invoke(t, root, 0, "resume", "stock")
	if bytes.Contains(resumedPass, []byte("pass-secret-token")) {
		t.Fatalf("raw env value leaked into resume/receipt: %s", resumedPass)
	}
	if !bytes.Contains(resumedPass, []byte(`"sha256:`)) {
		t.Fatalf("expected hashed env digest in resume: %s", resumedPass)
	}

	// Changing the declared env var automatically invalidates reuse without --fresh.
	t.Setenv("GASPER_TEST_STOCK_CHECK", "fail")
	var resumedDuringChange struct {
		Checks []struct {
			Applicability string `json:"applicability"`
			Reusable      bool   `json:"reusable"`
		}
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "stock"), &resumedDuringChange); err != nil || len(resumedDuringChange.Checks) != 1 ||
		resumedDuringChange.Checks[0].Applicability != "historical" || resumedDuringChange.Checks[0].Reusable {
		t.Fatalf("expected historical non-reusable receipt after env change: %+v (%v)", resumedDuringChange, err)
	}

	if out := invoke(t, root, 45, "verify", "stock", "--env", "GASPER_TEST_STOCK_CHECK", "Makefile:test", "stock.txt"); bytes.Contains(out, []byte("Reused passing check")) {
		t.Fatalf("env change should prevent reuse without --fresh: %s", out)
	}

	// Rejects invalid and duplicate --env names.
	for _, args := range [][]string{
		{"verify", "stock", "--env", "BAD=1", "Makefile:test", "stock.txt"},
		{"verify", "stock", "--env", "A", "--env", "A", "Makefile:test", "stock.txt"},
	} {
		var out, stderr bytes.Buffer
		if code := run(root, args, &out, &stderr); code != 1 {
			t.Fatalf("expected failure for %v, got code=%d stderr=%q", args, code, &stderr)
		}
	}
}

func TestInventoryWorkflowFixture(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i == -1 || len(os.Args) <= i+1 {
		return
	}
	switch os.Args[i+1] {
	case "worker", "worker-memory":
		expected := []string{"exec", "--json", "--model", "gpt-6.2-sol", "--sandbox", "workspace-write", "-"}
		prompt, err := io.ReadAll(os.Stdin)
		if err != nil || !slices.Equal(os.Args[i+2:], expected) || !strings.Contains(string(prompt), "Stock equals one") ||
			!strings.Contains(string(prompt), "Inventory fixture") || !strings.Contains(string(prompt), "Do not edit other files") {
			os.Exit(2)
		}
		_, payload, found := strings.Cut(string(prompt), "\n\nAssignment JSON:\n")
		var actual struct {
			Memory *memorinNote `json:"memory_context"`
		}
		if !found || json.Unmarshal([]byte(payload), &actual) != nil {
			os.Exit(2)
		}
		if os.Args[i+1] == "worker" && actual.Memory != nil ||
			os.Args[i+1] == "worker-memory" && (actual.Memory == nil || actual.Memory.Topic != "inventory/cancellation" ||
				actual.Memory.Note != "Only once per order" || actual.Memory.Revision != 2 || !strings.Contains(string(prompt), "reference data")) {
			os.Exit(2)
		}
		if err := os.WriteFile("stock.txt", []byte("1"), 0o600); err != nil {
			os.Exit(2)
		}
		fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"Restored stock."}}`)
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":8}}`)
		os.Exit(0)
	}
}

func TestWorkerPromptControlledEngineering(t *testing.T) {
	t.Run("omitted when controlled_engineering is false", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "Makefile", "test:\n\tgo test ./...\n")
		invoke(t, root, 0, "start", "plain", "-", "Plain fix", "Implement")
		invoke(t, root, 0, "prepare", "plain", "--accept", "Works")
		dir := fixtureTaskDir(t, root, "plain")

		var gotPrompt string
		var gotAssignment workerHandoff
		var out bytes.Buffer
		err := runWorkerAttempt(context.Background(), root, dir, []string{"--check", "Makefile:test"}, nil, func(_ context.Context, _ string, assignment workerHandoff, prompt string) (roleResult, error) {
			gotAssignment = assignment
			gotPrompt = prompt
			return roleResult{Message: "Done."}, nil
		}, &out)
		if err != nil {
			t.Fatalf("runWorkerAttempt failed: %v", err)
		}
		if gotAssignment.ControlledEngineering || strings.Contains(gotPrompt, "Controlled Engineering") || strings.Contains(gotPrompt, "controlled_engineering") {
			t.Fatalf("unexpected controlled engineering instruction/field when disabled:\n%s", gotPrompt)
		}
	})

	t.Run("injected when controlled_engineering is true", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "Makefile", "test:\n\tgo test ./...\n")
		invoke(t, root, 0, "profile", "controlled", "balanced", "on")
		invoke(t, root, 0, "start", "ctrl", "-", "Controlled fix", "Implement")
		invoke(t, root, 0, "prepare", "ctrl", "--accept", "Minimal root-cause fix")
		dir := fixtureTaskDir(t, root, "ctrl")

		var gotPrompt string
		var gotAssignment workerHandoff
		var out bytes.Buffer
		err := runWorkerAttempt(context.Background(), root, dir, []string{"--check", "Makefile:test"}, nil, func(_ context.Context, _ string, assignment workerHandoff, prompt string) (roleResult, error) {
			gotAssignment = assignment
			gotPrompt = prompt
			return roleResult{Message: "Done."}, nil
		}, &out)
		if err != nil {
			t.Fatalf("runWorkerAttempt failed: %v", err)
		}
		if !gotAssignment.ControlledEngineering {
			t.Fatal("expected ControlledEngineering=true in worker assignment")
		}
		for _, want := range []string{
			`"controlled_engineering":true`,
			"Controlled Engineering & Less Braking:",
			"match existing codebase patterns",
			"justify any new state/flag/lock/abstraction/schema",
			"smallest root-cause fix",
			"without stopping early",
		} {
			if !strings.Contains(gotPrompt, want) {
				t.Fatalf("worker prompt missing %q:\n%s", want, gotPrompt)
			}
		}
	})
}
