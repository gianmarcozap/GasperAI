package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/gianmarcozap/GasperAI/internal/design"
	"github.com/gianmarcozap/GasperAI/internal/doctor"
	"github.com/gianmarcozap/GasperAI/internal/tui"
	"github.com/gianmarcozap/GasperAI/internal/version"
	"github.com/gianmarcozap/GasperAI/internal/workflow"
)

const usage = `Usage:
  gasperai [tui]
  gasperai version
  gasperai design init-sandbox|start|approve [...]
  gasperai backend init|check [...]
  gasperai frontend check [...]
  gasperai setup --host codex|antigravity|claude --scope workspace
  gasperai sync
  gasperai doctor [--probe] [--all-hosts] [--task ID]
  gasperai profile list [--host HOST] [--all]
  gasperai profile use PROFILE [--global]
  gasperai profile policy PROFILE balanced|delegate_only
  gasperai profile controlled PROFILE on|off
  gasperai profile save PROFILE
  gasperai profile delete PROFILE
  gasperai profile import [FILE] [--force]
  gasperai tasks
  gasperai init new|legacy
  gasperai start ID PROFILE OBJECTIVE NEXT_STEP [--worktree]
  gasperai finish ID --merge|--discard
  gasperai pr ID create [--base BRANCH] [--draft] [--allow-unverified]
  gasperai pr ID status [--watch]
  gasperai pr ID check-size [--base BRANCH]
  gasperai switch-profile ID PROFILE
  gasperai checkpoint ID NEXT_STEP
  gasperai resume ID
  gasperai memorin save TOPIC TITLE NOTE [--vector FILE] [--shared]
  gasperai memorin search QUERY [--vector FILE --min-score SCORE]
  gasperai memorin recent [--limit N]
  gasperai memorin checkpoint TASK_ID SUMMARY [--next NEXT] [--decisions TEXT] [--blockers TEXT] [--files FILE1,FILE2]
  gasperai memorin export [--file FILE]
  gasperai memorin import [--file FILE]
  gasperai check ID [--env NAME ...] INPUT [INPUT ...] -- EXECUTABLE [ARG ...]
  gasperai check-locked ID [--env NAME ...] INPUT [INPUT ...] -- EXECUTABLE [ARG ...]
  gasperai simulate ID [--research] [--review standard|high] [--all-roles] [--fail-worker] [--live|--use-antigravity|--use-codex|--use-claude]
  gasperai probe ID --live|--use-codex|--use-chatgpt
  gasperai prepare ID --accept CRITERION [--accept CRITERION ...]
      [--preserve BEHAVIOR ...] [--ref FILE REASON ...] [--script MANAGER SCRIPT ...]
  gasperai handoff ID [--check SOURCE ...] [--catalog FILE] [--memory-topic TOPIC]
  gasperai route ID --kind docs|change|bug [--question QUESTION]
  gasperai lens ID analyst|architect|planner|qa [--live|--use-antigravity|--use-codex|--use-claude]
  gasperai research ID --live|--use-antigravity|--use-codex|--use-claude --question QUESTION
  gasperai tdd ID red SOURCE OBSERVED_REASON INPUT [INPUT ...]
  gasperai tdd ID status
  gasperai review ID freeze standard|high FILE [FILE ...]
  gasperai review ID submit CANDIDATE REVIEWER approve|reject EVIDENCE
  gasperai review ID run CANDIDATE --live|--use-antigravity|--use-codex|--use-claude
  gasperai review ID status CANDIDATE
  gasperai review ID abandon CANDIDATE --reason REASON
  gasperai verify ID [--fresh|--locked] [--env NAME ...] SOURCE INPUT [INPUT ...]
  gasperai worker-preflight ID
  gasperai worker ID --live|--use-antigravity|--use-codex|--use-chatgpt|--use-claude --check SOURCE [--check SOURCE ...] [--memory-topic TOPIC]

Use "-" as PROFILE to select the repository default.
"resume" marks the latest attempt and whether its evidence is reusable for the same command, inputs and isolation.
"memory" is a compatibility alias for "memorin".
`

func Main() int {
	root, err := os.Getwd()
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		return 1
	}
	return Run(root, os.Args[1:], os.Stdout, os.Stderr)
}

var launchTUI = tui.Launch

func Run(root string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version" || args[0] == "-v") {
		fmt.Fprintf(stdout, "gasperai %s\n", version.Version)
		return 0
	}
	if len(args) == 0 || args[0] == "tui" {
		if len(args) > 1 {
			fmt.Fprintln(stderr, "Usage: gasperai [tui]")
			return 2
		}
		if err := launchTUI(root, stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return 0
	}
	if args[0] == "doctor" {
		code, err := doctor.RunCLI(root, args[1:], stdout)
		if err != nil {
			if code == 2 {
				fmt.Fprintln(stderr, err)
				return 2
			}
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return code
	}
	if args[0] == "design" {
		code, err := design.RunCLI(root, args[1:], stdout)
		if err != nil {
			if code == 2 {
				fmt.Fprintln(stderr, err)
				return 2
			}
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return code
	}
	if args[0] == "backend" || args[0] == "frontend" {
		code, err := workflow.RunGate(root, args[0], args[1:], stdout)
		if err != nil {
			if code == 2 {
				fmt.Fprintln(stderr, err)
				return 2
			}
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return code
	}
	return workflow.Run(root, args, stdout, stderr)
}
