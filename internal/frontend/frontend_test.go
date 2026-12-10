package frontend

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticAuditDetectsOverMockingAndDesignDrift(t *testing.T) {
	root := t.TempDir()
	// Repo has DESIGN.md -> drift check enabled
	if err := os.WriteFile(filepath.Join(root, "DESIGN.md"), []byte("# Design System\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	feDir := filepath.Join(root, "web", "frontend")
	srcDir := filepath.Join(feDir, "src", "features", "projects")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feDir, "package.json"), []byte(`{"name":"web"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Test file mocking ./api
	testSrc := `import { vi } from "vitest";
vi.mock("./api", () => ({ listProjects: vi.fn() }));
`
	if err := os.WriteFile(filepath.Join(srcDir, "ProjectsPage.test.tsx"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Component with 6 raw inline style blocks despite DESIGN.md
	compSrc := `export function ProjectsPage() {
  return (
    <div style={{ padding: 12 }}>
      <h1 style={{ margin: 0 }}>Projects</h1>
      <p style={{ opacity: 0.7 }}>Sub</p>
      <div style={{ display: "flex" }}>
        <span style={{ color: "red" }}>A</span>
        <span style={{ color: "blue" }}>B</span>
      </div>
    </div>
  );
}
`
	if err := os.WriteFile(filepath.Join(srcDir, "ProjectsPage.tsx"), []byte(compSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	code, err := RunCLI(root, []string{"check", "feat-projects", "--skip-typecheck", "--skip-build"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected PASS with warnings, got code=%d err=%v out=%s", code, err, buf.String())
	}

	var report Report
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if !report.HasDesignMD || report.ReceiptHash == "" {
		t.Fatalf("unexpected report metadata: %+v", report)
	}
	ids := map[string]bool{}
	for _, f := range report.Findings {
		ids[f.ID] = true
	}
	if !ids["FE003_OVER_MOCKING"] {
		t.Errorf("expected FE003_OVER_MOCKING, got %+v", report.Findings)
	}
	if !ids["FE004_DESIGN_DRIFT"] {
		t.Errorf("expected FE004_DESIGN_DRIFT, got %+v", report.Findings)
	}
}

func runFrontendGitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestFrontendStaticAuditAtCommitReadsPinnedVersionDesignMDAndTracksSkipped(t *testing.T) {
	root := t.TempDir()
	runFrontendGitFixture(t, root, "init", "-b", "main")
	runFrontendGitFixture(t, root, "config", "user.email", "test@gasperai.local")
	runFrontendGitFixture(t, root, "config", "user.name", "GasperAI Test")

	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runFrontendGitFixture(t, root, "add", "README.md")
	runFrontendGitFixture(t, root, "commit", "-m", "initial")
	commitBase := runFrontendGitFixture(t, root, "rev-parse", "HEAD")

	feDir := filepath.Join(root, "web", "frontend")
	srcDir := filepath.Join(feDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "DESIGN.md"), []byte("# Design System\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feDir, "package.json"), []byte(`{"name":"web"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mockTestA := "import { vi } from \"vitest\";\nvi.mock(\"./api-commit-a\", () => ({ list: vi.fn() }));\n"
	driftCompA := `export function Page() {
  return (
    <div style={{ padding: 8 }}>
      <h1 style={{ margin: 0 }}>CommitA</h1>
      <p style={{ opacity: 0.8 }}>A</p>
      <span style={{ color: "red" }}>1</span>
      <span style={{ color: "blue" }}>2</span>
      <span style={{ color: "green" }}>3</span>
    </div>
  );
}
`
	if err := os.WriteFile(filepath.Join(srcDir, "Page.test.tsx"), []byte(mockTestA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "Page.tsx"), []byte(driftCompA), 0o644); err != nil {
		t.Fatal(err)
	}
	runFrontendGitFixture(t, root, "add", ".")
	runFrontendGitFixture(t, root, "commit", "-m", "commitA with DESIGN.md and warnings")
	commitA := runFrontendGitFixture(t, root, "rev-parse", "HEAD")

	// Mutate live disk: remove DESIGN.md, clean source files, and add a distracting root package.json.
	if err := os.Remove(filepath.Join(root, "DESIGN.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"root-distractor"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "Page.test.tsx"), []byte("export const ok = true;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "Page.tsx"), []byte("export function Page() { return <main>Clean</main>; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	code, err := RunCLIAtCommit(root, commitBase, commitA, []string{"check", "fe-task", "--skip-typecheck", "--skip-build"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected commitA PASS with warnings, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportA Report
	if err := json.Unmarshal(buf.Bytes(), &reportA); err != nil {
		t.Fatalf("unmarshal reportA: %v", err)
	}
	if reportA.Status != "PASS" || reportA.FrontendDir != "web/frontend" || !reportA.HasDesignMD || reportA.CheckSource["static"] != SourceCommit {
		t.Fatalf("unexpected reportA metadata: %+v", reportA)
	}
	foundMockA, foundDriftA := false, false
	for _, f := range reportA.Findings {
		if f.Severity != SeverityWarning {
			t.Fatalf("expected warning severity, got %+v", f)
		}
		if f.ID == "FE003_OVER_MOCKING" && strings.Contains(f.Evidence, "./api-commit-a") {
			foundMockA = true
		}
		if f.ID == "FE004_DESIGN_DRIFT" && f.File == "web/frontend/src/Page.tsx" {
			foundDriftA = true
		}
	}
	if !foundMockA || !foundDriftA {
		t.Fatalf("expected commitA findings from pinned blobs, got %+v", reportA.Findings)
	}

	// Commit clean frontend without DESIGN.md as commitB.
	if err := os.Remove(filepath.Join(root, "package.json")); err != nil {
		t.Fatal(err)
	}
	runFrontendGitFixture(t, root, "add", "-A")
	runFrontendGitFixture(t, root, "commit", "-m", "commitB clean frontend without DESIGN.md")
	commitB := runFrontendGitFixture(t, root, "rev-parse", "HEAD")

	// CommitC changes only a non-JS/TS CSS file so --changed-only has 0 eligible static files.
	if err := os.WriteFile(filepath.Join(srcDir, "styles.css"), []byte("body { margin: 0; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runFrontendGitFixture(t, root, "add", "web/frontend/src/styles.css")
	runFrontendGitFixture(t, root, "commit", "-m", "commitC css only")
	commitC := runFrontendGitFixture(t, root, "rev-parse", "HEAD")

	// Poison live worktree with DESIGN.md, drift, and untracked mocked test.
	if err := os.WriteFile(filepath.Join(root, "DESIGN.md"), []byte("# Live Design\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "Page.tsx"), []byte(driftCompA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "Live.test.tsx"), []byte("vi.mock(\"./session-live\", () => ({}));\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// commitB changed-only reads clean commitB blobs and ignores poisoned live files.
	buf.Reset()
	code, err = RunCLIAtCommit(root, commitA, commitB, []string{"check", "fe-task", "--changed-only", "--skip-typecheck", "--skip-build"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected commitB clean PASS, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportB Report
	if err := json.Unmarshal(buf.Bytes(), &reportB); err != nil {
		t.Fatalf("unmarshal reportB: %v", err)
	}
	if reportB.Status != "PASS" || reportB.HasDesignMD || reportB.CheckSource["static"] != SourceCommit || len(reportB.Findings) != 0 {
		t.Fatalf("expected clean commitB report, got %+v", reportB)
	}

	// commitC changed-only has 0 eligible JS/TS files -> static recorded as skipped.
	buf.Reset()
	code, err = RunCLIAtCommit(root, commitB, commitC, []string{"check", "fe-task", "--changed-only", "--skip-typecheck", "--skip-build"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected commitC SKIPPED, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportC Report
	if err := json.Unmarshal(buf.Bytes(), &reportC); err != nil {
		t.Fatalf("unmarshal reportC: %v", err)
	}
	if reportC.Status != "SKIPPED" || reportC.CheckSource["static"] != SourceSkipped {
		t.Fatalf("expected static skipped on commitC, got %+v", reportC)
	}

	// Standalone check (empty commit) preserves live worktree auditing.
	buf.Reset()
	code, err = RunCLI(root, []string{"check", "--skip-typecheck", "--skip-build"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected standalone live PASS with warnings, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportLive Report
	if err := json.Unmarshal(buf.Bytes(), &reportLive); err != nil {
		t.Fatalf("unmarshal reportLive: %v", err)
	}
	if !reportLive.HasDesignMD || reportLive.CheckSource["static"] != SourceWorktree {
		t.Fatalf("expected standalone worktree provenance + live DESIGN.md, got %+v", reportLive)
	}
	foundLiveMock, foundLiveDrift := false, false
	for _, f := range reportLive.Findings {
		if f.ID == "FE003_OVER_MOCKING" && strings.Contains(f.Evidence, "./session-live") {
			foundLiveMock = true
		}
		if f.ID == "FE004_DESIGN_DRIFT" {
			foundLiveDrift = true
		}
	}
	if !foundLiveMock || !foundLiveDrift {
		t.Fatalf("expected standalone check to audit live files, got %+v", reportLive.Findings)
	}
}
