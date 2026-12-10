package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"github.com/gianmarcozap/GasperAI/internal/assets"
)

var guideTemplateText = assets.ChangeGuideTemplate

const guideVersion = "<!-- gasperai:change-guide/v1 -->"

var guideTemplate = template.Must(template.New("guide").Funcs(template.FuncMap{
	"quoteBlock": quoteGuideBlock,
	"list":       renderGuideList,
	"jsonBlock": func(value any) (string, error) {
		data, err := json.MarshalIndent(value, "", "  ")
		return string(data), err
	},
}).Parse(guideTemplateText))

var managedGuideSections = []string{"## Goal", "### Success Criteria", "### Preserve", "### Documentation & References", "### Next Step", "## Validation Loop"}

type guideContext struct {
	References []changeReference `json:"references"`
	Stack      []stackSignal     `json:"stack"`
	Guidance   []string          `json:"guidance"`
}

type guideDocument struct {
	Preparation preparation
	NextStep    string
	lines       []string
	sections    map[string]guideSection
}

type guideSection struct{ start, end int }

func guidePath(root, id string) (string, error) {
	if !taskID.MatchString(id) || !filepath.IsLocal(id) {
		return "", errors.New("invalid change guide ID")
	}
	workspace, err := canonicalLocation(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(workspace, "gasper", "changes", id+".md")
	if err := requireUnredirected(path); err != nil {
		return "", fmt.Errorf("resolve change guide: %w", err)
	}
	return path, nil
}

func readGuide(root, id string) (*guideDocument, error) {
	path, err := guidePath(root, id)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	doc, err := parseGuide(id, string(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid change guide %s: %w", path, err)
	}
	return doc, nil
}

func parseGuide(id, raw string) (*guideDocument, error) {
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(raw, "\uFEFF"), "\r\n", "\n"), "\n")
	if len(lines) == 0 || lines[0] != guideVersion {
		return nil, errors.New("missing or unsupported guide version")
	}
	title := ""
	for _, line := range lines {
		if strings.HasPrefix(line, "# ") {
			title = line
			break
		}
	}
	if title != "# GasperAI Change: "+id {
		return nil, errors.New("guide title must match the task ID")
	}
	sections := make(map[string]guideSection)
	last := ""
	for i, line := range lines {
		if !strings.HasPrefix(line, "## ") && !strings.HasPrefix(line, "### ") {
			continue
		}
		if last != "" {
			s := sections[last]
			s.end = i
			sections[last] = s
			last = ""
		}
		for _, name := range managedGuideSections {
			if line != name {
				continue
			}
			if _, exists := sections[name]; exists {
				return nil, fmt.Errorf("duplicate section %s", name)
			}
			sections[name] = guideSection{i + 1, len(lines)}
			last = name
		}
	}
	for _, name := range managedGuideSections {
		if _, ok := sections[name]; !ok {
			return nil, fmt.Errorf("missing section %s", name)
		}
	}
	body := func(name string) []string {
		s := sections[name]
		return trimGuideBlanks(lines[s.start:s.end])
	}
	objective, err := parseGuideQuote(body("## Goal"))
	if err != nil {
		return nil, err
	}
	next, err := parseGuideQuote(body("### Next Step"))
	if err != nil {
		return nil, err
	}
	criteria, err := parseGuideList(body("### Success Criteria"), true)
	if err != nil || len(criteria) == 0 {
		return nil, errors.New("guide requires at least one valid acceptance criterion")
	}
	preserve, err := parseGuideList(body("### Preserve"), false)
	if err != nil {
		return nil, err
	}
	var details guideContext
	if err := parseGuideJSON(body("### Documentation & References"), &details); err != nil {
		return nil, fmt.Errorf("guide context: %w", err)
	}
	for _, ref := range details.References {
		if !filepath.IsLocal(ref.Path) || filepath.Clean(ref.Path) == "." || strings.TrimSpace(ref.Reason) == "" {
			return nil, errors.New("guide references require a relative workspace path and a reason")
		}
	}
	var checks []declaredCheck
	if err := parseGuideJSON(body("## Validation Loop"), &checks); err != nil {
		return nil, fmt.Errorf("guide checks: %w", err)
	}
	return &guideDocument{NextStep: next, lines: lines, sections: sections, Preparation: preparation{
		Objective: objective, Criteria: criteria, Preserve: preserve, References: details.References,
		Repository: repositoryContext{Stack: details.Stack, Guidance: details.Guidance, Checks: checks},
	}}, nil
}

func trimGuideBlanks(lines []string) []string {
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func quoteGuideBlock(value string) string {
	return "> " + strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\n", "\n> ")
}

func parseGuideQuote(lines []string) (string, error) {
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == ">" {
			parts = append(parts, "")
			continue
		}
		part, ok := strings.CutPrefix(line, "> ")
		if !ok {
			return "", errors.New("goal and next step must be Markdown blockquotes")
		}
		parts = append(parts, part)
	}
	value := strings.Join(parts, "\n")
	if strings.TrimSpace(value) == "" {
		return "", errors.New("goal and next step must be non-empty")
	}
	return value, nil
}

func renderGuideList(prefix string, values []string) string {
	items := make([]string, 0, len(values))
	for _, value := range values {
		items = append(items, prefix+strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\n", "\n  "))
	}
	return strings.Join(items, "\n")
}

func parseGuideList(lines []string, checklist bool) ([]string, error) {
	values := []string{}
	for _, line := range lines {
		if part, ok := strings.CutPrefix(line, "  "); ok && len(values) != 0 {
			values[len(values)-1] += "\n" + part
			continue
		}
		part, ok := strings.CutPrefix(line, "- ")
		if ok && checklist && len(part) >= 4 && (part[:4] == "[ ] " || part[:4] == "[x] " || part[:4] == "[X] ") {
			part = part[4:]
		} else if checklist {
			ok = false
		}
		if !ok || strings.TrimSpace(part) == "" {
			return nil, errors.New("invalid Markdown list in change guide")
		}
		values = append(values, part)
	}
	return values, nil
}

func parseGuideJSON(lines []string, dst any) error {
	if len(lines) < 3 || lines[0] != "```json" || lines[len(lines)-1] != "```" {
		return errors.New("expected a fenced JSON block")
	}
	return json.Unmarshal([]byte(strings.Join(lines[1:len(lines)-1], "\n")), dst)
}

func writeGuide(root, id string, old *guideDocument, planned preparation, next string, replace []string) error {
	var rendered bytes.Buffer
	data := struct {
		ID string
		preparation
		NextStep string
		Context  guideContext
		Checks   []declaredCheck
	}{id, planned, next, guideContext{planned.References, planned.Repository.Stack, planned.Repository.Guidance}, planned.Repository.Checks}
	if err := guideTemplate.Execute(&rendered, data); err != nil {
		return err
	}
	result := rendered.String()
	newDoc, err := parseGuide(id, result)
	if err != nil {
		return err
	}
	if old != nil {
		lines := append([]string(nil), old.lines...)
		ordered := append([]string(nil), replace...)
		sort.Slice(ordered, func(i, j int) bool { return old.sections[ordered[i]].start > old.sections[ordered[j]].start })
		for _, name := range ordered {
			before, after := old.sections[name], newDoc.sections[name]
			patched := append([]string(nil), lines[:before.start]...)
			patched = append(patched, newDoc.lines[after.start:after.end]...)
			lines = append(patched, lines[before.end:]...)
		}
		result = strings.Join(lines, "\n")
	}
	path, err := guidePath(root, id)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := requireUnredirected(path); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".guide-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(result)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return renameWithRetry(file.Name(), path)
}
