package frontend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/gianmarcozap/GasperAI/internal/state"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

const frontendUsage = `Usage:
  gasperai frontend check [TASK_ID] [--dir PATH] [--base REF] [--changed-only] [--skip-typecheck] [--skip-build]
`

// RunCLI handles `gasperai frontend <subcommand> ...`.
func RunCLI(root string, args []string, stdout io.Writer) (int, error) {
	return RunCLIWithBase(root, "", args, stdout)
}

func RunCLIWithBase(root, base string, args []string, stdout io.Writer) (int, error) {
	return RunCLIAtCommit(root, base, "", args, stdout)
}

// RunCLIAtCommit executes frontend checks, pinning frontend directory discovery,
// DESIGN.md presence, --changed-only paths, and static audit reads to commit
// when commit is non-empty, while tsc and build continue running on the clean
// task worktree.
func RunCLIAtCommit(root, base, commit string, args []string, stdout io.Writer) (int, error) {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		fmt.Fprint(stdout, frontendUsage)
		return 0, nil
	}
	if args[0] != "check" {
		return 2, fmt.Errorf("unknown frontend subcommand %q\n%s", args[0], frontendUsage)
	}
	return runCheck(root, base, commit, args[1:], stdout)
}

func runCheck(root, base, commit string, args []string, stdout io.Writer) (int, error) {
	var taskID, dirOverride string
	changedOnly := false
	skipTypecheck := false
	skipBuild := false

	for i := 0; i < len(args); {
		switch args[i] {
		case "--dir":
			if i+1 >= len(args) {
				return 2, errors.New("--dir requires a path")
			}
			dirOverride = args[i+1]
			i += 2
		case "--base":
			if i+1 >= len(args) {
				return 2, errors.New("--base requires a Git ref")
			}
			base = args[i+1]
			i += 2
		case "--changed-only":
			changedOnly = true
			i++
		case "--skip-typecheck":
			skipTypecheck = true
			i++
		case "--skip-build":
			skipBuild = true
			i++
		default:
			if taskID == "" && args[i] != "" && args[i][0] != '-' {
				taskID = args[i]
				i++
				continue
			}
			return 2, fmt.Errorf("unknown frontend check argument %q\n%s", args[i], frontendUsage)
		}
	}

	relDir, feDir, err := DetectFrontendDirAtCommit(root, commit, dirOverride)
	if err != nil {
		return 1, err
	}
	if taskID != "" {
		if !filepath.IsLocal(filepath.FromSlash(relDir)) {
			return 1, errors.New("task frontend checks must run inside the task checkout")
		}
		if commit == "" {
			checkout, err := state.CanonicalLocation(root)
			if err != nil {
				return 1, err
			}
			resolved, err := state.CanonicalLocation(feDir)
			if err != nil {
				return 1, err
			}
			relative, err := filepath.Rel(checkout, resolved)
			if err != nil || !filepath.IsLocal(relative) {
				return 1, errors.New("task frontend checks must resolve inside the task checkout")
			}
		}
	}

	hasDesign, err := HasDesignMDAtCommit(root, commit)
	if err != nil {
		return 1, err
	}
	headRef := "HEAD"
	if commit != "" {
		headRef = commit
	}
	baseCommit, err := worktree.MergeBase(root, headRef, base)
	if err != nil {
		return 1, err
	}
	var changedFiles map[string]bool
	if changedOnly {
		if commit != "" {
			changedFiles, err = worktree.ChangedFilesBetween(root, baseCommit, commit)
		} else {
			changedFiles, err = worktree.ChangedFiles(root, baseCommit)
		}
		if err != nil {
			return 1, err
		}
	}

	report := Report{
		TaskID:      taskID,
		BaseCommit:  baseCommit,
		FrontendDir: relDir,
		HasDesignMD: hasDesign,
		CheckSource: map[string]string{},
	}

	passed := 0
	if !skipTypecheck {
		f, ran := RunTypecheck(root, feDir, taskID)
		if ran {
			report.ChecksRun = append(report.ChecksRun, "tsc")
			report.CheckSource["tsc"] = SourceWorktree
			if f != nil {
				report.Findings = append(report.Findings, *f)
			} else {
				passed++
			}
		}
	}
	if !skipBuild {
		f, ran := RunBuild(root, feDir, taskID)
		if ran {
			report.ChecksRun = append(report.ChecksRun, "build")
			report.CheckSource["build"] = SourceWorktree
			if f != nil {
				report.Findings = append(report.Findings, *f)
			} else {
				passed++
			}
		}
	}

	staticFindings, scanned, err := RunStaticAuditAtCommit(root, feDir, relDir, commit, taskID, hasDesign, changedFiles)
	if err != nil {
		report.Findings = append(report.Findings, Finding{
			ID: "FE005_STATIC_AUDIT_FAILED", Gate: "static", Severity: SeverityBlocker,
			Evidence: err.Error(), Directive: "Resolve the audit error and rerun the check.",
			ReverifyCmd: buildReverifyCmd(taskID, feDir, root),
		})
	} else if scanned > 0 {
		report.ChecksRun = append(report.ChecksRun, "static")
		if commit != "" {
			report.CheckSource["static"] = SourceCommit
		} else {
			report.CheckSource["static"] = SourceWorktree
		}
		passed++
	} else {
		report.CheckSource["static"] = SourceSkipped
	}
	report.Findings = append(report.Findings, staticFindings...)

	report.Summary.Passed = passed
	report.Finalize()

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		return 1, err
	}
	if report.Status == "FAIL" {
		return 1, nil
	}
	return 0, nil
}
