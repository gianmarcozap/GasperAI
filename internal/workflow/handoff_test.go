package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestHandoffUsesSavedTaskAndOnlySelectedChecks(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", `{"default_profile":"balanced","profiles":{"balanced":{"host":"codex","roles":{"orchestrator":{"model":"gpt-6.2-astra"},"worker":{"model":"gpt-6.2-sol","effort":"medium"},"researcher":{"model":"gpt-6.1-terra"}}}}}`)
	write(t, root, "stock.go", "package stock\n")
	write(t, root, "package.json", `{"packageManager":"pnpm@10","scripts":{"test":"vitest run","lint":"eslint ."}}`)
	write(t, root, "AGENTS.md", "A repo policy must not be copied into the handoff.\n")
	invoke(t, root, 0, "start", "stock", "-", "Prevent duplicate stock restoration", "Prepare the change")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock is restored once", "--preserve", "Keep the API response", "--ref", "stock.go", "Reuse inventory updates")
	invoke(t, root, 0, "checkpoint", "stock", "Implement idempotency")

	// A handoff reads the saved preparation and pinned profile, not live discovery.
	write(t, root, "package.json", "not JSON anymore")
	write(t, root, "gasperai.json", `{"default_profile":"unrelated","profiles":{}}`)
	before := invoke(t, root, 0, "resume", "stock")
	raw := invoke(t, root, 0, "handoff", "stock", "--check", "package.json#scripts.test")
	var got handoffOutput
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("invalid handoff: %s: %v", raw, err)
	}
	if got.TaskID != "stock" || got.Host != "codex" || got.Profile != "balanced" || got.Role != "worker" || got.Model != "gpt-6.2-sol" || got.Effort != "medium" ||
		got.Objective != "Prevent duplicate stock restoration" || got.NextStep != "Implement idempotency" ||
		!slices.Equal(got.Criteria, []string{"Stock is restored once"}) || !slices.Equal(got.Preserve, []string{"Keep the API response"}) {
		t.Fatalf("unexpected assignment: %s", raw)
	}
	if len(got.References) != 1 || got.References[0].Path != "stock.go" || got.References[0].Reason != "Reuse inventory updates" ||
		len(got.Stack) != 1 || got.Stack[0].Source != "package.json" ||
		len(got.Checks) != 1 || got.Checks[0].Source != "package.json#scripts.test" ||
		!slices.Equal(got.Checks[0].Argv, []string{"pnpm", "run", "test"}) {
		t.Fatalf("wrong reference, repo signal, or planned checks: %s", raw)
	}
	for _, unrelated := range []string{"AGENTS.md", "A repo policy", "gpt-6.2-astra", "gpt-6.1-terra", "package.json#scripts.lint"} {
		if bytes.Contains(raw, []byte(unrelated)) {
			t.Errorf("handoff included unrelated data %q: %s", unrelated, raw)
		}
	}
	if after := invoke(t, root, 0, "resume", "stock"); !bytes.Equal(before, after) {
		t.Fatalf("handoff unexpectedly changed the task: %s", after)
	}
}

func TestHandoffRequiresPreparationAndRejectsUnknownChecks(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare the change")
	assertHandoffError(t, root, "prepare", "handoff", "stock")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock is restored once")
	assertHandoffError(t, root, "not declared", "handoff", "stock", "--check", "Makefile:test")
	var got handoffOutput
	if err := json.Unmarshal(invoke(t, root, 0, "handoff", "stock"), &got); err != nil {
		t.Fatal(err)
	}
	if got.Checks == nil || len(got.Checks) != 0 {
		t.Fatalf("new workspace should produce an explicit empty check list: %+v", got.Checks)
	}
}

func TestHandoffKeepsCheckOrderAndRejectsDuplicates(t *testing.T) {
	root := fixture(t)
	write(t, root, "Makefile", "test:\n\tgo test ./...\nlint:\n\tgo vet ./...\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Prepare the change")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock is restored once")
	raw := invoke(t, root, 0, "handoff", "stock", "--check", "Makefile:test", "--check", "Makefile:lint")
	var report handoffOutput
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	var sources []string
	for _, check := range report.Checks {
		sources = append(sources, check.Source)
	}
	if !reflect.DeepEqual(sources, []string{"Makefile:test", "Makefile:lint"}) {
		t.Fatalf("check order: %v", sources)
	}
	assertHandoffError(t, root, "already selected", "handoff", "stock", "--check", "Makefile:test", "--check", "Makefile:test")
}

func TestHandoffIncludesControlledEngineeringOnlyWhenEnabled(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "plain", "-", "Plain task", "Implement")
	invoke(t, root, 0, "prepare", "plain", "--accept", "Works")
	plainRaw := invoke(t, root, 0, "handoff", "plain")
	if bytes.Contains(plainRaw, []byte("controlled_engineering")) {
		t.Fatalf("default profile handoff must omit controlled_engineering: %s", plainRaw)
	}

	invoke(t, root, 0, "profile", "controlled", "balanced", "on")
	invoke(t, root, 0, "start", "ctrl", "-", "Controlled task", "Implement")
	invoke(t, root, 0, "prepare", "ctrl", "--accept", "Minimal root-cause fix")
	ctrlRaw := invoke(t, root, 0, "handoff", "ctrl")
	var got handoffOutput
	if err := json.Unmarshal(ctrlRaw, &got); err != nil {
		t.Fatalf("unmarshal handoff: %v\n%s", err, ctrlRaw)
	}
	if !got.ControlledEngineering || !bytes.Contains(ctrlRaw, []byte(`"controlled_engineering": true`)) {
		t.Fatalf("expected controlled_engineering=true in handoff, got: %s", ctrlRaw)
	}
}

func assertHandoffError(t *testing.T, root, want string, args ...string) {
	t.Helper()
	var out, stderr bytes.Buffer
	if code := run(root, args, &out, &stderr); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), want) {
		t.Fatalf("expected error %q, got code %d, stdout %s, stderr %s", want, code, &out, &stderr)
	}
	if _, err := os.Stat(filepath.Join(fixtureTaskDir(t, root, "stock"), "handoff.json")); !os.IsNotExist(err) {
		t.Fatalf("handoff must not create a second record: %v", err)
	}
}

type handoffOutput struct {
	TaskID                string `json:"task_id"`
	Host                  string
	Profile               string
	Role                  string
	Model                 string
	Effort                string
	ControlledEngineering bool `json:"controlled_engineering"`
	Objective             string
	NextStep   string   `json:"next_step"`
	Criteria   []string `json:"acceptance_criteria"`
	Preserve   []string
	References []struct{ Path, Reason string }
	Stack      []struct{ Name, Source string }
	Checks     []struct {
		Source string
		Argv   []string
	} `json:"planned_checks"`
}
