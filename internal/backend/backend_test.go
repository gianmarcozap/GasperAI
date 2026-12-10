package backend

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDBGateDetectsUnsafeSQLAndAllowsSuppressed(t *testing.T) {
	root := t.TempDir()
	migDir := filepath.Join(root, "migrations")
	if err := os.MkdirAll(migDir, 0o755); err != nil {
		t.Fatal(err)
	}
	unsafeSQL := `
CREATE INDEX idx_invoices_org ON invoices(org_id);
ALTER TABLE organizations ADD COLUMN billing_tier TEXT NOT NULL;
DROP TABLE legacy_logs;
`
	if err := os.WriteFile(filepath.Join(migDir, "001_invoices.sql"), []byte(unsafeSQL), 0o644); err != nil {
		t.Fatal(err)
	}
	safeSQL := `
SET lock_timeout = '2s';
CREATE INDEX CONCURRENTLY idx_users_email ON users(email);
ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'member';
`
	if err := os.WriteFile(filepath.Join(migDir, "002_safe.sql"), []byte(safeSQL), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := Config{MigrationsDir: "migrations"}
	findings, _, err := RunDBGate(root, "feat-invoices", cfg, nil)
	if err != nil {
		t.Fatalf("RunDBGate error: %v", err)
	}

	// Verify changedFiles filtering skips historical migrations
	onlySafe := map[string]bool{"migrations/002_safe.sql": true}
	filtered, _, err := RunDBGate(root, "feat-invoices", cfg, onlySafe)
	if err != nil {
		t.Fatalf("RunDBGate filtered error: %v", err)
	}
	if len(filtered) != 0 {
		t.Errorf("expected 0 findings when only safe migration is changed, got %+v", filtered)
	}

	ids := map[string]bool{}
	for _, f := range findings {
		ids[f.ID] = true
		if f.Directive == "" || f.ReverifyCmd == "" {
			t.Errorf("finding %s missing directive or reverify_cmd: %+v", f.ID, f)
		}
	}
	for _, want := range []string{"DB001_INDEX_LOCK", "DB002_DESTRUCTIVE_DROP", "DB003_NOT_NULL_NO_DEFAULT", "DB004_MISSING_LOCK_TIMEOUT"} {
		if !ids[want] {
			t.Errorf("expected finding %s, got %+v", want, findings)
		}
	}
}

func TestSecGateStaticSecretsAndDynamicBOLA(t *testing.T) {
	root := t.TempDir()
	// 1. Hardcoded secret file
	if err := os.WriteFile(filepath.Join(root, "config.go"), []byte(`package main
const awsKey = "AKIAIOSFODNN7EXAMPLE" // real-looking pattern
`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Note: line above contains "EXAMPLE" which is skipped; write a non-example AWS key
	if err := os.WriteFile(filepath.Join(root, "leak.go"), []byte("package main\nconst key = \"AKIA1234567890ABCDEF\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Mock API server with a BOLA bug (user_b gets 200 instead of 403)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// Bug: returns 200 for both user_a and user_b!
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":99,"owner":"user_a"}`))
	}))
	defer srv.Close()

	cfg := Config{
		BaseURL: srv.URL,
		Actors: map[string]map[string]string{
			"anon":   {},
			"user_a": {"Authorization": "Bearer tok_a"},
			"user_b": {"Authorization": "Bearer tok_b"},
		},
		Endpoints: []EndpointSpec{
			{
				Name:   "get-invoice",
				Method: "GET",
				Path:   "/api/v1/invoices/99",
				AuthMatrix: map[string]int{
					"anon":   401,
					"user_a": 200,
					"user_b": 403,
				},
			},
		},
	}

	// Test fixture secret should be downgraded to warning, not blocker
	if err := os.WriteFile(filepath.Join(root, "App.test.tsx"), []byte("const pem = '-----BEGIN PRIVATE KEY-----'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	findings, _, err := RunSecGate(root, "feat-invoices", srv.URL, cfg, nil)
	if err != nil {
		t.Fatalf("RunSecGate error: %v", err)
	}

	hasSecret := false
	hasTestWarning := false
	hasBOLA := false
	for _, f := range findings {
		if f.ID == "SEC001_HARDCODED_SECRET" && f.Severity == SeverityBlocker {
			hasSecret = true
		}
		if f.ID == "SEC001_HARDCODED_SECRET" && f.Severity == SeverityWarning && f.File == "App.test.tsx" {
			hasTestWarning = true
		}
		if f.ID == "SEC002_BOLA_LEAK" {
			hasBOLA = true
		}
	}
	if !hasSecret {
		t.Errorf("expected blocker SEC001_HARDCODED_SECRET, got %+v", findings)
	}
	if !hasTestWarning {
		t.Errorf("expected warning SEC001_HARDCODED_SECRET for App.test.tsx, got %+v", findings)
	}
	if !hasBOLA {
		t.Errorf("expected SEC002_BOLA_LEAK, got %+v", findings)
	}
}

func TestAPIGateContractAndOpenAPIBreakingChanges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"amount":100}`)) // missing total_amount
	}))
	defer srv.Close()

	cfg := Config{
		BaseURL: srv.URL,
		Endpoints: []EndpointSpec{
			{Name: "health", Method: "GET", Path: "/health", ExpectStatus: 200, RequiredFields: []string{"status"}},
			{Name: "order", Method: "GET", Path: "/orders/1", ExpectStatus: 200, RequiredFields: []string{"total_amount"}},
		},
	}

	findings, passed, err := RunAPIGate(t.TempDir(), "feat-api", srv.URL, cfg)
	if err != nil {
		t.Fatalf("RunAPIGate error: %v", err)
	}
	if passed != 1 {
		t.Errorf("expected 1 passing endpoint, got %d", passed)
	}
	if len(findings) != 1 || findings[0].ID != "API002_MISSING_FIELD" {
		t.Fatalf("expected API002_MISSING_FIELD, got %+v", findings)
	}

	// OpenAPI JSON breaking change check
	oldSpec := []byte(`{"paths":{"/orders":{"get":{}},"/legacy":{"get":{}}},"components":{"schemas":{"Order":{"properties":{"total_amount":{"type":"number"}}}}}}`)
	newSpec := []byte(`{"paths":{"/orders":{"get":{}}},"components":{"schemas":{"Order":{"properties":{"amount":{"type":"number"}}}}}}`)
	oaFindings, err := CompareOpenAPIJSON(oldSpec, newSpec, "openapi.json", "gasperai backend check --only api")
	if err != nil {
		t.Fatalf("CompareOpenAPIJSON error: %v", err)
	}
	if len(oaFindings) != 2 {
		t.Fatalf("expected 2 breaking OpenAPI findings (removed path + removed property), got %+v", oaFindings)
	}
}

func TestBenchGateDetectsPayloadBloatAndLatencyBudget(t *testing.T) {
	root := t.TempDir()
	bloatBody := strings.Repeat("x", 10*1024) // 10 KB

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			time.Sleep(25 * time.Millisecond)
		}
		w.WriteHeader(http.StatusOK)
		if r.URL.Path == "/bloat" {
			_, _ = w.Write([]byte(bloatBody))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	cfg := Config{
		BaseURL: srv.URL,
		Endpoints: []EndpointSpec{
			{
				Name: "fast", Method: "GET", Path: "/fast", ExpectStatus: 200,
				Bench: &BenchSpec{Requests: 10, Concurrency: 4, MaxP95Ms: 500, MaxPayloadKB: 16},
			},
			{
				Name: "bloat", Method: "GET", Path: "/bloat", ExpectStatus: 200,
				Bench: &BenchSpec{Requests: 6, Concurrency: 2, MaxP95Ms: 500, MaxPayloadKB: 2},
			},
			{
				Name: "slow", Method: "GET", Path: "/slow", ExpectStatus: 200,
				Bench: &BenchSpec{Requests: 6, Concurrency: 2, MaxP95Ms: 5, MaxPayloadKB: 16},
			},
		},
	}

	findings, metrics, passed, err := RunBenchGate(root, "feat-bench", srv.URL, cfg, true)
	if err != nil {
		t.Fatalf("RunBenchGate error: %v", err)
	}
	if passed != 1 || len(metrics) != 3 {
		t.Errorf("expected 1 passed and 3 metrics, got passed=%d metrics=%d", passed, len(metrics))
	}
	ids := map[string]bool{}
	for _, f := range findings {
		ids[f.ID] = true
	}
	if !ids["BENCH003_PAYLOAD_BLOAT"] || !ids["BENCH001_P95_BUDGET"] {
		t.Errorf("expected BENCH003_PAYLOAD_BLOAT and BENCH001_P95_BUDGET, got %+v", findings)
	}
}

func TestCLIInitAndCheckEndToEnd(t *testing.T) {
	root := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	var buf bytes.Buffer
	code, err := RunCLI(root, []string{"init"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("backend init failed: code=%d err=%v out=%s", code, err, buf.String())
	}

	// Verify DetectGates picks up the initialized config
	gates := DetectGates(root)
	if len(gates) == 0 {
		t.Fatalf("expected DetectGates to return gates after init")
	}

	// Run full check (api + sec + bench) via CLI against live mock server
	buf.Reset()
	code, err = RunCLI(root, []string{"check", "feat-health", "--url", srv.URL, "--save-baseline"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("backend check failed: code=%d err=%v out=%s", code, err, buf.String())
	}
	var report Report
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if report.Status != "PASS" || report.ReceiptHash == "" || len(report.BenchMetrics) != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func runGitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestDBGateAtCommitReadsPinnedVersionNotLiveWorktree(t *testing.T) {
	root := t.TempDir()
	runGitFixture(t, root, "init", "-b", "main")
	runGitFixture(t, root, "config", "user.email", "test@gasperai.local")
	runGitFixture(t, root, "config", "user.name", "GasperAI Test")

	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "README.md")
	runGitFixture(t, root, "commit", "-m", "initial")

	if err := os.MkdirAll(filepath.Join(root, "gasper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "gasper", "backend.json"), []byte(`{"migrations_dir":"migrations"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "migrations", "001_users.sql"), []byte("CREATE INDEX idx_users_from_commit_a ON users(email);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "gasper/backend.json", "migrations/001_users.sql")
	runGitFixture(t, root, "commit", "-m", "add unsafe migration")
	commitA := runGitFixture(t, root, "rev-parse", "HEAD")

	// Overwrite live worktree files with safe SQL and a redirected config.
	if err := os.WriteFile(filepath.Join(root, "gasper", "backend.json"), []byte(`{"migrations_dir":"other"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "migrations", "001_users.sql"), []byte("SET lock_timeout = '2s';\nCREATE INDEX CONCURRENTLY idx_users_from_live_disk ON users(email);\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	code, err := RunCLIAtCommit(root, "main", commitA, []string{"check", "task-1", "--only", "db"}, &buf)
	if err != nil || code != 1 {
		t.Fatalf("expected commitA db check failure, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportA Report
	if err := json.Unmarshal(buf.Bytes(), &reportA); err != nil {
		t.Fatalf("unmarshal reportA: %v", err)
	}
	if reportA.Status != "FAIL" || reportA.GateStatus["db"] != "FAIL" || reportA.GateSource["db"] != SourceCommit {
		t.Fatalf("expected commit-pinned FAIL report for commitA, got %+v", reportA)
	}
	if len(reportA.Findings) != 1 || reportA.Findings[0].ID != "DB001_INDEX_LOCK" || reportA.Findings[0].Evidence != "CREATE INDEX idx_users_from_commit_a ON users(email);" {
		t.Fatalf("expected finding from commitA blob, got %+v", reportA.Findings)
	}

	// Commit the safe migration as commitB, then poison the live working tree.
	if err := os.WriteFile(filepath.Join(root, "gasper", "backend.json"), []byte(`{"migrations_dir":"migrations"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "migrations", "001_users.sql"), []byte("SET lock_timeout = '2s';\nCREATE INDEX CONCURRENTLY idx_users_from_commit_b ON users(email);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "gasper/backend.json", "migrations/001_users.sql")
	runGitFixture(t, root, "commit", "-m", "fix migration")
	commitB := runGitFixture(t, root, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(root, "migrations", "001_users.sql"), []byte("DROP TABLE users_from_live_disk;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "migrations", "002_untracked.sql"), []byte("CREATE INDEX idx_untracked_live ON users(id);\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	buf.Reset()
	code, err = RunCLIAtCommit(root, commitA, commitB, []string{"check", "task-1", "--only", "db", "--changed-only"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected commitB db check pass, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportB Report
	if err := json.Unmarshal(buf.Bytes(), &reportB); err != nil {
		t.Fatalf("unmarshal reportB: %v", err)
	}
	if reportB.Status != "PASS" || reportB.GateStatus["db"] != "PASS" || reportB.GateSource["db"] != SourceCommit || reportB.Summary.Passed != 1 || len(reportB.Findings) != 0 {
		t.Fatalf("expected clean commit-pinned PASS from commitB blob, got %+v", reportB)
	}

	// Standalone checks (empty commit) must preserve live working tree reads.
	buf.Reset()
	code, err = RunCLI(root, []string{"check", "--only", "db"}, &buf)
	if err != nil || code != 1 {
		t.Fatalf("expected standalone live check failure, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportLive Report
	if err := json.Unmarshal(buf.Bytes(), &reportLive); err != nil {
		t.Fatalf("unmarshal reportLive: %v", err)
	}
	if reportLive.GateSource["db"] != SourceWorktree {
		t.Fatalf("expected standalone db check source %q, got %+v", SourceWorktree, reportLive.GateSource)
	}
	foundLiveDrop := false
	foundUntrackedIndex := false
	for _, f := range reportLive.Findings {
		if f.ID == "DB002_DESTRUCTIVE_DROP" && f.Evidence == "DROP TABLE users_from_live_disk;" {
			foundLiveDrop = true
		}
		if f.ID == "DB001_INDEX_LOCK" && f.Evidence == "CREATE INDEX idx_untracked_live ON users(id);" {
			foundUntrackedIndex = true
		}
	}
	if !foundLiveDrop || !foundUntrackedIndex {
		t.Fatalf("expected standalone check to read live worktree files, got %+v", reportLive.Findings)
	}
}

func TestAPIGateOpenAPIAtCommitReadsPinnedVersionsAndDistinguishesGitErrors(t *testing.T) {
	root := t.TempDir()
	runGitFixture(t, root, "init", "-b", "main")
	runGitFixture(t, root, "config", "user.email", "test@gasperai.local")
	runGitFixture(t, root, "config", "user.name", "GasperAI Test")

	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "README.md")
	runGitFixture(t, root, "commit", "-m", "initial without openapi")
	commitBase := runGitFixture(t, root, "rev-parse", "HEAD")

	if err := os.MkdirAll(filepath.Join(root, "gasper"), 0o755); err != nil {
		t.Fatal(err)
	}
	v1Spec := `{"paths":{"/health":{"get":{}},"/orders":{"get":{}}},"components":{"schemas":{"Order":{"properties":{"id":{"type":"string"},"total_amount":{"type":"number"}}}}}}`
	if err := os.WriteFile(filepath.Join(root, "gasper", "backend.json"), []byte(`{"openapi_spec":"openapi.json"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "openapi.json"), []byte(v1Spec), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "gasper/backend.json", "openapi.json")
	runGitFixture(t, root, "commit", "-m", "add initial openapi spec")
	commitNewSpec := runGitFixture(t, root, "rev-parse", "HEAD")

	// 1. Genuinely new spec (absent in commitBase) passes from commitNewSpec even if live file is broken.
	if err := os.WriteFile(filepath.Join(root, "openapi.json"), []byte(`{invalid-live-json`), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	code, err := RunCLIAtCommit(root, commitBase, commitNewSpec, []string{"check", "task-api", "--only", "api"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected new spec to pass from commitNewSpec, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportNew Report
	if err := json.Unmarshal(buf.Bytes(), &reportNew); err != nil {
		t.Fatalf("unmarshal reportNew: %v", err)
	}
	if reportNew.Status != "PASS" || reportNew.GateStatus["api"] != "PASS" || reportNew.GateSource["api"] != SourceCommit || reportNew.CheckSource["api.openapi"] != SourceCommit {
		t.Fatalf("unexpected new spec report: %+v", reportNew)
	}

	// 2. Breaking spec committed in commitBreaking is caught against commitNewSpec even if live file restores v1.
	breakingSpec := `{"paths":{"/health":{"get":{}}},"components":{"schemas":{"Order":{"properties":{"id":{"type":"string"}}}}}}`
	if err := os.WriteFile(filepath.Join(root, "openapi.json"), []byte(breakingSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "openapi.json")
	runGitFixture(t, root, "commit", "-m", "remove orders path and total_amount")
	commitBreaking := runGitFixture(t, root, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(root, "gasper", "backend.json"), []byte(`{"openapi_spec":"other.json"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "openapi.json"), []byte(v1Spec), 0o644); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	code, err = RunCLIAtCommit(root, commitNewSpec, commitBreaking, []string{"check", "task-api", "--only", "api"}, &buf)
	if err != nil || code != 1 {
		t.Fatalf("expected commitBreaking to fail OpenAPI diff, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportBreaking Report
	if err := json.Unmarshal(buf.Bytes(), &reportBreaking); err != nil {
		t.Fatalf("unmarshal reportBreaking: %v", err)
	}
	if reportBreaking.Status != "FAIL" || reportBreaking.GateStatus["api"] != "FAIL" || reportBreaking.GateSource["api"] != SourceCommit || reportBreaking.CheckSource["api.openapi"] != SourceCommit {
		t.Fatalf("unexpected breaking report metadata: %+v", reportBreaking)
	}
	foundRemovedPath := false
	foundRemovedProp := false
	for _, f := range reportBreaking.Findings {
		if f.ID == "API003_BREAKING_OPENAPI" && strings.Contains(f.Evidence, `Path "/orders" was removed`) {
			foundRemovedPath = true
		}
		if f.ID == "API003_BREAKING_OPENAPI" && strings.Contains(f.Evidence, `removed property "total_amount"`) {
			foundRemovedProp = true
		}
	}
	if !foundRemovedPath || !foundRemovedProp {
		t.Fatalf("expected breaking findings from commitBreaking vs commitNewSpec, got %+v", reportBreaking.Findings)
	}

	// 3. Non-breaking commitSafe + live HTTP records mixed per-check provenance and ignores live breaking spec.
	safeSpec := `{"paths":{"/health":{"get":{}},"/orders":{"get":{}},"/invoices":{"get":{}}},"components":{"schemas":{"Order":{"properties":{"id":{"type":"string"},"total_amount":{"type":"number"}}}}}}`
	mixedCfg := `{"openapi_spec":"openapi.json","endpoints":[{"name":"health","method":"GET","path":"/health","expect_status":200,"required_fields":["status"]}]}`
	if err := os.WriteFile(filepath.Join(root, "gasper", "backend.json"), []byte(mixedCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "openapi.json"), []byte(safeSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "gasper/backend.json", "openapi.json")
	runGitFixture(t, root, "commit", "-m", "restore v1 contract and add health endpoint")
	commitSafe := runGitFixture(t, root, "rev-parse", "HEAD")

	// Poison live openapi.json with breaking removals.
	if err := os.WriteFile(filepath.Join(root, "openapi.json"), []byte(breakingSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	buf.Reset()
	code, err = RunCLIAtCommit(root, commitNewSpec, commitSafe, []string{"check", "task-api", "--only", "api", "--url", srv.URL}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected mixed commitSafe + HTTP check to pass, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportMixed Report
	if err := json.Unmarshal(buf.Bytes(), &reportMixed); err != nil {
		t.Fatalf("unmarshal reportMixed: %v", err)
	}
	if reportMixed.Status != "PASS" || reportMixed.Summary.Passed != 2 || len(reportMixed.Findings) != 0 {
		t.Fatalf("expected clean PASS with 2 checks, got %+v", reportMixed)
	}
	if reportMixed.GateSource["api"] != SourceCommit+"+"+SourceExternalHTTP ||
		reportMixed.CheckSource["api.openapi"] != SourceCommit ||
		reportMixed.CheckSource["api.http"] != SourceExternalHTTP {
		t.Fatalf("expected mixed provenance, got gate_source=%+v check_source=%+v", reportMixed.GateSource, reportMixed.CheckSource)
	}

	// 4. Git read error on baseCommit must block instead of treating the spec as new.
	badBase := "0000000000000000000000000000000000000000"
	_, _, baseErr := RunAPIGateAtCommit(root, "task-api", "", badBase, commitSafe, Config{OpenAPISpec: "openapi.json"})
	if baseErr == nil || !strings.Contains(baseErr.Error(), "read base OpenAPI spec") {
		t.Fatalf("expected Git read error on invalid baseCommit, got %v", baseErr)
	}

	// 5. Standalone check (empty commit) preserves live worktree reads and flags the poisoned live spec.
	buf.Reset()
	code, err = RunCLI(root, []string{"check", "--only", "api", "--base", commitNewSpec}, &buf)
	if err != nil || code != 1 {
		t.Fatalf("expected standalone check to catch live breaking spec, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportLive Report
	if err := json.Unmarshal(buf.Bytes(), &reportLive); err != nil {
		t.Fatalf("unmarshal reportLive: %v", err)
	}
	if reportLive.GateSource["api"] != SourceWorktree || reportLive.CheckSource["api.openapi"] != SourceWorktree {
		t.Fatalf("expected worktree provenance for standalone check, got gate_source=%+v check_source=%+v", reportLive.GateSource, reportLive.CheckSource)
	}
	if len(reportLive.Findings) == 0 || reportLive.Findings[0].ID != "API003_BREAKING_OPENAPI" {
		t.Fatalf("expected API003_BREAKING_OPENAPI from live disk, got %+v", reportLive.Findings)
	}
}

func TestSecGateAtCommitReadsBatchedBlobsAndTracksSkipped(t *testing.T) {
	root := t.TempDir()
	runGitFixture(t, root, "init", "-b", "main")
	runGitFixture(t, root, "config", "user.email", "test@gasperai.local")
	runGitFixture(t, root, "config", "user.name", "GasperAI Test")

	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "README.md")
	runGitFixture(t, root, "commit", "-m", "initial")
	commitBase := runGitFixture(t, root, "rev-parse", "HEAD")

	for _, dir := range []string{"gasper", "app", "vendor", "assets"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfgJSON := `{"actors":{"anon":{},"user_a":{"Authorization":"Bearer tok_a"}},"endpoints":[{"name":"invoice","method":"GET","path":"/invoices/1","auth_matrix":{"anon":401,"user_a":200}}]}`
	if err := os.WriteFile(filepath.Join(root, "gasper", "backend.json"), []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	rawKey := "AKIA1234567890ABCDEF"
	if err := os.WriteFile(filepath.Join(root, "app", "config.go"), []byte("package app\nconst awsKey = \""+rawKey+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "config_test.go"), []byte("package app\nconst pem = \"-----BEGIN PRIVATE KEY-----\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "vendor", "thirdparty.go"), []byte("package vendor\nconst awsKey = \""+rawKey+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "allowed.go"), []byte("package app\nconst awsKey = \""+rawKey+"\" // gasper:allow SEC001\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", ".")
	runGitFixture(t, root, "commit", "-m", "add committed secret, test fixture, vendor, and allowlisted line")
	commitA := runGitFixture(t, root, "rev-parse", "HEAD")

	// Overwrite live app/config.go to clean code; pinned scan must still catch commitA secret.
	if err := os.WriteFile(filepath.Join(root, "app", "config.go"), []byte("package app\nconst awsKey = \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	code, err := RunCLIAtCommit(root, commitBase, commitA, []string{"check", "task-sec", "--only", "sec"}, &buf)
	if err != nil || code != 1 {
		t.Fatalf("expected commitA sec failure, got code=%d err=%v out=%s", code, err, buf.String())
	}
	if strings.Contains(buf.String(), rawKey) {
		t.Fatalf("report leaked raw secret value instead of redacting: %s", buf.String())
	}
	var reportA Report
	if err := json.Unmarshal(buf.Bytes(), &reportA); err != nil {
		t.Fatalf("unmarshal reportA: %v", err)
	}
	if reportA.Status != "FAIL" || reportA.GateStatus["sec"] != "FAIL" || reportA.GateSource["sec"] != SourceCommit || reportA.CheckSource["sec.secrets"] != SourceCommit {
		t.Fatalf("unexpected reportA metadata: %+v", reportA)
	}
	foundBlocker := false
	foundTestWarning := false
	for _, f := range reportA.Findings {
		if f.File == "vendor/thirdparty.go" || f.File == "app/allowed.go" {
			t.Fatalf("unexpected finding for filtered/suppressed file: %+v", f)
		}
		if f.File == "app/config.go" && f.ID == "SEC001_HARDCODED_SECRET" && f.Severity == SeverityBlocker {
			foundBlocker = true
		}
		if f.File == "app/config_test.go" && f.ID == "SEC001_HARDCODED_SECRET" && f.Severity == SeverityWarning {
			foundTestWarning = true
		}
	}
	if !foundBlocker || !foundTestWarning {
		t.Fatalf("expected commitA blocker + test warning, got %+v", reportA.Findings)
	}

	// Commit clean app files as commitB, then poison the live working tree with secrets.
	if err := os.WriteFile(filepath.Join(root, "app", "config.go"), []byte("package app\nconst awsKey = \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "config_test.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "app/config.go", "app/config_test.go")
	runGitFixture(t, root, "commit", "-m", "remove hardcoded secrets")
	commitB := runGitFixture(t, root, "rev-parse", "HEAD")

	// Commit C changes only an ineligible binary/image path so --changed-only has 0 eligible files.
	if err := os.WriteFile(filepath.Join(root, "assets", "logo.png"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "assets/logo.png")
	runGitFixture(t, root, "commit", "-m", "add binary asset only")
	commitC := runGitFixture(t, root, "rev-parse", "HEAD")

	// Poison live worktree with tracked edit + untracked leak.
	if err := os.WriteFile(filepath.Join(root, "app", "config.go"), []byte("package app\nconst awsKey = \"AKIA9999999999ABCDEF\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "leak.go"), []byte("package main\nconst tok = \"ghp_123456789012345678901234567890123456\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Mixed commitB + live HTTP passes from commit blobs and records mixed provenance.
	buf.Reset()
	code, err = RunCLIAtCommit(root, commitA, commitB, []string{"check", "task-sec", "--only", "sec", "--url", srv.URL}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected commitB mixed sec pass, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportB Report
	if err := json.Unmarshal(buf.Bytes(), &reportB); err != nil {
		t.Fatalf("unmarshal reportB: %v", err)
	}
	if reportB.Status != "PASS" || reportB.GateStatus["sec"] != "PASS" || len(reportB.Findings) != 0 ||
		reportB.GateSource["sec"] != SourceCommit+"+"+SourceExternalHTTP ||
		reportB.CheckSource["sec.secrets"] != SourceCommit ||
		reportB.CheckSource["sec.http"] != SourceExternalHTTP {
		t.Fatalf("unexpected commitB mixed report: %+v", reportB)
	}

	// commitC with --changed-only has 0 eligible static files: static-only reports SKIPPED.
	buf.Reset()
	code, err = RunCLIAtCommit(root, commitB, commitC, []string{"check", "task-sec", "--only", "sec", "--changed-only"}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected commitC skipped static sec check, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportCSkip Report
	if err := json.Unmarshal(buf.Bytes(), &reportCSkip); err != nil {
		t.Fatalf("unmarshal reportCSkip: %v", err)
	}
	if reportCSkip.Status != "SKIPPED" || reportCSkip.GateStatus["sec"] != "SKIPPED" || reportCSkip.CheckSource["sec.secrets"] != SourceSkipped {
		t.Fatalf("expected skipped static scan metadata on commitC, got %+v", reportCSkip)
	}

	// commitC with --changed-only + --url records HTTP as external_http and sec.secrets as skipped.
	buf.Reset()
	code, err = RunCLIAtCommit(root, commitB, commitC, []string{"check", "task-sec", "--only", "sec", "--changed-only", "--url", srv.URL}, &buf)
	if err != nil || code != 0 {
		t.Fatalf("expected commitC mixed changed-only check, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportCMixed Report
	if err := json.Unmarshal(buf.Bytes(), &reportCMixed); err != nil {
		t.Fatalf("unmarshal reportCMixed: %v", err)
	}
	if reportCMixed.GateSource["sec"] != SourceExternalHTTP ||
		reportCMixed.CheckSource["sec.secrets"] != SourceSkipped ||
		reportCMixed.CheckSource["sec.http"] != SourceExternalHTTP {
		t.Fatalf("expected sec.secrets=skipped and sec.http=external_http on commitC, got gate_source=%+v check_source=%+v", reportCMixed.GateSource, reportCMixed.CheckSource)
	}

	// Standalone check (empty commit) preserves live worktree scanning and catches poisoned live files.
	buf.Reset()
	code, err = RunCLI(root, []string{"check", "--only", "sec"}, &buf)
	if err != nil || code != 1 {
		t.Fatalf("expected standalone live sec check to fail, got code=%d err=%v out=%s", code, err, buf.String())
	}
	var reportLive Report
	if err := json.Unmarshal(buf.Bytes(), &reportLive); err != nil {
		t.Fatalf("unmarshal reportLive: %v", err)
	}
	if reportLive.GateSource["sec"] != SourceWorktree || reportLive.CheckSource["sec.secrets"] != SourceWorktree {
		t.Fatalf("expected worktree provenance for standalone sec check, got gate_source=%+v check_source=%+v", reportLive.GateSource, reportLive.CheckSource)
	}
	foundLiveConfig := false
	foundLiveLeak := false
	for _, f := range reportLive.Findings {
		if f.File == "app/config.go" && f.ID == "SEC001_HARDCODED_SECRET" {
			foundLiveConfig = true
		}
		if f.File == "leak.go" && f.ID == "SEC001_HARDCODED_SECRET" {
			foundLiveLeak = true
		}
	}
	if !foundLiveConfig || !foundLiveLeak {
		t.Fatalf("expected standalone check to catch live secrets in app/config.go and leak.go, got %+v", reportLive.Findings)
	}
}
