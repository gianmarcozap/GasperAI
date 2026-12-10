package memorin

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/state"
	_ "modernc.org/sqlite"
)

var TopicRegexp = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}(/[a-z0-9][a-z0-9_-]{0,47}){0,3}$`)

type Note struct {
	Topic    string   `json:"topic"`
	Title    string   `json:"title"`
	Note     string   `json:"note"`
	Revision int      `json:"revision"`
	Shared   bool     `json:"shared,omitempty"`
	Score    *float64 `json:"score,omitempty"`
}

type Conflict struct {
	OriginalTopic  string `json:"original_topic"`
	ConflictTopic  string `json:"conflict_topic"`
	SourceWorktree string `json:"source_worktree"`
	SourceRevision int    `json:"source_revision"`
	Title          string `json:"title"`
	Note           string `json:"note"`
	Shared         bool   `json:"shared,omitempty"`
}

type Matches struct {
	Mode      string     `json:"mode"`
	Matches   []Note     `json:"matches"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
}

func encodeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func Run(root, command string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%s requires save, search, recent, checkpoint, export, or import", command)
	}
	if args[0] == "export" {
		return runMemorinExport(root, command, args[1:], out)
	}
	if args[0] == "import" {
		return runMemorinImport(root, command, args[1:], out)
	}
	if args[0] == "checkpoint" {
		return runMemorinCheckpoint(root, command, args[1:], out)
	}
	var note Note
	var query string
	var vectorPath string
	var score float64
	var vector memorinVector
	var err error
	save := false
	recent := false
	recentLimit := 0
	switch args[0] {
	case "save":
		save = true
		if len(args) < 4 || !TopicRegexp.MatchString(args[1]) {
			return fmt.Errorf("%s save requires TOPIC TITLE NOTE [--vector FILE] [--shared]; use a lowercase topic", command)
		}
		note = Note{Topic: args[1], Title: strings.TrimSpace(args[2]), Note: strings.TrimSpace(args[3])}
		if note.Title == "" || len(note.Title) > 200 || note.Note == "" || len(note.Note) > 4000 {
			return fmt.Errorf("%s requires a title (200 bytes max) and note (4000 bytes max)", command)
		}
		seenVector := false
		for i := 4; i < len(args); {
			switch args[i] {
			case "--shared":
				if note.Shared {
					return fmt.Errorf("%s save accepts --shared at most once", command)
				}
				note.Shared = true
				i++
			case "--vector":
				if seenVector || i+1 >= len(args) {
					return fmt.Errorf("%s save accepts --vector FILE at most once", command)
				}
				vector, err = loadMemorinVector(root, args[i+1])
				if err != nil {
					return err
				}
				seenVector = true
				i += 2
			default:
				return fmt.Errorf("%s save accepts only [--vector FILE] [--shared]", command)
			}
		}
	case "search":
		query, vectorPath, score, err = parseMemorinSearch(command, args[1:])
	case "recent", "latest", "last":
		recent = true
		recentLimit, err = parseMemorinRecent(command, args[0], args[1:])
	default:
		return fmt.Errorf("%s requires save, search, recent, checkpoint, export, or import", command)
	}
	if err != nil {
		return err
	}
	db, err := OpenStore(root, save)
	if err != nil {
		return err
	}
	if db == nil {
		if vectorPath != "" {
			if _, err := loadMemorinVector(root, vectorPath); err != nil {
				return err
			}
		}
		return encodeJSON(out, Matches{Mode: "none", Matches: []Note{}})
	}
	defer db.Close()
	if save {
		if err := saveMemorinNote(db, &note, vector); err != nil {
			return err
		}
		return encodeJSON(out, note)
	}
	if recent {
		result, err := recentMemorinNotes(db, recentLimit)
		if err != nil {
			return err
		}
		return encodeJSON(out, result)
	}
	result, err := searchMemorinNotes(db, query)
	if err != nil {
		return err
	}
	if len(result.Matches) == 0 && vectorPath != "" {
		vector, err := loadMemorinVector(root, vectorPath)
		if err != nil {
			return err
		}
		result, err = searchSemanticMemorin(db, vector, score)
		if err != nil {
			return err
		}
	}
	return encodeJSON(out, result)
}

func OpenStore(root string, create bool) (*sql.DB, error) {
	callerWorkspace, err := state.CanonicalLocation(root)
	if err != nil {
		return nil, err
	}
	base := os.Getenv(state.StateDirEnv)
	if base == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		base = filepath.Join(config, "GasperAI")
	}
	if !filepath.IsAbs(base) {
		return nil, fmt.Errorf("%s must be absolute", state.StateDirEnv)
	}
	base, err = state.ResolveOutsideWorkspace(callerWorkspace, base)
	if err != nil {
		return nil, err
	}
	storeWorkspace, legacyWorkspaces := resolveMemoryWorkspaces(callerWorkspace, base)
	if storeWorkspace != callerWorkspace {
		base, err = state.ResolveOutsideWorkspace(storeWorkspace, base)
		if err != nil {
			return nil, err
		}
	}
	key := sha256.Sum256([]byte(storeWorkspace))
	// Keep the original primary-checkout storage location so existing project notes stay directly accessible.
	path := filepath.Join(base, "memory", fmt.Sprintf("%x", key), "memory.db")
	if err := state.RequireSeparateWorkerState(callerWorkspace, path); err != nil {
		return nil, err
	}
	if storeWorkspace != callerWorkspace {
		if err := state.RequireSeparateWorkerState(storeWorkspace, path); err != nil {
			return nil, err
		}
	}
	if err := state.RequireUnredirected(path); err != nil {
		return nil, err
	}
	legacyStores, err := findLegacyWorktreeStores(base, path, legacyWorkspaces)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	missing := errors.Is(err, os.ErrNotExist)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return nil, errors.New("memory database must be a regular file")
	case missing && !create && len(legacyStores) == 0:
		return nil, nil
	case err != nil && !missing:
		return nil, err
	}
	needCreate := create || missing
	if needCreate {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
	}
	if strings.ContainsAny(path, "?#") {
		return nil, errors.New("memory database path cannot contain ? or #")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout=3000"); err != nil {
		db.Close()
		return nil, err
	}
	if needCreate {
		if err := initMemorinStore(db); err != nil {
			db.Close()
			return nil, err
		}
	} else {
		if err := ensureMemorinMigrations(db); err != nil {
			db.Close()
			return nil, err
		}
	}
	if len(legacyStores) > 0 {
		if err := consolidateLegacyWorktreeStores(db, legacyStores); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

func ensureMemorinSharedColumn(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(notes)")
	if err != nil {
		return err
	}
	hasTable := false
	hasShared := false
	for rows.Next() {
		hasTable = true
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "shared" {
			hasShared = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if hasTable && !hasShared {
		if _, err := db.Exec("ALTER TABLE notes ADD COLUMN shared INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	return nil
}

func initMemorinStore(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(memorinSchema); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return ensureMemorinMigrations(db)
}

func ensureMemorinMigrations(db *sql.DB) error {
	if err := ensureMemorinSharedColumn(db); err != nil {
		return err
	}
	_, err := db.Exec(memorinWorktreeMetaSchema)
	return err
}

const memorinSchema = `
CREATE TABLE IF NOT EXISTS notes (
  id INTEGER PRIMARY KEY,
  topic TEXT NOT NULL, revision INTEGER NOT NULL, title TEXT NOT NULL, note TEXT NOT NULL,
  superseded_by INTEGER, model TEXT NOT NULL, dimensions INTEGER NOT NULL, vector TEXT NOT NULL,
  shared INTEGER NOT NULL DEFAULT 0,
  UNIQUE (topic, revision)
);
CREATE UNIQUE INDEX IF NOT EXISTS current_topic ON notes(topic) WHERE superseded_by IS NULL;
CREATE VIRTUAL TABLE IF NOT EXISTS notes_fts USING fts5(topic, title, note);
CREATE TRIGGER IF NOT EXISTS notes_index_insert AFTER INSERT ON notes BEGIN
  INSERT INTO notes_fts(rowid, topic, title, note) VALUES (new.id, new.topic, new.title, new.note);
END;
CREATE TRIGGER IF NOT EXISTS notes_index_supersede AFTER UPDATE OF superseded_by ON notes
WHEN new.superseded_by IS NOT NULL BEGIN
  DELETE FROM notes_fts WHERE rowid=old.id;
END;`

func saveMemorinNote(db *sql.DB, note *Note, vector memorinVector) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Topic upsert applies within this workspace store; retain history outside the index.
	note.Revision = 1
	var previous int
	err = tx.QueryRow(`UPDATE notes SET superseded_by=revision+1
		WHERE topic=? AND superseded_by IS NULL RETURNING revision`, note.Topic).Scan(&previous)
	if err == nil {
		note.Revision = previous + 1
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	sharedInt := 0
	if note.Shared {
		sharedInt = 1
	}
	if _, err := tx.Exec(`INSERT INTO notes(topic, revision, title, note, model, dimensions, vector, shared)
		VALUES(?,?,?,?,?,?,?,?)`, note.Topic, note.Revision, note.Title, note.Note,
		vector.Model, len(vector.Values), vector.serialized(), sharedInt); err != nil {
		return err
	}
	return tx.Commit()
}

const memorinCurrentPredicate = "n.superseded_by IS NULL"
const memorinColumns = "n.topic,n.title,n.note,n.revision"

func findMemorinTopic(db *sql.DB, topic string) (Note, error) {
	var note Note
	err := db.QueryRow("SELECT "+memorinColumns+" FROM notes n WHERE n.topic=? AND "+memorinCurrentPredicate, topic).
		Scan(&note.Topic, &note.Title, &note.Note, &note.Revision)
	return note, err
}

func HandoffNote(root, topic string) (Note, error) {
	const maxNoteBytes = 1024
	db, err := OpenStore(root, false)
	if err != nil {
		return Note{}, err
	}
	if db == nil {
		return Note{}, fmt.Errorf("memory topic %q not found in this workspace", topic)
	}
	defer db.Close()
	note, err := findMemorinTopic(db, topic)
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, fmt.Errorf("memory topic %q not found in this workspace", topic)
	}
	if err != nil {
		return Note{}, err
	}
	if len(note.Note) > maxNoteBytes {
		return Note{}, fmt.Errorf("memory topic %q exceeds the handoff limit of %d note bytes", topic, maxNoteBytes)
	}
	return note, nil
}

const (
	defaultMemorinRecentLimit = 3
	maxMemorinRecentLimit     = 20
)

func parseMemorinRecent(command, subcommand string, args []string) (int, error) {
	if len(args) == 0 {
		return defaultMemorinRecentLimit, nil
	}
	if len(args) != 2 || args[0] != "--limit" {
		return 0, fmt.Errorf("%s %s accepts only optional --limit N (1-%d)", command, subcommand, maxMemorinRecentLimit)
	}
	limit, err := strconv.Atoi(args[1])
	if err != nil || limit < 1 || limit > maxMemorinRecentLimit {
		return 0, fmt.Errorf("%s %s --limit must be an integer from 1 to %d", command, subcommand, maxMemorinRecentLimit)
	}
	return limit, nil
}

func recentMemorinNotes(db *sql.DB, limit int) (Matches, error) {
	result := Matches{Mode: "none", Matches: []Note{}}
	rows, err := db.Query("SELECT "+memorinColumns+" FROM notes n WHERE "+memorinCurrentPredicate+" ORDER BY n.id DESC LIMIT ?", limit)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var note Note
		if err := rows.Scan(&note.Topic, &note.Title, &note.Note, &note.Revision); err != nil {
			rows.Close()
			return result, err
		}
		result.Matches = append(result.Matches, note)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return result, err
	}
	if len(result.Matches) > 0 {
		result.Mode = "recent"
	}
	conflicts, err := listUnresolvedConflicts(db, nil)
	if err != nil {
		return result, err
	}
	result.Conflicts = conflicts
	return result, nil
}

func searchMemorinNotes(db *sql.DB, query string) (Matches, error) {
	result := Matches{Mode: "none", Matches: []Note{}}
	exact, err := findMemorinTopic(db, query)
	if err == nil {
		conflicts, cErr := listUnresolvedConflicts(db, []string{exact.Topic})
		if cErr != nil {
			return result, cErr
		}
		return Matches{Mode: "exact", Matches: []Note{exact}, Conflicts: conflicts}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	terms := memorinSearchTerms(query)
	if len(terms) > 0 {
		for i, term := range terms {
			terms[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
		}
		rows, err := db.Query("SELECT "+memorinColumns+" FROM notes_fts JOIN notes n ON notes_fts.rowid=n.id"+
			" WHERE notes_fts MATCH ? AND "+memorinCurrentPredicate+" ORDER BY bm25(notes_fts),n.topic LIMIT 3", strings.Join(terms, " AND "))
		if err != nil {
			return result, err
		}
		for rows.Next() {
			var note Note
			if err := rows.Scan(&note.Topic, &note.Title, &note.Note, &note.Revision); err != nil {
				rows.Close()
				return result, err
			}
			result.Matches = append(result.Matches, note)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return result, err
		}
		if len(result.Matches) > 0 {
			result.Mode = "text"
			topics := make([]string, 0, len(result.Matches))
			for _, m := range result.Matches {
				topics = append(topics, m.Topic)
			}
			conflicts, cErr := listUnresolvedConflicts(db, topics)
			if cErr != nil {
				return result, cErr
			}
			result.Conflicts = conflicts
			return result, nil
		}
	}
	return result, nil
}

func memorinSearchTerms(query string) []string {
	var terms []string
	for _, term := range strings.Fields(query) {
		term = strings.Trim(term, `"`)
		if term != "" {
			terms = append(terms, term)
		}
	}
	return terms
}
