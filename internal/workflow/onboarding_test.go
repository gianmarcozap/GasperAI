package workflow

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitNewCreatesOnlyProjectBrief(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(t.TempDir(), "state")
	t.Setenv("GASPERAI_STATE_DIR", state)
	got := invoke(t, root, 0, "init", "new")
	if !bytes.Contains(got, []byte("GASPER_PROJECT.md")) {
		t.Fatalf("missing output path: %s", got)
	}
	brief := projectBrief(t, root)
	for _, section := range []string{"## Project goal", "## Stack and conventions", "## Validation"} {
		if !strings.Contains(brief, section) {
			t.Fatalf("missing %q: %s", section, brief)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "GASPER_PROJECT.md" {
		t.Fatalf("expected only the brief, got %v (%v)", entries, err)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("init must not create task state: %v", err)
	}
	write(t, root, "GASPER_PROJECT.md", "Human edits\n")
	var out, stderr bytes.Buffer
	if code := run(root, []string{"init", "legacy"}, &out, &stderr); code != 1 || out.Len() != 0 ||
		!strings.Contains(stderr.String(), "already exists") || projectBrief(t, root) != "Human edits\n" {
		t.Fatalf("existing brief must be preserved: %d, %q, %q", code, &out, &stderr)
	}
}

func TestInitLegacyRecordsEvidenceAndLeavesProjectAlone(t *testing.T) {
	root := fixture(t)
	files := map[string]string{
		"go.mod": "module example.org/legacy\n", "AGENTS.md": "Private instruction text\n",
		".editorconfig": "root = true\n", "Makefile": "test:\n\tfixture-command-that-must-not-run\n",
		"internal/stock/stock_test.go": "package stock\n", "tests/e2e/checkout.spec.ts": "// example\n",
		"node_modules/vendor/skip.spec.ts": "// ignore\n", "internal/far/too/deep/skip_test.go": "package deep\n",
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, root, name, content)
	}
	invoke(t, root, 0, "init", "legacy")
	brief := projectBrief(t, root)
	for _, marker := range []string{"go.mod", "AGENTS.md", ".editorconfig", "Makefile:test", "internal/stock/stock_test.go", "tests/e2e/checkout.spec.ts", "unverified"} {
		if !strings.Contains(brief, marker) {
			t.Fatalf("missing evidence %q: %s", marker, brief)
		}
	}
	for _, marker := range []string{"Private instruction text", "fixture-command-that-must-not-run", "skip.spec.ts", "skip_test.go"} {
		if strings.Contains(brief, marker) {
			t.Fatalf("unexpected content %q: %s", marker, brief)
		}
	}
	for name, expected := range files {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != expected {
			t.Fatalf("project file changed: %s (%v)", name, err)
		}
	}
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Inspect existing tests")
	result := invoke(t, root, 0, "prepare", "stock", "--accept", "Stock is restored once", "--ref", "GASPER_PROJECT.md", "Reuse existing project conventions")
	if !bytes.Contains(result, []byte("GASPER_PROJECT.md")) {
		t.Fatalf("prepared change did not link the project brief: %s", result)
	}
}

func projectBrief(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "GASPER_PROJECT.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
