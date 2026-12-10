package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/backend"
	"github.com/gianmarcozap/GasperAI/internal/frontend"
	"github.com/gianmarcozap/GasperAI/internal/pr"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

func TestPRCreateRequiresPassingVerificationByDefault(t *testing.T) {
	root := initWorkflowGitRepo(t)
	invoke(t, root, 0, "start", "pr-gate", "-", "Test PR verification gate", "Verify first", "--worktree")

	var stdout, stderr bytes.Buffer
	code := run(root, []string{"pr", "pr-gate", "create"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "passing verification receipt") {
		t.Fatalf("expected verification gate refusal, got code=%d stderr=%q", code, stderr.String())
	}

	// Clean up worktree.
	invoke(t, root, 0, "finish", "pr-gate", "--discard")
}

func gitTaskFixture(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestPRRejectsEvidenceFromAnEarlierCommit(t *testing.T) {
	root := initWorkflowGitRepo(t)
	gitTaskFixture(t, root, "switch", "-c", "feature")

	invoke(t, root, 0, "start", "stale-receipt", "-", "Audit candidate", "Verify")
	invoke(t, root, 0, "prepare", "stale-receipt", "--accept", "Go test passes", "--script", "go", "test")
	invoke(t, root, 0, "verify", "stale-receipt", "--locked", "go.mod#go.test", "fixture.go")
	approveFixture(t, root, "stale-receipt", "standard", "fixture.go")
	write(t, root, "app.txt", "a different commit\n")
	gitTaskFixture(t, root, "add", "app.txt")
	gitTaskFixture(t, root, "commit", "-m", "advance feature candidate")

	runCommand := pr.RunCommand
	t.Cleanup(func() { pr.RunCommand = runCommand })
	sideEffect := false
	pr.RunCommand = func(_ string, name string, args ...string) (string, error) {
		if name == "git" && len(args) > 0 && args[0] == "push" || name == "gh" {
			sideEffect = true
			return "https://example.invalid/pull/1", nil
		}
		return runCommand(root, name, args...)
	}
	var stderr bytes.Buffer
	code := run(root, []string{"pr", "stale-receipt", "create"}, io.Discard, &stderr)
	if code != 1 || sideEffect || !strings.Contains(stderr.String(), "go.mod#go.test stale") {
		t.Fatalf("stale delivery exit=%d contacted remote=%v stderr=%s", code, sideEffect, &stderr)
	}
}

func approveFixture(t *testing.T, root, id, risk string, files ...string) {
	t.Helper()
	var frozen reviewReceipt
	args := append([]string{"review", id, "freeze", risk}, files...)
	if err := json.Unmarshal(invoke(t, root, 0, args...), &frozen); err != nil {
		t.Fatal(err)
	}
	reviewers := []string{"reviewer"}
	if risk == "high" {
		reviewers = []string{"judge_a", "judge_b"}
	}
	for _, reviewer := range reviewers {
		invoke(t, root, 0, "review", id, "submit", frozen.Candidate, reviewer, "approve", "Inspected the fixture and its acceptance criteria")
	}
}

func TestPRRequiresAllCurrentEvidenceAndPushesVerifiedCommit(t *testing.T) {
	root := initWorkflowGitRepo(t)
	gitTaskFixture(t, root, "switch", "-c", "feature")
	if err := os.Mkdir(filepath.Join(root, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	migration := "migrations/001 new table.sql"
	write(t, root, migration, "CREATE TABLE fixture (id int);\n")
	write(t, root, ".gitignore", "gasper/changes/\ngasper/backend.json\n")
	gitTaskFixture(t, root, "add", ".")
	gitTaskFixture(t, root, "commit", "-m", "add fixture migration")
	candidate, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	remoteBase, err := worktree.Commit(root, "main")
	if err != nil {
		t.Fatal(err)
	}
	const id = "candidate"
	invoke(t, root, 0, "start", id, "-", "Create fixture table", "Verify")
	invoke(t, root, 0, "prepare", id, "--accept", "Go checks and migration pass", "--script", "go", "test", "--script", "go", "vet")
	invoke(t, root, 0, "verify", id, "--locked", "go.mod#go.test", "fixture.go")
	approveFixture(t, root, id, "high", migration)

	runCommand := pr.RunCommand
	t.Cleanup(func() { pr.RunCommand = runCommand })
	pushed, failDuringDiff, promoted := false, false, false
	pr.RunCommand = func(dir, name string, args ...string) (string, error) {
		switch {
		case name == "git" && len(args) > 0 && args[0] == "diff" && failDuringDiff:
			failDuringDiff = false
			configDir := filepath.Join(root, "gasper", "backend.json")
			if err := os.MkdirAll(configDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 1 || err == nil {
				t.Fatalf("concurrent gate failure exit=%d error=%v", code, err)
			}
			if err := os.Remove(configDir); err != nil {
				t.Fatal(err)
			}
			return runCommand(dir, name, args...)
		case name == "git" && len(args) > 0 && args[0] == "ls-remote":
			return remoteBase + "\trefs/heads/main\n", nil
		case name == "git" && len(args) > 0 && args[0] == "push":
			if want := candidate + ":refs/heads/feature"; args[len(args)-1] != want {
				return "", fmt.Errorf("expected pinned push %s, got %v", want, args)
			}
			pushed = true
			return "", nil
		case name == "gh" && args[1] == "create":
			if args[len(args)-1] != "--draft" {
				return "", fmt.Errorf("PR should start as a draft: %v", args)
			}
			return "https://example.invalid/pull/1", nil
		case name == "gh" && args[1] == "view":
			return fmt.Sprintf(`{"headRefOid":"%s","baseRefOid":"%s","isDraft":%t}`, candidate, remoteBase, !promoted), nil
		case name == "gh" && args[1] == "ready":
			promoted = true
			return "", nil
		case name == "gh" && args[1] == "edit":
			body := args[len(args)-1]
			for _, text := range []string{candidate, remoteBase, "go vet ./...", "backend:db", "backend:sec", "high approved"} {
				if !strings.Contains(body, text) {
					return "", fmt.Errorf("PR body is missing %q: %s", text, body)
				}
			}
			return "https://example.invalid/pull/1", nil
		}
		return runCommand(dir, name, args...)
	}
	invoke(t, root, 1, "pr", id, "create")
	if pushed {
		t.Fatal("delivery pushed without all declared checks and gates")
	}
	var state struct {
		Delivery deliveryReport `json:"delivery"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	if state.Delivery.Candidate != candidate || state.Delivery.Status != "blocked" || !hasDeliveryNext(state.Delivery, "backend:db", "missing", "gasperai backend check") {
		t.Fatalf("unexpected resume state: %+v", state.Delivery)
	}
	invoke(t, root, 0, "verify", id, "--locked", "go.mod#go.vet", "fixture.go")
	if code, err := RunGate(root, "backend", []string{"check", id, "--changed-only"}, io.Discard); err != nil || code != 0 {
		t.Fatalf("backend check exit=%d error=%v", code, err)
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	if state.Delivery.Status != "ready" {
		t.Fatalf("ready candidate is blocked: %+v", state.Delivery)
	}
	// Unreadable configuration fails before the backend can emit its normal JSON report.
	configDir := filepath.Join(root, "gasper", "backend.json")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 1 || err == nil {
		t.Fatalf("invalid gate rerun exit=%d error=%v", code, err)
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	if state.Delivery.Candidate != candidate || !hasDeliveryNext(state.Delivery, "backend:policy", "failed", "fix gasper/backend.json") {
		t.Fatalf("invalid config prevented actionable resume: %+v", state.Delivery)
	}
	if err := os.Remove(configDir); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	if state.Delivery.Status != "blocked" || !hasDeliveryNext(state.Delivery, "backend:db", "failed", "gasperai backend check") {
		t.Fatalf("operational gate failure reused a previous pass: %+v", state.Delivery)
	}
	assertDeliveryRefused(t, root, "backend:db failed", "pr", id, "create")
	if pushed {
		t.Fatal("PR pushed after a failed gate rerun")
	}
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 0 || err != nil {
		t.Fatalf("backend recovery exit=%d error=%v", code, err)
	}
	failDuringDiff = true
	assertDeliveryRefused(t, root, "backend:db failed", "pr", id, "create")
	if pushed || failDuringDiff {
		t.Fatal("same-commit gate failure during delivery did not prevent push")
	}
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 0 || err != nil {
		t.Fatalf("backend recovery exit=%d error=%v", code, err)
	}
	// A config read failure starting while the base ref is absent must still record FAIL so restoring both does not revive PASS.
	gitTaskFixture(t, root, "branch", "-D", "main")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, err := RunGate(root, "backend", []string{"check", id, "--base", "main", "--only", "db"}, io.Discard); code != 1 || err == nil {
		t.Fatalf("missing-base config failure exit=%d error=%v", code, err)
	}
	if err := os.Remove(configDir); err != nil {
		t.Fatal(err)
	}
	gitTaskFixture(t, root, "branch", "main", remoteBase)
	assertDeliveryRefused(t, root, "backend:db failed", "pr", id, "create")
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 0 || err != nil {
		t.Fatalf("backend recovery after missing-base config failure exit=%d error=%v", code, err)
	}
	invoke(t, root, 0, "pr", id, "create")
	if !pushed {
		t.Fatal("the verified candidate was not pushed")
	}

	gitTaskFixture(t, root, "commit", "--allow-empty", "-m", "new candidate even with the same files")
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	if state.Delivery.Candidate == candidate || state.Delivery.Status != "blocked" {
		t.Fatalf("the new commit inherited delivery evidence: %+v", state.Delivery)
	}
	for _, required := range state.Delivery.Requirements {
		if required.Status != "stale" {
			t.Fatalf("expected stale evidence after commit change, got %+v", required)
		}
	}
}

func hasDeliveryNext(report deliveryReport, name, status, command string) bool {
	for _, requirement := range report.Requirements {
		if requirement.Name == name && requirement.Status == status && strings.HasPrefix(requirement.Next, command) {
			return true
		}
	}
	return false
}

func TestLatestFailedAttemptInvalidatesPassingEvidence(t *testing.T) {
	root := initWorkflowGitRepo(t)
	gitTaskFixture(t, root, "switch", "-c", "feature")
	write(t, root, "fixture_test.go", `package fixture
import ("os"; "testing")
func TestFixture(t *testing.T) {
	if os.Getenv("GASPERAI_FIXTURE_FAIL") != "" { t.Fatal("fixture failure") }
}
`)
	gitTaskFixture(t, root, "add", "fixture_test.go")
	gitTaskFixture(t, root, "commit", "-m", "add configurable fixture")
	const id = "last-attempt"
	invoke(t, root, 0, "start", id, "-", "Check candidate", "Verify")
	invoke(t, root, 0, "prepare", id, "--accept", "Test passes", "--script", "go", "test")
	invoke(t, root, 0, "verify", id, "--locked", "go.mod#go.test", "fixture_test.go")
	approveFixture(t, root, id, "standard", "fixture_test.go")
	t.Setenv("GASPERAI_FIXTURE_FAIL", "yes")
	invoke(t, root, 1, "verify", id, "--locked", "--env", "GASPERAI_FIXTURE_FAIL", "go.mod#go.test", "fixture_test.go")
	var state struct {
		Checks   []resumedCheck `json:"checks"`
		Delivery deliveryReport `json:"delivery"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, req := range state.Delivery.Requirements {
		if req.Name == "go.mod#go.test" && req.Status == "failed" {
			found = true
		}
	}
	if !found || state.Delivery.Status != "blocked" {
		t.Fatalf("latest failure did not block delivery: %+v", state.Delivery)
	}
	if len(state.Checks) != 2 {
		t.Fatalf("expected 2 check attempts, got %+v", state.Checks)
	}
	latestCount := 0
	for _, check := range state.Checks {
		if check.Reusable {
			t.Fatalf("stale or failed check remained reusable after latest failure: %+v", check)
		}
		if check.LatestAttempt {
			latestCount++
			if check.ExitCode == nil || *check.ExitCode == 0 {
				t.Fatalf("earlier passing check remained marked latest_attempt after failure: %+v", check)
			}
		}
	}
	if latestCount != 1 {
		t.Fatalf("expected exactly one latest_attempt receipt, got %d in %+v", latestCount, state.Checks)
	}

	// A legacy passing declared check with no candidate SHA must not appear reusable on a committed repo.
	zero := 0
	digest, err := inputDigest(root, "fixture_test.go")
	if err != nil {
		t.Fatal(err)
	}
	checkDir := filepath.Join(fixtureTaskDir(t, root, id), "checks")
	if err := writeJSON(checkDir, "legacy-no-candidate.json", checkResult{
		Source: "go.mod#go.test", Argv: []string{"go", "test", "./..."},
		Inputs: map[string]string{"fixture_test.go": digest}, InputProtection: windowsReadLock,
		StartedAt: time.Now().UTC(), ExitCode: &zero, InputsStable: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	for _, check := range state.Checks {
		if check.Candidate == "" && (check.Reusable || check.Applicability != "historical") {
			t.Fatalf("candidate-less passing receipt remained reusable on a git candidate: %+v", check)
		}
	}
	// Even on a dirty Git checkout (empty CleanCommit), a candidate-less receipt must stay non-reusable.
	write(t, root, "dirty.txt", "wip\n")
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	for _, check := range state.Checks {
		if check.Reusable || check.Applicability != "historical" {
			t.Fatalf("receipt remained reusable on a dirty git checkout: %+v", check)
		}
	}
}

func TestReviewScopeChangeMakesCommittedApprovalStale(t *testing.T) {
	root := initWorkflowGitRepo(t)
	const id = "criteria"
	invoke(t, root, 0, "start", id, "-", "Check candidate", "Review")
	invoke(t, root, 0, "prepare", id, "--accept", "Original acceptance", "--script", "go", "test")
	approveFixture(t, root, id, "standard", "app.txt")
	invoke(t, root, 0, "prepare", id, "--accept", "Updated acceptance", "--script", "go", "test")
	var state struct {
		Delivery deliveryReport `json:"delivery"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
		t.Fatal(err)
	}
	for _, r := range state.Delivery.Requirements {
		if r.Name == "review:standard" && r.Status == "stale" {
			return
		}
	}
	t.Fatalf("approval remained usable after criteria changed: %+v", state.Delivery)
}

func TestDeliveryEqualTimestampTieBreakerDeletedBaseAndFrontendGate(t *testing.T) {
	root := initWorkflowGitRepo(t)
	gitTaskFixture(t, root, "switch", "-c", "feature")
	for _, dir := range []string{"gasper", "migrations", filepath.Join("frontend", "src")} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, root, "gasper/backend.json", `{"migrations_dir":"migrations","endpoints":[{"name":"health","method":"GET","path":"/health","expect_status":200}]}`)
	write(t, root, "migrations/001 init.sql", "CREATE TABLE items (id int);\n")
	write(t, root, "frontend/package.json", `{"name":"web","scripts":{"build":"echo ok"}}`)
	write(t, root, "frontend/src/App.tsx", "export function App() { return null; }\n")
	gitTaskFixture(t, root, "add", ".")
	gitTaskFixture(t, root, "commit", "-m", "add migration, api policy, and frontend")
	candidate, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	baseCommit, err := worktree.MergeBase(root, candidate, "main")
	if err != nil {
		t.Fatal(err)
	}
	configDigest, _, err := backendConfigDigest(root)
	if err != nil {
		t.Fatal(err)
	}

	const id = "tie-fe-base"
	invoke(t, root, 0, "start", id, "-", "Check tie-breaker, frontend, and base recovery", "Verify")
	invoke(t, root, 0, "prepare", id, "--accept", "Checks and gates pass", "--script", "go", "test")
	invoke(t, root, 0, "verify", id, "--locked", "go.mod#go.test", "fixture.go")
	approveFixture(t, root, id, "standard", "frontend/src/App.tsx")

	// Missing frontend receipt blocks delivery.
	origRunCommand := pr.RunCommand
	t.Cleanup(func() { pr.RunCommand = origRunCommand })
	pr.RunCommand = func(dir, name string, args ...string) (string, error) {
		if name == "git" && len(args) > 0 && args[0] == "ls-remote" {
			return baseCommit + "\trefs/heads/main\n", nil
		}
		return origRunCommand(dir, name, args...)
	}
	assertDeliveryRefused(t, root, "frontend missing", "pr", id, "create")

	// Equal-timestamp PASS + FAIL receipts must fail closed regardless of filename order.
	gateDir := filepath.Join(fixtureTaskDir(t, root, id), "gates")
	if err := os.MkdirAll(gateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeGate := func(name string, r gateReceipt) {
		t.Helper()
		if err := writeJSON(gateDir, name, r); err != nil {
			t.Fatal(err)
		}
	}
	resumeDel := func() deliveryReport {
		t.Helper()
		var s struct {
			Delivery deliveryReport `json:"delivery"`
		}
		if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &s); err != nil {
			t.Fatal(err)
		}
		return s.Delivery
	}
	sameTime := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	writeGate("a-pass.json", gateReceipt{
		Candidate: candidate, Base: baseCommit, BackendConfig: configDigest, StartedAt: sameTime,
		Backend:       map[string]string{"db": "PASS", "api": "PASS", "sec": "PASS"},
		BackendSource: map[string]string{"db": backend.SourceCommit},
		BackendChecks: map[string]string{"sec.secrets": backend.SourceCommit}, // omits api.http external_http
	})
	writeGate("z-fail.json", gateReceipt{
		Candidate: candidate, Base: baseCommit, BackendConfig: configDigest, StartedAt: sameTime,
		Backend: map[string]string{"db": "FAIL"},
	})
	writeGate("a-fe-pass.json", gateReceipt{
		Candidate: candidate, Base: baseCommit, StartedAt: sameTime,
		Frontend: &frontend.Report{
			Status: "PASS", FrontendDir: "frontend", ChecksRun: []string{"build", "static"},
			CheckSource: map[string]string{"build": frontend.SourceWorktree, "static": frontend.SourceCommit},
		},
	})
	writeGate("z-fe-fail.json", gateReceipt{
		Candidate: candidate, Base: baseCommit, StartedAt: sameTime,
		Frontend: &frontend.Report{Status: "FAIL", FrontendDir: "frontend", ChecksRun: []string{"build", "static"}},
	})
	if d := resumeDel(); d.Status != "blocked" || !hasDeliveryNext(d, "backend:db", "failed", "gasperai backend check") || !hasDeliveryNext(d, "backend:api", "stale", "gasperai backend check") || !hasDeliveryNext(d, "frontend", "failed", "gasperai frontend check") {
		t.Fatalf("equal-timestamp failure or missing api.http provenance did not block: %+v", d)
	}

	// Newer PASS receipts (including a real live HTTP api check via RunGate) unblock delivery.
	var hits atomic.Int32
	var dirtyDuringAPI, corruptIndexAPI, dropBaseDuringAPI, failAPI atomic.Bool
	dirtyFile := filepath.Join(root, "transient-dirty.txt")
	gitIndexPath := filepath.Join(root, ".git", "index")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		switch {
		case dirtyDuringAPI.Load():
			_ = os.WriteFile(dirtyFile, []byte("dirty\n"), 0o644)
			w.WriteHeader(http.StatusInternalServerError)
		case corruptIndexAPI.Load():
			_ = os.WriteFile(gitIndexPath, []byte("bad"), 0o644)
			w.WriteHeader(http.StatusInternalServerError)
		case dropBaseDuringAPI.Load():
			cmd := exec.Command("git", "branch", "-D", "main")
			cmd.Dir = root
			_ = cmd.Run()
			w.WriteHeader(http.StatusInternalServerError)
		case failAPI.Load():
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	runAPI := func(wantCode int, extra ...string) error {
		t.Helper()
		args := append([]string{"check", id, "--only", "api", "--url", srv.URL}, extra...)
		code, err := RunGate(root, "backend", args, io.Discard)
		if code != wantCode {
			t.Fatalf("api gate %v exit=%d want=%d err=%v", args, code, wantCode, err)
		}
		return err
	}
	// Passing --save-baseline must NOT generate delivery PASS evidence.
	if err := runAPI(0, "--save-baseline"); err != nil {
		t.Fatal(err)
	}
	if d := resumeDel(); !hasDeliveryNext(d, "backend:api", "stale", "gasperai backend check") {
		t.Fatalf("passing --save-baseline generated delivery PASS evidence: %+v", d)
	}
	if err := runAPI(0); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected live api gate to query endpoint twice, got %d", got)
	}
	assertLatestAPIReceipt(t, gateDir, "PASS")

	// Failing --save-baseline must record FAIL (preserving external_http) and block delivery.
	failAPI.Store(true)
	_ = runAPI(1, "--save-baseline")
	failAPI.Store(false)
	assertLatestAPIReceipt(t, gateDir, "FAIL")
	if d := resumeDel(); d.Status != "blocked" || !hasDeliveryNext(d, "backend:api", "failed", "gasperai backend check") {
		t.Fatalf("failing --save-baseline did not invalidate prior PASS: %+v", d)
	}
	assertDeliveryRefused(t, root, "backend:api failed", "pr", id, "create")
	if err := runAPI(0); err != nil {
		t.Fatal(err)
	}

	// Failing rerun that dirties checkout must invalidate prior PASS even after cleanup.
	dirtyDuringAPI.Store(true)
	if err := runAPI(1); err == nil || !strings.Contains(err.Error(), "changed during the gate") {
		t.Fatalf("expected dirty-checkout error, got %v", err)
	}
	dirtyDuringAPI.Store(false)
	if err := os.Remove(dirtyFile); err != nil {
		t.Fatal(err)
	}
	if d := resumeDel(); d.Status != "blocked" || !hasDeliveryNext(d, "backend:api", "failed", "gasperai backend check") {
		t.Fatalf("dirty failing gate left PASS usable: %+v", d)
	}
	assertLatestAPIReceipt(t, gateDir, "FAIL")
	if err := runAPI(0); err != nil {
		t.Fatal(err)
	}

	// CleanCommit Git error during storeGateReceipt must also record FAIL with external_http.
	origIndex, err := os.ReadFile(gitIndexPath)
	if err != nil {
		t.Fatal(err)
	}
	corruptIndexAPI.Store(true)
	if err := runAPI(1); err == nil {
		t.Fatal("expected CleanCommit git error")
	}
	corruptIndexAPI.Store(false)
	if err := os.WriteFile(gitIndexPath, origIndex, 0o644); err != nil {
		t.Fatal(err)
	}
	if d := resumeDel(); d.Status != "blocked" || !hasDeliveryNext(d, "backend:api", "failed", "gasperai backend check") {
		t.Fatalf("CleanCommit git error left PASS usable: %+v", d)
	}
	assertLatestAPIReceipt(t, gateDir, "FAIL")
	if err := runAPI(0); err != nil {
		t.Fatal(err)
	}

	// Disappearing base ref during failing rerun must not resurrect PASS when restored.
	dropBaseDuringAPI.Store(true)
	_ = runAPI(1)
	dropBaseDuringAPI.Store(false)
	gitTaskFixture(t, root, "branch", "main", baseCommit)
	if d := resumeDel(); d.Status != "blocked" || !hasDeliveryNext(d, "backend:api", "failed", "gasperai backend check") {
		t.Fatalf("restoring base ref resurrected earlier PASS: %+v", d)
	}
	if err := runAPI(0); err != nil {
		t.Fatal(err)
	}

	later := time.Now().UTC().Add(time.Second)
	writeGate("b-pass-later.json", gateReceipt{
		Candidate: candidate, Base: baseCommit, BackendConfig: configDigest, StartedAt: later,
		Backend:       map[string]string{"db": "PASS", "sec": "PASS"},
		BackendSource: map[string]string{"db": backend.SourceCommit},
		BackendChecks: map[string]string{"sec.secrets": backend.SourceCommit},
	})
	// Frontend PASS missing build worktree provenance must be marked stale.
	writeGate("b-fe-no-build-prov.json", gateReceipt{
		Candidate: candidate, Base: baseCommit, StartedAt: later,
		Frontend: &frontend.Report{
			Status: "PASS", FrontendDir: "frontend", ChecksRun: []string{"build", "static"},
			CheckSource: map[string]string{"static": frontend.SourceCommit},
		},
	})
	if d := resumeDel(); d.Status != "blocked" || !hasDeliveryNext(d, "frontend", "stale", "gasperai frontend check") {
		t.Fatalf("frontend PASS missing build worktree provenance was not marked stale: %+v", d)
	}
	writeGate("b-fe-pass-later.json", gateReceipt{
		Candidate: candidate, Base: baseCommit, StartedAt: later.Add(time.Second),
		Frontend: &frontend.Report{
			Status: "PASS", FrontendDir: "frontend", ChecksRun: []string{"build", "static"},
			CheckSource: map[string]string{"build": frontend.SourceWorktree, "static": frontend.SourceCommit},
		},
	})
	if d := resumeDel(); d.Status != "ready" {
		t.Fatalf("expected ready once frontend and backend receipts pass: %+v", d)
	}

	// Deleting a task's recorded base branch still allows resume to report candidate and recovery guidance.
	var taskRec taskRecord
	taskDir := fixtureTaskDir(t, root, id)
	if err := readJSON(filepath.Join(taskDir, "task.json"), &taskRec); err != nil {
		t.Fatal(err)
	}
	taskRec.BaseBranch = "main"
	if err := writeJSON(taskDir, "task.json", taskRec); err != nil {
		t.Fatal(err)
	}
	gitTaskFixture(t, root, "branch", "-D", "main")
	if d := resumeDel(); d.Candidate != candidate || d.Status != "blocked" || !hasDeliveryNext(d, "base", "missing", "restore base branch") {
		t.Fatalf("deleted base did not yield actionable resume state: %+v", d)
	}

	// Malformed gasper/backend.json must block backend AND still report required frontend evidence in resume.
	gitTaskFixture(t, root, "branch", "main", baseCommit)
	write(t, root, "gasper/backend.json", "{malformed-json")
	gitTaskFixture(t, root, "add", "gasper/backend.json")
	gitTaskFixture(t, root, "commit", "-m", "commit malformed backend config")
	if d := resumeDel(); d.Status != "blocked" || !hasDeliveryNext(d, "backend:policy", "failed", "fix gasper/backend.json") || !hasDeliveryNext(d, "frontend", "stale", "gasperai frontend check") {
		t.Fatalf("malformed backend config suppressed frontend requirement in resume: %+v", d)
	}
}

func assertLatestAPIReceipt(t *testing.T, gateDir, wantStatus string) {
	t.Helper()
	entries, err := os.ReadDir(gateDir)
	if err != nil {
		t.Fatal(err)
	}
	var latest *gateReceipt
	for _, e := range entries {
		var r gateReceipt
		if err := readJSON(filepath.Join(gateDir, e.Name()), &r); err == nil && r.Backend["api"] != "" {
			if latest == nil || r.StartedAt.After(latest.StartedAt) {
				cp := r
				latest = &cp
			}
		}
	}
	if latest == nil || latest.Backend["api"] != wantStatus || latest.BackendSource["api"] != backend.SourceExternalHTTP || latest.BackendChecks["api.http"] != backend.SourceExternalHTTP {
		t.Fatalf("latest api receipt want %s with external_http provenance, got %+v", wantStatus, latest)
	}
}
