package workflow

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSimulateCodexRoles(t *testing.T) {
	for _, tc := range []struct {
		name, option string
		models       []string
	}{
		{"direct", "", []string{"gpt-6.2-astra", "gpt-6.2-sol"}},
		{"research", "--research", []string{"gpt-6.2-astra", "gpt-6.1-terra", "gpt-6.2-sol"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Implement the change")
			args := []string{"simulate", "stock"}
			if tc.option != "" {
				args = append(args, tc.option)
			}
			first := simulationOutput(t, invoke(t, root, 0, args...))
			if first.Status != "completed" || first.Reused || len(first.Steps) != len(tc.models) {
				t.Fatalf("unexpected first simulation: %+v", first)
			}
			for i, expected := range tc.models {
				if first.Steps[i].Model != expected {
					t.Errorf("step %d used %q, want %q", i, first.Steps[i].Model, expected)
				}
			}
			if first.Steps[0].Role != "orchestrator" || first.Steps[0].Effort != "high" || first.Steps[len(first.Steps)-1].Role != "worker" {
				t.Fatalf("incorrect role assignments: %+v", first.Steps)
			}
			plan := []string{"codex", "exec", "--json", "--model", "gpt-6.2-astra", "--sandbox", "read-only", "-c", `model_reasoning_effort="high"`, "-"}
			if !slices.Equal(first.Steps[0].Argv, plan) {
				t.Errorf("unexpected orchestrator command: %v", first.Steps[0].Argv)
			}
			worker := []string{"codex", "exec", "--json", "--model", "gpt-6.2-sol", "--sandbox", "workspace-write", "-"}
			if !slices.Equal(first.Steps[len(first.Steps)-1].Argv, worker) {
				t.Errorf("unexpected worker command: %v", first.Steps[len(first.Steps)-1].Argv)
			}
			again := simulationOutput(t, invoke(t, root, 0, args...))
			if !again.Reused || len(again.Steps) != len(tc.models) {
				t.Fatalf("simulation should reuse completed result: %+v", again)
			}
			var resumed struct {
				Simulation *simulationObservation `json:"simulation"`
				Checks     []json.RawMessage      `json:"checks"`
			}
			if err := json.Unmarshal(invoke(t, root, 0, "resume", "stock"), &resumed); err != nil || resumed.Simulation == nil || resumed.Simulation.Status != "completed" {
				t.Fatalf("resume did not report recorded simulation: %+v (%v)", resumed, err)
			}
			if len(resumed.Checks) != 0 {
				t.Fatal("simulated steps must not become check evidence")
			}
		})
	}
}

func TestOfflineWorkerFailureDoesNotFallback(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Implement the change")
	output := invoke(t, root, 1, "simulate", "stock", "--fail-worker")
	failure := simulationOutput(t, output)
	if failure.Status != "failed" || len(failure.Steps) != 2 || failure.Steps[1].Model != "gpt-6.2-sol" || failure.Steps[1].Status != "failed" {
		t.Fatalf("worker failure must not fall back: %+v", failure)
	}
	output = invoke(t, root, 0, "simulate", "stock")
	retry := simulationOutput(t, output)
	if retry.Status != "completed" || len(retry.Steps) != 3 || retry.Steps[2].Model != "gpt-6.2-sol" || retry.Steps[2].Status != "completed" {
		t.Fatalf("retry must reuse completed planning and retry only the same worker: %+v", retry)
	}
}

func TestResumeWithoutSimulationKeepsOriginalReport(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Implement the change")
	if output := invoke(t, root, 0, "resume", "stock"); strings.Contains(string(output), `"simulation"`) {
		t.Fatalf("unexpected simulation in manual task: %s", output)
	}
}

func TestSimulateAntigravityAllRolesAndReviewModes(t *testing.T) {
	t.Run("all-roles uses all 6 google models and modes", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Confirm all roles")
		got := simulationOutput(t, invoke(t, root, 0, "simulate", "stock", "--all-roles"))
		wantRoles := []string{"orchestrator", "researcher", "worker", "reviewer", "judge_a", "judge_b"}
		wantModels := []string{
			"gemini-4-argon-high",
			"gemini-3.8-flash-high",
			"gemini-4-hydrogen-high",
			"gemini-4-neon-medium",
			"gemini-4-argon-high",
			"gemini-4-neon-high",
		}
		if got.Status != "completed" || len(got.Steps) != len(wantRoles) {
			t.Fatalf("unexpected simulation: %+v", got)
		}
		for i := range wantRoles {
			if got.Steps[i].Role != wantRoles[i] || got.Steps[i].Model != wantModels[i] || got.Steps[i].Status != "completed" {
				t.Errorf("step %d got (%s, %s, %s), want (%s, %s, completed)",
					i, got.Steps[i].Role, got.Steps[i].Model, got.Steps[i].Status, wantRoles[i], wantModels[i])
			}
			wantMode := "plan"
			if wantRoles[i] == "worker" {
				wantMode = "accept-edits"
			}
			modeIdx := slices.Index(got.Steps[i].Argv, "--mode")
			if modeIdx < 0 || modeIdx+1 >= len(got.Steps[i].Argv) || got.Steps[i].Argv[modeIdx+1] != wantMode {
				t.Errorf("step %d (%s) mode argv=%v, want --mode %s", i, wantRoles[i], got.Steps[i].Argv, wantMode)
			}
		}
	})

	t.Run("review standard and high", func(t *testing.T) {
		root := fixture(t)
		write(t, root, "gasperai.json", antigravitySetupConfig)
		invoke(t, root, 0, "start", "std", "-", "Obj", "Next")
		std := simulationOutput(t, invoke(t, root, 0, "simulate", "std", "--review", "standard"))
		if len(std.Steps) != 3 || std.Steps[2].Role != "reviewer" {
			t.Fatalf("expected orchestrator, worker, reviewer; got %+v", std.Steps)
		}

		invoke(t, root, 0, "start", "hi", "-", "Obj", "Next")
		hi := simulationOutput(t, invoke(t, root, 0, "simulate", "hi", "--review", "high"))
		if len(hi.Steps) != 4 || hi.Steps[2].Role != "judge_a" || hi.Steps[3].Role != "judge_b" {
			t.Fatalf("expected orchestrator, worker, judge_a, judge_b; got %+v", hi.Steps)
		}
	})
}

// Independent view of the CLI JSON contract; no dependency on implementation types.
type simulationObservation struct {
	Status string `json:"status"`
	Reused bool   `json:"reused"`
	Steps  []struct {
		Role   string   `json:"role"`
		Model  string   `json:"model"`
		Effort string   `json:"effort"`
		Status string   `json:"status"`
		Argv   []string `json:"preview_argv"`
	} `json:"steps"`
}

func simulationOutput(t *testing.T, output []byte) simulationObservation {
	t.Helper()
	var result simulationObservation
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("invalid simulation JSON: %s (%v)", output, err)
	}
	return result
}
