package workflow

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/pr"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

func runPRCLI(root, dir string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("pr requires create [--base BRANCH] [--draft] [--allow-unverified], status [--watch], or check-size [--base BRANCH]")
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	repoDir, err := taskCheckout(root, task)
	if err != nil {
		return err
	}

	switch args[0] {
	case "check-size":
		base := deliveryBase(repoDir, task)
		if len(args) == 3 && args[1] == "--base" && strings.TrimSpace(args[2]) != "" {
			base = strings.TrimSpace(args[2])
		} else if len(args) != 1 {
			return errors.New("pr check-size accepts only optional --base BRANCH")
		}
		budget, err := pr.CheckDiffBudget(repoDir, base, pr.DefaultMaxFiles, pr.DefaultMaxLines)
		if err != nil {
			return err
		}
		return encodeJSON(out, budget)

	case "status":
		watch := false
		if len(args) == 2 && args[1] == "--watch" {
			watch = true
		} else if len(args) != 1 {
			return errors.New("pr status accepts only optional --watch")
		}
		target := task.PRURL
		if target == "" {
			target = task.WorktreeBranch
		}
		if target == "" {
			if cur, err := worktree.CurrentBranch(repoDir); err == nil {
				target = cur
			}
		}
		res, err := pr.Status(repoDir, target, watch)
		if err != nil {
			return err
		}
		return encodeJSON(out, res)

	case "create":
		base := deliveryBase(repoDir, task)
		baseOverride := false
		draft := false
		allowUnverified := false
		for i := 1; i < len(args); {
			switch args[i] {
			case "--draft":
				draft = true
				i++
			case "--allow-unverified":
				allowUnverified = true
				i++
			case "--base":
				if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
					return errors.New("pr create --base requires a branch name")
				}
				base = strings.TrimSpace(args[i+1])
				baseOverride = true
				i += 2
			default:
				return fmt.Errorf("pr create unknown argument %q", args[i])
			}
		}

		branch := task.WorktreeBranch
		if branch == "" {
			var err error
			branch, err = worktree.CurrentBranch(repoDir)
			if err != nil {
				return err
			}
		}

		if allowUnverified && !draft {
			return errors.New("--allow-unverified requires --draft")
		}
		remoteBranch := strings.TrimPrefix(base, "refs/heads/")
		if !baseOverride {
			remoteBranch = strings.TrimPrefix(remoteBranch, "origin/")
		}
		if branch == remoteBranch {
			return fmt.Errorf("PR requires a feature branch different from %q", remoteBranch)
		}
		candidate, err := worktree.CleanCommit(repoDir)
		if err != nil {
			return err
		}
		prepared, err := taskPreparation(repoDir, dir, &task)
		if err != nil {
			return err
		}
		localBase := base
		if _, err := worktree.Commit(repoDir, localBase); err != nil {
			localBase = "HEAD"
		}
		preflight, err := assessDelivery(repoDir, dir, task, localBase, candidate, prepared)
		if err != nil {
			return err
		}
		if !allowUnverified {
			required := slices.DeleteFunc(preflight.Requirements, func(r deliveryRequirement) bool {
				return r.Name == "frontend" || (strings.HasPrefix(r.Name, "backend:") && r.Name != "backend:policy")
			})
			if err := requireDeliveryRequirements(required); err != nil {
				return err
			}
		}
		if err := confirmDeliveryCandidate(repoDir, candidate); err != nil {
			return err
		}
		remoteBase, err := pr.RemoteBase(repoDir, remoteBranch)
		if err != nil {
			return err
		}
		observedBase := observedPRBase{Branch: remoteBranch, Commit: remoteBase, TrackingCommit: trackingPRBase(repoDir, remoteBranch)}
		if err := writeJSON(dir, observedPRBaseFile, observedBase); err != nil {
			return err
		}
		delivery, err := assessDelivery(repoDir, dir, task, remoteBase, candidate, prepared)
		if err != nil {
			return err
		}
		if !allowUnverified {
			if err := delivery.requireReady(); err != nil {
				return err
			}
		}
		var criteria []string
		if prepared != nil {
			criteria = prepared.Criteria
		}

		budget, budgetErr := pr.CheckDiffBudget(repoDir, remoteBase, pr.DefaultMaxFiles, pr.DefaultMaxLines)
		var budgetPtr *pr.DiffBudget
		if budgetErr == nil {
			budget.BaseRef = remoteBranch
			budgetPtr = &budget
		}

		if err := confirmDeliveryCandidate(repoDir, candidate); err != nil {
			return err
		}
		var authorize func() error
		if !allowUnverified {
			authorize = func() error { return authorizeDelivery(repoDir, dir, task, remoteBase, candidate) }
		}
		res, err := pr.Create(repoDir, pr.EvidenceSummary{
			TaskID:        task.ID,
			Objective:     task.Objective,
			Branch:        branch,
			BaseBranch:    remoteBranch,
			Criteria:      criteria,
			Checks:        delivery.checks,
			Commit:        candidate,
			BaseCommit:    remoteBase,
			Gates:         delivery.gates,
			ReviewOutcome: delivery.reviewOutcome,
			Verified:      delivery.Status == "ready",
			Authorize:     authorize,
			DiffBudget:    budgetPtr,
		}, draft)
		if res.URL != "" {
			task.PRURL = res.URL
			if saveErr := writeJSON(dir, "task.json", task); saveErr != nil {
				return errors.Join(err, saveErr)
			}
		}
		if err != nil {
			return err
		}
		return encodeJSON(out, res)

	default:
		return errors.New("pr requires create, status, or check-size")
	}
}
