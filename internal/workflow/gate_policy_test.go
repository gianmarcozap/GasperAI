package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/backend"
	"github.com/gianmarcozap/GasperAI/internal/frontend"
	"github.com/gianmarcozap/GasperAI/internal/pr"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type closedGateOutput struct{}

func (closedGateOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestIgnoredBackendPolicyCannotRedirectVerifiedDelivery(t *testing.T) {
	root := initWorkflowGitRepo(t)
	write(t, root, ".gitignore", "gasper/changes/\ngasper/backend.json\nmigrations/local-only.sql\n")
	gitTaskFixture(t, root, "add", ".gitignore")
	gitTaskFixture(t, root, "commit", "-m", "ignore local runtime configuration")
	const id = "policy-fixture"
	invoke(t, root, 0, "start", id, "-", "Add a migration", "Verify", "--worktree")
	dir := fixtureTaskDir(t, root, id)
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { invoke(t, root, 0, "finish", id, "--discard") })
	checkout := task.WorktreePath
	if err := os.Mkdir(filepath.Join(checkout, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	// First commit an unsafe migration to confirm a closed output pipe still persists the failure receipt.
	write(t, checkout, "migrations/001.sql", "CREATE INDEX unverified ON fixture (id);\n")
	gitTaskFixture(t, checkout, "add", "migrations/001.sql")
	gitTaskFixture(t, checkout, "commit", "-m", "add unsafe fixture migration")
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, closedGateOutput{}); code != 1 || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("closed output exit=%d error=%v", code, err)
	}
	assertDeliveryRefused(t, root, "backend:db failed", "finish", id, "--merge")

	write(t, checkout, "migrations/001.sql", "CREATE TABLE fixture (id int);\n")
	gitTaskFixture(t, checkout, "add", "migrations/001.sql")
	gitTaskFixture(t, checkout, "commit", "-m", "fix fixture migration")
	invoke(t, root, 0, "prepare", id, "--accept", "Test passes", "--script", "go", "test")
	invoke(t, root, 0, "verify", id, "--locked", "go.mod#go.test", "fixture.go")
	approveFixture(t, root, id, "standard", "migrations/001.sql")
	if code, err := RunGate(root, "backend", []string{"check", id}, io.Discard); code != 0 || err != nil {
		t.Fatalf("backend exit=%d error=%v", code, err)
	}
	status := func() deliveryReport {
		t.Helper()
		var report struct {
			Delivery deliveryReport `json:"delivery"`
		}
		if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &report); err != nil {
			t.Fatal(err)
		}
		return report.Delivery
	}
	ready := status()
	if ready.Status != "ready" {
		t.Fatalf("default policy did not pass: %+v", ready)
	}
	// An ignored live migration file must not affect the commit-pinned db gate.
	write(t, checkout, "migrations/local-only.sql", "CREATE INDEX unverified ON fixture (id);\n")
	var pinnedOut bytes.Buffer
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, &pinnedOut); code != 0 || err != nil {
		t.Fatalf("pinned db gate read ignored live file: exit=%d error=%v out=%s", code, err, pinnedOut.String())
	}
	var pinnedReport backend.Report
	if err := json.Unmarshal(pinnedOut.Bytes(), &pinnedReport); err != nil {
		t.Fatalf("unmarshal pinned report: %v", err)
	}
	if pinnedReport.Status != "PASS" || pinnedReport.Summary.Passed != 1 || len(pinnedReport.Findings) != 0 {
		t.Fatalf("expected clean PASS from pinned commit, got %+v", pinnedReport)
	}
	if err := os.Remove(filepath.Join(checkout, "migrations", "local-only.sql")); err != nil {
		t.Fatal(err)
	}

	// An unreadable configuration must invalidate an earlier pass as well.
	configDir := filepath.Join(checkout, "gasper", "backend.json")
	if err := os.Mkdir(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 1 || err == nil {
		t.Fatalf("unreadable configuration exit=%d error=%v", code, err)
	}
	if unreadable := status(); unreadable.Candidate != ready.Candidate || !hasDeliveryNext(unreadable, "backend:policy", "failed", "fix gasper/backend.json") {
		t.Fatalf("resume lost the candidate or recovery step: %+v", unreadable)
	}
	if err := os.Remove(configDir); err != nil {
		t.Fatal(err)
	}
	assertDeliveryRefused(t, root, "backend:db failed", "finish", id, "--merge")
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 0 || err != nil {
		t.Fatalf("backend recovery exit=%d error=%v", code, err)
	}

	write(t, checkout, "gasper/backend.json", `{"migrations_dir":"elsewhere","endpoints":[{"method":"GET","path":"/changed"}]}`)
	if current := status(); current.Status != "blocked" || current.Candidate != ready.Candidate {
		t.Fatalf("ignored policy changed delivery for the same commit: %+v", current)
	}
	assertDeliveryRefused(t, root, "backend:policy uncommitted", "pr", id, "create")
	assertDeliveryRefused(t, root, "backend:policy uncommitted", "finish", id, "--merge")

	// A successful check under an ignored override also cannot satisfy
	// automatic discovery when the override is removed.
	write(t, checkout, "gasper/backend.json", `{"migrations_dir":"migrations"}`)
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "db"}, io.Discard); code != 0 || err != nil {
		t.Fatalf("overridden backend exit=%d error=%v", code, err)
	}
	if err := os.Remove(filepath.Join(checkout, "gasper", "backend.json")); err != nil {
		t.Fatal(err)
	}
	assertDeliveryRefused(t, root, "backend:db stale", "finish", id, "--merge")
}

func TestRootMigrationsRequireDatabaseEvidence(t *testing.T) {
	root := initWorkflowGitRepo(t)
	base, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "gasper"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, "gasper/backend.json", `{"migrations_dir":"."}`)
	write(t, root, "001.sql", "CREATE TABLE fixture (id int);\n")
	gitTaskFixture(t, root, "add", ".")
	gitTaskFixture(t, root, "commit", "-m", "create a root migration")
	candidate, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := worktree.ChangedFiles(root, base)
	if err != nil {
		t.Fatal(err)
	}
	report := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	dir, err := canonicalLocation(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := assessGates(root, dir, "root-migration", changes, &report); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(report, "backend:db", "missing", "gasperai backend check") {
		t.Fatalf("root migration skipped delivery gate: %+v", report.Requirements)
	}
}

func TestAssessGatesDerivesDBFromPinnedCommitAndBlocksGitErrors(t *testing.T) {
	root := initWorkflowGitRepo(t)
	base, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, "migrations/001.sql", "CREATE TABLE fixture (id int);\n")
	gitTaskFixture(t, root, "add", "migrations/001.sql")
	gitTaskFixture(t, root, "commit", "-m", "add migration")
	candidate, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := worktree.ChangedFilesBetween(root, base, candidate)
	if err != nil {
		t.Fatal(err)
	}
	// Remove migrations from the live worktree; delivery must still require db from the pinned commit.
	if err := os.RemoveAll(filepath.Join(root, "migrations")); err != nil {
		t.Fatal(err)
	}
	dir, err := canonicalLocation(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	report := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "pinned-db", changes, &report); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(report, "backend:db", "missing", "gasperai backend check") {
		t.Fatalf("assessGates did not derive backend:db from pinned commit: %+v", report.Requirements)
	}

	// A Git read error against an invalid commit must surface as a blocker instead of skipping db.
	badReport := deliveryReport{Candidate: "0000000000000000000000000000000000000000", Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "pinned-db", changes, &badReport); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(badReport, "backend:db", "failed", "unable to read candidate") {
		t.Fatalf("Git read error was not surfaced as a backend:db blocker: %+v", badReport.Requirements)
	}
}

func TestLegacyLiveDBPassReceiptIsHistoricalAndRequiresRerun(t *testing.T) {
	root := initWorkflowGitRepo(t)
	base, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, "migrations/001.sql", "CREATE TABLE fixture (id int);\n")
	gitTaskFixture(t, root, "add", "migrations/001.sql")
	gitTaskFixture(t, root, "commit", "-m", "add safe migration")
	candidate, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := worktree.ChangedFilesBetween(root, base, candidate)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := canonicalLocation(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gateDir := filepath.Join(dir, "gates")
	if err := os.MkdirAll(gateDir, 0o700); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC().Add(-2 * time.Minute)
	if err := writeJSON(gateDir, "", gateReceipt{
		Candidate:     candidate,
		Base:          base,
		BackendConfig: "automatic",
		Backend:       map[string]string{"db": "PASS"},
		StartedAt:     t0,
	}); err != nil {
		t.Fatal(err)
	}
	legacyReport := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "legacy-db", changes, &legacyReport); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(legacyReport, "backend:db", "stale", "gasperai backend check") {
		t.Fatalf("legacy live db PASS was not treated as stale: %+v", legacyReport.Requirements)
	}

	if err := writeJSON(gateDir, "", gateReceipt{
		Candidate:     candidate,
		Base:          base,
		BackendConfig: "automatic",
		Backend:       map[string]string{"db": "PASS"},
		BackendSource: map[string]string{"db": backend.SourceWorktree},
		StartedAt:     t0.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	worktreeReport := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "legacy-db", changes, &worktreeReport); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(worktreeReport, "backend:db", "stale", "gasperai backend check") {
		t.Fatalf("worktree-sourced db PASS was not treated as stale: %+v", worktreeReport.Requirements)
	}

	if err := writeJSON(gateDir, "", gateReceipt{
		Candidate:     candidate,
		Base:          base,
		BackendConfig: "automatic",
		Backend:       map[string]string{"db": "PASS"},
		BackendSource: map[string]string{"db": backend.SourceCommit},
		StartedAt:     t0.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	pinnedReport := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "legacy-db", changes, &pinnedReport); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(pinnedReport, "backend:db", "passed", "") {
		t.Fatalf("commit-sourced db PASS did not satisfy delivery: %+v", pinnedReport.Requirements)
	}
}

func TestOpenAPIReceiptProvenanceInAssessGates(t *testing.T) {
	t.Run("openapi_spec_requires_commit_provenance_and_accepts_mixed_receipt", func(t *testing.T) {
		root := initWorkflowGitRepo(t)
		base, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "gasper"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, root, "gasper/backend.json", `{"openapi_spec":"openapi.json","endpoints":[{"name":"health","method":"GET","path":"/health","expect_status":200}]}`)
		write(t, root, "openapi.json", `{"paths":{"/health":{"get":{}}}}`)
		gitTaskFixture(t, root, "add", "gasper/backend.json", "openapi.json")
		gitTaskFixture(t, root, "commit", "-m", "add openapi spec and health endpoint")
		candidate, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		configDigest, _, err := backendConfigDigest(root)
		if err != nil {
			t.Fatal(err)
		}
		changes, err := worktree.ChangedFilesBetween(root, base, candidate)
		if err != nil {
			t.Fatal(err)
		}
		dir, err := canonicalLocation(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		gateDir := filepath.Join(dir, "gates")
		if err := os.MkdirAll(gateDir, 0o700); err != nil {
			t.Fatal(err)
		}

		t0 := time.Now().UTC().Add(-4 * time.Minute)
		// Historical live-spec PASS without check provenance must be stale and show rerun command.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate:     candidate,
			Base:          base,
			BackendConfig: configDigest,
			Backend:       map[string]string{"api": "PASS"},
			BackendSource: map[string]string{"api": backend.SourceWorktree + "+" + backend.SourceExternalHTTP},
			StartedAt:     t0,
		}); err != nil {
			t.Fatal(err)
		}
		historical := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "api-task", changes, &historical); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(historical, "backend:api", "stale", "gasperai backend check api-task --base main --only api") {
			t.Fatalf("historical live OpenAPI PASS was not marked stale: %+v", historical.Requirements)
		}

		// Worktree-sourced api.openapi must also stay stale.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate:     candidate,
			Base:          base,
			BackendConfig: configDigest,
			Backend:       map[string]string{"api": "PASS"},
			BackendSource: map[string]string{"api": backend.SourceWorktree + "+" + backend.SourceExternalHTTP},
			BackendChecks: map[string]string{"api.openapi": backend.SourceWorktree, "api.http": backend.SourceExternalHTTP},
			StartedAt:     t0.Add(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		worktreeSpec := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "api-task", changes, &worktreeSpec); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(worktreeSpec, "backend:api", "stale", "gasperai backend check api-task --base main --only api") {
			t.Fatalf("worktree-sourced OpenAPI PASS was not marked stale: %+v", worktreeSpec.Requirements)
		}

		// Valid mixed receipt (commit OpenAPI + external HTTP) satisfies delivery.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate:     candidate,
			Base:          base,
			BackendConfig: configDigest,
			Backend:       map[string]string{"api": "PASS"},
			BackendSource: map[string]string{"api": backend.SourceCommit + "+" + backend.SourceExternalHTTP},
			BackendChecks: map[string]string{"api.openapi": backend.SourceCommit, "api.http": backend.SourceExternalHTTP},
			StartedAt:     t0.Add(2 * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		mixed := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "api-task", changes, &mixed); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(mixed, "backend:api", "passed", "") {
			t.Fatalf("valid mixed OpenAPI+HTTP PASS did not satisfy delivery: %+v", mixed.Requirements)
		}

		// Newer FAIL receipt still overrides the earlier valid PASS.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate:     candidate,
			Base:          base,
			BackendConfig: configDigest,
			Backend:       map[string]string{"api": "FAIL"},
			StartedAt:     t0.Add(3 * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		failed := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "api-task", changes, &failed); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(failed, "backend:api", "failed", "gasperai backend check api-task --base main --only api") {
			t.Fatalf("newer api FAIL did not override valid mixed PASS: %+v", failed.Requirements)
		}
	})

	t.Run("http_only_api_preserves_pass_without_openapi_provenance", func(t *testing.T) {
		root := initWorkflowGitRepo(t)
		base, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "gasper"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, root, "gasper/backend.json", `{"endpoints":[{"name":"health","method":"GET","path":"/health","expect_status":200}]}`)
		gitTaskFixture(t, root, "add", "gasper/backend.json")
		gitTaskFixture(t, root, "commit", "-m", "add http-only endpoint policy")
		candidate, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		configDigest, _, err := backendConfigDigest(root)
		if err != nil {
			t.Fatal(err)
		}
		changes, err := worktree.ChangedFilesBetween(root, base, candidate)
		if err != nil {
			t.Fatal(err)
		}
		dir, err := canonicalLocation(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		gateDir := filepath.Join(dir, "gates")
		if err := os.MkdirAll(gateDir, 0o700); err != nil {
			t.Fatal(err)
		}

		t0 := time.Now().UTC().Add(-2 * time.Minute)
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate:     candidate,
			Base:          base,
			BackendConfig: configDigest,
			Backend:       map[string]string{"api": "PASS"},
			BackendSource: map[string]string{"api": backend.SourceExternalHTTP},
			BackendChecks: map[string]string{"api.http": backend.SourceExternalHTTP},
			StartedAt:     t0,
		}); err != nil {
			t.Fatal(err)
		}
		httpOnly := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "http-task", changes, &httpOnly); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(httpOnly, "backend:api", "passed", "") {
			t.Fatalf("HTTP-only api PASS did not satisfy delivery: %+v", httpOnly.Requirements)
		}

		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate:     candidate,
			Base:          base,
			BackendConfig: configDigest,
			Backend:       map[string]string{"api": "FAIL"},
			StartedAt:     t0.Add(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		httpFailed := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "http-task", changes, &httpFailed); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(httpFailed, "backend:api", "failed", "gasperai backend check http-task --base main --only api") {
			t.Fatalf("newer HTTP-only api FAIL did not override PASS: %+v", httpFailed.Requirements)
		}
	})
}

func TestSecReceiptProvenanceInAssessGates(t *testing.T) {
	root := initWorkflowGitRepo(t)
	base, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "gasper"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, "gasper/backend.json", `{"endpoints":[{"name":"invoice","method":"GET","path":"/invoices/1","auth_matrix":{"anon":401,"user_a":200}}]}`)
	write(t, root, "app.go", "package fixture\n")
	gitTaskFixture(t, root, "add", "gasper/backend.json", "app.go")
	gitTaskFixture(t, root, "commit", "-m", "add auth matrix and app file")
	candidate, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	configDigest, _, err := backendConfigDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := worktree.ChangedFilesBetween(root, base, candidate)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := canonicalLocation(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gateDir := filepath.Join(dir, "gates")
	if err := os.MkdirAll(gateDir, 0o700); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC().Add(-5 * time.Minute)
	// Historical live-worktree sec PASS without check_source must be stale.
	if err := writeJSON(gateDir, "", gateReceipt{
		Candidate:     candidate,
		Base:          base,
		BackendConfig: configDigest,
		Backend:       map[string]string{"sec": "PASS"},
		BackendSource: map[string]string{"sec": backend.SourceWorktree + "+" + backend.SourceExternalHTTP},
		StartedAt:     t0,
	}); err != nil {
		t.Fatal(err)
	}
	historical := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "sec-task", changes, &historical); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(historical, "backend:sec", "stale", "gasperai backend check sec-task --base main --only sec") {
		t.Fatalf("historical live sec PASS was not marked stale: %+v", historical.Requirements)
	}

	// Mixed receipt where --changed-only skipped the static scan must also stay stale.
	if err := writeJSON(gateDir, "", gateReceipt{
		Candidate:     candidate,
		Base:          base,
		BackendConfig: configDigest,
		Backend:       map[string]string{"sec": "PASS"},
		BackendSource: map[string]string{"sec": backend.SourceExternalHTTP},
		BackendChecks: map[string]string{"sec.secrets": backend.SourceSkipped, "sec.http": backend.SourceExternalHTTP},
		StartedAt:     t0.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	skippedStatic := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "sec-task", changes, &skippedStatic); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(skippedStatic, "backend:sec", "stale", "gasperai backend check sec-task --base main --only sec") {
		t.Fatalf("sec PASS with skipped static scan was not marked stale: %+v", skippedStatic.Requirements)
	}

	// Valid mixed receipt (commit static secrets + external HTTP) satisfies delivery.
	if err := writeJSON(gateDir, "", gateReceipt{
		Candidate:     candidate,
		Base:          base,
		BackendConfig: configDigest,
		Backend:       map[string]string{"sec": "PASS"},
		BackendSource: map[string]string{"sec": backend.SourceCommit + "+" + backend.SourceExternalHTTP},
		BackendChecks: map[string]string{"sec.secrets": backend.SourceCommit, "sec.http": backend.SourceExternalHTTP},
		StartedAt:     t0.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	mixed := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "sec-task", changes, &mixed); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(mixed, "backend:sec", "passed", "") {
		t.Fatalf("valid mixed sec PASS did not satisfy delivery: %+v", mixed.Requirements)
	}

	// Newer FAIL receipt overrides the valid mixed PASS.
	if err := writeJSON(gateDir, "", gateReceipt{
		Candidate:     candidate,
		Base:          base,
		BackendConfig: configDigest,
		Backend:       map[string]string{"sec": "FAIL"},
		StartedAt:     t0.Add(3 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	failed := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
	if err := assessGates(root, dir, "sec-task", changes, &failed); err != nil {
		t.Fatal(err)
	}
	if !hasDeliveryNext(failed, "backend:sec", "failed", "gasperai backend check sec-task --base main --only sec") {
		t.Fatalf("newer sec FAIL did not override valid mixed PASS: %+v", failed.Requirements)
	}
}

func TestFrontendReceiptProvenanceInAssessGates(t *testing.T) {
	t.Run("static_files_present_requires_commit_static_provenance", func(t *testing.T) {
		root := initWorkflowGitRepo(t)
		base, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		feSrc := filepath.Join(root, "web", "frontend", "src")
		if err := os.MkdirAll(feSrc, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, root, "web/frontend/package.json", `{"name":"web","scripts":{"build":"echo ok"}}`)
		write(t, root, "web/frontend/src/App.tsx", "export function App() { return <div>ok</div>; }\n")
		gitTaskFixture(t, root, "add", "web/frontend")
		gitTaskFixture(t, root, "commit", "-m", "add frontend app")
		candidate, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		changes, err := worktree.ChangedFilesBetween(root, base, candidate)
		if err != nil {
			t.Fatal(err)
		}
		dir, err := canonicalLocation(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		gateDir := filepath.Join(dir, "gates")
		if err := os.MkdirAll(gateDir, 0o700); err != nil {
			t.Fatal(err)
		}

		t0 := time.Now().UTC().Add(-5 * time.Minute)
		// Historical live-worktree PASS without static check_source must be stale.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate: candidate,
			Base:      base,
			Frontend: &frontend.Report{
				Status:      "PASS",
				FrontendDir: "web/frontend",
				ChecksRun:   []string{"build", "static"},
			},
			StartedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
		historical := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "fe-task", changes, &historical); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(historical, "frontend", "stale", "gasperai frontend check fe-task --base main") {
			t.Fatalf("historical live frontend PASS was not marked stale: %+v", historical.Requirements)
		}

		// Skipped static audit cannot satisfy delivery when static files exist in the commit.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate: candidate,
			Base:      base,
			Frontend: &frontend.Report{
				Status:      "PASS",
				FrontendDir: "web/frontend",
				ChecksRun:   []string{"build"},
				CheckSource: map[string]string{"build": frontend.SourceWorktree, "static": frontend.SourceSkipped},
			},
			StartedAt: t0.Add(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		skipped := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "fe-task", changes, &skipped); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(skipped, "frontend", "stale", "gasperai frontend check fe-task --base main") {
			t.Fatalf("frontend PASS with skipped static audit was not marked stale: %+v", skipped.Requirements)
		}

		// Valid receipt with worktree build + commit static satisfies delivery.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate: candidate,
			Base:      base,
			Frontend: &frontend.Report{
				Status:      "PASS",
				FrontendDir: "web/frontend",
				ChecksRun:   []string{"build", "static"},
				CheckSource: map[string]string{"build": frontend.SourceWorktree, "static": frontend.SourceCommit},
			},
			StartedAt: t0.Add(2 * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		valid := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "fe-task", changes, &valid); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(valid, "frontend", "passed", "") {
			t.Fatalf("valid commit-pinned frontend PASS did not satisfy delivery: %+v", valid.Requirements)
		}

		// Newer FAIL receipt overrides the valid PASS.
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate: candidate,
			Base:      base,
			Frontend: &frontend.Report{
				Status:      "FAIL",
				FrontendDir: "web/frontend",
				ChecksRun:   []string{"build", "static"},
				CheckSource: map[string]string{"build": frontend.SourceWorktree, "static": frontend.SourceCommit},
			},
			StartedAt: t0.Add(3 * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		failed := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "fe-task", changes, &failed); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(failed, "frontend", "failed", "gasperai frontend check fe-task --base main") {
			t.Fatalf("newer frontend FAIL did not override PASS: %+v", failed.Requirements)
		}
	})

	t.Run("no_static_files_accepts_skipped_static_with_passing_build", func(t *testing.T) {
		root := initWorkflowGitRepo(t)
		base, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "web", "frontend"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, root, "web/frontend/package.json", `{"name":"web","scripts":{"build":"echo ok"}}`)
		write(t, root, "web/frontend/index.html", "<html></html>\n")
		gitTaskFixture(t, root, "add", "web/frontend")
		gitTaskFixture(t, root, "commit", "-m", "add html-only frontend")
		candidate, err := worktree.Commit(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		changes, err := worktree.ChangedFilesBetween(root, base, candidate)
		if err != nil {
			t.Fatal(err)
		}
		dir, err := canonicalLocation(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		gateDir := filepath.Join(dir, "gates")
		if err := os.MkdirAll(gateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeJSON(gateDir, "", gateReceipt{
			Candidate: candidate,
			Base:      base,
			Frontend: &frontend.Report{
				Status:      "PASS",
				FrontendDir: "web/frontend",
				ChecksRun:   []string{"build"},
				CheckSource: map[string]string{"build": frontend.SourceWorktree, "static": frontend.SourceSkipped},
			},
			StartedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		rep := deliveryReport{Candidate: candidate, Base: "main", BaseCommit: base}
		if err := assessGates(root, dir, "fe-html", changes, &rep); err != nil {
			t.Fatal(err)
		}
		if !hasDeliveryNext(rep, "frontend", "passed", "") {
			t.Fatalf("frontend without JS/TS files should accept build PASS with skipped static: %+v", rep.Requirements)
		}
	})
}

func installFakeNPM(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	if runtime.GOOS == "windows" {
		script := "@echo off\r\nif not \"%GASPERAI_FAKE_NPM_FAIL%\"==\"\" (\r\n  echo fake build failure 1>&2\r\n  exit /b 1\r\n)\r\necho fake build ok\r\nexit /b 0\r\n"
		if err := os.WriteFile(filepath.Join(binDir, "npm.cmd"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		script := "#!/bin/sh\nif [ -n \"$GASPERAI_FAKE_NPM_FAIL\" ]; then\n  echo fake build failure >&2\n  exit 1\nfi\necho fake build ok\nexit 0\n"
		if err := os.WriteFile(filepath.Join(binDir, "npm"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestFrontendDeliveryE2EWithTempReposAndPRDouble(t *testing.T) {
	installFakeNPM(t)
	root := initWorkflowGitRepo(t)
	remoteBase, err := worktree.Commit(root, "main")
	if err != nil {
		t.Fatal(err)
	}

	const id = "fe-e2e"
	invoke(t, root, 0, "start", id, "-", "Ship frontend view", "Verify", "--worktree")
	dir := fixtureTaskDir(t, root, id)
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		t.Fatal(err)
	}
	checkout := task.WorktreePath
	if err := os.MkdirAll(filepath.Join(checkout, "web", "frontend", "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, checkout, "web/frontend/package.json", `{"name":"web","scripts":{"build":"echo ok"}}`)
	write(t, checkout, "web/frontend/src/App.tsx", "export function App() { return <main>v1</main>; }\n")
	gitTaskFixture(t, checkout, "add", "web/frontend")
	gitTaskFixture(t, checkout, "commit", "-m", "add frontend module")
	candidate1, err := worktree.Commit(checkout, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	invoke(t, root, 0, "prepare", id, "--accept", "Go and frontend pass", "--script", "go", "test")
	invoke(t, checkout, 0, "verify", id, "--locked", "go.mod#go.test", "fixture.go")
	approveFixture(t, root, id, "standard", "web/frontend/src/App.tsx")

	activeCandidate := candidate1
	pushed := false
	promoted := false
	origRunCommand := pr.RunCommand
	t.Cleanup(func() { pr.RunCommand = origRunCommand })
	pr.RunCommand = func(cmdDir, name string, args ...string) (string, error) {
		switch {
		case name == "git" && len(args) > 0 && args[0] == "ls-remote":
			return remoteBase + "\trefs/heads/main\n", nil
		case name == "git" && len(args) > 0 && args[0] == "push":
			want := activeCandidate + ":refs/heads/" + task.WorktreeBranch
			if args[len(args)-1] != want {
				return "", fmt.Errorf("expected pinned push %s, got %v", want, args)
			}
			pushed = true
			return "", nil
		case name == "gh" && len(args) > 1 && args[1] == "create":
			return "https://example.invalid/pull/42", nil
		case name == "gh" && len(args) > 1 && args[1] == "view":
			return fmt.Sprintf(`{"headRefOid":"%s","baseRefOid":"%s","isDraft":%t}`, activeCandidate, remoteBase, !promoted), nil
		case name == "gh" && len(args) > 1 && args[1] == "ready":
			promoted = true
			return "", nil
		case name == "gh" && len(args) > 1 && args[1] == "edit":
			if !strings.Contains(args[len(args)-1], "frontend") {
				return "", fmt.Errorf("PR body missing frontend gate: %s", args[len(args)-1])
			}
			return "https://example.invalid/pull/42", nil
		}
		return origRunCommand(cmdDir, name, args...)
	}

	resumeDelivery := func() deliveryReport {
		t.Helper()
		var state struct {
			Delivery deliveryReport `json:"delivery"`
		}
		if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &state); err != nil {
			t.Fatal(err)
		}
		return state.Delivery
	}

	// 1. Missing frontend evidence: resume shows rerun command; PR and merge both reject.
	if d := resumeDelivery(); d.Status != "blocked" || !hasDeliveryNext(d, "frontend", "missing", "gasperai frontend check "+id) {
		t.Fatalf("expected missing frontend in resume: %+v", d)
	}
	assertDeliveryRefused(t, root, "frontend missing", "pr", id, "create")
	assertDeliveryRefused(t, root, "frontend missing", "finish", id, "--merge")
	if pushed {
		t.Fatal("PR pushed with missing frontend evidence")
	}

	// 2. Failed frontend evidence: resume shows rerun command; PR and merge both reject.
	t.Setenv("GASPERAI_FAKE_NPM_FAIL", "1")
	if code, err := RunGate(root, "frontend", []string{"check", id}, io.Discard); code != 1 || err != nil {
		t.Fatalf("expected failed frontend build exit=1 err=nil, got code=%d err=%v", code, err)
	}
	t.Setenv("GASPERAI_FAKE_NPM_FAIL", "")
	if d := resumeDelivery(); d.Status != "blocked" || !hasDeliveryNext(d, "frontend", "failed", "gasperai frontend check "+id) {
		t.Fatalf("expected failed frontend in resume: %+v", d)
	}
	assertDeliveryRefused(t, root, "frontend failed", "pr", id, "create")
	assertDeliveryRefused(t, root, "frontend failed", "finish", id, "--merge")
	if pushed {
		t.Fatal("PR pushed with failed frontend evidence")
	}

	// 3. Valid frontend gate on candidate1, then advance commit -> stale evidence rejected by PR and merge.
	if code, err := RunGate(root, "frontend", []string{"check", id}, io.Discard); code != 0 || err != nil {
		t.Fatalf("frontend pass exit=%d err=%v", code, err)
	}
	if d := resumeDelivery(); d.Status != "ready" {
		t.Fatalf("expected ready candidate1, got %+v", d)
	}
	write(t, checkout, "web/frontend/src/App.tsx", "export function App() { return <main>v2</main>; }\n")
	gitTaskFixture(t, checkout, "add", "web/frontend/src/App.tsx")
	gitTaskFixture(t, checkout, "commit", "-m", "update frontend view to v2")
	candidate2, err := worktree.Commit(checkout, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	activeCandidate = candidate2
	invoke(t, checkout, 0, "verify", id, "--locked", "go.mod#go.test", "fixture.go")
	approveFixture(t, root, id, "standard", "web/frontend/src/App.tsx")

	if d := resumeDelivery(); d.Status != "blocked" || !hasDeliveryNext(d, "frontend", "stale", "gasperai frontend check "+id) {
		t.Fatalf("expected stale frontend in resume after new commit: %+v", d)
	}
	assertDeliveryRefused(t, root, "frontend stale", "pr", id, "create")
	assertDeliveryRefused(t, root, "frontend stale", "finish", id, "--merge")
	if pushed {
		t.Fatal("PR pushed with stale frontend evidence")
	}

	// 4. Rerun frontend check on candidate2 -> resume ready, PR double pushes, and local merge succeeds.
	if code, err := RunGate(root, "frontend", []string{"check", id}, io.Discard); code != 0 || err != nil {
		t.Fatalf("frontend candidate2 pass exit=%d err=%v", code, err)
	}
	if d := resumeDelivery(); d.Status != "ready" {
		t.Fatalf("expected ready candidate2, got %+v", d)
	}
	invoke(t, root, 0, "pr", id, "create")
	if !pushed || !promoted {
		t.Fatalf("expected PR double push+promote, got pushed=%v promoted=%v", pushed, promoted)
	}
	finishOut := invoke(t, root, 0, "finish", id, "--merge")
	if !strings.Contains(string(finishOut), `"merged": true`) {
		t.Fatalf("expected successful finish --merge: %s", finishOut)
	}
	if merged, _ := os.ReadFile(filepath.Join(root, "web", "frontend", "src", "App.tsx")); !strings.Contains(string(merged), "v2") {
		t.Fatalf("merged frontend content missing v2: %q", merged)
	}
}
