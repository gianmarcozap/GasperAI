package memorin

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gianmarcozap/GasperAI/internal/state"
)

func TestMemorinSharedExportImportRoundTripAndIdempotency(t *testing.T) {
	rootA := t.TempDir()
	t.Setenv(state.StateDirEnv, t.TempDir())

	var out bytes.Buffer
	// Local note must NOT be exported.
	if err := Run(rootA, "memorin", []string{"save", "local/status", "Daily status", "Ephemeral local note"}, &out); err != nil {
		t.Fatalf("save local failed: %v", err)
	}
	out.Reset()
	// Shared notes MUST be exported in deterministic alphabetical topic order.
	if err := Run(rootA, "memorin", []string{"save", "gotchas/windows", "Windows locks", "Keep task state outside workspace.", "--shared"}, &out); err != nil {
		t.Fatalf("save shared 1 failed: %v", err)
	}
	out.Reset()
	if err := Run(rootA, "memorin", []string{"save", "arch/auth", "JWT policy", "Short-lived JWTs with rotating refresh tokens.", "--shared"}, &out); err != nil {
		t.Fatalf("save shared 2 failed: %v", err)
	}
	out.Reset()

	if err := Run(rootA, "memorin", []string{"export"}, &out); err != nil {
		t.Fatalf("export failed: %v", err)
	}
	var exp ExportResult
	if err := json.Unmarshal(out.Bytes(), &exp); err != nil {
		t.Fatal(err)
	}
	if exp.Exported != 2 || len(exp.Topics) != 2 || exp.Topics[0] != "arch/auth" || exp.Topics[1] != "gotchas/windows" {
		t.Fatalf("unexpected export result: %+v", exp)
	}

	rawMD, err := os.ReadFile(filepath.Join(rootA, DefaultSharedMemoryFile))
	if err != nil {
		t.Fatal(err)
	}
	md := string(rawMD)
	if strings.Contains(md, "local/status") {
		t.Fatalf("local note leaked into exported shared memory:\n%s", md)
	}
	if !strings.Contains(md, sharedMemoryMarker) || !strings.Contains(md, "## arch/auth") || !strings.Contains(md, "**Title:** JWT policy") {
		t.Fatalf("exported markdown missing expected structure:\n%s", md)
	}

	// Import into a brand-new workspace B.
	rootB := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootB, DefaultSharedMemoryFile), rawMD, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(rootB, "memorin", []string{"import"}, &out); err != nil {
		t.Fatalf("import failed: %v", err)
	}
	var imp ImportResult
	if err := json.Unmarshal(out.Bytes(), &imp); err != nil {
		t.Fatal(err)
	}
	if imp.Imported != 2 || imp.Unchanged != 0 {
		t.Fatalf("unexpected first import result: %+v", imp)
	}

	// Verify searchable in workspace B.
	out.Reset()
	if err := Run(rootB, "memorin", []string{"search", "rotating refresh"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "arch/auth") {
		t.Fatalf("imported note not found via FTS search: %s", out.String())
	}

	// Re-import must be idempotent (0 imported, 2 unchanged).
	out.Reset()
	if err := Run(rootB, "memorin", []string{"import"}, &out); err != nil {
		t.Fatalf("re-import failed: %v", err)
	}
	var imp2 ImportResult
	if err := json.Unmarshal(out.Bytes(), &imp2); err != nil {
		t.Fatal(err)
	}
	if imp2.Imported != 0 || imp2.Unchanged != 2 {
		t.Fatalf("expected idempotent re-import (0 imported, 2 unchanged), got %+v", imp2)
	}
}

func TestMemorinMigrationAndValidation(t *testing.T) {
	root := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv(state.StateDirEnv, stateDir)

	// Invalid header rejected.
	if err := os.WriteFile(filepath.Join(root, DefaultSharedMemoryFile), []byte("# Not managed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(root, "memorin", []string{"import"}, &out); err == nil || !strings.Contains(err.Error(), sharedMemoryMarker) {
		t.Fatalf("expected marker error, got %v", err)
	}

	// Outside-workspace path rejected.
	if err := Run(root, "memorin", []string{"export", "--file", "../escape.md"}, &out); err == nil || !strings.Contains(err.Error(), "relative workspace path") {
		t.Fatalf("expected relative path error, got %v", err)
	}

	// Legacy SQLite table without `shared` column migrates cleanly.
	db, err := OpenStore(root, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TABLE notes; CREATE TABLE notes (id INTEGER PRIMARY KEY, topic TEXT NOT NULL, revision INTEGER NOT NULL, title TEXT NOT NULL, note TEXT NOT NULL, superseded_by INTEGER, model TEXT NOT NULL, dimensions INTEGER NOT NULL, vector TEXT NOT NULL, UNIQUE (topic, revision));`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Re-open via Run save --shared triggers migration.
	out.Reset()
	if err := Run(root, "memorin", []string{"save", "arch/legacy", "Migrated", "Worked cleanly", "--shared"}, &out); err != nil {
		t.Fatalf("migration save failed: %v", err)
	}
	var saved Note
	if err := json.Unmarshal(out.Bytes(), &saved); err != nil || !saved.Shared {
		t.Fatalf("expected shared note after migration: %s (%v)", out.String(), err)
	}
	// Verify DB column exists.
	db2, err := OpenStore(root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var cnt int
	if err := db2.QueryRow("SELECT COUNT(*) FROM notes WHERE shared=1").Scan(&cnt); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("expected 1 shared row, got %d", cnt)
	}
}
