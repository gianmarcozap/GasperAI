package memorin

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gianmarcozap/GasperAI/internal/state"
)

func runMemorinGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func initMemorinGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runMemorinGit(t, root, "init", "-b", "main")
	runMemorinGit(t, root, "config", "user.email", "test@gasperai.local")
	runMemorinGit(t, root, "config", "user.name", "GasperAI Test")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runMemorinGit(t, root, "add", "README.md")
	runMemorinGit(t, root, "commit", "-m", "init")
	return root
}

func TestMemorinSharesRepoStoreAcrossWorktreesAndIsolatesClonesAndNonGit(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(state.StateDirEnv, stateDir)

	mainRepo := initMemorinGitRepo(t)
	wtPath := filepath.Join(t.TempDir(), "wt-feature")
	runMemorinGit(t, mainRepo, "worktree", "add", "-b", "feat/memory", wtPath, "HEAD")

	// Independent clone of the same local repo must remain isolated.
	cloneRepo := filepath.Join(t.TempDir(), "independent-clone")
	runMemorinGit(t, filepath.Dir(cloneRepo), "clone", mainRepo, cloneRepo)

	// Non-Git directory must keep its own standalone behavior.
	nonGit := t.TempDir()

	// Save in main; verify existing primary-checkout DB path is reused.
	var out bytes.Buffer
	if err := Run(mainRepo, "memorin", []string{"save", "arch/cache", "Cache TTL", "Use 5m Redis TTL", "--shared"}, &out); err != nil {
		t.Fatalf("save in main failed: %v", err)
	}
	canonMain, err := state.CanonicalLocation(mainRepo)
	if err != nil {
		t.Fatal(err)
	}
	expectedMainDB := filepath.Join(stateDir, "memory", fmt.Sprintf("%x", sha256.Sum256([]byte(canonMain))), "memory.db")
	if _, err := os.Stat(expectedMainDB); err != nil {
		t.Fatalf("expected existing primary checkout DB path %s: %v", expectedMainDB, err)
	}

	// Linked worktree immediately reads note saved in main.
	out.Reset()
	if err := Run(wtPath, "memorin", []string{"search", "arch/cache"}, &out); err != nil {
		t.Fatalf("search in worktree failed: %v", err)
	}
	var wtRes Matches
	if err := json.Unmarshal(out.Bytes(), &wtRes); err != nil {
		t.Fatal(err)
	}
	if wtRes.Mode != "exact" || len(wtRes.Matches) != 1 || wtRes.Matches[0].Note != "Use 5m Redis TTL" {
		t.Fatalf("worktree did not see main note: %+v", wtRes)
	}

	// Saving from worktree is immediately visible in main.
	out.Reset()
	if err := Run(wtPath, "memorin", []string{"save", "wt/note", "Worktree finding", "Saved from linked worktree"}, &out); err != nil {
		t.Fatalf("save in worktree failed: %v", err)
	}
	out.Reset()
	if err := Run(mainRepo, "memorin", []string{"search", "wt/note"}, &out); err != nil {
		t.Fatalf("search in main failed: %v", err)
	}
	if !strings.Contains(out.String(), "Saved from linked worktree") {
		t.Fatalf("main did not see worktree note: %s", out.String())
	}

	// Independent clone must NOT see notes from mainRepo.
	out.Reset()
	if err := Run(cloneRepo, "memorin", []string{"search", "arch/cache"}, &out); err != nil {
		t.Fatalf("search in clone failed: %v", err)
	}
	var cloneRes Matches
	if err := json.Unmarshal(out.Bytes(), &cloneRes); err != nil {
		t.Fatal(err)
	}
	if cloneRes.Mode != "none" || len(cloneRes.Matches) != 0 {
		t.Fatalf("independent clone leaked notes from main repo: %+v", cloneRes)
	}

	// Non-Git project works independently.
	out.Reset()
	if err := Run(nonGit, "memorin", []string{"save", "plain/note", "Plain", "No git here"}, &out); err != nil {
		t.Fatalf("save in non-git failed: %v", err)
	}
	out.Reset()
	if err := Run(nonGit, "memorin", []string{"search", "plain/note"}, &out); err != nil {
		t.Fatalf("search in non-git failed: %v", err)
	}
	if !strings.Contains(out.String(), "No git here") {
		t.Fatalf("non-git note missing: %s", out.String())
	}
}

func TestMemorinConsolidatesLegacyWorktreeDBPreservingRevisionsSharedAndConflicts(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(state.StateDirEnv, stateDir)

	mainRepo := initMemorinGitRepo(t)
	wtPath := filepath.Join(t.TempDir(), "wt-legacy")
	runMemorinGit(t, mainRepo, "worktree", "add", "-b", "feat/legacy", wtPath, "HEAD")

	// Seed primary checkout DB with existing notes (including revision history).
	var out bytes.Buffer
	mustSave := func(repo string, args ...string) {
		t.Helper()
		out.Reset()
		if err := Run(repo, "memorin", append([]string{"save"}, args...), &out); err != nil {
			t.Fatalf("save %v failed: %v", args, err)
		}
	}
	mustSave(mainRepo, "arch/existing", "Existing v1", "Initial main note", "--shared")
	mustSave(mainRepo, "arch/existing", "Existing v2", "Updated main note", "--shared")
	mustSave(mainRepo, "arch/conflict", "Main auth v1", "Old main auth", "--shared")
	mustSave(mainRepo, "arch/conflict", "Main auth v2", "Use main rotating tokens", "--shared")
	mustSave(mainRepo, "arch/same", "Shared decision", "Identical content across both")

	// Directly create a legacy per-worktree DB at memory/<sha256(wtPath)>/memory.db.
	canonWT, err := state.CanonicalLocation(wtPath)
	if err != nil {
		t.Fatal(err)
	}
	legacyDBPath := filepath.Join(stateDir, "memory", fmt.Sprintf("%x", sha256.Sum256([]byte(canonWT))), "memory.db")
	if err := os.MkdirAll(filepath.Dir(legacyDBPath), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyDB, err := sql.Open("sqlite", legacyDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := initMemorinStore(legacyDB); err != nil {
		legacyDB.Close()
		t.Fatal(err)
	}
	seedLegacy := func(topic, title, body string, shared bool) {
		t.Helper()
		n := Note{Topic: topic, Title: title, Note: body, Shared: shared}
		if err := saveMemorinNote(legacyDB, &n, memorinVector{}); err != nil {
			t.Fatal(err)
		}
	}
	// 1. Worktree-only topic with 2 revisions and shared=true.
	seedLegacy("wt/only", "WT v1", "First worktree draft", false)
	seedLegacy("wt/only", "WT v2", "Final worktree decision", true)
	// 2. Identical content topic with shared=true (must merge shared flag without conflict).
	seedLegacy("arch/same", "Shared decision", "Identical content across both", true)
	// 3. Conflicting topic with 3 revisions and shared=true.
	seedLegacy("arch/conflict", "WT auth v1", "Draft 1", false)
	seedLegacy("arch/conflict", "WT auth v2", "Draft 2", true)
	seedLegacy("arch/conflict", "WT auth v3", "Use worktree oauth flow", true)
	legacyDB.Close()

	// Searching from worktree triggers consolidation into the shared main DB.
	out.Reset()
	if err := Run(wtPath, "memorin", []string{"search", "arch/conflict"}, &out); err != nil {
		t.Fatalf("search arch/conflict failed: %v", err)
	}
	var conflictSearch Matches
	if err := json.Unmarshal(out.Bytes(), &conflictSearch); err != nil {
		t.Fatal(err)
	}
	if conflictSearch.Mode != "exact" || len(conflictSearch.Matches) != 1 || conflictSearch.Matches[0].Note != "Use main rotating tokens" || conflictSearch.Matches[0].Revision != 2 {
		t.Fatalf("primary note altered or missing: %+v", conflictSearch)
	}
	if len(conflictSearch.Conflicts) != 1 {
		t.Fatalf("expected 1 visible conflict for arch/conflict, got %+v", conflictSearch.Conflicts)
	}
	c := conflictSearch.Conflicts[0]
	if c.OriginalTopic != "arch/conflict" || !strings.HasPrefix(c.ConflictTopic, "conflict/") ||
		c.SourceRevision != 3 || c.Title != "WT auth v3" || c.Note != "Use worktree oauth flow" || !c.Shared {
		t.Fatalf("unexpected conflict details: %+v", c)
	}

	// Verify recent also surfaces conflicts and FTS finds the preserved worktree note.
	out.Reset()
	if err := Run(mainRepo, "memorin", []string{"recent", "--limit", "10"}, &out); err != nil {
		t.Fatalf("recent failed: %v", err)
	}
	var recentRes Matches
	if err := json.Unmarshal(out.Bytes(), &recentRes); err != nil {
		t.Fatal(err)
	}
	if len(recentRes.Conflicts) != 1 || recentRes.Conflicts[0].ConflictTopic != c.ConflictTopic {
		t.Fatalf("recent did not expose conflict: %+v", recentRes)
	}

	out.Reset()
	if err := Run(mainRepo, "memorin", []string{"search", "oauth flow"}, &out); err != nil {
		t.Fatalf("fts search for conflicting note failed: %v", err)
	}
	if !strings.Contains(out.String(), c.ConflictTopic) {
		t.Fatalf("FTS search did not find preserved conflict note: %s", out.String())
	}

	// Verify revision chains and shared state were preserved in SQLite and export.
	db, err := OpenStore(mainRepo, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	assertRevCount := func(topic string, want int) {
		t.Helper()
		var got int
		if err := db.QueryRow("SELECT COUNT(*) FROM notes WHERE topic=?", topic).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("topic %q revisions = %d, want %d", topic, got, want)
		}
	}
	assertRevCount("arch/existing", 2)
	assertRevCount("wt/only", 2)
	assertRevCount("arch/conflict", 2)
	assertRevCount(c.ConflictTopic, 3)

	// Export shared notes: must include arch/existing, wt/only, arch/same (upgraded shared), arch/conflict, and conflict topic.
	out.Reset()
	if err := Run(mainRepo, "memorin", []string{"export"}, &out); err != nil {
		t.Fatalf("export failed: %v", err)
	}
	var exp ExportResult
	if err := json.Unmarshal(out.Bytes(), &exp); err != nil {
		t.Fatal(err)
	}
	exported := map[string]bool{}
	for _, topic := range exp.Topics {
		exported[topic] = true
	}
	for _, want := range []string{"arch/existing", "wt/only", "arch/same", "arch/conflict", c.ConflictTopic} {
		if !exported[want] {
			t.Fatalf("expected shared topic %q in export, got %+v", want, exp.Topics)
		}
	}

	// Idempotency: reopening from worktree must not create duplicate conflicts.
	out.Reset()
	if err := Run(wtPath, "memorin", []string{"search", "arch/conflict"}, &out); err != nil {
		t.Fatal(err)
	}
	var secondSearch Matches
	if err := json.Unmarshal(out.Bytes(), &secondSearch); err != nil {
		t.Fatal(err)
	}
	if len(secondSearch.Conflicts) != 1 {
		t.Fatalf("reopening duplicated conflicts: %+v", secondSearch.Conflicts)
	}
}

func TestMemorinPreservesDivergentHistoryWithSameActiveNoteAndIdempotency(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(state.StateDirEnv, stateDir)

	mainRepo := initMemorinGitRepo(t)
	wtPath := filepath.Join(t.TempDir(), "wt-history")
	runMemorinGit(t, mainRepo, "worktree", "add", "-b", "feat/history", wtPath, "HEAD")

	// Seed main DB directly so we can attach vectors and multiple revisions cleanly.
	mainDB, err := OpenStore(mainRepo, true)
	if err != nil {
		t.Fatal(err)
	}
	seedNote := func(db *sql.DB, topic, title, body string, shared bool, vec memorinVector) {
		t.Helper()
		n := Note{Topic: topic, Title: title, Note: body, Shared: shared}
		if err := saveMemorinNote(db, &n, vec); err != nil {
			t.Fatal(err)
		}
	}
	vecMainV1 := memorinVector{Model: "embed-v1", Values: []float64{1, 0}}
	vecWTV1 := memorinVector{Model: "embed-v1", Values: []float64{0, 1}}
	vecActive := memorinVector{Model: "embed-v1", Values: []float64{0.6, 0.8}}

	// Topic 1: Same active title+note, divergent prior revisions.
	seedNote(mainDB, "arch/divergent", "Main draft v1", "Initial main rationale", false, vecMainV1)
	seedNote(mainDB, "arch/divergent", "Agreed spec", "Final agreed architecture", false, memorinVector{})
	// Topic 2: Multi-revision equivalent chain (only shared/vectors differ).
	seedNote(mainDB, "arch/equiv", "Step 1", "Shared step one", false, memorinVector{})
	seedNote(mainDB, "arch/equiv", "Step 2", "Shared step two", false, memorinVector{})
	mainDB.Close()

	// Seed legacy worktree DB at memory/<sha256(wtPath)>/memory.db.
	canonWT, err := state.CanonicalLocation(wtPath)
	if err != nil {
		t.Fatal(err)
	}
	legacyDBPath := filepath.Join(stateDir, "memory", fmt.Sprintf("%x", sha256.Sum256([]byte(canonWT))), "memory.db")
	if err := os.MkdirAll(filepath.Dir(legacyDBPath), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyDB, err := sql.Open("sqlite", legacyDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := initMemorinStore(legacyDB); err != nil {
		legacyDB.Close()
		t.Fatal(err)
	}
	// Divergent 3-revision chain ending in the exact same active title+note.
	seedNote(legacyDB, "arch/divergent", "WT draft v1", "Alternative worktree exploration", true, vecWTV1)
	seedNote(legacyDB, "arch/divergent", "WT draft v2", "Refined worktree draft", false, memorinVector{})
	seedNote(legacyDB, "arch/divergent", "Agreed spec", "Final agreed architecture", true, vecActive)
	// Equivalent 2-revision chain adding shared flags and vectors.
	seedNote(legacyDB, "arch/equiv", "Step 1", "Shared step one", true, vecMainV1)
	seedNote(legacyDB, "arch/equiv", "Step 2", "Shared step two", true, vecWTV1)
	legacyDB.Close()

	// Opening via search triggers transactional consolidation.
	var out bytes.Buffer
	if err := Run(wtPath, "memorin", []string{"search", "arch/divergent"}, &out); err != nil {
		t.Fatalf("search arch/divergent failed: %v", err)
	}
	var searchRes Matches
	if err := json.Unmarshal(out.Bytes(), &searchRes); err != nil {
		t.Fatal(err)
	}
	if searchRes.Mode != "exact" || len(searchRes.Matches) != 1 || searchRes.Matches[0].Revision != 2 || searchRes.Matches[0].Note != "Final agreed architecture" {
		t.Fatalf("primary active note should remain canonical reference: %+v", searchRes)
	}
	if len(searchRes.Conflicts) != 1 {
		t.Fatalf("expected 1 conflict preserving divergent history, got %+v", searchRes.Conflicts)
	}
	conflictTopic := searchRes.Conflicts[0].ConflictTopic
	if searchRes.Conflicts[0].OriginalTopic != "arch/divergent" || !strings.HasPrefix(conflictTopic, "conflict/") || searchRes.Conflicts[0].SourceRevision != 3 || !searchRes.Conflicts[0].Shared {
		t.Fatalf("unexpected conflict record: %+v", searchRes.Conflicts[0])
	}

	// Verify both full histories, vectors, and shared flags are recoverable in the consolidated DB.
	db, err := OpenStore(mainRepo, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	readChain := func(topic string) []rawNoteRow {
		t.Helper()
		rows, err := db.Query("SELECT topic, revision, title, note, superseded_by, model, dimensions, vector, shared FROM notes WHERE topic=? ORDER BY revision ASC", topic)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var chain []rawNoteRow
		for rows.Next() {
			var r rawNoteRow
			if err := rows.Scan(&r.topic, &r.revision, &r.title, &r.note, &r.supersededBy, &r.model, &r.dimensions, &r.vector, &r.shared); err != nil {
				t.Fatal(err)
			}
			chain = append(chain, r)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return chain
	}

	mainChain := readChain("arch/divergent")
	if len(mainChain) != 2 ||
		mainChain[0].title != "Main draft v1" || mainChain[0].note != "Initial main rationale" || mainChain[0].dimensions != 2 ||
		mainChain[1].title != "Agreed spec" || mainChain[1].shared != 1 || mainChain[1].dimensions != 2 || mainChain[1].vector != vecActive.serialized() {
		t.Fatalf("unexpected main chain after consolidation: %+v", mainChain)
	}

	wtChain := readChain(conflictTopic)
	if len(wtChain) != 3 ||
		wtChain[0].title != "WT draft v1" || wtChain[0].note != "Alternative worktree exploration" || wtChain[0].shared != 1 || wtChain[0].dimensions != 2 ||
		wtChain[1].title != "WT draft v2" || wtChain[1].note != "Refined worktree draft" ||
		wtChain[2].title != "Agreed spec" || wtChain[2].shared != 1 || wtChain[2].dimensions != 2 {
		t.Fatalf("unexpected preserved worktree history under %s: %+v", conflictTopic, wtChain)
	}

	// Equivalent multi-revision chain must NOT create a conflict or duplicate revisions, while merging shared+vectors.
	equivChain := readChain("arch/equiv")
	if len(equivChain) != 2 ||
		equivChain[0].shared != 1 || equivChain[0].vector != vecMainV1.serialized() ||
		equivChain[1].shared != 1 || equivChain[1].vector != vecWTV1.serialized() {
		t.Fatalf("unexpected consolidated equivalent chain: %+v", equivChain)
	}

	// Reopening from both main and worktree must be idempotent (no duplicate revisions or conflicts).
	out.Reset()
	if err := Run(mainRepo, "memorin", []string{"recent", "--limit", "10"}, &out); err != nil {
		t.Fatal(err)
	}
	var recentMain Matches
	if err := json.Unmarshal(out.Bytes(), &recentMain); err != nil {
		t.Fatal(err)
	}
	if len(recentMain.Conflicts) != 1 {
		t.Fatalf("expected exactly 1 unresolved conflict after reopen from main, got %+v", recentMain.Conflicts)
	}
	out.Reset()
	if err := Run(wtPath, "memorin", []string{"search", "arch/divergent"}, &out); err != nil {
		t.Fatal(err)
	}
	var secondWT Matches
	if err := json.Unmarshal(out.Bytes(), &secondWT); err != nil {
		t.Fatal(err)
	}
	if len(secondWT.Conflicts) != 1 || len(readChain("arch/divergent")) != 2 || len(readChain(conflictTopic)) != 3 || len(readChain("arch/equiv")) != 2 {
		t.Fatalf("reopening store duplicated revisions or conflicts: %+v", secondWT)
	}
}
