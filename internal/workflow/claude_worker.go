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
	hostClaude = "claude"

	liveClaudeIsolation = "claude-print-restricted-tools"
	maxClaudePrompt     = 256000
)

var claudeEffortOrder = [...]string{"low", "medium", "high", "xhigh", "max"}

var claudeLiveRoute = liveRoute{
	isolation: liveClaudeIsolation,
	validate: func(assignment workerHandoff, prompt string) error {
		_, err := claudeWorkerArgs(assignment, prompt)
		return err
	},
}

func claudeWorkerArgs(assignment workerHandoff, prompt string) ([]string, error) {
	if !liveModelID.MatchString(assignment.Model) {
		return nil, errors.New("Claude worker requires a valid pinned model")
	}
	if assignment.Effort != "" && !slices.Contains(claudeEffortOrder[:], assignment.Effort) {
		return nil, errors.New("Claude worker requires a supported effort value")
	}
	if len(assignment.Checks) == 0 {
		return nil, errors.New("Claude worker requires at least one declared check")
	}
	if len(prompt) == 0 || len(prompt) > maxClaudePrompt {
		return nil, fmt.Errorf("Claude worker prompt must be between 1 and %d bytes", maxClaudePrompt)
	}
	return buildClaudeCommand(assignment.Model, assignment.Effort, "accept-edits"), nil
}

func buildClaudeCommand(model, effort, mode string) []string {
	permMode := "dontAsk"
	tools := "Read,Glob,Grep"
	if mode == "accept-edits" {
		permMode = "acceptEdits"
		tools = "Read,Edit,Write,Glob,Grep"
	}
	argv := []string{
		"claude",
		"--print",
		"--verbose",
		"--output-format", "stream-json",
		"--no-session-persistence",
		"--disable-slash-commands",
		"--strict-mcp-config",
		"--model", model,
	}
	if effort != "" {
		argv = append(argv, "--effort", effort)
	}
	return append(argv,
		"--permission-mode", permMode,
		"--tools", tools,
	)
}

// LocateClaudeBinary finds the Claude Code CLI binary across standard install paths and PATH.
func LocateClaudeBinary() (string, error) {
	home, _ := os.UserHomeDir()
	var candidates []string
	if runtime.GOOS == "windows" {
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin", "claude.exe"),
				filepath.Join(home, ".claude", "local", "claude.exe"),
			)
		}
		if appData := os.Getenv("APPDATA"); filepath.IsAbs(appData) {
			candidates = append(candidates, filepath.Join(appData, "npm", "claude.cmd"))
		}
		if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
			candidates = append(candidates, filepath.Join(local, "Programs", "claude", "claude.exe"))
		}
	} else if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "claude"),
			filepath.Join(home, ".claude", "local", "claude"),
		)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return exec.LookPath("claude")
}

func requireClaudeLayout(root, dir string) error {
	if err := requireWorkerLayout(root, dir); err != nil {
		return err
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		claudeHome := filepath.Join(home, ".claude")
		if _, err := os.Lstat(claudeHome); err == nil {
			if err := requireUnredirected(claudeHome); err != nil {
				return err
			}
			if err := requireSeparateWorkerState(root, claudeHome); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func nativeClaude(ctx context.Context, root string) (string, error) {
	root, err := canonicalLocation(root)
	if err != nil {
		return "", err
	}
	entry, err := LocateClaudeBinary()
	if err != nil {
		return "", fmt.Errorf("locate Claude Code CLI: %w", err)
	}
	resolved, err := resolveOutsideWorkspace(root, entry)
	if err != nil {
		return "", errors.New("cannot use a workspace-local or invalid Claude Code installation")
	}
	if err := requireOutsideTemporaryRoots(entry, resolved); err != nil {
		return "", err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	verOut, err := runDoctorCommand(probeCtx, root, resolved, "--version")
	if err != nil {
		return "", fmt.Errorf("check Claude version: %w", err)
	}
	if _, ok := semverAtLeast(verOut, minClaudeVersion); !ok {
		return "", fmt.Errorf("Claude worker requires version >= %s (got %q)", minClaudeVersion, strings.TrimSpace(verOut))
	}
	helpCtx, helpCancel := context.WithTimeout(ctx, 10*time.Second)
	defer helpCancel()
	helpOut, err := runDoctorCommand(helpCtx, root, resolved, "--help")
	if err != nil {
		return "", fmt.Errorf("check Claude capabilities: %w", err)
	}
	if missing := missingCapabilityFlags(helpOut, claudeRequiredFlags); len(missing) > 0 {
		return "", fmt.Errorf("Claude CLI is missing required flags: %s", strings.Join(missing, ", "))
	}
	return resolved, nil
}
