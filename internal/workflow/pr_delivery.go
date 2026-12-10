package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

const observedPRBaseFile = "pr-base.json"

type observedPRBase struct {
	Branch         string `json:"branch"`
	Commit         string `json:"commit"`
	TrackingCommit string `json:"tracking_commit,omitempty"`
}

func trackingPRBase(root, branch string) string {
	commit, _ := worktree.Commit(root, "refs/remotes/origin/"+branch)
	return commit
}

// Resume stays offline. It can still explain divergent PR requirements from a
// locally cached tracking ref or the base seen on the last PR creation attempt.
func resumePRDelivery(root, dir string, task taskRecord, prepared *preparation, local deliveryReport) (*deliveryReport, error) {
	if local.Candidate == "" {
		return nil, nil
	}
	var observed observedPRBase
	err := readJSON(filepath.Join(dir, observedPRBaseFile), &observed)
	switch {
	case errors.Is(err, os.ErrNotExist):
		branch := strings.TrimPrefix(local.Base, "origin/")
		if branch == "HEAD" {
			return nil, nil
		}
		commit := trackingPRBase(root, branch)
		if commit == "" {
			return nil, nil
		}
		observed = observedPRBase{Branch: branch, Commit: commit}
	case err != nil:
		return nil, err
	default:
		if tracking := trackingPRBase(root, observed.Branch); tracking != "" && tracking != observed.TrackingCommit {
			observed.Commit = tracking
		}
	}
	base, err := worktree.MergeBase(root, local.Candidate, observed.Commit)
	if err != nil {
		return nil, err
	}
	if base == local.BaseCommit {
		return nil, nil
	}
	report, err := assessDelivery(root, dir, task, observed.Commit, local.Candidate, prepared)
	if err != nil {
		return nil, err
	}
	report.TargetBranch = observed.Branch
	return &report, nil
}
