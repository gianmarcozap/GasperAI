package worktree

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/state"
)

const BranchPrefix = "gasper/"

type Info struct {
	Path        string `json:"path"`
	Branch      string `json:"branch"`
	BaseBranch  string `json:"base_branch"`
	NodeProject bool   `json:"node_project,omitempty"`
}

type FinishResult struct {
	TaskID     string `json:"task_id"`
	Mode       string `json:"mode"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"base_branch,omitempty"`
	Merged     bool   `json:"merged"`
	Removed    bool   `json:"removed"`
}

func gitArgsWithPlatformDefaults(args ...string) []string {
	if runtime.GOOS != "windows" {
		return args
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, "-c", "core.longpaths=true")
	out = append(out, args...)
	return out
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", gitArgsWithPlatformDefaults(args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err != nil {
		if trimmed != "" {
			return trimmed, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, trimmed)
		}
		return trimmed, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return trimmed, nil
}

func IsGitRepo(root string) bool {
	top, err := runGit(root, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		return false
	}
	canonRoot, err1 := state.CanonicalLocation(root)
	canonTop, err2 := state.CanonicalLocation(top)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(filepath.Clean(canonRoot), filepath.Clean(canonTop))
}

func CurrentBranch(root string) (string, error) {
	out, err := runGit(root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	if out == "" || out == "HEAD" {
		return "", errors.New("repository is in a detached HEAD state; checkout a branch before using --worktree")
	}
	return out, nil
}

func IsDirty(root string) (bool, error) {
	out, err := runGit(root, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// Path computes an external, unredirected worktree directory outside the workspace.
func Path(repoRoot, taskID string) (string, error) {
	workspace, err := state.CanonicalLocation(repoRoot)
	if err != nil {
		return "", fmt.Errorf("resolve workspace: %w", err)
	}
	base := os.Getenv(state.StateDirEnv)
	if base == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("locate user config directory: %w", err)
		}
		base = filepath.Join(config, "GasperAI")
	}
	if !filepath.IsAbs(base) {
		return "", fmt.Errorf("%s must be an absolute directory", state.StateDirEnv)
	}
	base, err = state.ResolveOutsideWorkspace(workspace, base)
	if err != nil {
		return "", fmt.Errorf("resolve worktree state directory: %w", err)
	}
	key := sha256.Sum256([]byte(workspace))
	wtPath := filepath.Join(base, "worktrees", fmt.Sprintf("%x", key), taskID)
	if err := state.RequireUnredirected(wtPath); err != nil {
		return "", err
	}
	if state.WithinDirectory(workspace, wtPath) || state.WithinDirectory(wtPath, workspace) {
		return "", state.ErrStateInsideWorkspace
	}
	return wtPath, nil
}

// Create provisions an isolated git worktree on branch gasper/<taskID> from HEAD.
func Create(repoRoot, taskID string) (Info, error) {
	if !IsGitRepo(repoRoot) {
		return Info{}, errors.New("--worktree requires a git repository")
	}
	baseBranch, err := CurrentBranch(repoRoot)
	if err != nil {
		return Info{}, err
	}
	wtPath, err := Path(repoRoot, taskID)
	if err != nil {
		return Info{}, err
	}
	if _, err := os.Lstat(wtPath); err == nil {
		return Info{}, fmt.Errorf("worktree path already exists: %s", wtPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Info{}, err
	}
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o700); err != nil {
		return Info{}, fmt.Errorf("prepare worktree parent: %w", err)
	}
	branch := BranchPrefix + taskID
	if _, err := runGit(repoRoot, "worktree", "add", "-b", branch, wtPath, "HEAD"); err != nil {
		return Info{}, err
	}
	_, pkgErr := os.Stat(filepath.Join(wtPath, "package.json"))
	return Info{
		Path:        wtPath,
		Branch:      branch,
		BaseBranch:  baseBranch,
		NodeProject: pkgErr == nil,
	}, nil
}

// Finish merges or discards a task worktree and cleans up its directory and branch.
func Finish(repoRoot, taskID, wtPath, branch, baseBranch, mode, candidate string, authorize func() error) (FinishResult, error) {
	if mode != "merge" && mode != "discard" {
		return FinishResult{}, errors.New("finish requires --merge or --discard")
	}
	if wtPath == "" || branch == "" {
		return FinishResult{}, errors.New("task does not have an active worktree")
	}
	res := FinishResult{
		TaskID:     taskID,
		Mode:       mode,
		Branch:     branch,
		BaseBranch: baseBranch,
	}

	if mode == "merge" {
		if _, err := os.Stat(wtPath); err != nil {
			return res, fmt.Errorf("worktree directory is missing: %w", err)
		}
		wtDirty, err := IsDirty(wtPath)
		if err != nil {
			return res, err
		}
		if wtDirty {
			return res, errors.New("worktree has uncommitted changes; commit them before --merge or use --discard")
		}
		baseDirty, err := IsDirty(repoRoot)
		if err != nil {
			return res, err
		}
		if baseDirty {
			return res, errors.New("base workspace has uncommitted changes; clean or stash them before --merge")
		}
		if baseBranch != "" {
			cur, err := CurrentBranch(repoRoot)
			if err != nil {
				return res, err
			}
			if cur != baseBranch {
				if _, err := runGit(repoRoot, "checkout", baseBranch); err != nil {
					return res, err
				}
			}
		}
		mergeArgs := []string{"merge", "--no-edit", branch}
		if candidate != "" {
			tip, err := Commit(repoRoot, branch)
			if err != nil {
				return res, err
			}
			if tip != candidate {
				return res, fmt.Errorf("task branch moved after verification")
			}
			mergeArgs = []string{"merge", "--ff-only", candidate}
		}
		if authorize != nil {
			if err := authorize(); err != nil {
				return res, err
			}
		}
		if _, err := runGit(repoRoot, mergeArgs...); err != nil {
			return res, err
		}
		res.Merged = true
		if _, err := runGit(repoRoot, "worktree", "remove", wtPath); err != nil {
			return res, err
		}
		if _, err := runGit(repoRoot, "branch", "-d", branch); err != nil {
			return res, err
		}
		res.Removed = true
		return res, nil
	}

	// Discard mode: force-remove worktree and delete branch.
	if _, err := os.Stat(wtPath); err == nil {
		if _, err := runGit(repoRoot, "worktree", "remove", "--force", wtPath); err != nil {
			return res, err
		}
	} else {
		_, _ = runGit(repoRoot, "worktree", "prune")
	}
	_, _ = runGit(repoRoot, "branch", "-D", branch)
	res.Removed = true
	return res, nil
}
