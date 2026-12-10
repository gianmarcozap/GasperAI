package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResumeDistinguishesLatestEvidenceFromMatchingFiles(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "audit", "-", "Inspect checks", "Prepare")
	write(t, root, "input.txt", "original")
	inputs, err := snapshotInputs(root, []string{"input.txt"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(fixtureTaskDir(t, root, "audit"), "checks")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	zero := 0
	first := checkResult{Argv: []string{"example"}, Inputs: inputs, InputsStable: true, ExitCode: &zero, StartedAt: time.Unix(10, 0)}
	unavailable := first
	unavailable.StartedAt = first.StartedAt.Add(time.Second)
	unavailable.ExitCode, unavailable.Error = nil, "isolated check could not start"
	other := first
	first.Isolation, unavailable.Isolation = liveCodexIsolation, liveCodexIsolation
	for name, rec := range map[string]checkResult{"a.json": unavailable, "b.json": first, "c.json": other} {
		if err := writeJSON(dir, name, rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, changed := range []bool{false, true} {
		if changed {
			write(t, root, "input.txt", "changed")
		}
		var report struct {
			Checks []struct {
				Latest   *bool `json:"latest_attempt"`
				Reusable *bool `json:"reusable"`
			}
		}
		if err := json.Unmarshal(invoke(t, root, 0, "resume", "audit"), &report); err != nil || len(report.Checks) != 3 {
			t.Fatalf("history: %+v %v", report, err)
		}
		for i, row := range report.Checks {
			if row.Latest == nil || *row.Latest != (i != 1) || row.Reusable == nil || *row.Reusable != (i == 2 && !changed) {
				t.Fatalf("wrong evidence flags at row %d (changed=%v): %+v", i, changed, row)
			}
		}
	}
}

func TestStartAndResume(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Write the regression check")
	write(t, root, "gasperai.json", `{"default_profile":"balanced","profiles":{"balanced":{"host":"codex","roles":{"orchestrator":{"model":"gpt-6.2-sol"},"worker":{"model":"gpt-6.2-astra"}}}}}`)
	invoke(t, root, 0, "checkpoint", "stock", "Inspect the fixture")
	invoke(t, root, 1, "start", "stock", "balanced", "Overwrite", "Unknown")

	output := invoke(t, root, 0, "resume", "stock")
	var resumed struct {
		Task taskRecord `json:"task"`
	}
	if err := json.Unmarshal(output, &resumed); err != nil {
		t.Fatal(err)
	}
	task := resumed.Task
	if task.Objective != "Restore stock once" || task.NextStep != "Inspect the fixture" || task.ProfileName != "balanced" || task.Profile.Host != "codex" {
		t.Fatalf("unexpected resumed task: %+v", task)
	}
	for name, expected := range map[string]role{
		"orchestrator": {Model: "gpt-6.2-astra", Effort: "high"},
		"worker":       {Model: "gpt-6.2-sol"},
		"researcher":   {Model: "gpt-6.1-terra"},
	} {
		if got := task.Profile.Roles[name]; got != expected {
			t.Errorf("resumed role %q = %+v, want %+v", name, got, expected)
		}
	}
}

func TestPortableResumeIncludesHandoffHostMismatchAndReviews(t *testing.T) {
	root := fixture(t)
	write(t, root, "inventory.go", "package inventory\n")
	invoke(t, root, 0, "start", "portable", "-", "Deliver portable resume", "Run review")
	invoke(t, root, 0, "prepare", "portable", "--accept", "Resume emits portable handoff", "--preserve", "Existing resume fields")

	// Freeze and approve a standard review so resume surfaces both receipts and review status.
	var freezeResp map[string]any
	if err := json.Unmarshal(invoke(t, root, 0, "review", "portable", "freeze", "standard", "inventory.go"), &freezeResp); err != nil {
		t.Fatal(err)
	}
	id := freezeResp["candidate"].(string)
	invoke(t, root, 0, "review", "portable", "submit", id, "reviewer", "approve", "Looks solid.")

	// Simulate resuming this codex task from an antigravity runtime host.
	t.Setenv("GASPERAI_HOST", "antigravity")
	raw := invoke(t, root, 0, "resume", "portable")
	var resumed struct {
		Reviews         []reviewReceipt `json:"reviews"`
		PortableHandoff portableHandoff `json:"portable_handoff"`
	}
	if err := json.Unmarshal(raw, &resumed); err != nil {
		t.Fatalf("unmarshal portable resume: %v", err)
	}
	if len(resumed.Reviews) != 1 || resumed.Reviews[0].Outcome != "approved" {
		t.Fatalf("expected 1 approved review receipt in resume, got %+v", resumed.Reviews)
	}
	h := resumed.PortableHandoff
	if h.Version != 1 || h.TaskID != "portable" || h.TaskHost != "codex" || h.RuntimeHost != "antigravity" || !h.HostMismatch {
		t.Fatalf("unexpected portable handoff host detection: %+v", h)
	}
	if h.ReviewStatus != "approved" || len(h.Criteria) != 1 || len(h.Preserve) != 1 {
		t.Fatalf("unexpected portable handoff criteria/review summary: %+v", h)
	}
	if h.RecommendedCmd != "Continue on host codex (profile balanced) or start a new task on antigravity" {
		t.Fatalf("unexpected recommended command on host mismatch: %q", h.RecommendedCmd)
	}
	handoffJSON, _ := json.Marshal(h)
	if bytes.Contains(handoffJSON, []byte(root)) {
		t.Fatalf("portable_handoff leaked host-specific absolute path %q: %s", root, handoffJSON)
	}
}

func TestPortableResumeTracksChecksWorktreeDeliveryAndReviewPriority(t *testing.T) {
	root := initWorkflowGitRepo(t)
	write(t, root, "gasperai.json", codexSetupConfig)
	write(t, root, "input.txt", "v1\n")
	gitTaskFixture(t, root, "add", "gasperai.json", "input.txt")
	gitTaskFixture(t, root, "commit", "-m", "initial")

	t.Setenv("GASPERAI_HOST", "codex")
	invoke(t, root, 0, "start", "wt-portable", "-", "Deliver worktree feature", "Verify", "--worktree")
	invoke(t, root, 0, "prepare", "wt-portable", "--accept", "Worktree handoff tracks checks and delivery")

	// Locate worktree path from resume and record one passing check + one historical check.
	var initial struct {
		Task taskRecord `json:"task"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "wt-portable"), &initial); err != nil {
		t.Fatal(err)
	}
	wtRoot := initial.Task.WorktreePath
	if wtRoot == "" {
		t.Fatal("expected worktree path for --worktree task")
	}
	staleInputs, err := snapshotInputs(wtRoot, []string{"input.txt"})
	if err != nil {
		t.Fatal(err)
	}
	write(t, wtRoot, "input.txt", "v2\n")
	gitTaskFixture(t, wtRoot, "add", "input.txt")
	gitTaskFixture(t, wtRoot, "commit", "-m", "update input")

	inputs, err := snapshotInputs(wtRoot, []string{"input.txt"})
	if err != nil {
		t.Fatal(err)
	}
	checksDir := filepath.Join(fixtureTaskDir(t, root, "wt-portable"), "checks")
	if err := os.MkdirAll(checksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	zero := 0
	var withCand struct {
		PortableHandoff portableHandoff `json:"portable_handoff"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "wt-portable"), &withCand); err != nil {
		t.Fatal(err)
	}
	passing := checkResult{Argv: []string{"go", "test"}, Candidate: withCand.PortableHandoff.Candidate, Inputs: inputs, InputsStable: true, ExitCode: &zero, StartedAt: time.Unix(20, 0)}
	stale := passing
	stale.StartedAt = time.Unix(10, 0)
	stale.Inputs = staleInputs
	if err := writeJSON(checksDir, "a.json", stale); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(checksDir, "b.json", passing); err != nil {
		t.Fatal(err)
	}

	// Freeze standard (approved) AND high (pending/disputed) reviews; high-risk non-approved must win.
	var stdFreeze map[string]any
	if err := json.Unmarshal(invoke(t, root, 0, "review", "wt-portable", "freeze", "standard", "input.txt"), &stdFreeze); err != nil {
		t.Fatal(err)
	}
	invoke(t, root, 0, "review", "wt-portable", "submit", stdFreeze["candidate"].(string), "reviewer", "approve", "ok")
	var highFreeze map[string]any
	if err := json.Unmarshal(invoke(t, root, 0, "review", "wt-portable", "freeze", "high", "input.txt"), &highFreeze); err != nil {
		t.Fatal(err)
	}
	invoke(t, root, 0, "review", "wt-portable", "submit", highFreeze["candidate"].(string), "judge_a", "approve", "ok")
	invoke(t, root, 0, "review", "wt-portable", "submit", highFreeze["candidate"].(string), "judge_b", "reject", "needs fix")

	var resumed struct {
		PortableHandoff portableHandoff `json:"portable_handoff"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "wt-portable"), &resumed); err != nil {
		t.Fatal(err)
	}
	h := resumed.PortableHandoff
	if h.Branch != "gasper/wt-portable" || h.BaseBranch == "" || h.Candidate == "" {
		t.Fatalf("missing git worktree identity in portable_handoff: %+v", h)
	}
	if h.TotalChecks != 2 || h.ReusableChecks != 1 {
		t.Fatalf("expected 1 reusable check out of 2, got %+v", h)
	}
	if h.ReviewStatus != "disputed" {
		t.Fatalf("expected high-risk disputed status to take priority over standard approved, got %q", h.ReviewStatus)
	}
	if h.DeliveryStatus != "blocked" || len(h.PendingActions) == 0 || h.RecommendedCmd != h.PendingActions[0] {
		t.Fatalf("expected blocked delivery with pending_actions and recommended_command, got %+v", h)
	}
	handoffJSON, _ := json.Marshal(h)
	if bytes.Contains(handoffJSON, []byte(root)) || bytes.Contains(handoffJSON, []byte(wtRoot)) {
		t.Fatalf("portable_handoff leaked local paths: %s", handoffJSON)
	}

	// Verify inline vs worktree ready-delivery recommendation.
	readyDelivery := &deliveryReport{Status: "ready"}
	inlineHandoff := buildPortableHandoff(root, taskRecord{ID: "inline-task", ProfileName: "balanced", Profile: profile{Host: "codex"}}, "abc123", nil, nil, nil, readyDelivery)
	if inlineHandoff.RecommendedCmd != "gasperai pr inline-task create" {
		t.Fatalf("expected inline ready task to recommend pr create, got %q", inlineHandoff.RecommendedCmd)
	}
	wtHandoff := buildPortableHandoff(root, taskRecord{ID: "wt-task", WorktreePath: wtRoot, ProfileName: "balanced", Profile: profile{Host: "codex"}}, "abc123", nil, nil, nil, readyDelivery)
	if wtHandoff.RecommendedCmd != "gasperai finish wt-task --merge" {
		t.Fatalf("expected worktree ready task to recommend finish --merge, got %q", wtHandoff.RecommendedCmd)
	}
}

func TestCheckEvidence(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a subprocess")
	}
	root := fixture(t)
	write(t, root, "example.txt", "before")
	invoke(t, root, 0, "start", "stock", "balanced", "Restore stock once", "Check the fixture")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GASPERAI_CHECK_FIXTURE", "1")
	for _, check := range []struct {
		mode string
		code int
	}{{"pass", 0}, {"fail", 7}} {
		t.Run(check.mode, func(t *testing.T) {
			invoke(t, root, check.code, "check", "stock", "example.txt", "--", program, "-test.run=^TestCheckFixtureProcess$", "--", check.mode)
		})
	}
	output := invoke(t, root, 0, "resume", "stock")
	for _, expected := range []string{`"exit_code": 0`, `"exit_code": 7`, `"applicability": "inputs_match"`} {
		if !bytes.Contains(output, []byte(expected)) {
			t.Errorf("resume output is missing %s: %s", expected, output)
		}
	}

	write(t, root, "example.txt", "changed")
	output = invoke(t, root, 0, "resume", "stock")
	if !bytes.Contains(output, []byte(`"applicability": "historical"`)) || bytes.Contains(output, []byte(`"applicability": "inputs_match"`)) {
		t.Fatalf("changed inputs should make the evidence historical: %s", output)
	}
}

func TestCheckFixtureProcess(t *testing.T) {
	if os.Getenv("GASPERAI_CHECK_FIXTURE") != "1" {
		return
	}
	if os.Args[len(os.Args)-1] == "fail" {
		os.Exit(7)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	write(t, root, "gasperai.json", `{"default_profile":"balanced","profiles":{"balanced":{"host":"codex","roles":{"orchestrator":{"model":"gpt-6.2-astra","effort":"high"},"worker":{"model":"gpt-6.2-sol"},"researcher":{"model":"gpt-6.1-terra"}}}}}`)
	return root
}

func fixtureTaskDir(t *testing.T, root, id string) string {
	t.Helper()
	dir, err := taskDirectory(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func invoke(t *testing.T, root string, want int, args ...string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if got := run(root, args, &stdout, &stderr); got != want {
		t.Fatalf("%v: exit = %d, want %d; stderr: %s", args, got, want, &stderr)
	}
	return stdout.Bytes()
}
