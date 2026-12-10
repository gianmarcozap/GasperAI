package lenses

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/assets"
)

const (
	KindAnalyst   = "analyst"
	KindArchitect = "architect"
	KindPlanner   = "planner"
	KindQA        = "qa"
)

var ValidKinds = []string{KindAnalyst, KindArchitect, KindPlanner, KindQA}

var sliceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

type Context struct {
	TaskID        string
	Objective     string
	ProjectBrief  string
	ChangeGuide   string
	SharedMemory  string
	Criteria      []string
}

type AnalystOutput struct {
	Objective          string   `json:"objective"`
	AcceptanceCriteria []string `json:"acceptance_criteria"`
	Preserve           []string `json:"preserve"`
	EdgeCases          []string `json:"edge_cases"`
	OpenQuestions      []string `json:"open_questions"`
}

type FileRef struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

type ArchitectOutput struct {
	Files      []FileRef `json:"files"`
	Contracts  []string  `json:"contracts"`
	Invariants []string  `json:"invariants"`
	Risk       string    `json:"risk"`
	Scripts    []string  `json:"scripts"`
}

type PlanSlice struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	DependsOn  []string `json:"depends_on"`
	Files      []string `json:"files"`
	Acceptance []string `json:"acceptance"`
	Isolation  string   `json:"isolation"`
}

type PlannerOutput struct {
	Slices []PlanSlice `json:"slices"`
}

type QACase struct {
	Criterion  string   `json:"criterion"`
	TestType   string   `json:"test_type"`
	Tier       string   `json:"tier"`
	Runner     string   `json:"runner"`
	TestTarget string   `json:"test_target"`
	EdgeCases  []string `json:"edge_cases"`
}

type QAOutput struct {
	Coverage []QACase `json:"coverage"`
}

func ValidKind(kind string) bool {
	return slices.Contains(ValidKinds, kind)
}

// BuildPrompt constructs the Pillar 1 compact guided prompt for a lens.
func BuildPrompt(kind string, ctx Context) (string, error) {
	playbook, ok := assets.LensPlaybook(kind)
	if !ok {
		return "", fmt.Errorf("unknown lens %q; expected one of: %s", kind, strings.Join(ValidKinds, ", "))
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(playbook))
	b.WriteString("\n\n---\nTask ID: " + ctx.TaskID)
	b.WriteString("\nObjective: " + strings.TrimSpace(ctx.Objective))
	if len(ctx.Criteria) > 0 {
		b.WriteString("\n\nAcceptance Criteria:\n")
		for _, c := range ctx.Criteria {
			b.WriteString("- " + c + "\n")
		}
	}
	if strings.TrimSpace(ctx.ProjectBrief) != "" {
		b.WriteString("\n\nProject Brief (excerpt):\n" + truncateBytes(strings.TrimSpace(ctx.ProjectBrief), 4096))
	}
	if strings.TrimSpace(ctx.SharedMemory) != "" {
		b.WriteString("\n\nRelevant Memorin Notes:\n" + truncateBytes(strings.TrimSpace(ctx.SharedMemory), 4096))
	}
	if strings.TrimSpace(ctx.ChangeGuide) != "" {
		b.WriteString("\n\nChange Guide:\n" + truncateBytes(strings.TrimSpace(ctx.ChangeGuide), 6144))
	}
	return b.String(), nil
}

func truncateBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "\n...[truncated]"
}

// ExtractJSON extracts a raw JSON object from an LLM response (tolerating fenced ```json blocks).
func ExtractJSON(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = strings.TrimSpace(trimmed[:end])
		}
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start < 0 || end <= start {
		return nil, errors.New("lens response did not contain a JSON object")
	}
	return []byte(trimmed[start : end+1]), nil
}

// ValidateAnalyst enforces Pillar 3 gates for Analyst/PM output.
func ValidateAnalyst(raw []byte) (AnalystOutput, error) {
	var out AnalystOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode analyst output: %w", err)
	}
	if strings.TrimSpace(out.Objective) == "" {
		return out, errors.New("analyst gate failed: objective must be non-empty")
	}
	if len(out.OpenQuestions) > 0 {
		return out, fmt.Errorf("analyst gate failed: %d unresolved open_questions remain", len(out.OpenQuestions))
	}
	if len(out.AcceptanceCriteria) == 0 {
		return out, errors.New("analyst gate failed: at least one testable acceptance criterion is required")
	}
	for i, c := range out.AcceptanceCriteria {
		if len(strings.Fields(strings.TrimSpace(c))) < 3 {
			return out, fmt.Errorf("analyst gate failed: acceptance_criteria[%d] %q is too vague (needs observable behavior)", i, c)
		}
	}
	return out, nil
}

// ValidateArchitect enforces Pillar 3 gates for Architect output against real workspace files.
func ValidateArchitect(raw []byte, workspaceRoot string) (ArchitectOutput, error) {
	var out ArchitectOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode architect output: %w", err)
	}
	if len(out.Files) == 0 {
		return out, errors.New("architect gate failed: at least one file reference is required")
	}
	if out.Risk != "standard" && out.Risk != "high" {
		return out, fmt.Errorf("architect gate failed: risk must be standard or high (got %q)", out.Risk)
	}
	if len(out.Invariants) == 0 {
		return out, errors.New("architect gate failed: at least one invariant is required")
	}
	for _, f := range out.Files {
		rel := filepath.Clean(strings.TrimSpace(f.Path))
		if !filepath.IsLocal(rel) || rel == "." {
			return out, fmt.Errorf("architect gate failed: file path %q must be a relative workspace path", f.Path)
		}
		if f.Action != "modify" && f.Action != "create" {
			return out, fmt.Errorf("architect gate failed: file %q action must be modify or create", f.Path)
		}
		if strings.TrimSpace(f.Reason) == "" {
			return out, fmt.Errorf("architect gate failed: file %q requires a non-empty reason", f.Path)
		}
		if f.Action == "modify" && workspaceRoot != "" {
			if _, err := os.Stat(filepath.Join(workspaceRoot, rel)); err != nil {
				return out, fmt.Errorf("architect gate failed: modify target %q does not exist in workspace", f.Path)
			}
		}
	}
	return out, nil
}

// ValidatePlanner enforces Pillar 3 gates for SM/Planner output (acyclic DAG, valid slices).
func ValidatePlanner(raw []byte) (PlannerOutput, error) {
	var out PlannerOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode planner output: %w", err)
	}
	if len(out.Slices) == 0 {
		return out, errors.New("planner gate failed: at least one slice is required")
	}
	index := make(map[string]PlanSlice, len(out.Slices))
	for _, s := range out.Slices {
		if !sliceIDPattern.MatchString(s.ID) {
			return out, fmt.Errorf("planner gate failed: invalid slice id %q", s.ID)
		}
		if _, dup := index[s.ID]; dup {
			return out, fmt.Errorf("planner gate failed: duplicate slice id %q", s.ID)
		}
		if strings.TrimSpace(s.Title) == "" || len(s.Files) == 0 || len(s.Acceptance) == 0 {
			return out, fmt.Errorf("planner gate failed: slice %q requires title, files, and acceptance criteria", s.ID)
		}
		if s.Isolation != "inline" && s.Isolation != "worktree" {
			return out, fmt.Errorf("planner gate failed: slice %q isolation must be inline or worktree", s.ID)
		}
		index[s.ID] = s
	}
	// Verify all depends_on exist and graph is acyclic (DFS 3-color).
	color := make(map[string]int, len(out.Slices)) // 0=unvisited, 1=visiting, 2=done
	var dfs func(id string) error
	dfs = func(id string) error {
		color[id] = 1
		for _, dep := range index[id].DependsOn {
			if _, ok := index[dep]; !ok {
				return fmt.Errorf("planner gate failed: slice %q depends on unknown slice %q", id, dep)
			}
			if color[dep] == 1 {
				return fmt.Errorf("planner gate failed: dependency cycle detected involving %q -> %q", id, dep)
			}
			if color[dep] == 0 {
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}
		color[id] = 2
		return nil
	}
	for _, s := range out.Slices {
		if color[s.ID] == 0 {
			if err := dfs(s.ID); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// ValidateQA enforces Pillar 3 gates for QA output (every criterion covered by a real test runner).
func ValidateQA(raw []byte, requiredCriteria []string) (QAOutput, error) {
	var out QAOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode qa output: %w", err)
	}
	if len(out.Coverage) == 0 {
		return out, errors.New("qa gate failed: coverage matrix must not be empty")
	}
	covered := make(map[string]bool, len(out.Coverage))
	for i, tc := range out.Coverage {
		crit := strings.TrimSpace(tc.Criterion)
		if crit == "" {
			return out, fmt.Errorf("qa gate failed: coverage[%d] missing criterion", i)
		}
		if !slices.Contains([]string{"unit", "integration", "e2e"}, tc.TestType) {
			return out, fmt.Errorf("qa gate failed: coverage[%d] invalid test_type %q", i, tc.TestType)
		}
		if tc.Tier != "fast" && tc.Tier != "e2e" {
			return out, fmt.Errorf("qa gate failed: coverage[%d] tier must be fast or e2e (got %q)", i, tc.Tier)
		}
		if strings.TrimSpace(tc.Runner) == "" || strings.TrimSpace(tc.TestTarget) == "" {
			return out, fmt.Errorf("qa gate failed: coverage[%d] requires concrete runner and test_target", i)
		}
		covered[strings.ToLower(crit)] = true
	}
	for _, req := range requiredCriteria {
		if !covered[strings.ToLower(strings.TrimSpace(req))] {
			return out, fmt.Errorf("qa gate failed: acceptance criterion %q is not covered in test matrix", req)
		}
	}
	return out, nil
}

// ClassifyCheckTier infers "e2e" vs "fast" from a script name or command argv.
func ClassifyCheckTier(source string, argv []string) string {
	joined := strings.ToLower(source + " " + strings.Join(argv, " "))
	for _, marker := range []string{"playwright", "cypress", "e2e"} {
		if strings.Contains(joined, marker) {
			return "e2e"
		}
	}
	return "fast"
}
