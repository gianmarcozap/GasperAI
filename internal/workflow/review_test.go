package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestReviewRejectsReservedWindowsReviewerID(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows reserved file names")
	}
	root := reviewFixture(t)
	id := reviewCommand(t, root, "freeze", "standard", "inventory.go")["candidate"].(string)
	assertReviewError(t, root, "requires REVIEWER", "submit", id, "con", "approve", "Reviewed")
	if got := reviewCommand(t, root, "status", id); got["received_judgments"] != float64(0) {
		t.Fatalf("reserved ID left a judgment: %v", got)
	}
}

func TestReviewGreenCheckDoesNotApproveAndLockRefusesWrites(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture subprocess")
	}
	root := reviewFixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GASPERAI_CHECK_FIXTURE", "1")
	invoke(t, root, 0, "check", "stock", "inventory.go", "--", exe, "-test.run=^TestCheckFixtureProcess$", "--", "pass")
	id := reviewCommand(t, root, "freeze", "high", "inventory.go")["candidate"].(string)
	record := filepath.Join(fixtureTaskDir(t, root, "stock"), "reviews", id)
	lock := filepath.Join(record, "submit.lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	assertReviewError(t, root, "no judgment was written", "submit", id, "alice", "approve", "Reviewed")
	if got := reviewCommand(t, root, "status", id); got["outcome"] != "pending" || got["received_judgments"] != float64(0) || got["current_approval"] != false {
		t.Fatalf("passing check or lock became approval: %v", got)
	}
	if _, err := os.Stat(filepath.Join(record, "judgments")); !os.IsNotExist(err) {
		t.Fatalf("lock did not protect the receipt: %v", err)
	}
	other := t.TempDir()
	write(t, other, "inventory.go", "package inventory\n")
	write(t, other, "gasperai.json", codexSetupConfig)
	invoke(t, other, 0, "start", "stock", "-", "Restore stock", "Review the candidate")
	if otherID := reviewCommand(t, other, "freeze", "high", "inventory.go")["candidate"]; otherID == id {
		t.Fatal("independent workspaces shared a fingerprint")
	}
}

func reviewFixture(t *testing.T) string {
	t.Helper()
	root := fixture(t)
	write(t, root, "inventory.go", "package inventory\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Review the candidate")
	return root
}

func reviewCommand(t *testing.T, root string, args ...string) map[string]any {
	t.Helper()
	raw := invoke(t, root, 0, append([]string{"review", "stock"}, args...)...)
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("invalid review report: %s (%v)", raw, err)
	}
	return result
}

func assertReviewError(t *testing.T, root, want string, args ...string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(root, append([]string{"review", "stock"}, args...), &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !bytes.Contains(stderr.Bytes(), []byte(want)) {
		t.Fatalf("expected %q: exit=%d stdout=%s stderr=%s", want, code, &stdout, &stderr)
	}
}

func TestRDDReceiptIsHistoricalAfterReviewedContentChanges(t *testing.T) {
	root := reviewFixture(t)
	initial := reviewCommand(t, root, "freeze", "standard", "inventory.go")
	id, ok := initial["candidate"].(string)
	if !ok || len(id) != 64 || initial["outcome"] != "pending" || initial["current_approval"] != false {
		t.Fatalf("freeze approved without a review: %v", initial)
	}
	reviewed := reviewCommand(t, root, "submit", id, "alice", "approve", "Compared the cancellation behavior with its acceptance test.")
	if reviewed["outcome"] != "approved" || reviewed["applicability"] != "current" || reviewed["current_approval"] != true {
		t.Fatalf("final judgment was not recorded: %v", reviewed)
	}
	write(t, root, "README.md", "Unrelated")
	if status := reviewCommand(t, root, "status", id); status["current_approval"] != true {
		t.Fatalf("unrelated file invalidated declared scope: %v", status)
	}
	write(t, root, "inventory.go", "package inventory\n// changed\n")
	if status := reviewCommand(t, root, "status", id); status["applicability"] != "historical" || status["current_approval"] != false {
		t.Fatalf("old approval was re-used: %v", status)
	}
	assertReviewError(t, root, "not current", "submit", id, "bob", "approve", "A changed candidate requires a new review")
	next := reviewCommand(t, root, "freeze", "standard", "inventory.go")
	if next["candidate"] == id || next["outcome"] != "pending" {
		t.Fatalf("changed candidate inherited old receipt: %v", next)
	}
}

func TestJDDRequiresTwoIndependentDeclaredReviewers(t *testing.T) {
	for _, tc := range []struct {
		second, outcome string
		approved        bool
	}{
		{"approve", "approved", true}, {"reject", "disputed", false},
	} {
		t.Run(tc.second, func(t *testing.T) {
			root := reviewFixture(t)
			id := reviewCommand(t, root, "freeze", "high", "inventory.go")["candidate"].(string)
			first := reviewCommand(t, root, "submit", id, "alice", "approve", "Reviewed test coverage and boundary conditions.")
			if first["outcome"] != "pending" || first["required_judgments"] != float64(2) ||
				first["current_approval"] != false || first["judgments"] != nil {
				t.Fatalf("partial decision leaked or granted approval: %v", first)
			}
			assertReviewError(t, root, "already submitted", "submit", id, "Alice", "approve", "Same identity cannot judge twice")
			second := reviewCommand(t, root, "submit", id, "bob", tc.second, "Independently inspected cancellation replay.")
			if judges, ok := second["judgments"].([]any); !ok || len(judges) != 2 ||
				second["outcome"] != tc.outcome || second["current_approval"] != tc.approved {
				t.Fatalf("unexpected dual outcome: %v", second)
			}
			assertReviewError(t, root, "already complete", "submit", id, "carol", "approve", "A third reviewer cannot overwrite the receipt")
		})
	}
}

func TestAutomatedReviewRunsStandardReviewerAndHighRiskBlindJudges(t *testing.T) {
	t.Run("standard risk dispatches reviewer", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "inventory.go", "package inventory\n")
		invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Review candidate")
		invoke(t, root, 0, "prepare", "stock", "--accept", "Stock restores cleanly")
		id := reviewCommand(t, root, "freeze", "standard", "inventory.go")["candidate"].(string)
		dir := fixtureTaskDir(t, root, "stock")

		var roles []string
		var out bytes.Buffer
		err := runLocalReviewWith(root, dir, []string{"run", id, "--use-antigravity"}, &out, func(name string, r role, prompt string) (roleResult, error) {
			roles = append(roles, name+":"+r.Model)
			if !bytes.Contains([]byte(prompt), []byte("package inventory")) {
				t.Fatalf("expected inline file excerpt in prompt: %s", prompt)
			}
			return roleResult{Message: "**APPROVE:** Verified inventory.go restores stock cleanly."}, nil
		})
		if err != nil {
			t.Fatalf("standard automated review failed: %v", err)
		}
		if len(roles) != 1 || roles[0] != "reviewer:gemini-4-neon-medium" {
			t.Fatalf("unexpected reviewer roles: %v", roles)
		}
		var receipt reviewReceipt
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || receipt.Outcome != "approved" || !receipt.CurrentApproval {
			t.Fatalf("unexpected receipt: %s (%v)", out.String(), err)
		}
		if len(receipt.Judgments) != 1 {
			t.Fatalf("expected 1 judgment, got %d", len(receipt.Judgments))
		}
		j := receipt.Judgments[0]
		if j.Host != "antigravity" || j.Profile != "antigravity" || j.Model != "gemini-4-neon-medium" || j.RecordedAt == "" {
			t.Fatalf("expected execution metadata in standard review judgment, got %+v", j)
		}
		// Verify metadata persists when queried via review status.
		status := reviewCommand(t, root, "status", id)
		judgments, ok := status["judgments"].([]any)
		if !ok || len(judgments) != 1 {
			t.Fatalf("expected 1 persisted judgment in status: %v", status)
		}
		persisted := judgments[0].(map[string]any)
		if persisted["model"] != "gemini-4-neon-medium" || persisted["host"] != "antigravity" || persisted["profile"] != "antigravity" {
			t.Fatalf("persisted judgment missing model metadata: %v", persisted)
		}
	})

	t.Run("high risk dispatches blind judge_a and judge_b", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "inventory.go", "package inventory\n")
		invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Review candidate")
		id := reviewCommand(t, root, "freeze", "high", "inventory.go")["candidate"].(string)
		dir := fixtureTaskDir(t, root, "stock")

		var mu sync.Mutex
		var seen []string
		var out bytes.Buffer
		err := runLocalReviewWith(root, dir, []string{"run", id, "--use-antigravity"}, &out, func(name string, r role, _ string) (roleResult, error) {
			mu.Lock()
			seen = append(seen, name+":"+r.Model)
			mu.Unlock()
			if name == "judge_a" {
				return roleResult{Message: "APPROVE: Checked invariant A."}, nil
			}
			return roleResult{Message: "REJECT: Missing boundary guard B."}, nil
		})
		if err != nil {
			t.Fatalf("high-risk automated review failed: %v", err)
		}
		slices.Sort(seen)
		if !slices.Equal(seen, []string{"judge_a:gemini-4-argon-high", "judge_b:gemini-4-neon-high"}) {
			t.Fatalf("unexpected judge roles: %v", seen)
		}
		var receipt reviewReceipt
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || receipt.Outcome != "disputed" || receipt.CurrentApproval || len(receipt.Judgments) != 2 {
			t.Fatalf("unexpected dual review receipt: %s (%v)", out.String(), err)
		}
		modelsByJudge := map[string]string{}
		for _, j := range receipt.Judgments {
			if j.Host != "antigravity" || j.Profile != "antigravity" || j.RecordedAt == "" {
				t.Fatalf("dual judge judgment missing metadata: %+v", j)
			}
			modelsByJudge[j.Reviewer] = j.Model
		}
		if modelsByJudge["judge_a"] != "gemini-4-argon-high" || modelsByJudge["judge_b"] != "gemini-4-neon-high" {
			t.Fatalf("unexpected recorded judge models: %v", modelsByJudge)
		}
	})
}

func TestLegacyReviewJudgmentWithoutModelMetadataRemainsValid(t *testing.T) {
	root := reviewFixture(t)
	id := reviewCommand(t, root, "freeze", "standard", "inventory.go")["candidate"].(string)
	judgmentsDir := filepath.Join(fixtureTaskDir(t, root, "stock"), "reviews", id, "judgments")
	if err := os.MkdirAll(judgmentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"reviewer":"alice","verdict":"approve","evidence":"Legacy judgment without model metadata"}`
	if err := os.WriteFile(filepath.Join(judgmentsDir, "alice.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	status := reviewCommand(t, root, "status", id)
	if status["outcome"] != "approved" || status["current_approval"] != true {
		t.Fatalf("legacy judgment failed validation: %v", status)
	}
}

func TestAutomatedReviewPersistsEffortAndSurfacesInResume(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", `{"default_profile":"codex-effort","profiles":{"codex-effort":{"host":"codex","roles":{"orchestrator":{"model":"gpt-6.2-astra","effort":"high"},"worker":{"model":"gpt-6.2-sol","effort":"medium"},"reviewer":{"model":"gpt-6.1-terra","effort":"high"}}}}}`)
	write(t, root, "inventory.go", "package inventory\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Review candidate")
	id := reviewCommand(t, root, "freeze", "standard", "inventory.go")["candidate"].(string)
	dir := fixtureTaskDir(t, root, "stock")

	var out bytes.Buffer
	err := runLocalReviewWith(root, dir, []string{"run", id, "--use-codex"}, &out, func(_ string, _ role, _ string) (roleResult, error) {
		return roleResult{Message: "APPROVE: Verified with high effort."}, nil
	})
	if err != nil {
		t.Fatalf("codex automated review failed: %v", err)
	}
	var resumed struct {
		Reviews []reviewReceipt `json:"reviews"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "stock"), &resumed); err != nil {
		t.Fatalf("unmarshal resume: %v", err)
	}
	if len(resumed.Reviews) != 1 || len(resumed.Reviews[0].Judgments) != 1 {
		t.Fatalf("expected 1 review judgment in resume, got %+v", resumed.Reviews)
	}
	j := resumed.Reviews[0].Judgments[0]
	if j.Host != "codex" || j.Profile != "codex-effort" || j.Model != "gpt-6.1-terra" || j.Effort != "high" || j.RecordedAt == "" {
		t.Fatalf("expected effort and execution metadata in resume review receipt, got %+v", j)
	}
}

func TestReviewRunRequiresUseAntigravity(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", antigravitySetupConfig)
	write(t, root, "inventory.go", "package inventory\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Review candidate")
	id := reviewCommand(t, root, "freeze", "standard", "inventory.go")["candidate"].(string)

	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "missing flag", args: []string{"run", id}},
		{name: "wrong flag", args: []string{"run", id, "--other"}},
		{name: "extra argument", args: []string{"run", id, "--use-antigravity", "extra"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertReviewError(t, root, "review run requires CANDIDATE --live|--use-antigravity|--use-codex|--use-claude", tc.args...)
		})
	}
}

func TestAutomatedReviewControlledEngineeringPayloadAndPrompt(t *testing.T) {
	t.Run("omitted when controlled_engineering is false", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "inventory.go", "package inventory\n")
		invoke(t, root, 0, "start", "plain-rev", "-", "Restore stock", "Review")
		var freezeResp map[string]any
		if err := json.Unmarshal(invoke(t, root, 0, "review", "plain-rev", "freeze", "standard", "inventory.go"), &freezeResp); err != nil {
			t.Fatal(err)
		}
		cand := freezeResp["candidate"].(string)
		dir := fixtureTaskDir(t, root, "plain-rev")

		var gotPrompt string
		var out bytes.Buffer
		err := runLocalReviewWith(root, dir, []string{"run", cand, "--use-antigravity"}, &out, func(_ string, _ role, prompt string) (roleResult, error) {
			gotPrompt = prompt
			return roleResult{Message: "APPROVE: Clean."}, nil
		})
		if err != nil {
			t.Fatalf("review run failed: %v", err)
		}
		if strings.Contains(gotPrompt, "controlled_engineering") || strings.Contains(gotPrompt, "Controlled Engineering check") {
			t.Fatalf("unexpected controlled engineering prompt/payload when disabled:\n%s", gotPrompt)
		}
	})

	t.Run("included for reviewer and blind judges when controlled_engineering is true", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "inventory.go", "package inventory\n")
		invoke(t, root, 0, "profile", "controlled", "antigravity", "on")
		invoke(t, root, 0, "start", "ctrl-rev", "antigravity", "Restore stock", "Review")
		invoke(t, root, 0, "prepare", "ctrl-rev", "--accept", "Minimal fix")

		var stdFreeze map[string]any
		if err := json.Unmarshal(invoke(t, root, 0, "review", "ctrl-rev", "freeze", "standard", "inventory.go"), &stdFreeze); err != nil {
			t.Fatal(err)
		}
		stdCand := stdFreeze["candidate"].(string)
		dir := fixtureTaskDir(t, root, "ctrl-rev")

		var stdPrompt string
		var stdOut bytes.Buffer
		if err := runLocalReviewWith(root, dir, []string{"run", stdCand, "--use-antigravity"}, &stdOut, func(_ string, _ role, prompt string) (roleResult, error) {
			stdPrompt = prompt
			return roleResult{Message: "APPROVE: Minimal and idiomatic."}, nil
		}); err != nil {
			t.Fatalf("standard review failed: %v", err)
		}
		for _, want := range []string{
			`"controlled_engineering":true`,
			"Controlled Engineering check:",
			"unjustified complexity",
			"speculative abstractions",
			"unrequested state, flags, locks, or schemas",
		} {
			if !strings.Contains(stdPrompt, want) {
				t.Fatalf("standard review prompt missing %q:\n%s", want, stdPrompt)
			}
		}

		var highFreeze map[string]any
		if err := json.Unmarshal(invoke(t, root, 0, "review", "ctrl-rev", "freeze", "high", "inventory.go"), &highFreeze); err != nil {
			t.Fatal(err)
		}
		highCand := highFreeze["candidate"].(string)

		var mu sync.Mutex
		promptsByRole := map[string]string{}
		var highOut bytes.Buffer
		if err := runLocalReviewWith(root, dir, []string{"run", highCand, "--use-antigravity"}, &highOut, func(name string, _ role, prompt string) (roleResult, error) {
			mu.Lock()
			promptsByRole[name] = prompt
			mu.Unlock()
			return roleResult{Message: "APPROVE: Checked complexity and scope."}, nil
		}); err != nil {
			t.Fatalf("high-risk review failed: %v", err)
		}
		for _, judge := range []string{"judge_a", "judge_b"} {
			p := promptsByRole[judge]
			if !strings.Contains(p, `"controlled_engineering":true`) || !strings.Contains(p, "Controlled Engineering check:") {
				t.Fatalf("%s prompt missing controlled engineering instruction/payload:\n%s", judge, p)
			}
		}
	})
}
