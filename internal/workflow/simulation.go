package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const simulationFile = "simulation.json"

type simulationStep struct {
	Role       string      `json:"role"`
	Model      string      `json:"model"`
	Effort     string      `json:"effort,omitempty"`
	Argv       []string    `json:"preview_argv"`
	Status     string      `json:"status"`
	DurationMS int64       `json:"duration_ms,omitempty"`
	Error      string      `json:"error,omitempty"`
	Result     *roleResult `json:"result,omitempty"`
}

type simulationReport struct {
	Mode     string           `json:"mode"`
	Status   string           `json:"status"`
	Research bool             `json:"research_required"`
	Review   string           `json:"review,omitempty"`
	Reused   bool             `json:"reused"`
	Steps    []simulationStep `json:"steps"`
}

func readSimulation(dir string) (*simulationReport, error) {
	var report simulationReport
	err := readJSON(filepath.Join(dir, simulationFile), &report)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return &report, err
}

func runSimulation(root, dir string, args []string, out io.Writer) error {
	return runSimulationWith(root, dir, args, out, nil)
}

func runSimulationWith(root, dir string, args []string, out io.Writer, execute roleExecutor) error {
	var research, failWorker bool
	var liveFlag, review string
	for len(args) > 0 {
		if _, ok := parseLiveHostFlag(args[0]); ok {
			if liveFlag != "" {
				return errors.New("simulate live host flag already specified")
			}
			liveFlag = args[0]
			args = args[1:]
			continue
		}
		switch args[0] {
		case "--research":
			research = true
			args = args[1:]
		case "--review":
			if len(args) < 2 || (args[1] != "standard" && args[1] != "high") {
				return errors.New("simulate --review requires standard or high")
			}
			if review == "all" || (review != "" && review != args[1]) {
				return errors.New("conflicting --review / --all-roles options")
			}
			review = args[1]
			args = args[2:]
		case "--all-roles":
			if review != "" && review != "all" {
				return errors.New("conflicting --review / --all-roles options")
			}
			research, review = true, "all"
			args = args[1:]
		case "--fail-worker":
			failWorker = true
			args = args[1:]
		default:
			return fmt.Errorf("unknown simulation option %q", args[0])
		}
	}
	if liveFlag != "" && failWorker {
		return fmt.Errorf("simulate cannot combine %s and --fail-worker", liveFlag)
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	if !supportedHost(task.Profile.Host) {
		return errors.New("simulation requires a supported task profile (codex, antigravity, claude)")
	}
	if liveFlag != "" {
		if err := validateLiveHostFlag(liveFlag, task.Profile.Host); err != nil {
			return err
		}
	}
	report, err := readSimulation(dir)
	if err != nil {
		return err
	}
	liveModeName := "live_" + task.Profile.Host + "_roles"
	if report == nil {
		mode := "offline_simulation"
		if liveFlag != "" {
			mode = liveModeName
		}
		report = &simulationReport{Mode: mode, Status: "in_progress", Research: research, Review: review}
	} else if (research && !report.Research) || (review != "" && report.Review != review) {
		return errors.New("simulation route is already set; start another task to change role options")
	}
	if report.Status == "completed" {
		report.Reused = true
		return encodeJSON(out, report)
	}
	if liveFlag != "" && execute == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		execFn, err := newLiveRoleExecutor(ctx, root, dir, task.Profile.Host)
		if err != nil {
			return err
		}
		report.Mode = liveModeName
		execute = func(step simulationStep, task taskRecord) (roleResult, error) {
			if !liveModelID.MatchString(step.Model) {
				return roleResult{}, fmt.Errorf("%s role requires a valid pinned model", task.Profile.Host)
			}
			if !validRoleEffort(task.Profile.Host, step.Effort) {
				return roleResult{}, fmt.Errorf("%s role requires a supported effort value", task.Profile.Host)
			}
			prompt := fmt.Sprintf(
				"Role smoke check (%s). Do NOT run tools, commands, or file edits. Reply in one short English sentence confirming your role %q for objective: %s",
				step.Role, step.Role, task.Objective,
			)
			if len(prompt) > maxAntigravityPrompt {
				return roleResult{}, fmt.Errorf("role prompt exceeds %d bytes", maxAntigravityPrompt)
			}
			return execFn(step.Role, role{Model: step.Model, Effort: step.Effort}, prompt, step.Role == "worker")
		}
	}

	roles := []string{"orchestrator"}
	if report.Research {
		roles = append(roles, "researcher")
	}
	roles = append(roles, "worker")
	switch report.Review {
	case "standard":
		roles = append(roles, "reviewer")
	case "high":
		roles = append(roles, "judge_a", "judge_b")
	case "all":
		roles = append(roles, "reviewer", "judge_a", "judge_b")
	}
	for i, name := range roles {
		if report.completed(name) {
			continue
		}
		assignment := task.Profile.Roles[name]
		step := simulationStep{Role: name, Model: assignment.Model, Effort: assignment.Effort, Status: "completed"}
		switch {
		case assignment.Model == "":
			step.Status, step.Error = "failed", "no model configured for this role"
		default:
			step.Argv = previewRoleCommand(task.Profile.Host, name, assignment)
			if failWorker && name == "worker" {
				step.Status, step.Error = "failed", "simulated worker error"
			} else if execute != nil {
				start := time.Now()
				result, err := execute(step, task)
				step.DurationMS = time.Since(start).Milliseconds()
				if err != nil {
					step.Status, step.Error = "failed", err.Error()
				} else {
					step.Result = &result
				}
			}
		}

		report.Status = "in_progress"
		if step.Status == "failed" {
			report.Status = "failed"
		} else if i == len(roles)-1 {
			report.Status = "completed"
		}
		report.Steps = append(report.Steps, step)
		if err := writeJSON(dir, simulationFile, report); err != nil {
			return err
		}
		if step.Status == "failed" {
			if err := encodeJSON(out, report); err != nil {
				return err
			}
			return fmt.Errorf("%s: %s", name, step.Error)
		}
	}
	return encodeJSON(out, report)
}

func (report *simulationReport) completed(role string) bool {
	for _, step := range report.Steps {
		if step.Role == role && step.Status == "completed" {
			return true
		}
	}
	return false
}

func previewRoleCommand(host, name string, assignment role) []string {
	switch host {
	case hostAntigravity:
		return previewAntigravityCommand(name, assignment)
	case hostClaude:
		return previewClaudeCommand(name, assignment)
	default:
		return previewCodexCommand(name, assignment)
	}
}

func previewClaudeCommand(name string, assignment role) []string {
	mode := ""
	if name == "worker" {
		mode = "accept-edits"
	}
	return buildClaudeCommand(assignment.Model, assignment.Effort, mode)
}

func previewAntigravityCommand(name string, assignment role) []string {
	mode := "plan"
	if name == "worker" {
		mode = "accept-edits"
	}
	return buildAntigravityCommand(assignment.Model, assignment.Effort, mode)
}

// Without an injected executor, the public simulator only renders these arguments.
func previewCodexCommand(name string, assignment role) []string {
	sandbox := "read-only"
	if name == "worker" {
		sandbox = "workspace-write"
	}
	argv := []string{"codex", "exec", "--json", "--model", assignment.Model, "--sandbox", sandbox}
	if assignment.Effort != "" {
		argv = append(argv, "-c", "model_reasoning_effort="+strconv.Quote(assignment.Effort))
	}
	return append(argv, "-")
}
