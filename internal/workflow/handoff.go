package workflow

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type workerHandoff struct {
	Version               int               `json:"version"`
	TaskID                string            `json:"task_id"`
	Host                  string            `json:"host"`
	Profile               string            `json:"profile"`
	Role                  string            `json:"role"`
	Model                 string            `json:"model"`
	Effort                string            `json:"effort,omitempty"`
	ControlledEngineering bool              `json:"controlled_engineering,omitempty"`
	Objective             string            `json:"objective"`
	NextStep              string            `json:"next_step"`
	Criteria              []string          `json:"acceptance_criteria"`
	Preserve              []string          `json:"preserve"`
	References            []changeReference `json:"references"`
	Stack                 []stackSignal     `json:"stack"`
	Checks                []declaredCheck   `json:"planned_checks"`
}

func runHandoff(root, dir string, args []string, out io.Writer) error {
	options, err := parseAssignmentOptions(args, "handoff")
	if err != nil {
		return err
	}
	assignment, err := loadHandoff(root, dir, options.checks, true)
	if err != nil {
		return err
	}
	preview := struct {
		workerHandoff
		EffortCompatibility string       `json:"effort_compatibility,omitempty"`
		Memory              *memorinNote `json:"memory_context,omitempty"`
	}{workerHandoff: assignment}
	if catalog := options.catalog; catalog != "" {
		if assignment.Host != hostCodex {
			return errors.New("--catalog validates Codex model catalogs only")
		}
		if !filepath.IsAbs(catalog) {
			catalog = filepath.Join(root, catalog)
		}
		status, err := checkCodexEffort(catalog, assignment.Model, assignment.Effort)
		if err != nil {
			return err
		}
		preview.EffortCompatibility = status
	}
	if options.topic != "" {
		note, err := handoffMemorinNote(root, options.topic)
		if err != nil {
			return err
		}
		preview.Memory = &note
	}
	return encodeJSON(out, preview)
}

type assignmentOptions struct {
	checks  []string
	catalog string
	topic   string
}

func parseAssignmentOptions(args []string, command string) (assignmentOptions, error) {
	var options assignmentOptions
	for len(args) > 0 {
		switch {
		case args[0] == "--catalog" && command == "handoff":
			if len(args) < 2 || !prepareValue(args[1]) {
				return options, errors.New("handoff requires --catalog FILE")
			}
			if options.catalog != "" {
				return options, errors.New("catalog already selected")
			}
			options.catalog = args[1]
		case args[0] == "--memory-topic":
			if len(args) < 2 || !memorinTopic.MatchString(args[1]) {
				return options, fmt.Errorf("%s requires --memory-topic TOPIC with a lowercase Memorín topic", command)
			}
			if options.topic != "" {
				return options, errors.New("memory topic already selected")
			}
			options.topic = args[1]
		case len(args) >= 2 && args[0] == "--check" && prepareValue(args[1]):
			options.checks = append(options.checks, args[:2]...)
		default:
			// Let the existing check parser report invalid check syntax.
			options.checks = append(options.checks, args...)
			return options, nil
		}
		args = args[2:]
	}
	return options, nil
}

func buildHandoff(root, dir string, args []string) (workerHandoff, error) {
	return loadHandoff(root, dir, args, false)
}

func loadHandoff(root, dir string, args []string, portablePreview bool) (workerHandoff, error) {
	var task taskRecord
	var prepped *preparation
	err := readJSON(filepath.Join(dir, "task.json"), &task)
	if portablePreview && errors.Is(err, os.ErrNotExist) {
		id := filepath.Base(dir)
		guide, readErr := readGuide(root, id)
		if readErr != nil {
			return workerHandoff{}, readErr
		}
		if guide == nil {
			return workerHandoff{}, err
		}
		name, p, loadErr := loadProfile(root, "-")
		if loadErr != nil {
			return workerHandoff{}, loadErr
		}
		task = taskRecord{ID: id, Objective: guide.Preparation.Objective, NextStep: guide.NextStep, ProfileName: name, Profile: p}
		prepped = &guide.Preparation
	} else if err != nil {
		return workerHandoff{}, err
	} else {
		prepped, err = taskPreparation(root, dir, &task)
		if err != nil {
			return workerHandoff{}, err
		}
	}
	if prepped == nil || len(prepped.Criteria) == 0 {
		return workerHandoff{}, errors.New("handoff requires a prepared task; run prepare first")
	}
	worker := task.Profile.Roles["worker"]
	if !supportedHost(task.Profile.Host) || strings.TrimSpace(worker.Model) == "" {
		return workerHandoff{}, errors.New("handoff requires a pinned worker model for a supported host")
	}

	checks, err := selectHandoffChecks(prepped.Repository.Checks, args)
	if err != nil {
		return workerHandoff{}, err
	}
	return workerHandoff{
		Version: 1, TaskID: task.ID, Host: task.Profile.Host, Profile: task.ProfileName,
		Role: "worker", Model: worker.Model, Effort: worker.Effort,
		ControlledEngineering: task.Profile.ControlledEngineering,
		Objective: prepped.Objective, NextStep: task.NextStep, Criteria: prepped.Criteria,
		Preserve: prepped.Preserve, References: prepped.References, Stack: prepped.Repository.Stack, Checks: checks,
	}, nil
}

func selectHandoffChecks(available []declaredCheck, args []string) ([]declaredCheck, error) {
	checks := make([]declaredCheck, 0)
	seen := make(map[string]bool)
	for len(args) > 0 {
		if len(args) < 2 || args[0] != "--check" || !prepareValue(args[1]) {
			return nil, errors.New("handoff accepts only --check SOURCE")
		}
		source := args[1]
		if seen[source] {
			return nil, fmt.Errorf("check %q already selected", source)
		}
		found := false
		for _, candidate := range available {
			if candidate.Source == source {
				checks = append(checks, candidate)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("check %q is not declared in the saved preparation", source)
		}
		seen[source] = true
		args = args[2:]
	}
	return checks, nil
}
