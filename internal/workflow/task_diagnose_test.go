package workflow

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func runDiagnoseGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s failed: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initDiagnoseGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	t.Setenv("GASPERAI_HOST", "codex")
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@gasperai.local"},
		{"config", "user.name", "GasperAI Test"},
	} {
		runDiagnoseGit(t, root, args...)
	}
	write(t, root, "gasperai.json", `{"default_profile":"balanced","profiles":{"balanced":{"host":"codex","roles":{"orchestrator":{"model":"gpt-6.2-astra","effort":"high"},"worker":{"model":"gpt-6.2-sol"},"researcher":{"model":"gpt-6.1-terra"},"reviewer":{"model":"gpt-6.2-astra"},"judge_a":{"model":"gpt-6.2-astra"},"judge_b":{"model":"gpt-6.2-sol"}}}}}`)
	write(t, root, "Makefile", "test:\n\techo ok\n")
	write(t, root, "app.txt", "v1\n")
	runDiagnoseGit(t, root, "add", ".")
	runDiagnoseGit(t, root, "commit", "-m", "initial")
	return root
}

func writePassingDeclaredCheck(t *testing.T, checkout, dir, candidate string) {
	t.Helper()
	inputs, err := snapshotInputs(checkout, []string{"app.txt", "Makefile"})
	if err != nil {
		t.Fatal(err)
	}
	checksDir := filepath.Join(dir, "checks")
	if err := os.MkdirAll(checksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	zero := 0
	rec := checkResult{
		Source:          "Makefile:test",
		Candidate:       candidate,
		InputProtection: lockedInputProtection(),
		Argv:            []string{"make", "-f", "Makefile", "test"},
		Inputs:          inputs,
		StartedAt:       time.Now().UTC(),
		ExitCode:        &zero,
		InputsStable:    true,
	}
	if err := writeJSON(checksDir, "", rec); err != nil {
		t.Fatal(err)
	}
}

func TestValidTaskID(t *testing.T) {
	valid := []string{"a", "fix-bug", "task-123", "0abc"}
	for _, id := range valid {
		if !ValidTaskID(id) {
			t.Errorf("ValidTaskID(%q) = false, want true", id)
		}
	}
	invalid := []string{"", "../bad", "BadCase", "has space", "under_score", "-leading", strings.Repeat("a", 65)}
	for _, id := range invalid {
		if ValidTaskID(id) {
			t.Errorf("ValidTaskID(%q) = true, want false", id)
		}
	}
}

func TestDiagnoseTaskNonexistentAndInvalid(t *testing.T) {
	root := fixture(t)
	if _, err := DiagnoseTask(root, "does-not-exist"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected clear not found error, got %v", err)
	}
	if _, err := DiagnoseTask(root, "../escape"); err == nil || !strings.Contains(err.Error(), "invalid task ID") {
		t.Fatalf("expected invalid task ID error, got %v", err)
	}
}

func TestDiagnoseTaskHealthyReadyAndMerged(t *testing.T) {
	root := initDiagnoseGitRepo(t)
	invoke(t, root, 0, "start", "wt-ready", "-", "Deliver worktree fix", "Prepare", "--worktree")
	invoke(t, root, 0, "prepare", "wt-ready", "--accept", "Worktree fix is verified")

	dir := fixtureTaskDir(t, root, "wt-ready")
	var rec taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &rec); err != nil {
		t.Fatal(err)
	}
	wtRoot := rec.WorktreePath
	if wtRoot == "" {
		t.Fatal("expected worktree path")
	}

	write(t, wtRoot, "app.txt", "v2\n")
	runDiagnoseGit(t, wtRoot, "add", ".")
	runDiagnoseGit(t, wtRoot, "commit", "-m", "implement and prepare")
	cand := runDiagnoseGit(t, wtRoot, "rev-parse", "HEAD")

	writePassingDeclaredCheck(t, wtRoot, dir, cand)
	var freezeResp map[string]any
	if err := json.Unmarshal(invoke(t, root, 0, "review", "wt-ready", "freeze", "standard", "app.txt"), &freezeResp); err != nil {
		t.Fatal(err)
	}
	reviewCand := freezeResp["candidate"].(string)
	invoke(t, root, 0, "review", "wt-ready", "submit", reviewCand, "reviewer", "approve", "All acceptance criteria met.")

	diag, err := DiagnoseTask(root, "wt-ready")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if !diag.Healthy || diag.Status != "ready" || !diag.Prepared || !diag.WorktreeOK || diag.Dirty {
		t.Fatalf("expected healthy ready diagnosis, got %+v", diag)
	}
	if diag.Branch != "gasper/wt-ready" || diag.BaseBranch != "main" || diag.Candidate != cand {
		t.Fatalf("unexpected git identity: branch=%q base=%q cand=%q", diag.Branch, diag.BaseBranch, diag.Candidate)
	}
	if diag.Checks.Total != 1 || diag.Checks.Passing != 1 || diag.Checks.Reusable != 1 || diag.Checks.Failing != 0 || diag.Checks.Stale != 0 {
		t.Fatalf("unexpected checks summary: %+v", diag.Checks)
	}
	if diag.Reviews == nil || diag.Reviews.CurrentOutcome != "approved" || diag.Reviews.ApprovedCount != 1 {
		t.Fatalf("unexpected reviews summary: %+v", diag.Reviews)
	}
	if diag.Delivery == nil || diag.Delivery.Status != "ready" {
		t.Fatalf("unexpected delivery summary: %+v", diag.Delivery)
	}
	for _, f := range diag.Findings {
		if f.Severity == "blocker" || f.Severity == "warning" {
			t.Fatalf("expected no blocker/warning findings on ready task, got %+v", f)
		}
	}

	invoke(t, root, 0, "finish", "wt-ready", "--merge")
	mergedDiag, err := DiagnoseTask(root, "wt-ready")
	if err != nil {
		t.Fatalf("DiagnoseTask after merge failed: %v", err)
	}
	if !mergedDiag.Healthy || mergedDiag.Status != "merged" || mergedDiag.MergedCommit != cand || mergedDiag.Delivery == nil || mergedDiag.Delivery.Status != "merged" {
		t.Fatalf("unexpected merged diagnosis: %+v", mergedDiag)
	}
}

func TestDiagnoseTaskUnprepared(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "unprepped", "-", "Add feature", "Run prepare")

	diag, err := DiagnoseTask(root, "unprepped")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if diag.Healthy || diag.Status != "unprepared" || diag.Prepared {
		t.Fatalf("expected unprepared diagnosis, got %+v", diag)
	}
	if len(diag.Findings) == 0 || diag.Findings[0].Severity != "blocker" || diag.Findings[0].Category != "preparation" {
		t.Fatalf("expected preparation blocker finding, got %+v", diag.Findings)
	}
}

func TestDiagnoseTaskWorkerErrorClassification(t *testing.T) {
	cases := []struct {
		name     string
		host     string
		errMsg   string
		wantCat  string
		wantHint string
	}{
		{name: "quota", host: "antigravity", errMsg: "HTTP 429 quota exhausted", wantCat: "quota", wantHint: "antigravity-no-argon"},
		{name: "permission", host: "codex", errMsg: "tool permission auto-denied", wantCat: "permission", wantHint: "permission"},
		{name: "timeout", host: "codex", errMsg: "context deadline exceeded", wantCat: "timeout", wantHint: "timed out"},
		{name: "auth", host: "claude", errMsg: "401 unauthorized: not logged in", wantCat: "auth", wantHint: "Re-authenticate"},
		{name: "model_unavailable", host: "antigravity", errMsg: "unknown model foo-99", wantCat: "model_unavailable", wantHint: "profile list"},
		{name: "execution_error", host: "codex", errMsg: "unexpected exit status 2", wantCat: "execution_error", wantHint: "gasperai doctor --probe"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			t.Setenv("GASPERAI_HOST", tc.host)
			write(t, root, "gasperai.json", `{"default_profile":"p","profiles":{"p":{"host":"`+tc.host+`","roles":{"orchestrator":{"model":"m1"},"worker":{"model":"m2"}}}}}`)
			invoke(t, root, 0, "start", "fail-worker", "p", "Run worker", "Verify")
			invoke(t, root, 0, "prepare", "fail-worker", "--accept", "Worker completes")

			dir := fixtureTaskDir(t, root, "fail-worker")
			workDir := filepath.Join(dir, "work")
			if err := os.MkdirAll(workDir, 0o700); err != nil {
				t.Fatal(err)
			}
			rep := workReport{
				Status:     "failed",
				DurationMS: 1250,
				Error:      tc.errMsg,
				Assignment: &workerHandoff{Model: "m2"},
			}
			if err := writeJSON(workDir, "report.json", rep); err != nil {
				t.Fatal(err)
			}

			diag, err := DiagnoseTask(root, "fail-worker")
			if err != nil {
				t.Fatalf("DiagnoseTask failed: %v", err)
			}
			if diag.Healthy || diag.Status != "failed" || diag.Worker == nil {
				t.Fatalf("expected failed worker diagnosis, got %+v", diag)
			}
			if diag.Worker.ErrorCategory != tc.wantCat || !strings.Contains(diag.Worker.Remediation, tc.wantHint) {
				t.Fatalf("worker classification = %+v, want category %q and hint containing %q", diag.Worker, tc.wantCat, tc.wantHint)
			}
			if len(diag.Findings) == 0 || diag.Findings[0].Severity != "blocker" || diag.Findings[0].Category != "worker" {
				t.Fatalf("expected prioritized worker blocker finding, got %+v", diag.Findings)
			}
		})
	}
}

func TestDiagnoseTaskInterruptedWorker(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stalled", "-", "Fix bug", "Run worker")
	invoke(t, root, 0, "prepare", "stalled", "--accept", "Bug is fixed")

	dir := fixtureTaskDir(t, root, "stalled")
	if err := os.MkdirAll(filepath.Join(dir, "work"), 0o700); err != nil {
		t.Fatal(err)
	}

	diag, err := DiagnoseTask(root, "stalled")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if diag.Healthy || diag.Status != "in_progress" || diag.Worker == nil {
		t.Fatalf("expected in_progress diagnosis, got %+v", diag)
	}
	if diag.Worker.Status != "in_progress_or_unknown" || !diag.Worker.Stalled {
		t.Fatalf("expected stalled worker state, got %+v", diag.Worker)
	}
	if len(diag.Findings) == 0 || diag.Findings[0].Severity != "blocker" || !strings.Contains(diag.Findings[0].Message, "stalled") {
		t.Fatalf("expected stalled worker blocker finding, got %+v", diag.Findings)
	}
}

func TestDiagnoseTaskFailingAndStaleChecks(t *testing.T) {
	root := initDiagnoseGitRepo(t)
	invoke(t, root, 0, "start", "checks-task", "-", "Verify checks", "Run checks")
	invoke(t, root, 0, "prepare", "checks-task", "--accept", "Checks pass")

	oldInputs, err := snapshotInputs(root, []string{"app.txt", "Makefile"})
	if err != nil {
		t.Fatal(err)
	}
	oldCand := runDiagnoseGit(t, root, "rev-parse", "HEAD")

	write(t, root, "app.txt", "v2\n")
	runDiagnoseGit(t, root, "add", ".")
	runDiagnoseGit(t, root, "commit", "-m", "update app and prepare")
	curCand := runDiagnoseGit(t, root, "rev-parse", "HEAD")

	curInputs, err := snapshotInputs(root, []string{"app.txt", "Makefile"})
	if err != nil {
		t.Fatal(err)
	}
	dir := fixtureTaskDir(t, root, "checks-task")
	checksDir := filepath.Join(dir, "checks")
	if err := os.MkdirAll(checksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	zero, two := 0, 2
	now := time.Now().UTC()
	stalePass := checkResult{
		Source: "Makefile:test", Candidate: oldCand, InputProtection: lockedInputProtection(),
		Argv: []string{"make", "-f", "Makefile", "test"}, Inputs: oldInputs,
		StartedAt: now.Add(-2 * time.Minute), ExitCode: &zero, InputsStable: true,
	}
	curPass := checkResult{
		Candidate: curCand, Argv: []string{"echo", "lint"}, Inputs: curInputs,
		StartedAt: now.Add(-1 * time.Minute), ExitCode: &zero, InputsStable: true,
	}
	curFail := checkResult{
		Source: "Makefile:test", Candidate: curCand, InputProtection: lockedInputProtection(),
		Argv: []string{"make", "-f", "Makefile", "test"}, Inputs: curInputs,
		StartedAt: now, ExitCode: &two, InputsStable: true,
	}
	for name, rec := range map[string]checkResult{"1-stale.json": stalePass, "2-pass.json": curPass, "3-fail.json": curFail} {
		if err := writeJSON(checksDir, name, rec); err != nil {
			t.Fatal(err)
		}
	}

	diag, err := DiagnoseTask(root, "checks-task")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if diag.Healthy || diag.Status != "blocked" {
		t.Fatalf("expected blocked unhealthy diagnosis, got status=%q healthy=%v", diag.Status, diag.Healthy)
	}
	if diag.Checks.Total != 3 || diag.Checks.Stale != 1 || diag.Checks.Passing != 1 || diag.Checks.Reusable != 1 || diag.Checks.Failing != 1 {
		t.Fatalf("unexpected check counts: %+v", diag.Checks)
	}
	if !slices.Equal(diag.Checks.FailedSources, []string{"Makefile:test"}) {
		t.Fatalf("failed_sources = %v, want [Makefile:test]", diag.Checks.FailedSources)
	}
	// Verify findings are prioritized: blockers before warnings.
	seenWarning := false
	for _, f := range diag.Findings {
		if f.Severity == "warning" {
			seenWarning = true
		} else if f.Severity == "blocker" && seenWarning {
			t.Fatalf("blocker appeared after warning in Findings: %+v", diag.Findings)
		}
	}
}

func TestDiagnoseTaskRejectedAndAbandonedReviews(t *testing.T) {
	root := initDiagnoseGitRepo(t)
	invoke(t, root, 0, "start", "rev-task", "-", "Review feature", "Run review")
	invoke(t, root, 0, "prepare", "rev-task", "--accept", "Review passes")
	runDiagnoseGit(t, root, "add", ".")
	runDiagnoseGit(t, root, "commit", "-m", "prepare")
	cand := runDiagnoseGit(t, root, "rev-parse", "HEAD")
	dir := fixtureTaskDir(t, root, "rev-task")
	writePassingDeclaredCheck(t, root, dir, cand)

	// Freeze and abandon first candidate.
	var firstFreeze map[string]any
	if err := json.Unmarshal(invoke(t, root, 0, "review", "rev-task", "freeze", "standard", "app.txt"), &firstFreeze); err != nil {
		t.Fatal(err)
	}
	firstID := firstFreeze["candidate"].(string)
	invoke(t, root, 0, "review", "rev-task", "abandon", firstID, "--reason", "Superseded by high-risk review")

	// Freeze high-risk candidate and record a rejection with model metadata from judge_a while judge_b is pending.
	var highFreeze map[string]any
	if err := json.Unmarshal(invoke(t, root, 0, "review", "rev-task", "freeze", "high", "app.txt"), &highFreeze); err != nil {
		t.Fatal(err)
	}
	highID := highFreeze["candidate"].(string)
	judgmentsDir := filepath.Join(dir, "reviews", highID, "judgments")
	if err := os.MkdirAll(judgmentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(judgmentsDir, "judge_a.json", reviewJudgment{
		Reviewer:   "judge_a",
		Verdict:    "reject",
		Evidence:   "Missing nil guard on handler input",
		Host:       "antigravity",
		Profile:    "antigravity-no-argon",
		Model:      "gemini-4-hydrogen-high",
		RecordedAt: "2026-12-01T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	pendingDiag, err := DiagnoseTask(root, "rev-task")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if pendingDiag.Healthy || pendingDiag.Status != "blocked" || pendingDiag.Reviews == nil {
		t.Fatalf("expected blocked diagnosis with reviews, got %+v", pendingDiag)
	}
	rev := pendingDiag.Reviews
	if rev.Total != 2 || rev.AbandonedCount != 1 || rev.PendingCount != 1 || !slices.Equal(rev.PendingJudges, []string{"judge_b"}) {
		t.Fatalf("unexpected pending/abandoned review counts: %+v", rev)
	}
	if rev.LatestRejection == nil || rev.LatestRejection.Reviewer != "judge_a" || rev.LatestRejection.Model != "gemini-4-hydrogen-high" || !strings.Contains(rev.LatestRejection.Evidence, "Missing nil guard") {
		t.Fatalf("missing latest rejection evidence: %+v", rev.LatestRejection)
	}

	// Add judge_b rejection so outcome transitions to rejected.
	if err := writeJSON(judgmentsDir, "judge_b.json", reviewJudgment{
		Reviewer:   "judge_b",
		Verdict:    "reject",
		Evidence:   "Missing regression test for nil input",
		Host:       "antigravity",
		Profile:    "antigravity-no-argon",
		Model:      "gemini-4-neon-high",
		RecordedAt: "2026-12-01T10:05:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	rejDiag, err := DiagnoseTask(root, "rev-task")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if rejDiag.Reviews.CurrentOutcome != "rejected" || rejDiag.Reviews.RejectedCount != 1 || rejDiag.Reviews.AbandonedCount != 1 || len(rejDiag.Reviews.PendingJudges) != 0 {
		t.Fatalf("unexpected rejected review summary: %+v", rejDiag.Reviews)
	}
	if rejDiag.Reviews.LatestRejection == nil || rejDiag.Reviews.LatestRejection.Reviewer != "judge_b" || rejDiag.Reviews.LatestRejection.Model != "gemini-4-neon-high" {
		t.Fatalf("expected judge_b as latest rejection, got %+v", rejDiag.Reviews.LatestRejection)
	}
}

func TestDiagnoseTaskDirtyCheckout(t *testing.T) {
	root := initDiagnoseGitRepo(t)
	invoke(t, root, 0, "start", "dirty-task", "-", "Fix bug", "Commit")
	invoke(t, root, 0, "prepare", "dirty-task", "--accept", "Bug fixed")
	// Leave gasper/changes/dirty-task.md uncommitted so checkout is dirty.

	diag, err := DiagnoseTask(root, "dirty-task")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if diag.Healthy || diag.Status != "blocked" || !diag.Dirty || diag.Candidate != "" {
		t.Fatalf("expected dirty blocked diagnosis, got %+v", diag)
	}
	hasCheckoutBlocker := false
	for _, f := range diag.Findings {
		if f.Severity == "blocker" && f.Category == "checkout" {
			hasCheckoutBlocker = true
		}
	}
	if !hasCheckoutBlocker {
		t.Fatalf("expected checkout blocker finding, got %+v", diag.Findings)
	}
}

func TestDiagnoseTaskMissingWorktreeGraceful(t *testing.T) {
	root := initDiagnoseGitRepo(t)
	invoke(t, root, 0, "start", "gone-wt", "-", "Worktree task", "Verify", "--worktree")
	dir := fixtureTaskDir(t, root, "gone-wt")
	var rec taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &rec); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(rec.WorktreePath); err != nil {
		t.Fatal(err)
	}

	diag, err := DiagnoseTask(root, "gone-wt")
	if err != nil {
		t.Fatalf("expected graceful diagnosis on missing worktree, got error: %v", err)
	}
	if diag.Healthy || diag.WorktreeOK || diag.Status != "blocked" {
		t.Fatalf("expected blocked broken-worktree diagnosis, got %+v", diag)
	}
	if len(diag.Findings) == 0 || diag.Findings[0].Severity != "blocker" || diag.Findings[0].Category != "worktree" {
		t.Fatalf("expected worktree blocker finding, got %+v", diag.Findings)
	}
}

func TestDiagnoseTaskMemorinCheckpointAndHostMismatch(t *testing.T) {
	root := initDiagnoseGitRepo(t)
	invoke(t, root, 0, "start", "cp-task", "-", "Checkpoint task", "Resume later")
	invoke(t, root, 0, "prepare", "cp-task", "--accept", "Checkpoint surfaces")
	runDiagnoseGit(t, root, "add", ".")
	runDiagnoseGit(t, root, "commit", "-m", "prepare")

	invoke(t, root, 0, "memorin", "checkpoint", "cp-task", "Saved halfway state",
		"--next", "Run verify --locked",
		"--decisions", "Keep existing API",
		"--blockers", "Waiting on test fixture",
		"--files", "app.txt")

	t.Setenv("GASPERAI_HOST", "antigravity")
	diag, err := DiagnoseTask(root, "cp-task")
	if err != nil {
		t.Fatalf("DiagnoseTask failed: %v", err)
	}
	if !diag.HostMismatch || diag.Host != "codex" || diag.RuntimeHost != "antigravity" {
		t.Fatalf("expected host mismatch (task=codex, runtime=antigravity), got %+v", diag)
	}
	if diag.Checkpoint == nil || diag.Checkpoint.Summary != "Saved halfway state" || diag.Checkpoint.Revision != 1 || diag.Checkpoint.Blockers != "Waiting on test fixture" {
		t.Fatalf("expected Memorin checkpoint surfaced, got %+v", diag.Checkpoint)
	}
	var sawMismatch, sawCheckpointInfo, sawCheckpointBlocker bool
	for _, f := range diag.Findings {
		if f.Category == "host_mismatch" && f.Severity == "warning" {
			sawMismatch = true
		}
		if f.Category == "checkpoint" && f.Severity == "info" && strings.Contains(f.Message, "Saved halfway state") {
			sawCheckpointInfo = true
		}
		if f.Category == "checkpoint" && f.Severity == "warning" && strings.Contains(f.Message, "Waiting on test fixture") {
			sawCheckpointBlocker = true
		}
	}
	if !sawMismatch || !sawCheckpointInfo || !sawCheckpointBlocker {
		t.Fatalf("missing expected host_mismatch/checkpoint findings: %+v", diag.Findings)
	}
}
