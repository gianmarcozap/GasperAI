package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkerMemorinLocalCycle(t *testing.T) {
	if testing.Short() {
		t.Skip("runs offline worker and check subprocesses")
	}
	root := fixture(t)
	write(t, root, "stock.txt", "0")
	write(t, root, "Makefile", "test:\n\tcheck stock\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Implement the fix")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one", "--preserve", "Do not edit other files", "--ref", "stock.txt", "Inventory fixture")
	const topic = "inventory/cancellation"
	invoke(t, root, 0, "memorin", "save", topic, "Earlier decision", "Previous text")
	invoke(t, root, 0, "memorin", "save", topic, "Current decision", "Only once per order")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installInventoryCheckFixture(t)
	dir := fixtureTaskDir(t, root, "stock")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	process := codexProcess{executable: exe, dir: root, prefix: []string{"-test.run=^TestInventoryWorkflowFixture$", "--", "worker-memory"}}
	if err := runPreparedWorker(ctx, dir, []string{"--check", "Makefile:test", "--memory-topic", topic}, process, &out); err != nil {
		t.Fatalf("offline worker failed: %v: %s", err, &out)
	}
	invoke(t, root, 0, "verify", "stock", "Makefile:test", "stock.txt")
	var resumed struct {
		Work   workReport
		Checks []checkResult
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "stock"), &resumed); err != nil ||
		resumed.Work.Memory == nil || resumed.Work.Memory.Revision != 2 || len(resumed.Checks) != 1 ||
		!isPassingCheck(&resumed.Checks[0]) {
		t.Fatalf("missing pinned context or actual test evidence: %+v (%v)", resumed, err)
	}
	receipt := reviewCommand(t, root, "freeze", "standard", "stock.txt")
	if receipt["current_approval"] != false || receipt["outcome"] != "pending" {
		t.Fatalf("worker or test granted review approval: %v", receipt)
	}
	receipt = reviewCommand(t, root, "submit", receipt["candidate"].(string), "fixture-reviewer", "approve", "Compared stock change with the local check.")
	if receipt["current_approval"] != true {
		t.Fatalf("separate review was not recorded: %v", receipt)
	}
}

func TestWorkerMemorinFreezesContextBeforeDispatch(t *testing.T) {
	root := fixture(t)
	write(t, root, "Makefile", "test:\n\tcheck stock\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Implement the fix")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Restore stock once")
	dir := fixtureTaskDir(t, root, "stock")
	var out bytes.Buffer
	launches := 0
	runWorker := func(topic string) error {
		return runWorkerAttempt(context.Background(), root, dir, []string{"--check", "Makefile:test", "--memory-topic", topic}, nil,
			func(_ context.Context, _ string, _ workerHandoff, prompt string) (roleResult, error) {
				launches++
				pinned, err := readWork(dir)
				if err != nil || pinned == nil || pinned.Status != "in_progress_or_unknown" || pinned.Memory == nil ||
					pinned.Memory.Topic != topic || pinned.Memory.Revision != 1 || pinned.Memory.Note != "Only once per order" {
					t.Fatalf("context was not pinned before dispatch: %+v (%v)", pinned, err)
				}
				if !strings.Contains(prompt, "reference data") || !strings.Contains(prompt, `"memory_context":`) ||
					!strings.Contains(prompt, "Only once per order") {
					t.Fatalf("selected note missing from prompt: %s", prompt)
				}
				return roleResult{}, errors.New("offline fixture simulates interrupted outcome")
			}, &out)
	}
	const topic = "inventory/cancellation"
	if err := runWorker(topic); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected a missing-topic error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "work")); !os.IsNotExist(err) || launches != 0 {
		t.Fatalf("missing topic claimed work or dispatched: %d %v", launches, err)
	}
	invoke(t, root, 0, "memorin", "save", topic, "First decision", "Only once per order")
	if err := runWorker(topic); err == nil || launches != 1 || !bytes.Contains(out.Bytes(), []byte("Only once per order")) {
		t.Fatalf("failed work did not report its pinned memory: %d %s (%v)", launches, &out, err)
	}
	invoke(t, root, 0, "memorin", "save", topic, "Second decision", "Later revision")
	out.Reset()
	if err := runWorker(topic); err == nil || launches != 1 || !bytes.Contains(out.Bytes(), []byte("Only once per order")) ||
		bytes.Contains(out.Bytes(), []byte("Later revision")) {
		t.Fatalf("replay loaded memory again or launched: %d %s (%v)", launches, &out, err)
	}
	out.Reset()
	if err := runWorker("inventory/other"); err == nil || !strings.Contains(err.Error(), "recorded assignment") ||
		launches != 1 || out.Len() != 0 {
		t.Fatalf("wrong replay topic was not refused: %d %s (%v)", launches, &out, err)
	}
}
