package workflow

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func runWorkerPreflight(root, dir string, args []string, out io.Writer) error {
	if len(args) != 0 {
		return errors.New("worker-preflight requires only a task ID")
	}
	if err := requireWorkerLayout(root, dir); err != nil {
		return err
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	if !supportedHost(task.Profile.Host) || strings.TrimSpace(task.Profile.Roles["worker"].Model) == "" {
		return errors.New("worker-preflight requires a pinned worker model for a supported host")
	}
	return encodeJSON(out, struct {
		TaskID              string `json:"task_id"`
		Status              string `json:"status"`
		ExecSandboxVerified bool   `json:"exec_sandbox_verified"`
		LiveWorkerEnabled   bool   `json:"live_worker_enabled"`
	}{TaskID: task.ID, Status: "layout_eligible"})
}

func requireWorkerLayout(root, dir string) error {
	if runtime.GOOS != "windows" {
		return errors.New("worker layout preflight is supported only on Windows")
	}
	if os.Getenv(stateDirEnv) != "" {
		return fmt.Errorf("worker-preflight refuses %s overrides; use the default Windows state location", stateDirEnv)
	}
	if err := requireSeparateWorkerState(root, dir); err != nil {
		return err
	}

	config, err := os.UserConfigDir()
	if err != nil {
		return fmt.Errorf("locate user config directory: %w", err)
	}
	originalBase := filepath.Join(config, "GasperAI")
	config, err = canonicalLocation(config)
	if err != nil {
		return fmt.Errorf("resolve user config directory: %w", err)
	}
	base := filepath.Join(config, "GasperAI")
	if strings.HasPrefix(filepath.VolumeName(base), `\\`) {
		return errors.New("worker-preflight requires a local Windows state path")
	}
	if err := requireUnredirected(base); err != nil {
		return err
	}
	if !withinDirectory(base, dir) {
		return errors.New("worker task state must be in the default Windows state location")
	}
	if err := requireOutsideTemporaryRoots(originalBase, base); err != nil {
		return err
	}

	return nil
}

func requireOutsideTemporaryRoots(originalBase, base string) error {
	roots := []string{os.TempDir(), os.Getenv("TEMP"), os.Getenv("TMP"), os.Getenv("TMPDIR")}
	seen := make(map[string]bool)
	for _, name := range roots {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if !filepath.IsAbs(name) {
			return errors.New("worker-preflight cannot establish an absolute temporary root")
		}
		temporary, err := canonicalLocation(name)
		if err != nil {
			return fmt.Errorf("resolve temporary root: %w", err)
		}
		// Checking the resolved destination alone misses a junction under
		// a temporary root that redirects to an otherwise eligible path.
		_, err = resolveOutsideWorkspace(temporary, originalBase)
		if errors.Is(err, errStateInsideWorkspace) || withinDirectory(base, temporary) {
			return errors.New("worker state must not overlap a temporary root")
		}
		if err != nil {
			return fmt.Errorf("resolve worker state against temporary root: %w", err)
		}
	}
	return nil
}
