package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"time"
)

// parseLiveHostFlag parses a live execution authorization flag.
// --live auto-selects the task's configured host; host-specific flags require a matching host.
func parseLiveHostFlag(flag string) (expectedHost string, isLive bool) {
	switch flag {
	case "--live":
		return "", true
	case "--use-antigravity":
		return hostAntigravity, true
	case "--use-codex", "--use-chatgpt":
		return hostCodex, true
	case "--use-claude":
		return hostClaude, true
	default:
		return "", false
	}
}

func validateLiveHostFlag(flag, taskHost string) error {
	expectedHost, ok := parseLiveHostFlag(flag)
	if !ok {
		return errors.New("expected --live, --use-antigravity, --use-codex (--use-chatgpt), or --use-claude")
	}
	if !supportedHost(taskHost) {
		return fmt.Errorf("unsupported task host %q", taskHost)
	}
	if expectedHost != "" && expectedHost != taskHost {
		switch taskHost {
		case hostCodex:
			return fmt.Errorf("task host is %q; use --use-codex, --use-chatgpt, or --live", taskHost)
		case hostAntigravity:
			return fmt.Errorf("task host is %q; use --use-antigravity or --live", taskHost)
		case hostClaude:
			return fmt.Errorf("task host is %q; use --use-claude or --live", taskHost)
		default:
			return fmt.Errorf("task host is %q; use --live", taskHost)
		}
	}
	return nil
}

func validRoleEffort(host, effort string) bool {
	if effort == "" {
		return true
	}
	switch host {
	case hostAntigravity:
		return slices.Contains(antigravityEffortOrder[:], effort)
	case hostCodex:
		return slices.Contains(codexEffortOrder[:], effort)
	case hostClaude:
		return slices.Contains(claudeEffortOrder[:], effort)
	default:
		return false
	}
}

func codexUsesAPIKey() bool {
	return os.Getenv("OPENAI_API_KEY") != "" || os.Getenv("CODEX_API_KEY") != "" || os.Getenv("CODEX_ACCESS_TOKEN") != ""
}

func buildCodexRoleCommand(model, effort, sandbox string) []string {
	argv := []string{
		"codex", "--ask-for-approval", "never", "--disable", "hooks", "--disable", "apps",
		"exec", "--ignore-user-config", "--ignore-rules", "--ephemeral", "--json",
		"--model", model, "--sandbox", sandbox,
	}
	if effort != "" {
		argv = append(argv, "-c", "model_reasoning_effort="+strconv.Quote(effort))
	}
	argv = append(argv, "-c", `model_provider="openai"`)
	if !codexUsesAPIKey() {
		argv = append(argv, "-c", `forced_login_method="chatgpt"`)
	}
	if runtime.GOOS == "windows" {
		argv = append(argv, "-c", `windows.sandbox="elevated"`)
	}
	return append(argv,
		"-c", "agents.enabled=false",
		"-c", "sandbox_workspace_write.network_access=false", "-",
	)
}

type liveRoleFn func(roleName string, r role, prompt string, writeMode bool) (roleResult, error)

func newLiveRoleExecutor(ctx context.Context, root, dir, host string) (liveRoleFn, error) {
	switch host {
	case hostAntigravity:
		if err := requireAntigravityLayout(root, dir); err != nil {
			return nil, err
		}
		exe, err := nativeAntigravity(ctx, root)
		if err != nil {
			return nil, err
		}
		proc := antigravityProcess{executable: exe, dir: root, idleTimeout: 3 * time.Minute}
		return func(_ string, r role, prompt string, writeMode bool) (roleResult, error) {
			mode := ""
			if writeMode {
				mode = "accept-edits"
			}
			return proc.runPrompt(ctx, buildAntigravityCommand(r.Model, r.Effort, mode), prompt)
		}, nil
	case hostCodex:
		if err := requireNativeWorkerLayout(root, dir); err != nil {
			return nil, err
		}
		exe, err := nativeCodex(ctx, root)
		if err != nil {
			return nil, err
		}
		proc := codexProcess{executable: exe, dir: root, idleTimeout: 3 * time.Minute}
		if !codexUsesAPIKey() {
			if err := requireChatGPT(proc); err != nil {
				return nil, err
			}
		}
		return func(_ string, r role, prompt string, writeMode bool) (roleResult, error) {
			sandbox := "read-only"
			if writeMode {
				sandbox = "workspace-write"
			}
			return proc.runPrompt(ctx, buildCodexRoleCommand(r.Model, r.Effort, sandbox), prompt)
		}, nil
	case hostClaude:
		if err := requireClaudeLayout(root, dir); err != nil {
			return nil, err
		}
		exe, err := nativeClaude(ctx, root)
		if err != nil {
			return nil, err
		}
		proc := claudeProcess{executable: exe, dir: root, idleTimeout: 3 * time.Minute}
		return func(_ string, r role, prompt string, writeMode bool) (roleResult, error) {
			mode := ""
			if writeMode {
				mode = "accept-edits"
			}
			return proc.runPrompt(ctx, buildClaudeCommand(r.Model, r.Effort, mode), prompt)
		}, nil
	default:
		return nil, fmt.Errorf("unsupported host %q", host)
	}
}

// RunHostPrompt runs a single read-only prompt against any supported host CLI (used by doctor --probe).
func RunHostPrompt(ctx context.Context, dir, host, executable, model, effort, prompt string) (RoleResult, error) {
	switch host {
	case hostAntigravity:
		proc := antigravityProcess{executable: executable, dir: dir, idleTimeout: 30 * time.Second}
		return proc.runPrompt(ctx, buildAntigravityCommand(model, effort, ""), prompt)
	case hostCodex:
		proc := codexProcess{executable: executable, dir: dir, idleTimeout: 30 * time.Second}
		return proc.runPrompt(ctx, buildCodexRoleCommand(model, effort, "read-only"), prompt)
	case hostClaude:
		proc := claudeProcess{executable: executable, dir: dir, idleTimeout: 30 * time.Second}
		return proc.runPrompt(ctx, buildClaudeCommand(model, effort, ""), prompt)
	default:
		return RoleResult{}, fmt.Errorf("unsupported probe host %q", host)
	}
}
