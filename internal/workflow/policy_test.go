package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoutePreviewsOnlyNecessaryWork(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Identify the change")
	dir := fixtureTaskDir(t, root, "stock")
	for _, tt := range []struct {
		name     string
		flags    []string
		path     string
		question string
	}{
		{"documentation", []string{"--kind", "docs"}, "direct", ""},
		{"known change", []string{"--kind", "change"}, "direct", ""},
		{"unknown boundary", []string{"--kind", "change", "--question", "Who owns cancellation retries?"}, "research", "Who owns cancellation retries?"},
		{"bug without red", []string{"--kind", "bug"}, "reproduce", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := invoke(t, root, 0, append([]string{"route", "stock"}, tt.flags...)...)
			var plan struct{ Route, Question string }
			if err := json.Unmarshal(raw, &plan); err != nil || plan.Route != tt.path || plan.Question != tt.question {
				t.Fatalf("unexpected route: %s (%v)", raw, err)
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "task.json" {
		t.Fatalf("preview wrote task state: %v %v", entries, err)
	}
}

func TestTDDUsesObservedEvidenceWithoutTreatingInfraFailureAsRed(t *testing.T) {
	root := fixture(t)
	write(t, root, "inventory.go", "original")
	write(t, root, "Makefile", "test:\n\tcheck inventory\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Reproduce the bug")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Restore stock once")
	dir := fixtureTaskDir(t, root, "stock")
	checks := filepath.Join(dir, "checks")
	if err := os.Mkdir(checks, 0o700); err != nil {
		t.Fatal(err)
	}
	argv := []string{"make", "-f", "Makefile", "test"}
	now := time.Now()
	isolation := ""
	record := func(filename string, offset time.Duration, code *int, stable bool) {
		t.Helper()
		inputs, err := snapshotInputs(root, []string{"inventory.go", "Makefile"})
		if err != nil {
			t.Fatal(err)
		}
		err = writeJSON(checks, filename, checkResult{Argv: argv, Inputs: inputs, StartedAt: now.Add(offset), ExitCode: code, InputsStable: stable, Isolation: isolation})
		if err != nil {
			t.Fatal(err)
		}
	}
	assertState := func(state string) {
		t.Helper()
		raw := invoke(t, root, 0, "tdd", "stock", "status")
		var got struct{ Status string }
		if err := json.Unmarshal(raw, &got); err != nil || got.Status != state {
			t.Fatalf("want %s: %s (%v)", state, raw, err)
		}
	}
	red := func(code int) []byte {
		t.Helper()
		return invoke(t, root, code, "tdd", "stock", "red", "Makefile:test", "Expected one stock restoration, observed two", "inventory.go")
	}
	assertState("needs_red")
	record("infra.json", 0, nil, true)
	red(1)
	assertState("needs_red")
	bad, good := 1, 0
	record("red.json", time.Second, &bad, true)
	red(0)
	assertState("awaiting_green")
	red(1)
	if raw := invoke(t, root, 0, "route", "stock", "--kind", "bug"); !bytes.Contains(raw, []byte(`"route": "direct"`)) {
		t.Fatalf("known reproduced bug did not route direct: %s", raw)
	}
	write(t, root, "inventory.go", "fixed")
	record("green.json", 2*time.Second, &good, true)
	assertState("green")
	write(t, root, "README.md", "irrelevant")
	assertState("green")
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	isolation = liveCodexIsolation
	if err := writeJSON(work, "report.json", workReport{Status: "completed", Isolation: isolation}); err != nil {
		t.Fatal(err)
	}
	assertState("awaiting_green")
	record("sandbox-green.json", 3*time.Second, &good, true)
	assertState("green")
	write(t, root, "inventory.go", "regressed")
	assertState("awaiting_green")
	record("failure.json", 4*time.Second, &bad, true)
	assertState("latest_check_failed")
	write(t, root, "Makefile", "test:\n\tdifferent check\n")
	assertState("declaration_changed")
}

func TestTDDAcceptsAntigravityWorkerIsolation(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", antigravitySetupConfig)
	write(t, root, "inventory.go", "original")
	write(t, root, "Makefile", "test:\n\tcheck inventory\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Reproduce the bug")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Restore stock once")
	dir := fixtureTaskDir(t, root, "stock")
	checks := filepath.Join(dir, "checks")
	if err := os.Mkdir(checks, 0o700); err != nil {
		t.Fatal(err)
	}
	argv := []string{"make", "-f", "Makefile", "test"}
	now := time.Now()
	bad, good := 1, 0
	inputs, err := snapshotInputs(root, []string{"inventory.go", "Makefile"})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(checks, "red.json", checkResult{Argv: argv, Inputs: inputs, StartedAt: now, ExitCode: &bad, InputsStable: true}); err != nil {
		t.Fatal(err)
	}
	invoke(t, root, 0, "tdd", "stock", "red", "Makefile:test", "Observed failure", "inventory.go")

	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(work, "report.json", workReport{Status: "completed", Isolation: liveAntigravityIsolation}); err != nil {
		t.Fatal(err)
	}
	write(t, root, "inventory.go", "fixed")
	fixedInputs, err := snapshotInputs(root, []string{"inventory.go", "Makefile"})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(checks, "agy-green.json", checkResult{Argv: argv, Inputs: fixedInputs, StartedAt: now.Add(time.Second), ExitCode: &good, InputsStable: true, Isolation: liveAntigravityIsolation}); err != nil {
		t.Fatal(err)
	}
	raw := invoke(t, root, 0, "tdd", "stock", "status")
	var got struct{ Status string }
	if err := json.Unmarshal(raw, &got); err != nil || got.Status != "green" {
		t.Fatalf("expected green for antigravity isolation, got %s (%v)", raw, err)
	}
}

func TestRedRequiresHumanObservedReason(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Reproduce the bug")
	var out, stderr bytes.Buffer
	code := run(root, []string{"tdd", "stock", "red", "Makefile:test", "  ", "inventory.go"}, &out, &stderr)
	if code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "observed failure reason") {
		t.Fatalf("missing review was not rejected: %d %q %q", code, &out, &stderr)
	}
}

func TestResearchExecutesPinnedResearcherAndReplaysIdempotently(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", antigravitySetupConfig)
	write(t, root, "retry.go", "package main\n")
	invoke(t, root, 0, "start", "retry", "-", "Fix retries", "Investigate ownership")
	invoke(t, root, 0, "prepare", "retry", "--accept", "Retries stop at 3", "--ref", "retry.go", "Retry handler")
	dir := fixtureTaskDir(t, root, "retry")

	calls := 0
	execFn := func(r role, prompt string) (roleResult, error) {
		calls++
		if r.Model != "gemini-3.8-flash-high" || !strings.Contains(prompt, "Who owns retries?") || !strings.Contains(prompt, "Retries stop at 3") {
			t.Fatalf("unexpected researcher dispatch: role=%+v prompt=%s", r, prompt)
		}
		return roleResult{Message: "retry.go owns retry handling."}, nil
	}
	var out bytes.Buffer
	if err := runResearchWith(root, dir, []string{"--use-antigravity", "--question", "Who owns retries?"}, &out, execFn); err != nil {
		t.Fatalf("initial research failed: %v", err)
	}
	out.Reset()
	if err := runResearchWith(root, dir, []string{"--use-antigravity", "--question", "Who owns retries?"}, &out, execFn); err != nil {
		t.Fatalf("replay research failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 researcher call, got %d", calls)
	}
	var report researchReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Reused || report.Result == nil || report.Result.Message != "retry.go owns retry handling." {
		t.Fatalf("unexpected replayed research report: %s (%v)", out.String(), err)
	}
	if err := runResearchWith(root, dir, []string{"--use-antigravity", "--question", "Different question?"}, &out, execFn); err == nil {
		t.Fatal("expected mismatched research question error")
	}
	resumed := invoke(t, root, 0, "resume", "retry")
	if !bytes.Contains(resumed, []byte(`"research"`)) || !bytes.Contains(resumed, []byte("retry.go owns retry handling.")) {
		t.Fatalf("resume missing research evidence: %s", resumed)
	}
}
