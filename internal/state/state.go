package state

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const StateDirEnv = "GASPERAI_STATE_DIR"

var ErrStateInsideWorkspace = errors.New("GasperAI task state must be outside the workspace")

func TaskDirectory(root, id string) (string, error) {
	workspace, err := CanonicalLocation(root)
	if err != nil {
		return "", fmt.Errorf("resolve workspace: %w", err)
	}
	base := os.Getenv(StateDirEnv)
	if base == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("locate user config directory: %w", err)
		}
		base = filepath.Join(config, "GasperAI")
	}
	if !filepath.IsAbs(base) {
		return "", fmt.Errorf("%s must be an absolute directory", StateDirEnv)
	}
	base, err = ResolveOutsideWorkspace(workspace, base)
	if err != nil {
		return "", fmt.Errorf("resolve state directory: %w", err)
	}

	key := sha256.Sum256([]byte(workspace))
	external := filepath.Join(base, "workspaces", fmt.Sprintf("%x", key), "tasks", id)
	if err := RequireUnredirected(external); err != nil {
		return "", err
	}
	if WithinDirectory(workspace, external) || WithinDirectory(external, workspace) {
		return "", ErrStateInsideWorkspace
	}
	externalExists, err := taskDirExists(external)
	if err != nil {
		return "", err
	}
	legacy := filepath.Join(workspace, ".gasperai", "tasks", id)
	legacyExists, err := taskDirExists(legacy)
	if err != nil {
		return "", err
	}
	if legacyExists {
		if err := RequireUnredirected(legacy); err != nil {
			return "", err
		}
		if externalExists {
			return "", fmt.Errorf("task %q exists in both external and legacy state; neither was selected", id)
		}
		return legacy, nil
	}
	return external, nil
}

func RequireUnredirected(path string) error {
	resolved, err := CanonicalLocation(path)
	if err != nil {
		return err
	}
	if relative, err := filepath.Rel(path, resolved); err != nil || relative != "." {
		return errors.New("GasperAI task state path must not redirect through a symlink or junction")
	}
	return nil
}

func taskDirExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("task state path is not a directory: %s", path)
	}
	return true, nil
}

// Resolve links in the longest existing prefix, including for new state paths.
// This does not create anything while checking path separation.
func CanonicalLocation(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var suffix []string
	for {
		_, err := os.Lstat(path)
		if err == nil {
			resolved, err := resolveExistingLocation(path)
			if err != nil {
				return "", err
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, os.ErrNotExist) || parent == path {
			return "", err
		}
		suffix = append(suffix, filepath.Base(path))
		path = parent
	}
}

func WithinDirectory(parent, path string) bool {
	relative, err := filepath.Rel(parent, path)
	return err == nil && filepath.IsLocal(relative)
}

// A path must neither end inside the workspace nor reach an external
// destination through a junction or symlink inside the workspace.
func ResolveOutsideWorkspace(workspace, path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var destination string
	for prefix := absolute; ; prefix = filepath.Dir(prefix) {
		resolved, err := CanonicalLocation(prefix)
		if err != nil {
			return "", err
		}
		if WithinDirectory(workspace, resolved) {
			return "", ErrStateInsideWorkspace
		}
		if destination == "" {
			destination = resolved
		}
		if parent := filepath.Dir(prefix); parent == prefix {
			return destination, nil
		}
	}
}

func RequireSeparateWorkerState(workspace, statePath string) error {
	if workspace == "" {
		return errors.New("worker requires an explicit workspace")
	}
	workerRoot, err := CanonicalLocation(workspace)
	if err != nil {
		return err
	}
	stateRoot, err := ResolveOutsideWorkspace(workerRoot, statePath)
	if errors.Is(err, ErrStateInsideWorkspace) {
		return errors.New("worker task state must be outside the worker workspace")
	}
	if err != nil {
		return err
	}
	if WithinDirectory(stateRoot, workerRoot) {
		return errors.New("worker task state must be outside the worker workspace")
	}
	return nil
}
