package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type stackSignal struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type declaredCheck struct {
	Name   string   `json:"name"`
	Source string   `json:"source"`
	Argv   []string `json:"argv"`
}

type repositoryContext struct {
	Stack    []stackSignal   `json:"stack"`
	Guidance []string        `json:"guidance"`
	Checks   []declaredCheck `json:"checks"`
}

var checkNames = []string{"lint", "typecheck", "test", "build", "check", "e2e"}
var packageManagers = []string{"npm", "pnpm", "yarn", "bun"}
var packageScriptName = regexp.MustCompile(`^[a-z0-9][a-z0-9:_-]{0,63}$`)
var makeTarget = regexp.MustCompile(`^([a-z]+)[ \t]*:(.*)$`)

func discoverRepository(root string) (repositoryContext, error) {
	result := repositoryContext{Stack: []stackSignal{}, Guidance: []string{}, Checks: []declaredCheck{}}
	for _, signal := range []stackSignal{{"go", "go.mod"}, {"javascript", "package.json"}, {"python", "pyproject.toml"}, {"rust", "Cargo.toml"}} {
		regular, err := regularFile(filepath.Join(root, signal.Source))
		if err != nil {
			return result, err
		}
		if !regular {
			continue
		}
		result.Stack = append(result.Stack, signal)
		if signal.Source == "package.json" {
			checks, err := packageChecks(root)
			if err != nil {
				return result, err
			}
			result.Checks = append(result.Checks, checks...)
		}
	}
	for _, guide := range []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md", "README.md", "CONTRIBUTING.md"} {
		regular, err := regularFile(filepath.Join(root, guide))
		if err != nil {
			return result, err
		}
		if regular {
			result.Guidance = append(result.Guidance, guide)
		}
	}
	for _, filename := range []string{"GNUmakefile", "Makefile"} {
		regular, err := regularFile(filepath.Join(root, filename))
		if err != nil {
			return result, err
		}
		if regular {
			checks, err := makeChecks(root, filename)
			if err != nil {
				return result, err
			}
			result.Checks = append(result.Checks, checks...)
			break
		}
	}
	return result, nil
}

func packageChecks(root string) ([]declaredCheck, error) {
	var manifest struct {
		PackageManager string            `json:"packageManager"`
		Scripts        map[string]string `json:"scripts"`
	}
	if err := readJSON(filepath.Join(root, "package.json"), &manifest); err != nil {
		return nil, err
	}
	manager, _, _ := strings.Cut(manifest.PackageManager, "@")
	if !slices.Contains(packageManagers, manager) {
		return nil, nil
	}
	var checks []declaredCheck
	for _, name := range checkNames {
		if strings.TrimSpace(manifest.Scripts[name]) != "" {
			checks = append(checks, declaredCheck{Name: name, Source: "package.json#scripts." + name, Argv: []string{manager, "run", name}})
		}
	}
	return checks, nil
}

func registerPackageScript(root, manager, script string) (declaredCheck, error) {
	if manager == "go" {
		if script != "test" && script != "vet" {
			return declaredCheck{}, errors.New("--script go supports only test or vet")
		}
		regular, err := regularFile(filepath.Join(root, "go.mod"))
		if err != nil {
			return declaredCheck{}, err
		}
		if !regular {
			return declaredCheck{}, errors.New("--script go requires a regular go.mod in the workspace root")
		}
		return declaredCheck{Name: script, Source: "go.mod#go." + script, Argv: []string{"go", script, "./..."}}, nil
	}
	if !slices.Contains(packageManagers, manager) || !packageScriptName.MatchString(script) {
		return declaredCheck{}, errors.New("--script requires a supported package manager (npm, pnpm, yarn, bun) and a valid script name")
	}
	regular, err := regularFile(filepath.Join(root, "package.json"))
	if err != nil {
		return declaredCheck{}, err
	}
	if !regular {
		return declaredCheck{}, errors.New("--script requires a regular package.json in the workspace root")
	}
	var manifest struct {
		PackageManager string            `json:"packageManager"`
		Scripts        map[string]string `json:"scripts"`
	}
	if err := readJSON(filepath.Join(root, "package.json"), &manifest); err != nil {
		return declaredCheck{}, err
	}
	if strings.TrimSpace(manifest.PackageManager) != "" {
		declared, _, _ := strings.Cut(manifest.PackageManager, "@")
		if declared != manager {
			return declaredCheck{}, fmt.Errorf("package.json declares packageManager %q, not %q", declared, manager)
		}
	}
	if strings.TrimSpace(manifest.Scripts[script]) == "" {
		return declaredCheck{}, fmt.Errorf("package.json does not declare script %q", script)
	}
	return declaredCheck{Name: script, Source: "package.json#scripts." + script, Argv: []string{manager, "run", script}}, nil
}

func validPackageCheck(root string, selected declaredCheck) (bool, error) {
	current, err := packageChecks(root)
	if err != nil {
		return false, err
	}
	for _, check := range current {
		if check.Source == selected.Source && slices.Equal(check.Argv, selected.Argv) {
			return true, nil
		}
	}
	if !strings.HasPrefix(selected.Source, "package.json#scripts.") {
		return false, nil
	}
	script := strings.TrimPrefix(selected.Source, "package.json#scripts.")
	if len(selected.Argv) != 3 || selected.Argv[1] != "run" || selected.Argv[2] != script {
		return false, nil
	}
	got, err := registerPackageScript(root, selected.Argv[0], script)
	if err != nil {
		return false, nil
	}
	return got.Source == selected.Source && slices.Equal(got.Argv, selected.Argv), nil
}

func validGoCheck(root string, selected declaredCheck) (bool, error) {
	if !strings.HasPrefix(selected.Source, "go.mod#go.") {
		return false, nil
	}
	script := strings.TrimPrefix(selected.Source, "go.mod#go.")
	got, err := registerPackageScript(root, "go", script)
	if err != nil {
		return false, nil
	}
	return got.Source == selected.Source && slices.Equal(got.Argv, selected.Argv), nil
}

func makeChecks(root, filename string) ([]declaredCheck, error) {
	raw, err := os.ReadFile(filepath.Join(root, filename))
	if err != nil {
		return nil, err
	}
	targets := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := makeTarget.FindStringSubmatch(line)
		if len(parts) == 3 && !strings.HasPrefix(strings.TrimLeft(parts[2], " \t:"), "=") {
			targets[parts[1]] = true
		}
	}
	var checks []declaredCheck
	for _, name := range checkNames {
		if targets[name] {
			checks = append(checks, declaredCheck{Name: name, Source: filename + ":" + name, Argv: []string{"make", "-f", filename, name}})
		}
	}
	return checks, nil
}

func regularFile(name string) (bool, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}
