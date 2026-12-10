package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPrepareEmptyWorkspaceDoesNotInventContext(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock on cancellation", "Prepare the change")
	before := invoke(t, root, 0, "resume", "stock")
	if bytes.Contains(before, []byte(`"preparation"`)) {
		t.Fatalf("unexpected preparation for an unprepared task: %s", before)
	}

	saved := invoke(t, root, 0, "prepare", "stock", "--accept", "Repeated cancellation restores stock only once")
	prep := decodePreparation(t, saved)
	if prep.Objective != "Restore stock on cancellation" || !slices.Equal(prep.Criteria, []string{"Repeated cancellation restores stock only once"}) {
		t.Fatalf("unexpected change intent: %s", saved)
	}
	if len(prep.Repository.Stack)+len(prep.Repository.Guidance)+len(prep.Repository.Checks) != 0 {
		t.Fatalf("empty workspace should not produce repository facts: %s", saved)
	}
	assertPreparedResume(t, root, saved)
}

func TestPrepareLegacyWorkspaceUsesDeclaredChecksAndReferences(t *testing.T) {
	root := fixture(t)
	write(t, root, "go.mod", "module legacy\n")
	write(t, root, "AGENTS.md", "Use existing inventory services.\n")
	write(t, root, "Makefile", ".PHONY: test lint\ntest: ## Run tests\n\tgo test ./...\nlint:\n\tgo vet ./...\n")
	if err := os.Mkdir(filepath.Join(root, "inventory"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, root, "inventory/stock.go", "package inventory\n")
	invoke(t, root, 0, "start", "stock", "-", "Prevent duplicate stock restore", "Prepare the change")
	saved := invoke(t, root, 0, "prepare", "stock",
		"--accept", "Restoration is idempotent",
		"--preserve", "Keep the cancellation response unchanged",
		"--ref", "inventory/stock.go", "Reuse the existing stock update")
	prep := decodePreparation(t, saved)
	if !slices.Equal(prep.Preserve, []string{"Keep the cancellation response unchanged"}) || len(prep.References) != 1 || prep.References[0].Path != "inventory/stock.go" || prep.References[0].Reason != "Reuse the existing stock update" {
		t.Fatalf("legacy invariants or references were lost: %s", saved)
	}
	if len(prep.Repository.Stack) != 1 || prep.Repository.Stack[0].Name != "go" || prep.Repository.Stack[0].Source != "go.mod" ||
		!slices.Equal(prep.Repository.Guidance, []string{"AGENTS.md"}) || len(prep.Repository.Checks) != 2 {
		t.Fatalf("unexpected repo context: %s", saved)
	}
	for _, check := range prep.Repository.Checks {
		if !slices.Equal(check.Argv, []string{"make", "-f", "Makefile", check.Name}) || check.Source != "Makefile:"+check.Name {
			t.Fatalf("unexpected declared check: %+v", check)
		}
	}
	assertPreparedResume(t, root, saved)
}

func TestPrepareDeclaresOnlyPackageScriptsWithKnownManager(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Add stock screen", "Prepare the change")
	write(t, root, "package.json", `{"scripts":{"test":"vitest run"}}`)
	result := decodePreparation(t, invoke(t, root, 0, "prepare", "stock", "--accept", "Screen renders"))
	if len(result.Repository.Stack) != 1 || len(result.Repository.Checks) != 0 {
		t.Fatalf("package manifest without a manager is not a runnable check: %+v", result)
	}
	write(t, root, "package.json", `{"packageManager":"pnpm@10","scripts":{"test":"vitest run","build":""}}`)
	result = decodePreparation(t, invoke(t, root, 0, "prepare", "stock", "--accept", "Screen renders"))
	checks := result.Repository.Checks
	if len(checks) != 1 || !slices.Equal(checks[0].Argv, []string{"pnpm", "run", "test"}) || checks[0].Source != "package.json#scripts.test" {
		t.Fatalf("unexpected declared scripts: %+v", checks)
	}
}

func TestPrepareRegistersExplicitPackageScriptWithoutModifyingManifest(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Validate contract", "Run contract tests")
	manifest := `{"scripts":{"test:contract":"node schema.test.mjs","test":"node unit.mjs"}}`
	write(t, root, "package.json", manifest)

	saved := invoke(t, root, 0, "prepare", "stock", "--accept", "Contract tests pass", "--script", "npm", "test:contract")
	result := decodePreparation(t, saved)
	if len(result.Repository.Checks) != 1 ||
		result.Repository.Checks[0].Name != "test:contract" ||
		result.Repository.Checks[0].Source != "package.json#scripts.test:contract" ||
		!slices.Equal(result.Repository.Checks[0].Argv, []string{"npm", "run", "test:contract"}) {
		t.Fatalf("unexpected registered script check: %+v", result.Repository.Checks)
	}
	assertPreparedResume(t, root, saved)

	afterManifest, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil || string(afterManifest) != manifest {
		t.Fatalf("prepare modified package.json: %v %s", err, afterManifest)
	}

	// Rejects missing script, unsupported manager, invalid script name, duplicates, and conflicting packageManager.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing script", []string{"prepare", "stock", "--accept", "ok", "--script", "npm", "test:missing"}, "does not declare script"},
		{"unsupported manager", []string{"prepare", "stock", "--accept", "ok", "--script", "pip", "test:contract"}, "supported package manager"},
		{"invalid script name", []string{"prepare", "stock", "--accept", "ok", "--script", "npm", "bad script!"}, "valid script name"},
		{"duplicate script", []string{"prepare", "stock", "--accept", "ok", "--script", "npm", "test:contract", "--script", "npm", "test:contract"}, "already registered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			if code := run(root, tc.args, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("expected error %q, got code=%d stderr=%q", tc.want, code, &stderr)
			}
		})
	}

	write(t, root, "package.json", `{"packageManager":"pnpm@10","scripts":{"test:contract":"node schema.test.mjs"}}`)
	var out, stderr bytes.Buffer
	if code := run(root, []string{"prepare", "stock", "--accept", "ok", "--script", "npm", "test:contract"}, &out, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), `declares packageManager "pnpm", not "npm"`) {
		t.Fatalf("expected conflicting packageManager refusal, got code=%d stderr=%q", code, &stderr)
	}
}

func TestPrepareRegistersExplicitGoTestAndVetChecks(t *testing.T) {
	root := fixture(t)
	write(t, root, "go.mod", "module example.com/app\n")
	invoke(t, root, 0, "start", "go-check", "-", "Check go script registration", "Prepare")
	saved := invoke(t, root, 0, "prepare", "go-check", "--accept", "Tests and vet pass", "--script", "go", "test", "--script", "go", "vet")
	prep := decodePreparation(t, saved)
	if len(prep.Repository.Checks) != 2 ||
		prep.Repository.Checks[0].Source != "go.mod#go.test" ||
		!slices.Equal(prep.Repository.Checks[0].Argv, []string{"go", "test", "./..."}) ||
		prep.Repository.Checks[1].Source != "go.mod#go.vet" ||
		!slices.Equal(prep.Repository.Checks[1].Argv, []string{"go", "vet", "./..."}) {
		t.Fatalf("unexpected go checks: %s", saved)
	}
	if got, err := verifyDeclaration(root, declaredCheck{Name: "test", Source: "go.mod#go.test", Argv: []string{"go", "test", "./..."}}); err != nil || got != "go.mod" {
		t.Fatalf("verifyDeclaration failed for go.mod#go.test: got=%q err=%v", got, err)
	}
	var out, stderr bytes.Buffer
	if code := run(root, []string{"prepare", "go-check", "--accept", "ok", "--script", "go", "install"}, &out, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "supports only test or vet") {
		t.Fatalf("expected unsupported go script refusal, got code=%d stderr=%q", code, &stderr)
	}
}

func TestPrepareRejectsInvalidReferencesWithoutReplacingPlan(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Preserve current rules", "Prepare the change")
	saved := invoke(t, root, 0, "prepare", "stock", "--accept", "Preserve inventory counts")
	invoke(t, root, 1, "prepare", "stock", "--accept", "Changed", "--ref", "../outside.go", "Not in workspace")
	invoke(t, root, 1, "prepare", "stock", "--preserve", "Missing acceptance criteria")
	assertPreparedResume(t, root, saved)
}

type preparedOutput struct {
	Objective  string   `json:"objective"`
	Criteria   []string `json:"acceptance_criteria"`
	Preserve   []string `json:"preserve"`
	References []struct {
		Path, Reason string
	}
	Repository struct {
		Stack    []struct{ Name, Source string }
		Guidance []string
		Checks   []struct {
			Name, Source string
			Argv         []string
		}
	}
}

func decodePreparation(t *testing.T, data []byte) preparedOutput {
	t.Helper()
	var value preparedOutput
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("invalid preparation JSON: %v: %s", err, data)
	}
	return value
}

func assertPreparedResume(t *testing.T, root string, want []byte) {
	t.Helper()
	var resumed struct {
		Preparation json.RawMessage
		Checks      []json.RawMessage
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "stock"), &resumed); err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, resumed.Preparation); err != nil {
		t.Fatalf("invalid saved preparation: %v", err)
	}
	var expected bytes.Buffer
	if err := json.Compact(&expected, want); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(compact.Bytes(), expected.Bytes()) || len(resumed.Checks) != 0 {
		t.Fatalf("resume changed preparation or created test evidence: %s", compact.Bytes())
	}
}
