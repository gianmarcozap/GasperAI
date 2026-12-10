package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	hostCodex       = "codex"
	hostAntigravity = "antigravity"

	liveAntigravityVersion   = "1.5.14"
	liveAntigravityIsolation = "antigravity-1.5.14-windows-terminal-sandbox"
	maxAntigravityPrompt     = 256000
)

var antigravityEffortOrder = [...]string{"low", "medium", "high", "xhigh", "max"}

var antigravityLiveRoute = liveRoute{
	isolation: liveAntigravityIsolation,
	validate: func(assignment workerHandoff, prompt string) error {
		_, err := antigravityWorkerArgs(assignment, prompt)
		return err
	},
}

func supportedHost(host string) bool {
	return host == hostCodex || host == hostAntigravity || host == hostClaude
}

func antigravityWorkerArgs(assignment workerHandoff, prompt string) ([]string, error) {
	if !liveModelID.MatchString(assignment.Model) {
		return nil, errors.New("Antigravity worker requires a valid pinned model")
	}
	if assignment.Effort != "" && !slices.Contains(antigravityEffortOrder[:], assignment.Effort) {
		return nil, errors.New("Antigravity worker requires a supported effort value")
	}
	if len(assignment.Checks) == 0 {
		return nil, errors.New("Antigravity worker requires at least one declared check")
	}
	if len(prompt) == 0 || len(prompt) > maxAntigravityPrompt {
		return nil, fmt.Errorf("Antigravity worker prompt must be between 1 and %d bytes", maxAntigravityPrompt)
	}
	return buildAntigravityCommand(assignment.Model, assignment.Effort, "accept-edits"), nil
}

func buildAntigravityCommand(model, effort, mode string) []string {
	argv := []string{"agy", "--model", model}
	if effort != "" {
		argv = append(argv, "--effort", effort)
	}
	if mode != "" {
		argv = append(argv, "--mode", mode)
	}
	return append(argv,
		"--sandbox",
		"--disable-slash-commands",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--print-timeout", "0s",
	)
}

func requireAntigravityLayout(root, dir string) error {
	var home string
	if runtime.GOOS == "windows" {
		if err := requireWindowsUserLayout(root, dir); err != nil {
			return err
		}
		home = os.Getenv("USERPROFILE")
	} else {
		if err := requireWorkerLayout(root, dir); err != nil {
			return err
		}
		home, _ = os.UserHomeDir()
	}
	if filepath.IsAbs(home) {
		agyHome := filepath.Join(home, ".gemini", "antigravity-cli")
		if _, err := os.Lstat(agyHome); err == nil {
			if err := requireUnredirected(agyHome); err != nil {
				return err
			}
			if err := requireSeparateWorkerState(root, agyHome); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func nativeAntigravity(ctx context.Context, root string) (string, error) {
	root, err := canonicalLocation(root)
	if err != nil {
		return "", err
	}
	var entry, resolved string
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if !filepath.IsAbs(local) {
			return "", errors.New("Antigravity requires an absolute Windows LOCALAPPDATA")
		}
		entry = filepath.Join(local, "agy", "bin", "agy.exe")
		resolved, err = resolveOutsideWorkspace(root, entry)
		if err != nil || !sameWorkerPath(entry, resolved) {
			return "", errors.New("cannot use an unrecognized redirect or workspace-local Antigravity installation")
		}
	} else {
		entry, err = exec.LookPath("agy")
		if err != nil {
			if home, hErr := os.UserHomeDir(); hErr == nil && filepath.IsAbs(home) {
				candidate := filepath.Join(home, ".local", "bin", "agy")
				if info, sErr := os.Stat(candidate); sErr == nil && !info.IsDir() {
					entry, err = candidate, nil
				}
			}
		}
		if err != nil {
			return "", fmt.Errorf("locate Antigravity CLI: %w", err)
		}
		resolved, err = resolveOutsideWorkspace(root, entry)
		if err != nil {
			return "", errors.New("cannot use a workspace-local or invalid Antigravity installation")
		}
	}
	if err := requireOutsideTemporaryRoots(entry, resolved); err != nil {
		return "", err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	verOut, err := runDoctorCommand(probeCtx, root, resolved, "--version")
	if err != nil {
		return "", fmt.Errorf("check Antigravity version: %w", err)
	}
	if _, ok := semverAtLeast(verOut, minAntigravityVersion); !ok {
		return "", fmt.Errorf("Antigravity worker requires version >= %s (got %q)", minAntigravityVersion, strings.TrimSpace(verOut))
	}
	helpCtx, helpCancel := context.WithTimeout(ctx, 10*time.Second)
	defer helpCancel()
	helpOut, err := runDoctorCommand(helpCtx, root, resolved, "--help")
	if err != nil {
		return "", fmt.Errorf("check Antigravity capabilities: %w", err)
	}
	if missing := missingCapabilityFlags(helpOut, antigravityRequiredFlags); len(missing) > 0 {
		return "", fmt.Errorf("Antigravity CLI is missing required flags: %s", strings.Join(missing, ", "))
	}
	return resolved, nil
}
