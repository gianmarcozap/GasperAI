package workflow

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const codexSetupConfig = `{
  "default_profile": "codex",
  "profiles": {
    "codex": {
      "host": "codex",
      "roles": {
        "orchestrator": {"model": "gpt-6.2-sol", "effort": "medium"},
        "researcher": {"model": "gpt-6.1-terra"},
        "worker": {"model": "gpt-6.2-sol", "effort": "medium"},
        "reviewer": {"model": "gpt-6.2-sol", "effort": "medium"},
        "judge_a": {"model": "gpt-6.2-astra", "effort": "high"},
        "judge_b": {"model": "gpt-6.2-sol", "effort": "high"}
      }
    }
  }
}
`

const claudeSetupConfig = `{
  "default_profile": "claude",
  "profiles": {
    "claude": {
      "host": "claude",
      "roles": {
        "orchestrator": {"model": "opus", "effort": "high"},
        "researcher": {"model": "haiku"},
        "worker": {"model": "sonnet", "effort": "high"},
        "reviewer": {"model": "sonnet", "effort": "medium"},
        "judge_a": {"model": "opus", "effort": "high"},
        "judge_b": {"model": "sonnet", "effort": "high"}
      }
    },
    "claude-sonnet": {
      "host": "claude",
      "roles": {
        "orchestrator": {"model": "sonnet", "effort": "high"},
        "researcher": {"model": "haiku"},
        "worker": {"model": "sonnet", "effort": "medium"},
        "reviewer": {"model": "sonnet", "effort": "medium"},
        "judge_a": {"model": "sonnet", "effort": "high"},
        "judge_b": {"model": "haiku"}
      }
    },
    "claude-opus": {
      "host": "claude",
      "roles": {
        "orchestrator": {"model": "opus", "effort": "high"},
        "researcher": {"model": "sonnet", "effort": "medium"},
        "worker": {"model": "opus", "effort": "high"},
        "reviewer": {"model": "sonnet", "effort": "high"},
        "judge_a": {"model": "opus", "effort": "high"},
        "judge_b": {"model": "sonnet", "effort": "high"}
      }
    }
  }
}
`

const antigravitySetupConfig = `{
  "default_profile": "antigravity",
  "profiles": {
    "antigravity": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-argon-high"},
        "researcher": {"model": "gemini-3.8-flash-high"},
        "worker": {"model": "gemini-4-hydrogen-high"},
        "reviewer": {"model": "gemini-4-neon-medium"},
        "judge_a": {"model": "gemini-4-argon-high"},
        "judge_b": {"model": "gemini-4-neon-high"}
      }
    },
    "antigravity-no-argon": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-neon-high"},
        "researcher": {"model": "gemini-3.8-flash-high"},
        "worker": {"model": "gemini-4-hydrogen-high"},
        "reviewer": {"model": "gemini-4-neon-medium"},
        "judge_a": {"model": "gemini-4-neon-high"},
        "judge_b": {"model": "gemini-4-hydrogen-high"}
      }
    },
    "antigravity-hydrogen": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-hydrogen-high"},
        "researcher": {"model": "gemini-3.8-flash-high"},
        "worker": {"model": "gemini-4-hydrogen-high"},
        "reviewer": {"model": "gemini-4-hydrogen-medium"},
        "judge_a": {"model": "gemini-4-hydrogen-high"},
        "judge_b": {"model": "gemini-3.8-flash-high"}
      }
    }
  }
}
`

const codexSetupBlock = `<!-- gasperai:codex -->
## GasperAI

GasperAI separates the interactive orchestrator control plane from subordinate role execution:

1. **Subordinate Worker or Role invocation (Inner Loop):** If your prompt contains ` + "`Assignment JSON:`" + ` or ` + "`Role smoke check`" + `, GasperAI dispatched you for a single scoped turn. Follow only ` + "`gasper/changes/<id>.md`" + ` and the assignment scope. Do NOT invoke ` + "`gasperai`" + `, do not delegate, do not run planned checks, do not commit, and do not edit GasperAI task state or ` + "`gasper/changes`" + `. Never call ` + "`run_command`" + ` (shell) or ` + "`call_mcp_tool`" + ` in headless print mode (they are denied and abort the turn); use only ` + "`read_file`" + ` (plus ` + "`edit_file`" + ` and ` + "`write_file`" + ` for the worker role).
2. **Interactive Orchestrator session (Outer Loop):** When the user asks for a code change, bug fix, or review in chat, drive the GasperAI CLI automatically behind the scenes using ` + "`route`" + ` and ` + "`resume`" + ` as the single source of workflow and evidence guidance:
   - **Memory recall & save:** Run ` + "`gasperai memorin recent`" + ` for fast status recall and ` + "`gasperai memorin search <query>`" + ` before deciding open questions (linked worktrees share the repo's Memorín store). Before context compaction or handoff on an active task, save a commit-bound checkpoint with ` + "`gasperai memorin checkpoint <id> \"<summary>\" [--next \"...\"] [--decisions \"...\"] [--files ...]`" + ` (surfaced in ` + "`gasperai resume <id>`" + `). Save key decisions and completion status with ` + "`gasperai memorin save <topic> \"<title>\" \"<note>\"`" + ` (add ` + "`--shared`" + ` + ` + "`gasperai memorin export`" + ` for durable system knowledge).
   - **Small, well-understood fixes:** Resolve directly in the current session (` + "`inline`" + ` on a clean checkout; use ` + "`--worktree`" + ` for multi-file/PR work or when ` + "`route`" + ` flags a dirty checkout). Run ` + "`gasperai start <id> - \"<objective>\" \"<next-step>\"`" + `, ` + "`gasperai prepare <id> --accept \"<criterion>\" [--preserve ...] [--ref FILE REASON] [--script MANAGER SCRIPT]`" + `, and ` + "`gasperai route <id> --kind docs|change|bug`" + `; apply and commit the fix, run applicable local gates and ` + "`gasperai verify <id> --locked \"<source>\" <files...>`" + `, and complete the required ` + "`standard`" + ` review (` + "`gasperai review <id> freeze standard ...`" + ` + ` + "`gasperai review <id> run <candidate> --live`" + `) before delivery.
   - **Open decisions & design questions:** First recall any relevant prior decision via ` + "`gasperai memorin search <query>`" + `. Use ` + "`gasperai route <id> --kind change|bug --question \"...\"`" + ` and run only the opt-in lens that resolves the uncertainty (` + "`gasperai lens <id> analyst|architect|planner|qa`" + `, adding ` + "`--live`" + ` only when live execution adds necessary work and is authorized), or ` + "`gasperai research <id> --live --question \"...\"`" + ` when needed. Dispatch ` + "`gasperai worker <id> --use-codex --check \"<source>\"`" + ` (or ` + "`--live`" + ` / ` + "`--use-chatgpt`" + `) only when isolated execution is warranted and authorized. Record ` + "`gasperai tdd <id> red ...`" + ` before fixing bugs.
   - **Gates & Design Studio:** Follow ` + "`route`" + `'s ` + "`backend_gates`" + ` (` + "`gasperai backend check <id>`" + `) and ` + "`frontend_checks`" + ` (` + "`gasperai frontend check <id> --changed-only`" + `), resolving every ` + "`blocker`" + ` ` + "`directive`" + ` until ` + "`status: PASS`" + `. Invoke ` + "`gasperai design`" + ` ONLY when explicitly requested via ` + "`/gasper-design`" + `; for modules inside an existing SaaS with ` + "`DESIGN.md`" + `, read ` + "`DESIGN.md`" + ` + a sibling module and confirm UX scope with the user before coding.
   - **High-risk delivery (` + "`review:high`" + `) & evidence reuse:** Stabilize and commit the candidate and pass all declared checks (` + "`gasperai verify <id> --locked \"<source>\" <files...>`" + `) and applicable gates before freezing. Inspect ` + "`gasperai resume <id>`" + ` to see what ` + "`delivery`" + ` / ` + "`pr_delivery`" + ` still requires and reuse valid current evidence without rerunning passing checks. Freeze ` + "`high`" + ` on the stabilized candidate (` + "`gasperai review <id> freeze high ...`" + `), run ` + "`gasperai review <id> run <candidate> --live`" + ` (executes only pending judges), then ship via ` + "`gasperai finish <id> --merge|--discard`" + ` or ` + "`gasperai pr <id> check-size|create|status`" + `.
3. **Workspace Harness Precedence:** In this workspace, GasperAI (` + "`gasper/changes/<id>.md`" + ` and ` + "`gasperai memorin`" + `) is the sole orchestrator and memory system. It supersedes any global ` + "`gentle-ai`" + ` / ODD rules (` + "`odd/tasks/...`" + `) and ` + "`engram`" + ` MCP tools (` + "`mem_*`" + `). Do NOT invoke ` + "`engram`" + ` (` + "`mem_*`" + `) tools or create ` + "`odd/tasks/`" + ` files; use only ` + "`gasperai`" + ` commands.
<!-- /gasperai:codex -->
`

const antigravitySetupBlock = `<!-- gasperai:antigravity -->
## GasperAI

GasperAI separates the interactive orchestrator control plane from subordinate role execution:

1. **Subordinate Worker or Role invocation (Inner Loop):** If your prompt contains ` + "`Assignment JSON:`" + ` or ` + "`Role smoke check`" + `, GasperAI dispatched you for a single scoped turn. Follow only ` + "`gasper/changes/<id>.md`" + ` and the assignment scope. Do NOT invoke ` + "`gasperai`" + `, do not delegate, do not run planned checks, do not commit, and do not edit GasperAI task state or ` + "`gasper/changes`" + `. Never call ` + "`run_command`" + ` (shell) or ` + "`call_mcp_tool`" + ` in headless print mode (they are denied and abort the turn); use only ` + "`read_file`" + ` (plus ` + "`edit_file`" + ` and ` + "`write_file`" + ` for the worker role).
2. **Interactive Orchestrator session (Outer Loop):** When the user asks for a code change, bug fix, or review in chat, drive the GasperAI CLI automatically behind the scenes using ` + "`route`" + ` and ` + "`resume`" + ` as the single source of workflow and evidence guidance:
   - **Memory recall & save:** Run ` + "`gasperai memorin recent`" + ` for fast status recall and ` + "`gasperai memorin search <query>`" + ` before deciding open questions (linked worktrees share the repo's Memorín store). Before context compaction or handoff on an active task, save a commit-bound checkpoint with ` + "`gasperai memorin checkpoint <id> \"<summary>\" [--next \"...\"] [--decisions \"...\"] [--files ...]`" + ` (surfaced in ` + "`gasperai resume <id>`" + `). Save key decisions and completion status with ` + "`gasperai memorin save <topic> \"<title>\" \"<note>\"`" + ` (add ` + "`--shared`" + ` + ` + "`gasperai memorin export`" + ` for durable system knowledge).
   - **Small, well-understood fixes:** Resolve directly in the current session (` + "`inline`" + ` on a clean checkout; use ` + "`--worktree`" + ` for multi-file/PR work or when ` + "`route`" + ` flags a dirty checkout). Run ` + "`gasperai start <id> - \"<objective>\" \"<next-step>\"`" + `, ` + "`gasperai prepare <id> --accept \"<criterion>\" [--preserve ...] [--ref FILE REASON] [--script MANAGER SCRIPT]`" + `, and ` + "`gasperai route <id> --kind docs|change|bug`" + `; apply and commit the fix, run applicable local gates and ` + "`gasperai verify <id> --locked \"<source>\" <files...>`" + `, and complete the required ` + "`standard`" + ` review (` + "`gasperai review <id> freeze standard ...`" + ` + ` + "`gasperai review <id> run <candidate> --use-antigravity`" + `) before delivery.
   - **Open decisions & design questions:** First recall any relevant prior decision via ` + "`gasperai memorin search <query>`" + `. Use ` + "`gasperai route <id> --kind change|bug --question \"...\"`" + ` and run only the opt-in lens that resolves the uncertainty (` + "`gasperai lens <id> analyst|architect|planner|qa`" + `, adding ` + "`--use-antigravity`" + ` only when live execution adds necessary work and is authorized), or ` + "`gasperai research <id> --use-antigravity --question \"...\"`" + ` when needed. Dispatch ` + "`gasperai worker <id> --use-antigravity --check \"<source>\"`" + ` only when isolated execution is warranted and authorized. Record ` + "`gasperai tdd <id> red ...`" + ` before fixing bugs.
   - **Gates & Design Studio:** Follow ` + "`route`" + `'s ` + "`backend_gates`" + ` (` + "`gasperai backend check <id>`" + `) and ` + "`frontend_checks`" + ` (` + "`gasperai frontend check <id> --changed-only`" + `), resolving every ` + "`blocker`" + ` ` + "`directive`" + ` until ` + "`status: PASS`" + `. Invoke ` + "`gasperai design`" + ` ONLY when explicitly requested via ` + "`/gasper-design`" + `; for modules inside an existing SaaS with ` + "`DESIGN.md`" + `, read ` + "`DESIGN.md`" + ` + a sibling module and confirm UX scope with the user before coding.
   - **High-risk delivery (` + "`review:high`" + `) & evidence reuse:** Stabilize and commit the candidate and pass all declared checks (` + "`gasperai verify <id> --locked \"<source>\" <files...>`" + `) and applicable gates before freezing. Inspect ` + "`gasperai resume <id>`" + ` to see what ` + "`delivery`" + ` / ` + "`pr_delivery`" + ` still requires and reuse valid current evidence without rerunning passing checks. Freeze ` + "`high`" + ` on the stabilized candidate (` + "`gasperai review <id> freeze high ...`" + `), run ` + "`gasperai review <id> run <candidate> --use-antigravity`" + ` (executes only pending judges), then ship via ` + "`gasperai finish <id> --merge|--discard`" + ` or ` + "`gasperai pr <id> check-size|create|status`" + `.
   - **Quota contingency:** If a role fails with quota exhaustion (429 on gemini-4-argon-high), switch the active task profile with ` + "`gasperai switch-profile <id> antigravity-no-argon`" + ` (or ` + "`antigravity-hydrogen`" + `) and retry only the pending step.
3. **Workspace Harness Precedence:** In this workspace, GasperAI (` + "`gasper/changes/<id>.md`" + ` and ` + "`gasperai memorin`" + `) is the sole orchestrator and memory system. It supersedes any global ` + "`gentle-ai`" + ` / ODD rules (` + "`odd/tasks/...`" + `) and ` + "`engram`" + ` MCP tools (` + "`mem_*`" + `). Do NOT invoke ` + "`engram`" + ` (` + "`mem_*`" + `) tools or create ` + "`odd/tasks/`" + ` files; use only ` + "`gasperai`" + ` commands.
<!-- /gasperai:antigravity -->
`

const claudeSetupBlock = `<!-- gasperai:claude -->
## GasperAI

GasperAI separates the interactive orchestrator control plane from subordinate role execution:

1. **Subordinate Worker or Role invocation (Inner Loop):** If your prompt contains ` + "`Assignment JSON:`" + ` or ` + "`Role smoke check`" + `, GasperAI dispatched you for a single scoped turn. Follow only ` + "`gasper/changes/<id>.md`" + ` and the assignment scope. Do NOT invoke ` + "`gasperai`" + `, do not delegate, do not run planned checks, do not commit, and do not edit GasperAI task state or ` + "`gasper/changes`" + `. In headless print mode, shell/MCP tools are disabled; use only file-reading tools (plus Edit/Write for the worker role).
2. **Interactive Orchestrator session (Outer Loop):** When the user asks for a code change, bug fix, or review in chat, drive the GasperAI CLI automatically behind the scenes using ` + "`route`" + ` and ` + "`resume`" + ` as the single source of workflow and evidence guidance:
   - **Memory recall & save:** Run ` + "`gasperai memorin recent`" + ` for fast status recall and ` + "`gasperai memorin search <query>`" + ` before deciding open questions (linked worktrees share the repo's Memorín store). Before context compaction or handoff on an active task, save a commit-bound checkpoint with ` + "`gasperai memorin checkpoint <id> \"<summary>\" [--next \"...\"] [--decisions \"...\"] [--files ...]`" + ` (surfaced in ` + "`gasperai resume <id>`" + `). Save key decisions and completion status with ` + "`gasperai memorin save <topic> \"<title>\" \"<note>\"`" + ` (add ` + "`--shared`" + ` + ` + "`gasperai memorin export`" + ` for durable system knowledge).
   - **Small, well-understood fixes:** Resolve directly in the current session (` + "`inline`" + ` on a clean checkout; use ` + "`--worktree`" + ` for multi-file/PR work or when ` + "`route`" + ` flags a dirty checkout). Run ` + "`gasperai start <id> - \"<objective>\" \"<next-step>\"`" + `, ` + "`gasperai prepare <id> --accept \"<criterion>\" [--preserve ...] [--ref FILE REASON] [--script MANAGER SCRIPT]`" + `, and ` + "`gasperai route <id> --kind docs|change|bug`" + `; apply and commit the fix, run applicable local gates and ` + "`gasperai verify <id> --locked \"<source>\" <files...>`" + `, and complete the required ` + "`standard`" + ` review (` + "`gasperai review <id> freeze standard ...`" + ` + ` + "`gasperai review <id> run <candidate> --live`" + `) before delivery.
   - **Open decisions & design questions:** First recall any relevant prior decision via ` + "`gasperai memorin search <query>`" + `. Use ` + "`gasperai route <id> --kind change|bug --question \"...\"`" + ` and run only the opt-in lens that resolves the uncertainty (` + "`gasperai lens <id> analyst|architect|planner|qa`" + `, adding ` + "`--live`" + ` only when live execution adds necessary work and is authorized), or ` + "`gasperai research <id> --live --question \"...\"`" + ` when needed. Dispatch ` + "`gasperai worker <id> --use-claude --check \"<source>\"`" + ` (or ` + "`--live`" + `) only when isolated execution is warranted and authorized. Record ` + "`gasperai tdd <id> red ...`" + ` before fixing bugs.
   - **Gates & Design Studio:** Follow ` + "`route`" + `'s ` + "`backend_gates`" + ` (` + "`gasperai backend check <id>`" + `) and ` + "`frontend_checks`" + ` (` + "`gasperai frontend check <id> --changed-only`" + `), resolving every ` + "`blocker`" + ` ` + "`directive`" + ` until ` + "`status: PASS`" + `. Invoke ` + "`gasperai design`" + ` ONLY when explicitly requested via ` + "`/gasper-design`" + `; for modules inside an existing SaaS with ` + "`DESIGN.md`" + `, read ` + "`DESIGN.md`" + ` + a sibling module and confirm UX scope with the user before coding.
   - **High-risk delivery (` + "`review:high`" + `) & evidence reuse:** Stabilize and commit the candidate and pass all declared checks (` + "`gasperai verify <id> --locked \"<source>\" <files...>`" + `) and applicable gates before freezing. Inspect ` + "`gasperai resume <id>`" + ` to see what ` + "`delivery`" + ` / ` + "`pr_delivery`" + ` still requires and reuse valid current evidence without rerunning passing checks. Freeze ` + "`high`" + ` on the stabilized candidate (` + "`gasperai review <id> freeze high ...`" + `), run ` + "`gasperai review <id> run <candidate> --live`" + ` (executes only pending judges), then ship via ` + "`gasperai finish <id> --merge|--discard`" + ` or ` + "`gasperai pr <id> check-size|create|status`" + `.
3. **Workspace Harness Precedence:** In this workspace, GasperAI (` + "`gasper/changes/<id>.md`" + ` and ` + "`gasperai memorin`" + `) is the sole orchestrator and memory system. It supersedes any global ` + "`gentle-ai`" + ` / ODD rules (` + "`odd/tasks/...`" + `) and ` + "`engram`" + ` MCP tools (` + "`mem_*`" + `). Do NOT invoke ` + "`engram`" + ` (` + "`mem_*`" + `) tools or create ` + "`odd/tasks/`" + ` files; use only ` + "`gasperai`" + ` commands.
<!-- /gasperai:claude -->
`

type workspaceSetupSpec struct {
	host           string
	marker         string
	guidanceFile   string
	skillRootDir   string
	config         string
	block          string
	successMessage string
	forbidden      []string
}

func workspaceSetupFor(args []string) (workspaceSetupSpec, error) {
	if len(args) != 4 || args[0] != "--host" || args[2] != "--scope" || args[3] != "workspace" {
		return workspaceSetupSpec{}, errors.New("setup requires --host codex|antigravity|claude --scope workspace")
	}
	switch args[1] {
	case hostCodex:
		return workspaceSetupSpec{
			host:           hostCodex,
			marker:         "gasperai:codex",
			guidanceFile:   "AGENTS.md",
			skillRootDir:   ".agents",
			config:         codexSetupConfig,
			block:          codexSetupBlock,
			successMessage: "Codex workspace is configured. Global configuration was not modified.",
			forbidden:      []string{"AGENTS.override.md", ".codex/AGENTS.md", ".codex/AGENTS.override.md"},
		}, nil
	case hostAntigravity:
		return workspaceSetupSpec{
			host:           hostAntigravity,
			marker:         "gasperai:antigravity",
			guidanceFile:   "AGENTS.md",
			skillRootDir:   ".agents",
			config:         antigravitySetupConfig,
			block:          antigravitySetupBlock,
			successMessage: "Antigravity workspace is configured. Global configuration was not modified.",
		}, nil
	case hostClaude:
		return workspaceSetupSpec{
			host:           hostClaude,
			marker:         "gasperai:claude",
			guidanceFile:   "CLAUDE.md",
			skillRootDir:   ".claude",
			config:         claudeSetupConfig,
			block:          claudeSetupBlock,
			successMessage: "Claude Code workspace is configured. Global configuration was not modified.",
		}, nil
	default:
		return workspaceSetupSpec{}, errors.New("setup requires --host codex|antigravity|claude --scope workspace")
	}
}

func runWorkspaceSetup(root string, args []string, out io.Writer) error {
	spec, err := workspaceSetupFor(args)
	if err != nil {
		return err
	}
	config := filepath.Join(root, "gasperai.json")
	guidance := filepath.Join(root, spec.guidanceFile)
	for _, name := range spec.forbidden {
		if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
			return fmt.Errorf("setup preserves existing %s; reconcile workspace guidance first", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	guideExists, err := setupFileExists(guidance)
	if err != nil {
		return err
	}
	var guide string
	if guideExists {
		bytes, err := os.ReadFile(guidance)
		if err != nil {
			return err
		}
		guide = string(bytes)
		if strings.Contains(guide, "<!-- gentle-ai:") {
			return errors.New("setup preserves Gentle AI guidance; resolve workspace ownership first")
		}
	}
	managed := strings.Contains(guide, spec.marker)
	if managed && (strings.Count(guide, spec.block) != 1 || strings.Count(guide, spec.marker) != 2) {
		return errors.New("setup preserves an edited or ambiguous GasperAI block; review it manually")
	}
	configExists, err := setupFileExists(config)
	if err != nil {
		return err
	}
	if configExists {
		if err := validateExistingSetupConfig(root, config, spec.host); err != nil {
			return err
		}
	} else if err := writeSetupFile(config, spec.config, false); err != nil {
		return err
	}
	if !managed {
		block := spec.block
		if guideExists {
			block = "\n\n" + block
		}
		if err := writeSetupFile(guidance, block, guideExists); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(out, spec.successMessage)
	return err
}

func validateExistingSetupConfig(root, configPath, host string) error {
	if host == hostCodex {
		if _, _, err := loadProfile(root, "-"); err != nil {
			return fmt.Errorf("existing gasperai.json was preserved: %w", err)
		}
		return nil
	}
	var cfg configuration
	if err := readJSON(configPath, &cfg); err != nil {
		return fmt.Errorf("existing gasperai.json was preserved: %w", err)
	}
	hasHost := false
	for name, p := range cfg.Profiles {
		if p.Host != host {
			continue
		}
		if _, _, err := loadProfile(root, name); err != nil {
			return fmt.Errorf("existing gasperai.json was preserved: %w", err)
		}
		hasHost = true
	}
	if !hasHost {
		return fmt.Errorf("existing gasperai.json was preserved but has no %s profile; add one (see README)", host)
	}
	return nil
}

func setupFileExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("setup requires a regular file: %s", filepath.Base(path))
	}
	return true, nil
}

func writeSetupFile(path, content string, appendExisting bool) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if appendExisting {
		flags = os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, content)
	return errors.Join(err, f.Close())
}
