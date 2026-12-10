package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	liveCodexVersion   = "codex-cli 0.170.0"
	liveCodexIsolation = "codex-0.170.0-windows-elevated"
)

var liveModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

var codexLiveRoute = liveRoute{
	isolation: liveCodexIsolation,
	validate: func(assignment workerHandoff, _ string) error {
		_, err := liveWorkerArgs(assignment)
		return err
	},
}

func runLiveWorker(root, dir string, args []string, out io.Writer) error {
	if len(args) < 3 {
		return errors.New("worker requires --live, --use-antigravity, --use-codex (--use-chatgpt), or --use-claude and at least one --check SOURCE")
	}
	if _, ok := parseLiveHostFlag(args[0]); !ok {
		return errors.New("worker requires --live, --use-antigravity, --use-codex (--use-chatgpt), or --use-claude and at least one --check SOURCE")
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	if err := validateLiveHostFlag(args[0], task.Profile.Host); err != nil {
		return err
	}
	switch task.Profile.Host {
	case hostCodex:
		if err := requireNativeWorkerLayout(root, dir); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		prior, err := readWork(dir)
		if err != nil {
			return err
		}
		var process codexProcess
		if prior == nil {
			executable, err := nativeCodex(ctx, root)
			if err != nil {
				return err
			}
			process = codexProcess{executable: executable, dir: root, idleTimeout: 3 * time.Minute}
			if !codexUsesAPIKey() {
				if err := requireChatGPT(process); err != nil {
					return err
				}
			}
		}
		return runWorkerAttempt(ctx, root, dir, args[1:], &codexLiveRoute, func(ctx context.Context, _ string, assignment workerHandoff, prompt string) (roleResult, error) {
			argv, err := liveWorkerArgs(assignment)
			if err != nil {
				return roleResult{}, err
			}
			return process.runPrompt(ctx, argv, prompt)
		}, out)
	case hostAntigravity:
		if err := requireAntigravityLayout(root, dir); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		prior, err := readWork(dir)
		if err != nil {
			return err
		}
		var process antigravityProcess
		if prior == nil {
			executable, err := nativeAntigravity(ctx, root)
			if err != nil {
				return err
			}
			process = antigravityProcess{executable: executable, dir: root, idleTimeout: 3 * time.Minute}
		}
		return runWorkerAttempt(ctx, root, dir, args[1:], &antigravityLiveRoute, func(ctx context.Context, _ string, assignment workerHandoff, prompt string) (roleResult, error) {
			argv, err := antigravityWorkerArgs(assignment, prompt)
			if err != nil {
				return roleResult{}, err
			}
			return process.runPrompt(ctx, argv, prompt)
		}, out)
	case hostClaude:
		if err := requireClaudeLayout(root, dir); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		prior, err := readWork(dir)
		if err != nil {
			return err
		}
		var process claudeProcess
		if prior == nil {
			executable, err := nativeClaude(ctx, root)
			if err != nil {
				return err
			}
			process = claudeProcess{executable: executable, dir: root, idleTimeout: 3 * time.Minute}
		}
		return runWorkerAttempt(ctx, root, dir, args[1:], &claudeLiveRoute, func(ctx context.Context, _ string, assignment workerHandoff, prompt string) (roleResult, error) {
			argv, err := claudeWorkerArgs(assignment, prompt)
			if err != nil {
				return roleResult{}, err
			}
			return process.runPrompt(ctx, argv, prompt)
		}, out)
	default:
		return fmt.Errorf("unsupported worker host %q", task.Profile.Host)
	}
}

func requireWindowsUserLayout(root, dir string) error {
	if err := requireWorkerLayout(root, dir); err != nil {
		return err
	}
	home := os.Getenv("USERPROFILE")
	if !filepath.IsAbs(home) || !sameWorkerPath(os.Getenv("APPDATA"), filepath.Join(home, "AppData", "Roaming")) ||
		!sameWorkerPath(os.Getenv("LOCALAPPDATA"), filepath.Join(home, "AppData", "Local")) {
		return errors.New("live Codex requires the tested standard Windows AppData locations")
	}
	for _, path := range []string{home, os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA")} {
		if err := requireUnredirected(path); err != nil {
			return err
		}
	}
	return nil
}

func requireNativeWorkerLayout(root, dir string) error {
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
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" && filepath.IsAbs(home) {
		codexHome = filepath.Join(home, ".codex")
	}
	if !filepath.IsAbs(codexHome) || strings.HasPrefix(filepath.VolumeName(codexHome), `\\`) {
		return errors.New("live Codex requires an absolute local Codex home")
	}
	if err := requireUnredirected(codexHome); err != nil {
		return err
	}
	if err := requireSeparateWorkerState(root, codexHome); err != nil {
		return err
	}
	return requireOutsideTemporaryRoots(codexHome, codexHome)
}

func sameWorkerPath(a, b string) bool {
	relative, err := filepath.Rel(a, b)
	return err == nil && relative == "."
}

func nativeCodex(ctx context.Context, root string) (string, error) {
	root, err := canonicalLocation(root)
	if err != nil {
		return "", err
	}
	var exe, resolved string
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if !filepath.IsAbs(local) {
			return "", errors.New("Codex requires an absolute Windows LOCALAPPDATA")
		}
		exe = filepath.Join(local, "Programs", "OpenAI", "Codex", "bin", "codex.exe")
		resolved, err = resolveOutsideWorkspace(root, exe)
		if err != nil || !supportedNativeCodexPath(os.Getenv("USERPROFILE"), exe, resolved) {
			return "", errors.New("cannot use an unrecognized redirect or workspace-local Codex installation")
		}
	} else {
		exe, err = exec.LookPath("codex")
		if err != nil {
			return "", fmt.Errorf("locate Codex CLI: %w", err)
		}
		resolved, err = resolveOutsideWorkspace(root, exe)
		if err != nil {
			return "", errors.New("cannot use a workspace-local or invalid Codex installation")
		}
	}
	if err := requireOutsideTemporaryRoots(exe, resolved); err != nil {
		return "", err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Pin the resolved binary, not the standalone launcher's mutable current junction.
	verOut, err := runDoctorCommand(probeCtx, root, resolved, "--version")
	if err != nil {
		return "", fmt.Errorf("check Codex version: %w", err)
	}
	trimmedVer := strings.TrimSpace(verOut)
	if !strings.HasPrefix(trimmedVer, "codex-cli ") {
		return "", fmt.Errorf("Codex worker requires codex-cli version >= %s (got %q)", minCodexVersion, trimmedVer)
	}
	if _, ok := semverAtLeast(trimmedVer, minCodexVersion); !ok {
		return "", fmt.Errorf("Codex worker requires codex-cli version >= %s (got %q)", minCodexVersion, trimmedVer)
	}
	helpCtx, helpCancel := context.WithTimeout(ctx, 10*time.Second)
	defer helpCancel()
	helpOut, err := runDoctorCommand(helpCtx, root, resolved, "exec", "--help")
	if err != nil {
		return "", fmt.Errorf("check Codex exec capabilities: %w", err)
	}
	if missing := missingCapabilityFlags(helpOut, codexRequiredExecFlags); len(missing) > 0 {
		return "", fmt.Errorf("Codex CLI is missing required exec flags: %s", strings.Join(missing, ", "))
	}
	return resolved, nil
}

var codexStandaloneReleasePattern = regexp.MustCompile(`^(\d+\.\d+\.\d+)-x86_64-pc-windows-msvc$`)

func supportedNativeCodexPath(home, entry, resolved string) bool {
	if sameWorkerPath(entry, resolved) {
		return true
	}
	if !filepath.IsAbs(home) {
		return false
	}
	releasesDir := filepath.Join(home, ".codex", "packages", "standalone", "releases")
	rel, err := filepath.Rel(releasesDir, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 3 || parts[1] != "bin" {
		return false
	}
	match := codexStandaloneReleasePattern.FindStringSubmatch(parts[0])
	if match == nil {
		return false
	}
	if _, ok := semverAtLeast(match[1], minCodexVersion); !ok {
		return false
	}
	standalone := filepath.Join(releasesDir, parts[0], "bin", "codex.exe")
	return sameWorkerPath(standalone, resolved)
}

func liveWorkerArgs(assignment workerHandoff) ([]string, error) {
	if !liveModelID.MatchString(assignment.Model) || !slices.Contains(codexEffortOrder[:], assignment.Effort) {
		return nil, errors.New("live worker requires a valid pinned model and explicit supported effort value")
	}
	if len(assignment.Checks) == 0 {
		return nil, errors.New("live worker requires at least one declared check")
	}
	return buildCodexRoleCommand(assignment.Model, assignment.Effort, "workspace-write"), nil
}

func codexSandboxCheckArgs(root string, argv []string) []string {
	args := []string{"sandbox", "--include-managed-config", "--permission-profile", ":workspace", "-C", root,
		"-c", `windows.sandbox="elevated"`, "-c", "sandbox_workspace_write.network_access=false", "--"}
	return append(args, argv...)
}

func windowsCheckProgram(root string, argv []string) ([]string, error) {
	if len(argv) == 0 {
		return nil, errors.New("missing isolated check executable")
	}
	exe, err := exec.LookPath(argv[0])
	if err != nil {
		return nil, fmt.Errorf("locate declared check %q: %w", argv[0], err)
	}
	workspace, err := canonicalLocation(root)
	if err != nil {
		return nil, err
	}
	path, err := resolveOutsideWorkspace(workspace, exe)
	if err != nil || !filepath.IsAbs(exe) {
		return nil, errors.New("isolated checks require a tool installed outside the workspace")
	}
	if err := requireOutsideTemporaryRoots(exe, path); err != nil {
		return nil, fmt.Errorf("isolated check tool must not be writable through a temporary root: %w", err)
	}
	if strings.EqualFold(filepath.Ext(path), ".exe") {
		return append([]string{path}, argv[1:]...), nil
	}
	// The Windows sandbox launches a process directly. Only the fixed package
	// script shape from discovery may go through a Windows command shim.
	return windowsBatchCheckArgv(os.Getenv("SystemRoot"), path, argv)
}

func windowsBatchCheckArgv(systemRoot, path string, argv []string) ([]string, error) {
	if len(argv) != 3 || !strings.EqualFold(filepath.Ext(path), ".cmd") ||
		!slices.Contains(packageManagers, argv[0]) ||
		argv[1] != "run" || !packageScriptName.MatchString(argv[2]) ||
		strings.ContainsAny(path, "\x00\r\n\"%!=^&|<>()") {
		return nil, errors.New("unsupported executable or unsafe Windows package-manager shim")
	}
	if !filepath.IsAbs(systemRoot) {
		return nil, errors.New("isolated check requires an absolute Windows SystemRoot")
	}
	return []string{filepath.Join(systemRoot, "System32", "cmd.exe"), "/d", "/v:off", "/c", "call", path, "run", argv[2]}, nil
}
