package workflow

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type taskFinding struct {
	Severity    string `json:"severity"`
	Category    string `json:"category"`
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"`
}

type taskWorkerDiag struct {
	Status        string `json:"status"`
	Isolation     string `json:"isolation,omitempty"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"effort,omitempty"`
	DurationMS    int64  `json:"duration_ms,omitempty"`
	Error         string `json:"error,omitempty"`
	ErrorCategory string `json:"error_category,omitempty"`
	Remediation   string `json:"remediation,omitempty"`
	Stalled       bool   `json:"stalled,omitempty"`
	Message       string `json:"message,omitempty"`
}

type taskResearchDiag struct {
	Status        string `json:"status"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"effort,omitempty"`
	Question      string `json:"question,omitempty"`
	DurationMS    int64  `json:"duration_ms,omitempty"`
	Error         string `json:"error,omitempty"`
	ErrorCategory string `json:"error_category,omitempty"`
	Remediation   string `json:"remediation,omitempty"`
	Stalled       bool   `json:"stalled,omitempty"`
}

type taskChecksDiag struct {
	Total         int      `json:"total"`
	Passing       int      `json:"passing"`
	Failing       int      `json:"failing"`
	Stale         int      `json:"stale"`
	Reusable      int      `json:"reusable"`
	FailedSources []string `json:"failed_sources,omitempty"`
}

type taskReviewRejection struct {
	Candidate  string `json:"candidate"`
	Reviewer   string `json:"reviewer"`
	Model      string `json:"model,omitempty"`
	Host       string `json:"host,omitempty"`
	Profile    string `json:"profile,omitempty"`
	Evidence   string `json:"evidence"`
	RecordedAt string `json:"recorded_at,omitempty"`
	Current    bool   `json:"current"`
}

type taskReviewsDiag struct {
	Total           int                  `json:"total"`
	CurrentOutcome  string               `json:"current_outcome,omitempty"`
	ApprovedCount   int                  `json:"approved_count"`
	RejectedCount   int                  `json:"rejected_count"`
	DisputedCount   int                  `json:"disputed_count"`
	AbandonedCount  int                  `json:"abandoned_count"`
	PendingCount    int                  `json:"pending_count"`
	PendingJudges   []string             `json:"pending_judges,omitempty"`
	LatestRejection *taskReviewRejection `json:"latest_rejection,omitempty"`
}

type taskDeliveryRequirement struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Next   string `json:"next,omitempty"`
}

type taskDeliveryDiag struct {
	Status       string                    `json:"status"`
	Base         string                    `json:"base,omitempty"`
	BaseCommit   string                    `json:"base_commit,omitempty"`
	Requirements []taskDeliveryRequirement `json:"requirements,omitempty"`
}

type taskDiagnosis struct {
	TaskID       string             `json:"task_id"`
	Objective    string             `json:"objective,omitempty"`
	NextStep     string             `json:"next_step,omitempty"`
	Prepared     bool               `json:"prepared"`
	Checkout     string             `json:"checkout,omitempty"`
	WorktreeOK   bool               `json:"worktree_ok"`
	Dirty        bool               `json:"dirty,omitempty"`
	Branch       string             `json:"branch,omitempty"`
	BaseBranch   string             `json:"base_branch,omitempty"`
	Candidate    string             `json:"candidate,omitempty"`
	MergedCommit string             `json:"merged_commit,omitempty"`
	Profile      string             `json:"profile,omitempty"`
	Host         string             `json:"host,omitempty"`
	RuntimeHost  string             `json:"runtime_host,omitempty"`
	HostMismatch bool               `json:"host_mismatch,omitempty"`
	Status       string             `json:"status"`
	Healthy      bool               `json:"healthy"`
	Summary      string             `json:"summary"`
	Worker       *taskWorkerDiag    `json:"worker,omitempty"`
	Research     *taskResearchDiag  `json:"research,omitempty"`
	Checks       taskChecksDiag     `json:"checks"`
	TDDStatus    string             `json:"tdd_status,omitempty"`
	Reviews      *taskReviewsDiag   `json:"reviews,omitempty"`
	Delivery     *taskDeliveryDiag  `json:"delivery,omitempty"`
	Checkpoint   *memorinCheckpoint `json:"checkpoint,omitempty"`
	Findings     []taskFinding      `json:"findings,omitempty"`
}

func validTaskID(id string) bool {
	return taskID.MatchString(id) && filepath.IsLocal(id)
}

func diagnoseTask(root, id string) (taskDiagnosis, error) {
	if !validTaskID(id) {
		return taskDiagnosis{}, fmt.Errorf("invalid task ID %q", id)
	}
	owner, dir, err := findTaskDirectory(root, id)
	if err != nil {
		return taskDiagnosis{}, err
	}
	var record taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &record); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return taskDiagnosis{}, fmt.Errorf("task %q not found", id)
		}
		return taskDiagnosis{}, err
	}

	runtimeHost := detectRuntimeHost()
	diag := taskDiagnosis{
		TaskID:       record.ID,
		Objective:    record.Objective,
		NextStep:     record.NextStep,
		Branch:       record.WorktreeBranch,
		BaseBranch:   record.BaseBranch,
		MergedCommit: record.MergedCommit,
		Profile:      record.ProfileName,
		Host:         record.Profile.Host,
		RuntimeHost:  runtimeHost,
		HostMismatch: runtimeHost != "" && record.Profile.Host != "" && runtimeHost != record.Profile.Host,
	}

	if diag.HostMismatch {
		diag.Findings = append(diag.Findings, taskFinding{
			Severity:    "warning",
			Category:    "host_mismatch",
			Message:     fmt.Sprintf("Task host %q differs from active runtime host %q.", diag.Host, diag.RuntimeHost),
			Remediation: fmt.Sprintf("Continue on host %s (profile %s) or start a new task on %s.", diag.Host, diag.Profile, diag.RuntimeHost),
		})
	}

	checkout := owner
	if record.MergedCommit == "" {
		resolvedCheckout, checkoutErr := taskCheckout(owner, record)
		if checkoutErr != nil {
			diag.WorktreeOK = false
			diag.Checkout = record.WorktreePath
			if diag.Checkout == "" {
				diag.Checkout = owner
			}
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "worktree",
				Message:     fmt.Sprintf("Task worktree is unavailable or broken: %v", checkoutErr),
				Remediation: fmt.Sprintf("Restore the worktree at %s on branch %s, or run `gasperai finish %s --discard` to clean up.", diag.Checkout, record.WorktreeBranch, record.ID),
			})
		} else {
			diag.WorktreeOK = true
			diag.Checkout = resolvedCheckout
			checkout = resolvedCheckout
		}
	} else {
		diag.WorktreeOK = true
		diag.Checkout = owner
		diag.Candidate = record.MergedCommit
	}

	isGit := diag.WorktreeOK && worktree.IsGitRepo(checkout)
	if isGit && record.MergedCommit == "" {
		if diag.Branch == "" {
			if branch, branchErr := worktree.CurrentBranch(checkout); branchErr == nil {
				diag.Branch = branch
			} else {
				diag.Findings = append(diag.Findings, taskFinding{
					Severity:    "warning",
					Category:    "checkout",
					Message:     fmt.Sprintf("Could not resolve current git branch: %v", branchErr),
					Remediation: "Checkout a named branch before running worktree or delivery commands.",
				})
			}
		}
		if diag.BaseBranch == "" {
			diag.BaseBranch = worktree.DefaultBase(checkout)
		}
		dirty, dirtyErr := worktree.IsDirty(checkout)
		if dirtyErr != nil {
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "checkout",
				Message:     fmt.Sprintf("Could not inspect git status in checkout %s: %v", checkout, dirtyErr),
				Remediation: "Verify git repository health in the task checkout.",
			})
		} else if dirty {
			diag.Dirty = true
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "checkout",
				Message:     "Checkout has uncommitted or untracked changes; no clean candidate commit is available.",
				Remediation: "Commit or stash your changes on the task branch before running `verify --locked`, `review freeze`, or delivery.",
			})
		} else {
			cand, candErr := worktree.CleanCommit(checkout)
			if candErr != nil {
				diag.Findings = append(diag.Findings, taskFinding{
					Severity:    "blocker",
					Category:    "checkout",
					Message:     fmt.Sprintf("Could not resolve clean candidate commit: %v", candErr),
					Remediation: "Verify HEAD commit exists and checkout is clean.",
				})
			} else {
				diag.Candidate = cand
			}
		}
	}

	var prepared *preparation
	var prepErr error
	if diag.WorktreeOK {
		prepared, prepErr = taskPreparation(checkout, dir, &record)
	} else {
		prepared, prepErr = readPreparation(dir)
	}
	if prepErr != nil {
		diag.Findings = append(diag.Findings, taskFinding{
			Severity:    "blocker",
			Category:    "preparation",
			Message:     fmt.Sprintf("Task preparation or change guide is invalid: %v", prepErr),
			Remediation: fmt.Sprintf("Repair `gasper/changes/%s.md` or rerun `gasperai prepare %s --accept ...`.", record.ID, record.ID),
		})
	} else {
		diag.Objective = record.Objective
		diag.NextStep = record.NextStep
		diag.Prepared = prepared != nil && len(prepared.Criteria) > 0
		if !diag.Prepared && record.MergedCommit == "" {
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "preparation",
				Message:     "Task has not been prepared with acceptance criteria.",
				Remediation: fmt.Sprintf("Run `gasperai prepare %s --accept CRITERION` before dispatching work or verification.", record.ID),
			})
		}
	}

	work, workErr := readWork(dir)
	if workErr != nil {
		diag.Findings = append(diag.Findings, taskFinding{
			Severity:    "blocker",
			Category:    "worker",
			Message:     fmt.Sprintf("Could not read worker report: %v", workErr),
			Remediation: fmt.Sprintf("Inspect `%s` for a corrupted worker report.", filepath.Join(dir, "work", "report.json")),
		})
	} else if work != nil {
		wDiag := &taskWorkerDiag{
			Status:     work.Status,
			Isolation:  work.Isolation,
			DurationMS: work.DurationMS,
			Error:      work.Error,
		}
		if work.Assignment != nil {
			wDiag.Model = work.Assignment.Model
			wDiag.Effort = work.Assignment.Effort
		}
		if work.Result != nil {
			wDiag.Message = strings.TrimSpace(work.Result.Message)
		}
		switch work.Status {
		case "in_progress_or_unknown":
			wDiag.Stalled = true
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "worker",
				Message:     "Worker attempt is stalled or was interrupted (`work/` exists without a completed `report.json`).",
				Remediation: fmt.Sprintf("Inspect changes in %s; GasperAI will not relaunch an interrupted worker automatically. Finish manually or clean up the stale `work/` directory if retrying.", checkout),
			})
		case "failed":
			cat, rem := classifyTaskHostError(diag.Host, work.Error, record.ID)
			wDiag.ErrorCategory = cat
			wDiag.Remediation = rem
			msg := fmt.Sprintf("Worker failed (%s)", cat)
			if strings.TrimSpace(work.Error) != "" {
				msg += ": " + strings.TrimSpace(work.Error)
			}
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "worker",
				Message:     msg,
				Remediation: rem,
			})
		case "completed":
			diag.Findings = append(diag.Findings, taskFinding{
				Severity: "info",
				Category: "worker",
				Message:  fmt.Sprintf("Worker completed in %d ms.", work.DurationMS),
			})
		}
		diag.Worker = wDiag
	}

	research, researchErr := readResearch(dir)
	if researchErr != nil {
		diag.Findings = append(diag.Findings, taskFinding{
			Severity:    "warning",
			Category:    "research",
			Message:     fmt.Sprintf("Could not read research report: %v", researchErr),
			Remediation: fmt.Sprintf("Inspect `%s`.", filepath.Join(dir, "research", "report.json")),
		})
	} else if research != nil {
		rDiag := &taskResearchDiag{
			Status:     research.Status,
			Model:      research.Model,
			Effort:     research.Effort,
			Question:   research.Question,
			DurationMS: research.DurationMS,
			Error:      research.Error,
		}
		workerDone := work != nil && work.Status == "completed"
		severity := "blocker"
		if workerDone || record.MergedCommit != "" {
			severity = "warning"
		}
		switch research.Status {
		case "in_progress_or_unknown":
			rDiag.Stalled = true
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    severity,
				Category:    "research",
				Message:     "Research attempt is stalled or was interrupted (`research/` exists without a completed `report.json`).",
				Remediation: "Inspect partial research state; GasperAI will not automatically relaunch an interrupted research attempt.",
			})
		case "failed":
			cat, rem := classifyTaskHostError(diag.Host, research.Error, record.ID)
			rDiag.ErrorCategory = cat
			rDiag.Remediation = rem
			msg := fmt.Sprintf("Research failed (%s)", cat)
			if strings.TrimSpace(research.Error) != "" {
				msg += ": " + strings.TrimSpace(research.Error)
			}
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    severity,
				Category:    "research",
				Message:     msg,
				Remediation: rem,
			})
		}
		diag.Research = rDiag
	}

	diag.Checks = diagnoseTaskChecks(checkout, dir, diag.Candidate, diag.WorktreeOK, isGit, record.MergedCommit != "", &diag.Findings, record.ID)

	if diag.WorktreeOK {
		tdd, tddErr := inspectTDD(checkout, dir)
		if tddErr != nil {
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "tdd",
				Message:     fmt.Sprintf("Could not inspect TDD baseline: %v", tddErr),
				Remediation: fmt.Sprintf("Run `gasperai tdd %s status` or inspect `%s`.", record.ID, filepath.Join(dir, "tdd")),
			})
		} else {
			diag.TDDStatus = tdd.Status
			if tdd.Baseline != nil {
				switch tdd.Status {
				case "awaiting_green":
					diag.Findings = append(diag.Findings, taskFinding{
						Severity:    "blocker",
						Category:    "tdd",
						Message:     fmt.Sprintf("TDD red baseline (%s) is still awaiting a passing green check.", tdd.Baseline.Check.Source),
						Remediation: fmt.Sprintf("Run `gasperai verify %s --locked %s INPUT...` after fixing the issue.", record.ID, tdd.Baseline.Check.Source),
					})
				case "latest_check_failed":
					diag.Findings = append(diag.Findings, taskFinding{
						Severity:    "blocker",
						Category:    "tdd",
						Message:     fmt.Sprintf("Latest check after TDD red baseline (%s) failed.", tdd.Baseline.Check.Source),
						Remediation: fmt.Sprintf("Fix the failure and rerun `gasperai verify %s --locked %s INPUT...`.", record.ID, tdd.Baseline.Check.Source),
					})
				case "declaration_changed":
					diag.Findings = append(diag.Findings, taskFinding{
						Severity:    "blocker",
						Category:    "tdd",
						Message:     fmt.Sprintf("Check declaration for TDD baseline (%s) changed.", tdd.Baseline.Check.Source),
						Remediation: fmt.Sprintf("Re-run `gasperai prepare %s ...` to refresh declared checks.", record.ID),
					})
				case "unverified_check":
					diag.Findings = append(diag.Findings, taskFinding{
						Severity:    "blocker",
						Category:    "tdd",
						Message:     "TDD green verification is incomplete or worker attempt did not complete.",
						Remediation: fmt.Sprintf("Inspect worker status and rerun `gasperai verify %s --locked %s INPUT...`.", record.ID, tdd.Baseline.Check.Source),
					})
				case "green":
					diag.Findings = append(diag.Findings, taskFinding{
						Severity: "info",
						Category: "tdd",
						Message:  fmt.Sprintf("TDD baseline (%s) reached green.", tdd.Baseline.Check.Source),
					})
				}
			}
		}
	}

	if diag.WorktreeOK {
		reviewsDiag, revErr := diagnoseTaskReviews(checkout, dir, record.ID, &diag.Findings)
		if revErr != nil {
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "warning",
				Category:    "review",
				Message:     fmt.Sprintf("Could not inspect review receipts: %v", revErr),
				Remediation: fmt.Sprintf("Inspect `%s`.", filepath.Join(dir, "reviews")),
			})
		} else {
			diag.Reviews = reviewsDiag
		}
	}

	if record.MergedCommit != "" {
		diag.Delivery = &taskDeliveryDiag{Status: "merged"}
	} else if isGit {
		delivery, delivErr := assessDelivery(checkout, dir, record, deliveryBase(checkout, record), diag.Candidate, prepared)
		if delivErr != nil {
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "blocker",
				Category:    "delivery",
				Message:     fmt.Sprintf("Could not assess delivery readiness: %v", delivErr),
				Remediation: fmt.Sprintf("Run `gasperai resume %s` to inspect task delivery state.", record.ID),
			})
		} else {
			dDiag := &taskDeliveryDiag{
				Status:     delivery.Status,
				Base:       delivery.Base,
				BaseCommit: delivery.BaseCommit,
			}
			for _, req := range delivery.Requirements {
				dDiag.Requirements = append(dDiag.Requirements, taskDeliveryRequirement{
					Name:   req.Name,
					Status: req.Status,
					Next:   req.Next,
				})
				if req.Status != "passed" {
					if req.Name == "candidate" && diag.Dirty {
						continue
					}
					if strings.HasPrefix(req.Name, "review:") && diag.Reviews != nil &&
						((diag.Reviews.LatestRejection != nil && diag.Reviews.LatestRejection.Current) ||
							diag.Reviews.CurrentOutcome == "disputed" ||
							len(diag.Reviews.PendingJudges) > 0) &&
						(req.Status == "failed" || req.Status == "pending") {
						continue
					}
					diag.Findings = append(diag.Findings, taskFinding{
						Severity:    "blocker",
						Category:    "delivery",
						Message:     fmt.Sprintf("Delivery requirement %q is %s.", req.Name, req.Status),
						Remediation: req.Next,
					})
				}
			}
			diag.Delivery = dDiag
		}
	}

	cp, cpErr := latestMemorinCheckpoint(owner, record.ID)
	if cpErr != nil {
		diag.Findings = append(diag.Findings, taskFinding{
			Severity:    "warning",
			Category:    "checkpoint",
			Message:     fmt.Sprintf("Could not load Memorin checkpoint: %v", cpErr),
			Remediation: "Run `gasperai memorin recent` to check workspace memory state.",
		})
	} else if cp != nil {
		diag.Checkpoint = cp
		diag.Findings = append(diag.Findings, taskFinding{
			Severity:    "info",
			Category:    "checkpoint",
			Message:     fmt.Sprintf("Memorin checkpoint rev %d: %s", cp.Revision, cp.Summary),
			Remediation: cp.Next,
		})
		if strings.TrimSpace(cp.Blockers) != "" {
			diag.Findings = append(diag.Findings, taskFinding{
				Severity:    "warning",
				Category:    "checkpoint",
				Message:     fmt.Sprintf("Recorded checkpoint blocker: %s", strings.TrimSpace(cp.Blockers)),
				Remediation: cp.Next,
			})
		}
	}

	prioritizeFindings(diag.Findings)
	diag.Status, diag.Healthy = computeTaskStatusAndHealth(diag)
	diag.Summary = buildTaskDiagnosisSummary(diag)
	return diag, nil
}

func diagnoseTaskChecks(checkout, dir, candidate string, worktreeOK, isGit, merged bool, findings *[]taskFinding, taskID string) taskChecksDiag {
	var out taskChecksDiag
	if !worktreeOK {
		rawChecks, err := readCheckEvidence(dir)
		if err != nil {
			*findings = append(*findings, taskFinding{
				Severity: "warning",
				Category: "checks",
				Message:  fmt.Sprintf("Could not read check receipts: %v", err),
			})
			return out
		}
		out.Total = len(rawChecks)
		out.Stale = len(rawChecks)
		return out
	}

	checks, err := readChecks(checkout, dir, candidate)
	if err != nil {
		*findings = append(*findings, taskFinding{
			Severity:    "blocker",
			Category:    "checks",
			Message:     fmt.Sprintf("Could not read check receipts: %v", err),
			Remediation: fmt.Sprintf("Inspect `%s` for corrupted check receipts.", filepath.Join(dir, "checks")),
		})
		return out
	}
	out.Total = len(checks)
	if len(checks) == 0 {
		return out
	}

	failedSet := make(map[string]bool)
	for _, c := range checks {
		if c.Reusable {
			out.Reusable++
		}
		if c.Applicability == "inputs_match" {
			if isPassingCheck(&c.checkResult) {
				out.Passing++
			} else {
				out.Failing++
				if c.LatestAttempt {
					failedSet[checkSourceLabel(c.checkResult)] = true
				}
			}
			continue
		}
		// An unstable or launch-failed check for the current candidate and matching inputs is failing, not merely stale.
		if (!isGit || (candidate != "" && c.Candidate == candidate)) && inputsMatch(checkout, c.Inputs) && envMatches(c.Env) && (!c.InputsStable || c.ExitCode == nil) {
			out.Failing++
			if c.LatestAttempt {
				failedSet[checkSourceLabel(c.checkResult)] = true
			}
			continue
		}
		out.Stale++
	}

	for src := range failedSet {
		out.FailedSources = append(out.FailedSources, src)
	}
	slices.Sort(out.FailedSources)

	if len(out.FailedSources) > 0 {
		*findings = append(*findings, taskFinding{
			Severity:    "blocker",
			Category:    "checks",
			Message:     fmt.Sprintf("%d check receipt(s) failed for the current checkout (%s).", out.Failing, strings.Join(out.FailedSources, ", ")),
			Remediation: fmt.Sprintf("Fix the failing check(s) and rerun `gasperai verify %s --locked SOURCE INPUT...`.", taskID),
		})
	}
	if out.Stale > 0 && !merged {
		*findings = append(*findings, taskFinding{
			Severity:    "warning",
			Category:    "checks",
			Message:     fmt.Sprintf("%d check receipt(s) are stale or historical for the current checkout.", out.Stale),
			Remediation: fmt.Sprintf("Rerun `gasperai verify %s --locked SOURCE INPUT...` on the current committed candidate.", taskID),
		})
	}
	return out
}

func checkSourceLabel(c checkResult) string {
	if strings.TrimSpace(c.Source) != "" {
		return strings.TrimSpace(c.Source)
	}
	if len(c.Argv) > 0 {
		return strings.Join(c.Argv, " ")
	}
	return "check"
}

func diagnoseTaskReviews(checkout, dir, taskID string, findings *[]taskFinding) (*taskReviewsDiag, error) {
	reviewDir := filepath.Join(dir, "reviews")
	if err := requireUnredirected(reviewDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(reviewDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	target, err := newReviewTarget(checkout, taskID)
	if err != nil {
		return nil, err
	}

	type reviewWithDecisions struct {
		receipt   reviewReceipt
		decisions []reviewJudgment
	}
	var loaded []reviewWithDecisions
	for _, entry := range entries {
		if !entry.IsDir() || !reviewIdentity.MatchString(entry.Name()) {
			continue
		}
		receipt, decisions, rErr := readReviewReceipt(target, filepath.Join(reviewDir, entry.Name()), entry.Name())
		if rErr != nil {
			continue
		}
		loaded = append(loaded, reviewWithDecisions{receipt: receipt, decisions: decisions})
	}
	if len(loaded) == 0 {
		return nil, nil
	}

	slices.SortFunc(loaded, func(a, b reviewWithDecisions) int {
		if a.receipt.Applicability != b.receipt.Applicability {
			if a.receipt.Applicability == "current" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.receipt.Candidate, b.receipt.Candidate)
	})

	receipts := make([]reviewReceipt, len(loaded))
	for i, item := range loaded {
		receipts[i] = item.receipt
	}

	out := &taskReviewsDiag{
		Total:          len(loaded),
		CurrentOutcome: selectCurrentReviewStatus(receipts),
	}

	pendingJudgesSet := make(map[string]bool)
	var latestRej *taskReviewRejection
	var latestRejTime time.Time

	for _, item := range loaded {
		r := item.receipt
		switch r.Outcome {
		case "approved":
			out.ApprovedCount++
		case "rejected":
			out.RejectedCount++
		case "disputed":
			out.DisputedCount++
		case "abandoned":
			out.AbandonedCount++
		case "pending":
			out.PendingCount++
		}

		isCurrent := r.Applicability == "current"
		if isCurrent && r.Outcome == "pending" {
			expected := []string{"reviewer"}
			if r.Snapshot.Risk == "high" {
				expected = []string{"judge_a", "judge_b"}
			}
			submitted := make(map[string]bool, len(item.decisions))
			for _, d := range item.decisions {
				submitted[d.Reviewer] = true
			}
			for _, roleName := range expected {
				if !submitted[roleName] {
					pendingJudgesSet[roleName] = true
				}
			}
		}

		decisions := item.decisions
		if len(decisions) == 0 {
			decisions = r.Judgments
		}
		for _, j := range decisions {
			if j.Verdict != "reject" {
				continue
			}
			candRej := taskReviewRejection{
				Candidate:  r.Candidate,
				Reviewer:   j.Reviewer,
				Model:      j.Model,
				Host:       j.Host,
				Profile:    j.Profile,
				Evidence:   j.Evidence,
				RecordedAt: j.RecordedAt,
				Current:    isCurrent,
			}
			parsedTime, _ := time.Parse(time.RFC3339, j.RecordedAt)
			if latestRej == nil ||
				(candRej.Current && !latestRej.Current) ||
				(candRej.Current == latestRej.Current && shouldReplaceRejection(latestRej, latestRejTime, candRej, parsedTime)) {
				copyRej := candRej
				latestRej = &copyRej
				latestRejTime = parsedTime
			}
		}
	}

	for roleName := range pendingJudgesSet {
		out.PendingJudges = append(out.PendingJudges, roleName)
	}
	slices.Sort(out.PendingJudges)
	out.LatestRejection = latestRej

	if out.LatestRejection != nil && out.LatestRejection.Current {
		modelNote := ""
		if out.LatestRejection.Model != "" {
			modelNote = fmt.Sprintf(" (%s)", out.LatestRejection.Model)
		}
		*findings = append(*findings, taskFinding{
			Severity:    "blocker",
			Category:    "review",
			Message:     fmt.Sprintf("Current review candidate %s rejected by %s%s: %s", shortDigest(out.LatestRejection.Candidate), out.LatestRejection.Reviewer, modelNote, out.LatestRejection.Evidence),
			Remediation: fmt.Sprintf("Address the review findings, commit the changes, and freeze a fresh candidate with `gasperai review %s freeze ...`.", taskID),
		})
	} else if out.CurrentOutcome == "disputed" {
		*findings = append(*findings, taskFinding{
			Severity:    "blocker",
			Category:    "review",
			Message:     "Current high-risk review is disputed between judges.",
			Remediation: fmt.Sprintf("Address the rejection findings, commit the changes, and freeze a fresh candidate with `gasperai review %s freeze high ...`.", taskID),
		})
	}

	if len(out.PendingJudges) > 0 {
		*findings = append(*findings, taskFinding{
			Severity:    "blocker",
			Category:    "review",
			Message:     fmt.Sprintf("Current review is pending judgment from: %s.", strings.Join(out.PendingJudges, ", ")),
			Remediation: fmt.Sprintf("Run `gasperai review %s run <candidate> --live` or submit the remaining judgments.", taskID),
		})
	}

	if out.AbandonedCount > 0 {
		sev := "info"
		rem := ""
		if out.CurrentOutcome == "abandoned" {
			sev = "warning"
			rem = fmt.Sprintf("Freeze a new candidate with `gasperai review %s freeze standard|high FILE...`.", taskID)
		}
		*findings = append(*findings, taskFinding{
			Severity:    sev,
			Category:    "review",
			Message:     fmt.Sprintf("%d review candidate(s) were abandoned.", out.AbandonedCount),
			Remediation: rem,
		})
	}

	return out, nil
}

func shouldReplaceRejection(cur *taskReviewRejection, curTime time.Time, next taskReviewRejection, nextTime time.Time) bool {
	if !nextTime.IsZero() && !curTime.IsZero() {
		if !nextTime.Equal(curTime) {
			return nextTime.After(curTime)
		}
	} else if !nextTime.IsZero() && curTime.IsZero() {
		return true
	} else if nextTime.IsZero() && !curTime.IsZero() {
		return false
	}
	if next.Candidate != cur.Candidate {
		return next.Candidate > cur.Candidate
	}
	return next.Reviewer > cur.Reviewer
}

func classifyTaskHostError(host, errMsg, taskID string) (string, string) {
	lower := strings.ToLower(errMsg)
	switch {
	case strings.Contains(lower, "429") || strings.Contains(lower, "quota") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "exhausted") || strings.Contains(lower, "too many requests"):
		hint := "Switch to a lighter profile or wait for provider quota reset."
		if host == hostAntigravity {
			hint = fmt.Sprintf("Quota exhausted on Antigravity; switch task profile with `gasperai switch-profile %s antigravity-no-argon` or `antigravity-hydrogen`.", taskID)
		} else if host == hostCodex {
			hint = fmt.Sprintf("Quota exhausted on Codex; switch task profile with `gasperai switch-profile %s codex-light`.", taskID)
		}
		return "quota", hint
	case strings.Contains(lower, "401") || strings.Contains(lower, "403") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "unauthenticated") || strings.Contains(lower, "not logged in") || strings.Contains(lower, "api key") || strings.Contains(lower, "token expired") || strings.Contains(lower, "login"):
		return "auth", fmt.Sprintf("Re-authenticate the %s CLI (or verify your API key/session) and run `gasperai doctor --probe`.", host)
	case strings.Contains(lower, "model not found") || strings.Contains(lower, "unknown model") || strings.Contains(lower, "invalid model") || strings.Contains(lower, "unsupported model"):
		return "model_unavailable", fmt.Sprintf("Configured model is unavailable on %s; inspect `gasperai profile list` and update the task with `gasperai switch-profile %s PROFILE`.", host, taskID)
	case strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout"):
		return "timeout", fmt.Sprintf("Host %s timed out during execution; inspect partial changes in the task checkout and retry or finish manually.", host)
	case strings.Contains(lower, "permission") || strings.Contains(lower, "auto-denied") || strings.Contains(lower, "denied"):
		return "permission", fmt.Sprintf("Headless permission denied by %s; review host CLI permission rules and task scope.", host)
	default:
		return "execution_error", fmt.Sprintf("Inspect error output and host readiness with `gasperai doctor --probe`; resolve or finish the task manually.")
	}
}

func severityRank(severity string) int {
	switch severity {
	case "blocker":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func prioritizeFindings(findings []taskFinding) {
	slices.SortStableFunc(findings, func(a, b taskFinding) int {
		return cmp.Compare(severityRank(a.Severity), severityRank(b.Severity))
	})
}

func computeTaskStatusAndHealth(diag taskDiagnosis) (string, bool) {
	hasBlocker := false
	for _, f := range diag.Findings {
		if f.Severity == "blocker" {
			hasBlocker = true
			break
		}
	}

	if !diag.WorktreeOK {
		return "blocked", false
	}
	if diag.MergedCommit != "" {
		return "merged", !hasBlocker
	}
	if diag.Worker != nil && diag.Worker.Status == "failed" {
		return "failed", false
	}
	if diag.Worker != nil && diag.Worker.Status == "in_progress_or_unknown" {
		return "in_progress", false
	}
	if diag.Research != nil && diag.Research.Status == "failed" && (diag.Worker == nil || diag.Worker.Status != "completed") {
		return "failed", false
	}
	if diag.Research != nil && diag.Research.Status == "in_progress_or_unknown" && (diag.Worker == nil || diag.Worker.Status != "completed") {
		return "in_progress", false
	}
	if !diag.Prepared {
		return "unprepared", false
	}
	if hasBlocker || (diag.Delivery != nil && diag.Delivery.Status != "ready") {
		return "blocked", false
	}
	return "ready", true
}

func buildTaskDiagnosisSummary(diag taskDiagnosis) string {
	blockers, warnings := 0, 0
	firstBlocker := ""
	for _, f := range diag.Findings {
		switch f.Severity {
		case "blocker":
			blockers++
			if firstBlocker == "" {
				firstBlocker = f.Message
			}
		case "warning":
			warnings++
		}
	}

	switch diag.Status {
	case "merged":
		return fmt.Sprintf("Task %q is merged (commit %s).", diag.TaskID, shortDigest(diag.MergedCommit))
	case "ready":
		if diag.Candidate != "" {
			return fmt.Sprintf("Task %q is ready for delivery on candidate %s.", diag.TaskID, shortDigest(diag.Candidate))
		}
		return fmt.Sprintf("Task %q is ready.", diag.TaskID)
	case "unprepared":
		return fmt.Sprintf("Task %q is unprepared: run `gasperai prepare %s --accept ...`.", diag.TaskID, diag.TaskID)
	case "in_progress":
		return fmt.Sprintf("Task %q is in_progress: %s", diag.TaskID, firstBlocker)
	case "failed":
		return fmt.Sprintf("Task %q failed: %s", diag.TaskID, firstBlocker)
	default:
		if firstBlocker != "" {
			return fmt.Sprintf("Task %q is blocked (%d blocker(s), %d warning(s)): %s", diag.TaskID, blockers, warnings, firstBlocker)
		}
		return fmt.Sprintf("Task %q is blocked (%d blocker(s), %d warning(s)).", diag.TaskID, blockers, warnings)
	}
}

func shortDigest(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
