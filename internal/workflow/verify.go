package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

func runVerify(root, dir string, args []string, stdout, stderr io.Writer) (int, error) {
	work, err := readWork(dir)
	if err != nil {
		return 1, err
	}
	if work != nil && work.Isolation != "" {
		if err := requireWorkerLayout(root, dir); err != nil {
			return 1, err
		}
	}
	return runVerifyUsing(root, dir, args, stdout, stderr, liveCheckCommand)
}

type sandboxCheckCommand func(context.Context, string, string, []string) (*exec.Cmd, error)

func parseVerifyOptions(args []string) (locked, fresh bool, envNames, rest []string, err error) {
	for len(args) > 0 {
		switch args[0] {
		case "--locked":
			if fresh {
				return false, false, nil, nil, errors.New("verify accepts at most one of --fresh or --locked")
			}
			locked, fresh = true, true
			args = args[1:]
		case "--fresh":
			if fresh {
				return false, false, nil, nil, errors.New("verify accepts at most one of --fresh or --locked")
			}
			fresh = true
			args = args[1:]
		case "--env":
			if len(args) < 2 || !prepareValue(args[1]) {
				return false, false, nil, nil, errors.New("verify requires a variable name after --env")
			}
			envNames = append(envNames, args[1])
			args = args[2:]
		default:
			return locked, fresh, envNames, args, nil
		}
	}
	return locked, fresh, envNames, args, nil
}

func runVerifyUsing(root, dir string, args []string, stdout, stderr io.Writer, sandbox sandboxCheckCommand) (int, error) {
	locked, fresh, envNames, args, err := parseVerifyOptions(args)
	if err != nil {
		return 1, err
	}
	env, err := snapshotEnv(envNames)
	if err != nil {
		return 1, err
	}
	if len(args) < 2 {
		return 1, errors.New("verify requires a declared check source followed by at least one input file")
	}
	source := args[0]
	selector := []string{"--check", source}
	work, err := readWork(dir)
	if err != nil {
		return 1, err
	}
	var selected []declaredCheck
	if work != nil {
		if work.Status != "completed" || work.Assignment == nil {
			return 1, errors.New("verify requires a completed worker attempt when one exists")
		}
		selected, err = selectHandoffChecks(work.Assignment.Checks, selector)
	} else {
		var handoff workerHandoff
		handoff, err = buildHandoff(root, dir, selector)
		selected = handoff.Checks
	}
	if err != nil {
		return 1, err
	}
	check := selected[0]
	declaration, err := verifyDeclaration(root, check)
	if err != nil {
		return 1, err
	}
	files := append(append([]string(nil), args[1:]...), declaration)
	if err := preflightVerifyInputs(root, files); err != nil {
		return 1, err
	}
	protection := ""
	if locked {
		release, err := lockInputs(root, files)
		if err != nil {
			return 1, err
		}
		defer release()
		if _, err := verifyDeclaration(root, check); err != nil {
			return 1, err
		}
		protection = lockedInputProtection()
	}
	inputs, err := snapshotInputs(root, files)
	if err != nil {
		return 1, err
	}
	if work != nil && work.Isolation != "" {
		digest, ok := work.Declarations[declaration]
		if !ok || inputs[filepath.Clean(declaration)] != digest {
			return 1, fmt.Errorf("check declaration %q changed since worker dispatch; refusing to verify", declaration)
		}
	}
	prior, err := readCheckEvidence(dir)
	if err != nil {
		return 1, err
	}
	isolation := ""
	if work != nil {
		isolation = work.Isolation
	}
	candidate, err := worktree.CleanCommit(root)
	if err != nil {
		return 1, err
	}
	prior = slices.DeleteFunc(prior, func(result checkResult) bool {
		return result.Isolation != isolation || result.Candidate != candidate
	})
	if isolation != "" && isolation != liveCodexIsolation && isolation != liveAntigravityIsolation && isolation != liveClaudeIsolation {
		return 1, errors.New("unknown worker isolation; refusing to verify")
	}
	if !fresh && latestDeclaredAttemptAllowsReuse(prior, source, candidate) && hasReusablePass(prior, check.Argv, inputs, env) {
		_, err := fmt.Fprintf(stdout, "Reused passing check %s (declared inputs match).\n", source)
		return 0, err
	}
	result := checkResult{
		Source: source, Candidate: candidate, Argv: check.Argv, Inputs: inputs,
		Env: env, Isolation: isolation, InputProtection: protection,
	}
	if isolation == liveCodexIsolation {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		start := time.Now()
		cmd, err := sandbox(ctx, root, dir, check.Argv)
		if err != nil {
			result.StartedAt = start.UTC()
			result.DurationMS = time.Since(start).Milliseconds()
			result.Error = "isolated check could not start"
			result.InputsStable = inputsMatch(root, inputs) && envMatches(env)
			if recordErr := recordUnavailableCheck(dir, result); recordErr != nil {
				return 1, errors.Join(err, fmt.Errorf("record check evidence: %w", recordErr))
			}
			return 1, err
		}
		return executeProtectedCheck(root, dir, result, cmd, stdout, stderr)
	}
	return executeProtectedCheck(root, dir, result, exec.Command(check.Argv[0], check.Argv[1:]...), stdout, stderr)
}

func preflightVerifyInputs(root string, names []string) error {
	var missing []string
	for _, name := range names {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("input must be a relative workspace file: %q", name)
		}
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				missing = append(missing, name)
				continue
			}
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("input must be a regular file: %q", name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing verify inputs: %s", strings.Join(missing, ", "))
	}
	return nil
}

func recordUnavailableCheck(dir string, result checkResult) error {
	checks := filepath.Join(dir, "checks")
	if err := os.MkdirAll(checks, 0o700); err != nil {
		return err
	}
	return writeJSON(checks, "", result)
}

func liveCheckCommand(ctx context.Context, root, dir string, argv []string) (*exec.Cmd, error) {
	if runtime.GOOS != "windows" {
		if len(argv) == 0 {
			return nil, errors.New("missing isolated check executable")
		}
		return exec.CommandContext(ctx, argv[0], argv[1:]...), nil
	}
	if err := requireNativeWorkerLayout(root, dir); err != nil {
		return nil, err
	}
	exe, err := nativeCodex(ctx, root)
	if err != nil {
		return nil, err
	}
	program, err := windowsCheckProgram(root, argv)
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, exe, codexSandboxCheckArgs(root, program)...), nil
}

func verifyDeclaration(root string, selected declaredCheck) (string, error) {
	end := strings.IndexAny(selected.Source, ":#")
	if end < 1 {
		return "", errors.New("declared check has no source file")
	}
	name := selected.Source[:end]
	changed := fmt.Errorf("check declaration changed or is no longer present: %s; run prepare again", selected.Source)
	switch name {
	case "package.json", "Makefile", "GNUmakefile", "go.mod":
	default:
		return "", changed
	}
	regular, err := regularFile(filepath.Join(root, name))
	if err != nil {
		return "", err
	}
	if !regular {
		return "", changed
	}
	if name == "go.mod" {
		ok, err := validGoCheck(root, selected)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", changed
		}
		return name, nil
	}
	if name == "package.json" {
		ok, err := validPackageCheck(root, selected)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", changed
		}
		return name, nil
	}
	current, err := makeChecks(root, name)
	if err != nil {
		return "", err
	}
	for _, check := range current {
		if check.Source == selected.Source && slices.Equal(check.Argv, selected.Argv) {
			return name, nil
		}
	}
	return "", changed
}

func latestDeclaredAttemptAllowsReuse(prior []checkResult, source, candidate string) bool {
	if source == "" || candidate == "" {
		return true
	}
	var latest *checkResult
	for i := range prior {
		entry := &prior[i]
		if entry.Source != source || entry.Candidate != candidate {
			continue
		}
		if latest == nil || takesCheckPrecedence(entry, latest) {
			latest = entry
		}
	}
	return latest == nil || isPassingCheck(latest)
}

func hasReusablePass(prior []checkResult, argv []string, inputs, env map[string]string) bool {
	var latest *checkResult
	for i := range prior {
		previous := &prior[i]
		if !slices.Equal(previous.Argv, argv) || !maps.Equal(previous.Inputs, inputs) || !maps.Equal(previous.Env, env) {
			continue
		}
		if latest == nil || takesCheckPrecedence(previous, latest) {
			latest = previous
		}
	}
	return latest != nil && isPassingCheck(latest) && envMatches(latest.Env)
}

func takesCheckPrecedence(candidate, previous *checkResult) bool {
	return candidate.StartedAt.After(previous.StartedAt) ||
		(candidate.StartedAt.Equal(previous.StartedAt) && !isPassingCheck(candidate))
}

func isPassingCheck(result *checkResult) bool {
	return result.InputsStable && result.ExitCode != nil && *result.ExitCode == 0
}
