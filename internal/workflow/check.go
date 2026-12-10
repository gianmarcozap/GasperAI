package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type checkResult struct {
	Source          string            `json:"source,omitempty"`
	Candidate       string            `json:"candidate,omitempty"`
	InputProtection string            `json:"input_protection,omitempty"`
	Isolation       string            `json:"isolation,omitempty"`
	Argv            []string          `json:"argv"`
	Inputs          map[string]string `json:"inputs"`
	Env             map[string]string `json:"env,omitempty"`
	StartedAt       time.Time         `json:"started_at"`
	DurationMS      int64             `json:"duration_ms"`
	ExitCode        *int              `json:"exit_code"`
	Error           string            `json:"error,omitempty"`
	InputsStable    bool              `json:"inputs_stable"`
	Applicability   string            `json:"applicability,omitempty"`
}

const (
	windowsReadLock = "windows_read_lock"
	posixReadLock   = "posix_read_lock"
)

func lockedInputProtection() string {
	if runtime.GOOS == "windows" {
		return windowsReadLock
	}
	return posixReadLock
}

var envVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func runCheckMode(root, dir string, args []string, stdout, stderr io.Writer, locked bool) (int, error) {
	end := slices.Index(args, "--")
	if end < 1 || end == len(args)-1 {
		return 1, errors.New("check requires INPUT followed by -- and an executable")
	}
	var inputNames, envNames []string
	for i := 0; i < end; i++ {
		if args[i] == "--env" {
			if i+1 >= end || args[i+1] == "" {
				return 1, errors.New("check requires a variable name after --env")
			}
			envNames = append(envNames, args[i+1])
			i++
			continue
		}
		inputNames = append(inputNames, args[i])
	}
	if len(inputNames) < 1 {
		return 1, errors.New("check requires INPUT followed by -- and an executable")
	}
	env, err := snapshotEnv(envNames)
	if err != nil {
		return 1, err
	}
	var record taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &record); err != nil {
		return 1, err
	}
	protection := ""
	if locked {
		release, err := lockInputs(root, inputNames)
		if err != nil {
			return 1, err
		}
		defer release()
		protection = lockedInputProtection()
	}
	inputs, err := snapshotInputs(root, inputNames)
	if err != nil {
		return 1, err
	}
	argv := args[end+1:]
	result := checkResult{Argv: argv, Inputs: inputs, Env: env, InputProtection: protection}
	return executeProtectedCheck(root, dir, result, exec.Command(argv[0], argv[1:]...), stdout, stderr)
}

func executeProtectedCheck(root, dir string, result checkResult, cmd *exec.Cmd, stdout, stderr io.Writer) (int, error) {
	checks := filepath.Join(dir, "checks")
	if err := os.MkdirAll(checks, 0o700); err != nil {
		return 1, err
	}

	cmd.Dir, cmd.Stdout, cmd.Stderr = root, stdout, stderr
	start := time.Now()
	runErr := cmd.Run()
	result.StartedAt = start.UTC()
	result.DurationMS = time.Since(start).Milliseconds()
	result.InputsStable = inputsMatch(root, result.Inputs) && envMatches(result.Env)
	var candidateErr error
	if result.Candidate != "" {
		after, err := worktree.CleanCommit(root)
		if err != nil {
			candidateErr = err
		} else if after != result.Candidate {
			candidateErr = errors.New("the task checkout changed during verification; rerun on the committed candidate")
		}
		if candidateErr != nil {
			result.InputsStable = false
			result.Error = candidateErr.Error()
		}
	}
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		result.ExitCode = &code
	}
	if runErr != nil && result.ExitCode == nil {
		result.Error = runErr.Error()
	}
	if err := writeJSON(checks, "", result); err != nil {
		return 1, fmt.Errorf("record check evidence: %w", err)
	}
	if result.ExitCode == nil {
		return 1, runErr
	}
	if candidateErr != nil {
		return 1, candidateErr
	}
	if *result.ExitCode < 0 {
		return 1, runErr
	}
	return *result.ExitCode, nil
}

func snapshotInputs(root string, names []string) (map[string]string, error) {
	result := make(map[string]string, len(names))
	for _, name := range names {
		digest, err := inputDigest(root, name)
		if err != nil {
			return nil, err
		}
		result[filepath.Clean(name)] = digest
	}
	return result, nil
}

func inputDigest(root, name string) (string, error) {
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("input must be a relative workspace file: %q", name)
	}
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("input must be a regular file: %q", name)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func inputsMatch(root string, inputs map[string]string) bool {
	for name, expected := range inputs {
		actual, err := inputDigest(root, name)
		if err != nil || expected != actual {
			return false
		}
	}
	return len(inputs) > 0
}

func snapshotEnv(names []string) (map[string]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	result := make(map[string]string, len(names))
	for _, name := range names {
		if !envVarName.MatchString(name) {
			return nil, fmt.Errorf("invalid environment variable name %q", name)
		}
		if _, exists := result[name]; exists {
			return nil, fmt.Errorf("environment variable %q already selected", name)
		}
		result[name] = envDigest(name)
	}
	return result, nil
}

func envDigest(name string) string {
	val, ok := os.LookupEnv(name)
	if !ok {
		return "unset"
	}
	sum := sha256.Sum256([]byte(val))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func envMatches(env map[string]string) bool {
	for name, expected := range env {
		if envDigest(name) != expected {
			return false
		}
	}
	return true
}
