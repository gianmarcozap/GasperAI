package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/backend"
	"github.com/gianmarcozap/GasperAI/internal/frontend"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type routePlan struct {
	TaskID         string   `json:"task_id"`
	Kind           string   `json:"kind"`
	Route          string   `json:"route"`
	Isolation      string   `json:"isolation,omitempty"`
	BackendGates   []string `json:"backend_gates,omitempty"`
	FrontendChecks []string `json:"frontend_checks,omitempty"`
	Question       string   `json:"question,omitempty"`
	TDD            string   `json:"tdd,omitempty"`
}

func suggestIsolation(root, dir string, task taskRecord, kind string) string {
	if task.WorktreePath != "" {
		return "worktree"
	}
	if kind == "docs" {
		return "inline"
	}
	if worktree.IsGitRepo(root) {
		if dirty, err := worktree.IsDirty(root); err == nil && dirty {
			return "worktree"
		}
	}
	if guide, err := readGuide(root, task.ID); err == nil && guide != nil && len(guide.Preparation.References) >= 4 {
		return "worktree"
	}
	return "inline"
}

func runRoute(root, checkout, dir string, args []string, out io.Writer) error {
	if (len(args) != 2 && len(args) != 4) || args[0] != "--kind" ||
		!slices.Contains([]string{"docs", "change", "bug"}, args[1]) {
		return errors.New("route requires --kind docs|change|bug [--question QUESTION]")
	}
	plan := routePlan{Kind: args[1], Route: "direct"}
	if len(args) == 4 {
		if args[2] != "--question" || !prepareValue(args[3]) {
			return errors.New("route requires a non-empty --question")
		}
		plan.Question, plan.Route = strings.TrimSpace(args[3]), "research"
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	plan.TaskID = task.ID
	plan.Isolation = suggestIsolation(root, dir, task, plan.Kind)
	if plan.Kind != "docs" {
		plan.BackendGates = backend.DetectGates(checkout)
		_, plan.FrontendChecks = frontend.RequiredChecks(checkout)
	}
	if plan.Kind == "bug" {
		report, err := inspectTDD(checkout, dir)
		if err != nil {
			return err
		}
		plan.TDD = report.Status
		if plan.Question == "" {
			switch report.Status {
			case "needs_red":
				plan.Route = "reproduce"
			case "green":
				plan.Route = "close"
			case "declaration_changed", "unverified_check", "latest_check_failed":
				plan.Route = "review_evidence"
			}
		}
	}
	return encodeJSON(out, plan)
}

type tddBaseline struct {
	Check  declaredCheck `json:"check"`
	Red    checkResult   `json:"red"`
	Reason string        `json:"observed_reason"`
}

type tddReport struct {
	Status   string       `json:"status"`
	Baseline *tddBaseline `json:"baseline,omitempty"`
	Latest   *checkResult `json:"latest,omitempty"`
}

func runTDD(root, dir string, args []string, out io.Writer) error {
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	switch {
	case len(args) == 1 && args[0] == "status":
	case len(args) >= 4 && args[0] == "red":
		if !prepareValue(args[2]) {
			return errors.New("tdd red requires an observed failure reason")
		}
		if err := recordTDDRed(root, dir, args[1], strings.TrimSpace(args[2]), args[3:]); err != nil {
			return err
		}
	default:
		return errors.New("tdd requires status or red SOURCE OBSERVED_REASON INPUT [INPUT ...]")
	}
	report, err := inspectTDD(root, dir)
	if err != nil {
		return err
	}
	return encodeJSON(out, report)
}

func recordTDDRed(root, dir, source, reason string, files []string) error {
	work, err := readWork(dir)
	if err != nil {
		return err
	}
	if work != nil {
		return errors.New("tdd red must be recorded before starting the worker")
	}
	handoff, err := buildHandoff(root, dir, []string{"--check", source})
	if err != nil {
		return err
	}
	check := handoff.Checks[0]
	declaration, err := verifyDeclaration(root, check)
	if err != nil {
		return err
	}
	inputs, err := snapshotInputs(root, append(slices.Clone(files), declaration))
	if err != nil {
		return err
	}
	prior, err := readCheckEvidence(dir)
	if err != nil {
		return err
	}
	last := latestPolicyCheck(prior, check, inputs, "", nil)
	if last == nil || !last.InputsStable || last.ExitCode == nil || *last.ExitCode <= 0 {
		return errors.New("tdd red requires the latest matching, stable, failed local check; run verify and inspect the failure first")
	}
	state := filepath.Join(dir, "tdd")
	if err := requireUnredirected(state); err != nil {
		return err
	}
	if err := os.Mkdir(state, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("tdd baseline already exists; use tdd status")
		}
		return err
	}
	if err := writeJSON(state, "red.json", tddBaseline{Check: check, Red: *last, Reason: reason}); err != nil {
		return fmt.Errorf("write tdd baseline: %w", err)
	}
	return nil
}

func inspectTDD(root, dir string) (tddReport, error) {
	report := tddReport{Status: "needs_red"}
	state := filepath.Join(dir, "tdd")
	if err := requireUnredirected(state); err != nil {
		return report, err
	}
	var baseline tddBaseline
	if err := readJSON(filepath.Join(state, "red.json"), &baseline); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, err := os.Lstat(state); errors.Is(err, os.ErrNotExist) {
				return report, nil
			}
			return report, errors.New("recorded tdd baseline is incomplete")
		}
		return report, err
	}
	report.Baseline = &baseline
	if !prepareValue(baseline.Reason) || !baseline.Red.InputsStable || baseline.Red.StartedAt.IsZero() ||
		baseline.Red.Isolation != "" || baseline.Red.ExitCode == nil || *baseline.Red.ExitCode <= 0 ||
		!slices.Equal(baseline.Red.Argv, baseline.Check.Argv) {
		return report, errors.New("recorded tdd baseline is invalid")
	}
	declaration, err := verifyDeclaration(root, baseline.Check)
	if err != nil {
		report.Status = "declaration_changed"
		return report, nil
	}
	digest, err := inputDigest(root, declaration)
	if err != nil || digest != baseline.Red.Inputs[filepath.Clean(declaration)] {
		report.Status = "declaration_changed"
		return report, nil
	}
	report.Status = "awaiting_green"
	files := make([]string, 0, len(baseline.Red.Inputs))
	for name := range baseline.Red.Inputs {
		files = append(files, name)
	}
	inputs, err := snapshotInputs(root, files)
	if err != nil {
		report.Status = "unverified_check"
		return report, nil
	}
	work, err := readWork(dir)
	if err != nil {
		return report, err
	}
	isolation := ""
	if work != nil {
		if work.Status != "completed" || (work.Isolation != "" && work.Isolation != liveCodexIsolation && work.Isolation != liveAntigravityIsolation) {
			report.Status = "unverified_check"
			return report, nil
		}
		isolation = work.Isolation
	}
	evidence, err := readCheckEvidence(dir)
	if err != nil {
		return report, err
	}
	report.Latest = latestPolicyCheck(evidence, baseline.Check, inputs, isolation, &baseline.Red)
	if last := report.Latest; last != nil {
		switch {
		case !last.InputsStable || last.ExitCode == nil || *last.ExitCode < 0:
			report.Status = "unverified_check"
		case isPassingCheck(last):
			report.Status = "green"
		default:
			report.Status = "latest_check_failed"
		}
	}
	return report, nil
}

func latestPolicyCheck(prior []checkResult, check declaredCheck, inputs map[string]string, isolation string, after *checkResult) *checkResult {
	var latest *checkResult
	tied := false
	for i := range prior {
		got := &prior[i]
		if got.Isolation != isolation || !slices.Equal(got.Argv, check.Argv) ||
			!maps.Equal(got.Inputs, inputs) || (after != nil && (!maps.Equal(got.Env, after.Env) || !got.StartedAt.After(after.StartedAt))) {
			continue
		}
		if latest == nil || got.StartedAt.After(latest.StartedAt) {
			latest, tied = got, false
		} else if got.StartedAt.Equal(latest.StartedAt) {
			tied = true
		}
	}
	if tied {
		return nil
	}
	return latest
}

type researchReport struct {
	TaskID     string      `json:"task_id"`
	Role       string      `json:"role"`
	Model      string      `json:"model"`
	Effort     string      `json:"effort,omitempty"`
	Question   string      `json:"question"`
	Status     string      `json:"status"`
	DurationMS int64       `json:"duration_ms"`
	Reused     bool        `json:"reused,omitempty"`
	Error      string      `json:"error,omitempty"`
	Result     *roleResult `json:"result,omitempty"`
}

func readResearch(dir string) (*researchReport, error) {
	path := filepath.Join(dir, "research")
	var report researchReport
	err := readJSON(filepath.Join(path, "report.json"), &report)
	if !errors.Is(err, os.ErrNotExist) {
		return &report, err
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &researchReport{Status: "in_progress_or_unknown"}, nil
}

func parseResearchOptions(args []string) (string, string, error) {
	var liveFlag string
	var question string
	for len(args) > 0 {
		if _, ok := parseLiveHostFlag(args[0]); ok {
			if liveFlag != "" {
				return "", "", errors.New("research live host flag already specified")
			}
			liveFlag = args[0]
			args = args[1:]
			continue
		}
		switch args[0] {
		case "--question":
			if len(args) < 2 || !prepareValue(args[1]) {
				return "", "", errors.New("research requires --question QUESTION")
			}
			if question != "" {
				return "", "", errors.New("research --question already specified")
			}
			question = strings.TrimSpace(args[1])
			args = args[2:]
		default:
			return "", "", fmt.Errorf("unknown research option %q", args[0])
		}
	}
	if liveFlag == "" || question == "" {
		return "", "", errors.New("research requires --live|--use-antigravity|--use-codex|--use-claude and --question QUESTION")
	}
	return question, liveFlag, nil
}

func runResearch(root, dir string, args []string, out io.Writer) error {
	return runResearchWith(root, dir, args, out, nil)
}

func runResearchWith(root, dir string, args []string, out io.Writer, execute func(role, string) (roleResult, error)) error {
	question, liveFlag, err := parseResearchOptions(args)
	if err != nil {
		return err
	}
	if err := requireSeparateWorkerState(root, dir); err != nil {
		return err
	}
	saved, err := readResearch(dir)
	if err != nil {
		return err
	}
	if saved != nil {
		if saved.Question != question {
			return errors.New("research question does not match the recorded research")
		}
		if saved.Status == "completed" {
			saved.Reused = true
			return encodeJSON(out, saved)
		}
		if err := encodeJSON(out, saved); err != nil {
			return err
		}
		return errors.New("research did not complete; the recorded attempt will not be relaunched")
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	if err := validateLiveHostFlag(liveFlag, task.Profile.Host); err != nil {
		return err
	}
	assigned := task.Profile.Roles["researcher"]
	if !liveModelID.MatchString(assigned.Model) {
		return errors.New("research requires a valid pinned researcher model")
	}
	if !validRoleEffort(task.Profile.Host, assigned.Effort) {
		return errors.New("research requires a supported researcher effort value")
	}
	prepped, err := taskPreparation(root, dir, &task)
	if err != nil {
		return err
	}
	assignment := struct {
		TaskID     string              `json:"task_id"`
		Role       string              `json:"role"`
		Objective  string              `json:"objective"`
		Question   string              `json:"question"`
		Criteria   []string            `json:"acceptance_criteria,omitempty"`
		Preserve   []string            `json:"preserve,omitempty"`
		References []changeReference   `json:"references,omitempty"`
		Files      []reviewFileExcerpt `json:"files,omitempty"`
	}{
		TaskID:    task.ID,
		Role:      "researcher",
		Objective: task.Objective,
		Question:  question,
	}
	if prepped != nil {
		assignment.Criteria = prepped.Criteria
		assignment.Preserve = prepped.Preserve
		assignment.References = prepped.References
		assignment.Files = readReferenceExcerpts(root, prepped.References, researchExcerptBudget)
	}
	payload, err := json.Marshal(assignment)
	if err != nil {
		return err
	}
	prompt := "Subordinate Researcher role. CRITICAL: In headless print mode, shell commands (run_command) and MCP tools (call_mcp_tool) are denied and immediately abort your turn; use ONLY read_file (make ZERO run_command, edit_file, write_file, or call_mcp_tool calls). Do NOT invoke gasperai or delegate. Answer the research question concisely in English with file and line evidence.\n\nAssignment JSON:\n" + string(payload)
	if len(prompt) > maxAntigravityPrompt {
		return fmt.Errorf("researcher prompt exceeds %d bytes", maxAntigravityPrompt)
	}
	if execute == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		execFn, err := newLiveRoleExecutor(ctx, root, dir, task.Profile.Host)
		if err != nil {
			return err
		}
		execute = func(r role, p string) (roleResult, error) {
			return execFn("researcher", r, p, false)
		}
	}
	state := filepath.Join(dir, "research")
	if err := os.Mkdir(state, 0o700); err != nil {
		return fmt.Errorf("reserve research attempt: %w", err)
	}
	report := researchReport{
		TaskID:   task.ID,
		Role:     "researcher",
		Model:    assigned.Model,
		Effort:   assigned.Effort,
		Question: question,
		Status:   "in_progress_or_unknown",
	}
	start := time.Now()
	result, err := execute(assigned, prompt)
	report.Status, report.DurationMS = "completed", time.Since(start).Milliseconds()
	if err != nil {
		report.Status, report.Error = "failed", err.Error()
	} else {
		report.Result = &result
	}
	if err := writeJSON(state, "report.json", report); err != nil {
		return fmt.Errorf("save research evidence: %w", err)
	}
	if err := encodeJSON(out, report); err != nil {
		return err
	}
	if report.Status != "completed" {
		return errors.New("research did not complete; the recorded attempt will not be relaunched")
	}
	return nil
}
