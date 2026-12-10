package workflow

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/assets"
)

const projectBriefName = "GASPER_PROJECT.md"

var projectBriefTemplate = assets.ProjectBriefTemplate

func initProject(root, mode string, out io.Writer) error {
	path := filepath.Join(root, projectBriefName)
	if _, err := os.Lstat(path); err == nil {
		return projectBriefExists()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	brief := projectBriefTemplate
	if mode == "legacy" {
		evidence, err := inspectLegacy(root)
		if err != nil {
			return err
		}
		brief += evidence
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return projectBriefExists()
	}
	if err != nil {
		return err
	}
	_, writeErr := io.WriteString(f, brief)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return fmt.Errorf("write %s: %w", projectBriefName, err)
	}
	_, err = fmt.Fprintf(out, "Created %s (%s).\n", projectBriefName, mode)
	return err
}

func projectBriefExists() error {
	return fmt.Errorf("%s already exists; edit it in place", projectBriefName)
}

func inspectLegacy(root string) (string, error) {
	repo, err := discoverRepository(root)
	if err != nil {
		return "", err
	}
	conventions := slices.Clone(repo.Guidance)
	for _, name := range []string{".editorconfig", ".prettierrc", "eslint.config.js", "eslint.config.mjs", "ruff.toml", "rustfmt.toml", "golangci.yml", ".golangci.yml"} {
		found, err := regularFile(filepath.Join(root, name))
		if err != nil {
			return "", err
		}
		if found {
			conventions = append(conventions, name)
		}
	}
	tests, truncated, err := sampleProjectTests(root)
	if err != nil {
		return "", err
	}
	var stack, checks []string
	for _, signal := range repo.Stack {
		stack = append(stack, signal.Name+" ("+signal.Source+")")
	}
	for _, check := range repo.Checks {
		checks = append(checks, check.Source)
	}
	var report strings.Builder
	report.WriteString("\n## Legacy evidence\n\nThese are unverified signals, not confirmed conventions or test results.\n")
	for _, group := range []struct {
		title string
		items []string
	}{{"Stack markers", stack}, {"Guidance and configuration files", conventions}, {"Declared checks (not run)", checks}, {"Sample test paths", tests}} {
		fmt.Fprintf(&report, "\n### %s\n\n", group.title)
		if len(group.items) == 0 {
			report.WriteString("None detected within the supported scope.\n")
		}
		for _, item := range group.items {
			fmt.Fprintf(&report, "    %q\n", item)
		}
	}
	if truncated {
		report.WriteString("\nThe search reached its entry or example limit; the sample is incomplete.\n")
	}
	return report.String(), nil
}

func sampleProjectTests(root string) ([]string, bool, error) {
	const maxDepth, maxExamples = 2, 12
	remaining := 512
	var paths []string
	var truncated bool
	var visit func(string, int) error
	visit = func(rel string, depth int) error {
		if remaining == 0 || len(paths) == maxExamples {
			truncated = true
			return nil
		}
		dir, err := os.Open(filepath.Join(root, rel))
		if err != nil {
			return err
		}
		entries, err := dir.ReadDir(remaining + 1)
		closeErr := dir.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if len(entries) > remaining {
			entries, truncated = entries[:remaining], true
		}
		remaining -= len(entries)
		slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			path := filepath.Join(rel, name)
			if entry.IsDir() && depth < maxDepth && !slices.Contains([]string{"node_modules", "vendor", "dist", "build", "target", "coverage"}, name) {
				if err := visit(path, depth+1); err != nil {
					return err
				}
			} else if entry.Type().IsRegular() && looksLikeTest(name) {
				if len(paths) == maxExamples {
					truncated = true
					return nil
				}
				paths = append(paths, filepath.ToSlash(path))
			}
		}
		return nil
	}
	err := visit(".", 0)
	return paths, truncated, err
}

func looksLikeTest(name string) bool {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	switch ext {
	case ".go":
		return strings.HasSuffix(stem, "_test")
	case ".py":
		return strings.HasPrefix(stem, "test_") || strings.HasSuffix(stem, "_test")
	case ".js", ".jsx", ".ts", ".tsx":
		return strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec")
	}
	return false
}
