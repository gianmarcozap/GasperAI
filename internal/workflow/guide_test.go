package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuidePrepareWritesPortableMarkdownAndHandoffFollowsIt(t *testing.T) {
	root := fixture(t)
	write(t, root, "stock.go", "package stock\n")
	write(t, root, "Makefile", "test:\n\tgo test ./...\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Prepare the fix")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Restore once", "--preserve", "Keep the API shape", "--ref", "stock.go", "Reuse existing inventory updates")
	path := filepath.Join(root, "gasper", "changes", "stock.md")
	raw := readGuideTestBytes(t, path)
	for _, expected := range []string{"<!-- gasperai:change-guide/v1 -->", "## All Needed Context", "## Implementation Blueprint", "## Validation Loop", "- [ ] Restore once", "stock.go", "Makefile:test"} {
		if !bytes.Contains(raw, []byte(expected)) {
			t.Fatalf("guide is missing %q: %s", expected, raw)
		}
	}
	dir := fixtureTaskDir(t, root, "stock")
	if _, err := os.Stat(filepath.Join(dir, "preparation.json")); !os.IsNotExist(err) {
		t.Fatalf("new preparation must not duplicate the guide: %v", err)
	}
	edited := strings.Replace(string(raw), "- [ ] Restore once", "- [ ] Restore once even on retry", 1) + "\n## Local Notes\n\nKeep this note.\n"
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	invoke(t, root, 0, "checkpoint", "stock", "Implement idempotency")
	for _, args := range [][]string{{"handoff", "stock", "--check", "Makefile:test"}, {"resume", "stock"}} {
		out := invoke(t, root, 0, args...)
		if !bytes.Contains(out, []byte("Restore once even on retry")) || !bytes.Contains(out, []byte("Implement idempotency")) {
			t.Fatalf("%s did not use updated guide content: %s", args[0], out)
		}
	}
	if !bytes.Contains(readGuideTestBytes(t, path), []byte("Keep this note.")) {
		t.Fatal("checkpoint removed notes outside its section")
	}
	invoke(t, root, 0, "prepare", "stock", "--accept", "Only first cancellation restores stock")
	after := readGuideTestBytes(t, path)
	if !bytes.Contains(after, []byte("Keep this note.")) || !bytes.Contains(after, []byte("Implement idempotency")) ||
		!bytes.Contains(after, []byte("Only first cancellation restores stock")) {
		t.Fatalf("refresh lost the next step, notes, or new criteria: %s", after)
	}
}

func TestGuideCanBeHandedOffFromAnotherWorkspaceWithoutLocalTask(t *testing.T) {
	first := fixture(t)
	invoke(t, first, 0, "start", "stock", "-", "Restore stock once", "Implement the fix")
	invoke(t, first, 0, "prepare", "stock", "--accept", "Restore once")
	raw := readGuideTestBytes(t, filepath.Join(first, "gasper", "changes", "stock.md"))

	other := fixture(t)
	d := filepath.Join(other, "gasper", "changes")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, d, "stock.md", string(raw))
	out := invoke(t, other, 0, "handoff", "stock")
	var assignment handoffOutput
	if err := json.Unmarshal(out, &assignment); err != nil || assignment.Model != "gpt-6.2-sol" || assignment.Objective != "Restore stock once" || assignment.NextStep != "Implement the fix" {
		t.Fatalf("unexpected portable assignment: %s (%v)", out, err)
	}
	if _, err := os.Stat(fixtureTaskDir(t, other, "stock")); !os.IsNotExist(err) {
		t.Fatalf("handoff unexpectedly created a local task: %v", err)
	}
}

func TestGuideInvalidContentDoesNotFallBackToOldPreparation(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Prepare the fix")
	dir := fixtureTaskDir(t, root, "stock")
	write(t, dir, "preparation.json", `{"objective":"Legacy plan","acceptance_criteria":["Legacy criterion"],"repository":{}}`)
	if out := invoke(t, root, 0, "handoff", "stock"); !bytes.Contains(out, []byte("Legacy criterion")) {
		t.Fatalf("old preparation is no longer readable: %s", out)
	}
	guides := filepath.Join(root, "gasper", "changes")
	if err := os.MkdirAll(guides, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, guides, "stock.md", "# Broken guide\n")
	assertHandoffError(t, root, "guide", "handoff", "stock")
}

func readGuideTestBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
