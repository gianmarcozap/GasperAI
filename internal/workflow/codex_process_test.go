package workflow

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCodexProcessRecordsResultAndResumes(t *testing.T) {
	root, process := processFixture(t, "worker-failed")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Implement the change")
	dir := fixtureTaskDir(t, root, "stock")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var report bytes.Buffer
	if err := runSimulationWith(root, dir, nil, &report, func(step simulationStep, task taskRecord) (roleResult, error) {
		return process.run(ctx, step, task)
	}); err == nil {
		t.Fatal("expected simulated worker process failure")
	}
	partial := readProcessReport(t, report.Bytes())
	if partial.Status != "failed" || len(partial.Steps) != 2 || partial.Steps[1].Status != "failed" {
		t.Fatalf("unexpected failure record: %+v", partial)
	}
	first := partial.Steps[0].Result
	if first == nil || first.Message != "Planned the change." || first.Usage == nil || first.Usage.InputTokens == nil || *first.Usage.InputTokens != 12 || first.Usage.OutputTokens != nil {
		t.Fatalf("unexpected orchestrator result or usage: %+v", first)
	}

	process.prefix[len(process.prefix)-1] = "success"
	report.Reset()
	if err := runSimulationWith(root, dir, nil, &report, func(step simulationStep, task taskRecord) (roleResult, error) {
		return process.run(ctx, step, task)
	}); err != nil {
		t.Fatal(err)
	}
	actual := invoke(t, root, 0, "resume", "stock")
	var resumed struct {
		Simulation json.RawMessage `json:"simulation"`
	}
	if err := json.Unmarshal(actual, &resumed); err != nil {
		t.Fatal(err)
	}
	done := readProcessReport(t, resumed.Simulation)
	if done.Status != "completed" || len(done.Steps) != 3 || done.Steps[2].Result == nil || done.Steps[2].Result.Message != "Implemented the change." {
		t.Fatalf("unexpected resumed result: %+v", done)
	}
	trace, err := os.ReadFile(filepath.Join(root, "fixture-invocations.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(trace)); !slices.Equal(got, []string{"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.2-sol"}) {
		t.Fatalf("unexpected invoked models: %v", got)
	}
}

func TestCodexProcessRejectsUnfinishedTurn(t *testing.T) {
	_, process := processFixture(t, "unfinished")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	assignment := role{Model: "gpt-6.2-astra", Effort: "high"}
	step := simulationStep{Role: "orchestrator", Argv: previewCodexCommand("orchestrator", assignment)}
	_, err := process.run(ctx, step, taskRecord{Objective: "Restore stock once"})
	if err == nil || !strings.Contains(err.Error(), "without turn.completed") {
		t.Fatalf("want unfinished-turn error; got %v", err)
	}
}

func processFixture(t *testing.T, mode string) (string, codexProcess) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs an offline subprocess")
	}
	root := fixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return root, codexProcess{executable: exe, dir: root, prefix: []string{"-test.run=^TestOfflineCodexFixture$", "--", mode}}
}

func readProcessReport(t *testing.T, data []byte) simulationReport {
	t.Helper()
	var report simulationReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("invalid process report: %v (%s)", err, data)
	}
	return report
}

func TestOfflineCodexFixture(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i == -1 {
		return
	}
	mode, args := os.Args[i+1], os.Args[i+2:]
	modelIndex := slices.Index(args, "--model")
	prompt, err := io.ReadAll(os.Stdin)
	if err != nil || modelIndex < 0 || modelIndex+1 >= len(args) || !slices.Contains(args, "--json") || !strings.Contains(string(prompt), "Restore stock once") {
		fmt.Println(`{"type":"turn.failed"}`)
		os.Exit(2)
	}
	model := args[modelIndex+1]
	roleName, sandbox := "orchestrator", "read-only"
	if model == "gpt-6.2-sol" {
		roleName, sandbox = "worker", "workspace-write"
	}
	sandboxIndex := slices.Index(args, "--sandbox")
	if sandboxIndex < 0 || sandboxIndex+1 >= len(args) || args[sandboxIndex+1] != sandbox || !strings.Contains(string(prompt), roleName) || (roleName == "orchestrator" && !slices.Contains(args, `model_reasoning_effort="high"`)) {
		fmt.Println(`{"type":"turn.failed"}`)
		os.Exit(2)
	}
	trace, err := os.OpenFile("fixture-invocations.txt", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintln(trace, model)
	trace.Close()
	out := bufio.NewWriter(os.Stdout)
	if mode == "worker-failed" && roleName == "worker" {
		fmt.Fprintln(out, `{"type":"turn.failed","error":{"message":"fixture error"}}`)
		out.Flush()
		os.Exit(1)
	}
	message := "Planned the change."
	if roleName == "worker" {
		message = "Implemented the change."
	}
	fmt.Fprintf(out, "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":%q}}\n", message)
	if mode != "unfinished" {
		fmt.Fprintln(out, `{"type":"turn.completed","usage":{"input_tokens":12}}`)
	}
	out.Flush()
	os.Exit(0)
}
