package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/pr"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type deliveryRequirement struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Next   string `json:"next,omitempty"`
}

type deliveryReport struct {
	Checkout     string                `json:"checkout"`
	Candidate    string                `json:"candidate,omitempty"`
	Base         string                `json:"base,omitempty"`
	BaseCommit   string                `json:"base_commit,omitempty"`
	Status       string                `json:"status"`
	TargetBranch string                `json:"target_branch,omitempty"`
	Requirements []deliveryRequirement `json:"requirements,omitempty"`

	checks        []pr.CheckSummary
	gates         []string
	reviewOutcome string
}

func deliveryBase(root string, task taskRecord) string {
	if task.BaseBranch != "" {
		return task.BaseBranch
	}
	return worktree.DefaultBase(root)
}

func assessDelivery(root, dir string, task taskRecord, base, candidate string, prepared *preparation) (deliveryReport, error) {
	report := deliveryReport{Checkout: root, Candidate: candidate, Base: base, Status: "blocked"}
	if candidate == "" {
		report.Requirements = []deliveryRequirement{{"candidate", "uncommitted", "commit the task changes and verify the committed candidate"}}
		return report, nil
	}
	var err error
	report.BaseCommit, err = worktree.MergeBase(root, candidate, base)
	if err != nil {
		report.Requirements = []deliveryRequirement{
			{"base", "missing", fmt.Sprintf("restore base branch %q or verify repository git refs before retrying delivery", base)},
		}
		return report, nil
	}
	if prepared == nil || len(prepared.Repository.Checks) == 0 {
		report.Requirements = append(report.Requirements, deliveryRequirement{
			"verification", "missing", fmt.Sprintf("gasperai prepare %s --accept CRITERION --script MANAGER SCRIPT", task.ID),
		})
	} else if err := assessDeclaredChecks(root, dir, task.ID, prepared.Repository.Checks, &report); err != nil {
		return report, err
	}

	changed, err := worktree.ChangedFilesBetween(root, report.BaseCommit, candidate)
	if err != nil {
		return report, err
	}
	if err := assessGates(root, dir, task.ID, changed, &report); err != nil {
		return report, err
	}
	if err := assessReviews(root, dir, task.ID, &report); err != nil {
		return report, err
	}
	if !slices.ContainsFunc(report.Requirements, func(r deliveryRequirement) bool { return r.Status != "passed" }) {
		report.Status = "ready"
	}
	return report, nil
}

func assessDeclaredChecks(root, dir, taskID string, required []declaredCheck, report *deliveryReport) error {
	history, err := readCheckEvidence(dir)
	if err != nil {
		return err
	}
	for _, check := range required {
		requirement := deliveryRequirement{
			Name:   check.Source,
			Status: "missing",
			Next:   fmt.Sprintf("gasperai verify %s --locked %s INPUT...", taskID, check.Source),
		}
		var latest *checkResult
		for i := range history {
			entry := &history[i]
			if entry.Source != check.Source && (entry.Source != "" || !slices.Equal(entry.Argv, check.Argv)) {
				continue
			}
			requirement.Status = "stale"
			if entry.Source == check.Source && entry.Candidate == report.Candidate &&
				(latest == nil || takesCheckPrecedence(entry, latest)) {
				latest = entry
			}
		}
		if latest != nil && slices.Equal(latest.Argv, check.Argv) {
			switch {
			case !inputsMatch(root, latest.Inputs) || !envMatches(latest.Env):
				requirement.Status = "stale"
			case !isPassingCheck(latest):
				requirement.Status = "failed"
			case latest.InputProtection == windowsReadLock || latest.InputProtection == posixReadLock:
				requirement.Status, requirement.Next = "passed", ""
				report.checks = append(report.checks, pr.CheckSummary{
					Command: strings.Join(latest.Argv, " "), ExitCode: 0, Protection: latest.InputProtection,
				})
			}
		}
		report.Requirements = append(report.Requirements, requirement)
	}
	return nil
}

func assessReviews(root, dir, taskID string, report *deliveryReport) error {
	reviewDir := filepath.Join(dir, "reviews")
	if err := requireUnredirected(reviewDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(reviewDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	target, err := newReviewTarget(root, taskID)
	if err != nil {
		return err
	}
	risk := "standard"
	type frozenCandidate struct {
		id, path string
		snapshot reviewSnapshot
	}
	var snapshots []frozenCandidate
	for _, entry := range entries {
		if !entry.IsDir() || !reviewIdentity.MatchString(entry.Name()) {
			continue
		}
		frozen := frozenCandidate{id: entry.Name(), path: filepath.Join(reviewDir, entry.Name())}
		if err := readEvidenceFile(filepath.Join(frozen.path, "snapshot.json"), &frozen.snapshot); err != nil {
			return err
		}
		if frozen.snapshot.Task != taskID || snapshotIdentity(frozen.snapshot) != frozen.id {
			return errors.New("review snapshot does not match its identity")
		}
		if frozen.snapshot.Workspace != target.workspaceKey {
			continue // A closed worktree may have historical review receipts.
		}
		if frozen.snapshot.Risk == "high" {
			risk = "high"
		}
		snapshots = append(snapshots, frozen)
	}
	status := "missing"
	for _, frozen := range snapshots {
		if frozen.snapshot.Risk != risk {
			continue
		}
		if frozen.snapshot.Commit != report.Candidate {
			if status == "missing" {
				status = "stale"
			}
			continue
		}
		receipt, _, err := readReviewReceipt(target, frozen.path, frozen.id)
		if err != nil {
			return err
		}
		if receipt.Applicability != "current" {
			if status == "missing" {
				status = "stale"
			}
			continue
		}
		switch {
		case receipt.Outcome == "abandoned":
			if status == "missing" || status == "stale" {
				status = "abandoned"
			}
		case receipt.Outcome == "rejected" || receipt.Outcome == "disputed":
			status = "failed"
		case status != "failed" && receipt.CurrentApproval:
			status = "passed"
		case status == "missing" || status == "stale" || status == "abandoned":
			status = "pending"
		}
	}

	next := fmt.Sprintf("gasperai review %s freeze %s FILE... then run or submit review", taskID, risk)
	if status == "failed" {
		next = "address the review findings, commit the changes, and freeze a new candidate"
	}
	if status == "abandoned" {
		next = fmt.Sprintf("previous candidate abandoned; run gasperai review %s freeze %s FILE... for a fresh candidate", taskID, risk)
	}
	if status == "passed" {
		next = ""
		report.reviewOutcome = risk + " approved"
	}
	report.Requirements = append(report.Requirements, deliveryRequirement{"review:" + risk, status, next})
	return nil
}

func (r deliveryReport) requireReady() error {
	return requireDeliveryRequirements(r.Requirements)
}

func requireDeliveryRequirements(requirements []deliveryRequirement) error {
	var reasons []string
	for _, requirement := range requirements {
		if requirement.Status != "passed" {
			reasons = append(reasons, fmt.Sprintf("%s %s (%s)", requirement.Name, requirement.Status, requirement.Next))
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	return fmt.Errorf("delivery requires a current passing verification receipt for every declared check and applicable approvals: %s", strings.Join(reasons, "; "))
}

func confirmDeliveryCandidate(root, candidate string) error {
	current, err := worktree.CleanCommit(root)
	if err != nil {
		return err
	}
	if current == "" || current != candidate {
		return errors.New("the checkout changed before delivery; run resume to inspect the current candidate")
	}
	return nil
}

// authorizeDelivery re-reads the latest required evidence at the point of
// delivery, including failures recorded without changes to the Git commit.
func authorizeDelivery(root, dir string, task taskRecord, base, candidate string) error {
	if err := confirmDeliveryCandidate(root, candidate); err != nil {
		return err
	}
	prepared, err := taskPreparation(root, dir, &task)
	if err != nil {
		return err
	}
	report, err := assessDelivery(root, dir, task, base, candidate, prepared)
	if err != nil {
		return err
	}
	return report.requireReady()
}
