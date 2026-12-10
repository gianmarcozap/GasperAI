package workflow

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const preparationFile = "preparation.json"

type changeReference struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type preparation struct {
	Objective  string            `json:"objective"`
	Criteria   []string          `json:"acceptance_criteria"`
	Preserve   []string          `json:"preserve"`
	References []changeReference `json:"references"`
	Repository repositoryContext `json:"repository"`
}

func readPreparation(dir string) (*preparation, error) {
	var result preparation
	err := readJSON(filepath.Join(dir, preparationFile), &result)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return &result, err
}

func runPrepare(root, dir string, args []string, out io.Writer) error {
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	id := filepath.Base(dir)
	existing, err := readGuide(root, id)
	if err != nil {
		return err
	}
	if existing != nil {
		task.Objective, task.NextStep = existing.Preparation.Objective, existing.NextStep
	}
	result := preparation{
		Objective: task.Objective, Criteria: []string{}, Preserve: []string{}, References: []changeReference{},
	}
	type scriptRequest struct{ manager, script string }
	var scripts []scriptRequest
	seenScripts := map[string]bool{}
	for len(args) > 0 {
		switch args[0] {
		case "--accept", "--preserve":
			if len(args) < 2 || !prepareValue(args[1]) {
				return fmt.Errorf("%s requires a non-empty value", args[0])
			}
			if args[0] == "--accept" {
				result.Criteria = append(result.Criteria, args[1])
			} else {
				result.Preserve = append(result.Preserve, args[1])
			}
			args = args[2:]
		case "--ref":
			if len(args) < 3 || !prepareValue(args[1]) || !prepareValue(args[2]) {
				return errors.New("--ref requires a workspace file and a reason")
			}
			path, err := referencePath(root, args[1])
			if err != nil {
				return err
			}
			result.References = append(result.References, changeReference{Path: path, Reason: args[2]})
			args = args[3:]
		case "--script":
			if len(args) < 3 || !prepareValue(args[1]) || !prepareValue(args[2]) {
				return errors.New("--script requires a package manager and a script name")
			}
			if seenScripts[args[2]] {
				return fmt.Errorf("script %q already registered", args[2])
			}
			seenScripts[args[2]] = true
			scripts = append(scripts, scriptRequest{manager: args[1], script: args[2]})
			args = args[3:]
		default:
			return fmt.Errorf("unknown prepare option %q", args[0])
		}
	}
	if len(result.Criteria) == 0 {
		return errors.New("prepare requires at least one --accept criterion")
	}
	repo, err := discoverRepository(root)
	if err != nil {
		return err
	}
	for _, req := range scripts {
		check, err := registerPackageScript(root, req.manager, req.script)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(repo.Checks, func(c declaredCheck) bool { return c.Source == check.Source })
		if idx >= 0 {
			if !slices.Equal(repo.Checks[idx].Argv, check.Argv) {
				return fmt.Errorf("script %q conflicts with discovered check", req.script)
			}
			continue
		}
		repo.Checks = append(repo.Checks, check)
	}
	result.Repository = repo
	if err := writeGuide(root, id, existing, result, task.NextStep, managedGuideSections); err != nil {
		return err
	}
	return encodeJSON(out, result)
}

func prepareValue(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && !strings.HasPrefix(value, "--")
}

func referencePath(root, name string) (string, error) {
	if filepath.IsLocal(name) {
		path := filepath.Join(root, name)
		regular, err := regularFile(path)
		if err != nil {
			return "", err
		}
		if regular {
			canonicalRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				return "", err
			}
			canonicalPath, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			if rel, err := filepath.Rel(canonicalRoot, canonicalPath); err == nil && filepath.IsLocal(rel) {
				return filepath.ToSlash(filepath.Clean(name)), nil
			}
		}
	}
	return "", fmt.Errorf("reference must be an existing regular workspace file: %q", name)
}
