package memorin

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/state"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

const memorinWorktreeMetaSchema = `
CREATE TABLE IF NOT EXISTS merged_worktree_stores (
  store_key TEXT PRIMARY KEY,
  source_path TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS memory_conflicts (
  id INTEGER PRIMARY KEY,
  original_topic TEXT NOT NULL,
  conflict_topic TEXT NOT NULL UNIQUE,
  source_worktree TEXT NOT NULL,
  source_revision INTEGER NOT NULL,
  resolved INTEGER NOT NULL DEFAULT 0
);`

type legacyWorktreeStore struct {
	key      string
	path     string
	worktree string
}

type rawNoteRow struct {
	topic        string
	revision     int
	title        string
	note         string
	supersededBy sql.NullInt64
	model        string
	dimensions   int
	vector       string
	shared       int
}

type dstNoteRow struct {
	id int64
	rawNoteRow
}

func resolveMemoryWorkspaces(callerWorkspace, base string) (string, []string) {
	if !worktree.IsGitRepo(callerWorkspace) {
		return callerWorkspace, nil
	}
	mainRoot, linked, err := worktree.WorktreePaths(callerWorkspace)
	if err != nil || mainRoot == "" {
		return callerWorkspace, nil
	}
	canonicalMain, err := state.CanonicalLocation(mainRoot)
	if err != nil {
		return callerWorkspace, nil
	}
	seen := map[string]bool{strings.ToLower(canonicalMain): true}
	var legacy []string
	addCandidate := func(candidate string) {
		canon, err := state.CanonicalLocation(candidate)
		if err != nil || canon == "" {
			return
		}
		norm := strings.ToLower(canon)
		if seen[norm] {
			return
		}
		seen[norm] = true
		legacy = append(legacy, canon)
	}
	if callerWorkspace != canonicalMain {
		addCandidate(callerWorkspace)
	}
	for _, wt := range linked {
		addCandidate(wt)
	}
	mainKey := fmt.Sprintf("%x", sha256.Sum256([]byte(canonicalMain)))
	wtRoot := filepath.Join(base, "worktrees", mainKey)
	if entries, err := os.ReadDir(wtRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				addCandidate(filepath.Join(wtRoot, entry.Name()))
			}
		}
	}
	sort.Strings(legacy)
	return canonicalMain, legacy
}

func findLegacyWorktreeStores(base, canonicalDBPath string, legacyWorkspaces []string) ([]legacyWorktreeStore, error) {
	var stores []legacyWorktreeStore
	for _, wt := range legacyWorkspaces {
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(wt)))
		path := filepath.Join(base, "memory", key, "memory.db")
		if strings.EqualFold(filepath.Clean(path), filepath.Clean(canonicalDBPath)) {
			continue
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := state.RequireUnredirected(path); err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		stores = append(stores, legacyWorktreeStore{key: key, path: path, worktree: wt})
	}
	return stores, nil
}

func consolidateLegacyWorktreeStores(dst *sql.DB, stores []legacyWorktreeStore) error {
	for _, src := range stores {
		merged, err := isWorktreeStoreMerged(dst, src.key)
		if err != nil {
			return err
		}
		if merged {
			continue
		}
		topics, byTopic, err := readLegacyStoreNotes(src.path)
		if err != nil {
			return fmt.Errorf("read legacy worktree memory %s: %w", src.path, err)
		}
		if err := mergeLegacyStoreTx(dst, src, topics, byTopic); err != nil {
			return fmt.Errorf("consolidate legacy worktree memory %s: %w", src.path, err)
		}
	}
	return nil
}

func isWorktreeStoreMerged(db *sql.DB, storeKey string) (bool, error) {
	var marker int
	err := db.QueryRow("SELECT 1 FROM merged_worktree_stores WHERE store_key=?", storeKey).Scan(&marker)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func readLegacyStoreNotes(path string) ([]string, map[string][]rawNoteRow, error) {
	if strings.ContainsAny(path, "?#") {
		return nil, nil, errors.New("legacy memory database path cannot contain ? or #")
	}
	srcDB, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, nil, err
	}
	defer srcDB.Close()
	srcDB.SetMaxOpenConns(1)
	if _, err := srcDB.Exec("PRAGMA busy_timeout=3000"); err != nil {
		return nil, nil, err
	}

	hasNotes, hasShared, err := inspectNotesTable(srcDB)
	if err != nil || !hasNotes {
		return nil, nil, err
	}

	sharedExpr := "0"
	if hasShared {
		sharedExpr = "shared"
	}
	rows, err := srcDB.Query(
		"SELECT topic, revision, title, note, superseded_by, model, dimensions, vector, " + sharedExpr +
			" FROM notes ORDER BY topic ASC, revision ASC",
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var topics []string
	byTopic := map[string][]rawNoteRow{}
	for rows.Next() {
		var r rawNoteRow
		if err := rows.Scan(&r.topic, &r.revision, &r.title, &r.note, &r.supersededBy, &r.model, &r.dimensions, &r.vector, &r.shared); err != nil {
			return nil, nil, err
		}
		if _, seen := byTopic[r.topic]; !seen {
			topics = append(topics, r.topic)
		}
		byTopic[r.topic] = append(byTopic[r.topic], r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return topics, byTopic, nil
}

func inspectNotesTable(db *sql.DB) (hasTable, hasShared bool, err error) {
	rows, err := db.Query("PRAGMA table_info(notes)")
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	for rows.Next() {
		hasTable = true
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, false, err
		}
		if name == "shared" {
			hasShared = true
		}
	}
	return hasTable, hasShared, rows.Err()
}

func mergeLegacyStoreTx(dst *sql.DB, src legacyWorktreeStore, topics []string, byTopic map[string][]rawNoteRow) error {
	tx, err := dst.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var marker int
	err = tx.QueryRow("SELECT 1 FROM merged_worktree_stores WHERE store_key=?", src.key).Scan(&marker)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	for _, topic := range topics {
		srcRows := byTopic[topic]
		if len(srcRows) == 0 {
			continue
		}
		srcActive := activeRawNote(srcRows)

		dstRows, err := readTopicRowsTx(tx, topic)
		if err != nil {
			return err
		}
		if len(dstRows) == 0 {
			if err := insertNoteChain(tx, topic, srcRows); err != nil {
				return err
			}
			continue
		}

		dstActive, hasDstActive := activeDstNote(dstRows)
		switch {
		case hasDstActive && historiesEquivalent(dstRows, srcRows):
			// Identical revision chains: merge shared flags and missing vectors in-place without duplicating.
			if err := mergeEquivalentHistoryTx(tx, dstRows, srcRows); err != nil {
				return err
			}
		default:
			// Divergent active content or divergent prior revisions: keep primary checkout's active note
			// as reference and preserve the full worktree chain under a visible conflict/<slug> topic.
			if hasDstActive && dstActive.title == srcActive.title && dstActive.note == srcActive.note {
				if err := mergeRowMetadataTx(tx, dstActive, srcActive); err != nil {
					return err
				}
			}
			conflictTopic, err := uniqueConflictTopic(tx, topic, src.worktree, src.key)
			if err != nil {
				return err
			}
			if err := insertNoteChain(tx, conflictTopic, srcRows); err != nil {
				return err
			}
			if _, err := tx.Exec(
				"INSERT INTO memory_conflicts(original_topic, conflict_topic, source_worktree, source_revision, resolved) VALUES(?,?,?,?,0)",
				topic, conflictTopic, src.worktree, srcActive.revision,
			); err != nil {
				return err
			}
		}
	}

	if _, err := tx.Exec("INSERT INTO merged_worktree_stores(store_key, source_path) VALUES(?,?)", src.key, src.path); err != nil {
		return err
	}
	return tx.Commit()
}

func readTopicRowsTx(tx *sql.Tx, topic string) ([]dstNoteRow, error) {
	rows, err := tx.Query(
		"SELECT id, topic, revision, title, note, superseded_by, model, dimensions, vector, shared FROM notes WHERE topic=? ORDER BY revision ASC",
		topic,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []dstNoteRow
	for rows.Next() {
		var r dstNoteRow
		if err := rows.Scan(&r.id, &r.topic, &r.revision, &r.title, &r.note, &r.supersededBy, &r.model, &r.dimensions, &r.vector, &r.shared); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

func activeDstNote(rows []dstNoteRow) (dstNoteRow, bool) {
	for i := len(rows) - 1; i >= 0; i-- {
		if !rows[i].supersededBy.Valid {
			return rows[i], true
		}
	}
	return dstNoteRow{}, false
}

func historiesEquivalent(dstRows []dstNoteRow, srcRows []rawNoteRow) bool {
	if len(dstRows) != len(srcRows) {
		return false
	}
	for i := range dstRows {
		d, s := dstRows[i].rawNoteRow, srcRows[i]
		if d.revision != s.revision || d.title != s.title || d.note != s.note || d.supersededBy != s.supersededBy {
			return false
		}
		if !vectorsCompatible(d, s) {
			return false
		}
	}
	return true
}

func vectorsCompatible(a, b rawNoteRow) bool {
	if a.dimensions == 0 || b.dimensions == 0 {
		return true
	}
	return a.model == b.model && a.dimensions == b.dimensions && a.vector == b.vector
}

func mergeEquivalentHistoryTx(tx *sql.Tx, dstRows []dstNoteRow, srcRows []rawNoteRow) error {
	for i := range dstRows {
		if err := mergeRowMetadataTx(tx, dstRows[i], srcRows[i]); err != nil {
			return err
		}
	}
	return nil
}

func mergeRowMetadataTx(tx *sql.Tx, dst dstNoteRow, src rawNoteRow) error {
	if src.shared != 0 && dst.shared == 0 {
		if _, err := tx.Exec("UPDATE notes SET shared=1 WHERE id=?", dst.id); err != nil {
			return err
		}
	}
	if dst.dimensions == 0 && src.dimensions > 0 {
		if _, err := tx.Exec("UPDATE notes SET model=?, dimensions=?, vector=? WHERE id=?", src.model, src.dimensions, src.vector, dst.id); err != nil {
			return err
		}
	}
	return nil
}

func activeRawNote(rows []rawNoteRow) rawNoteRow {
	for i := len(rows) - 1; i >= 0; i-- {
		if !rows[i].supersededBy.Valid {
			return rows[i]
		}
	}
	return rows[len(rows)-1]
}

func insertNoteChain(tx *sql.Tx, targetTopic string, rows []rawNoteRow) error {
	for _, r := range rows {
		res, err := tx.Exec(
			`INSERT INTO notes(topic, revision, title, note, superseded_by, model, dimensions, vector, shared)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			targetTopic, r.revision, r.title, r.note, r.supersededBy, r.model, r.dimensions, r.vector, r.shared,
		)
		if err != nil {
			return err
		}
		if r.supersededBy.Valid {
			if rowID, err := res.LastInsertId(); err == nil {
				if _, err := tx.Exec("DELETE FROM notes_fts WHERE rowid=?", rowID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func uniqueConflictTopic(tx *sql.Tx, originalTopic, worktreePath, storeKey string) (string, error) {
	topicSlug := sanitizeTopicSegment(strings.ReplaceAll(originalTopic, "/", "-"))
	wtSlug := sanitizeTopicSegment(filepath.Base(worktreePath))
	shortHash := storeKey
	if len(shortHash) > 6 {
		shortHash = shortHash[:6]
	}
	basePart := topicSlug
	if wtSlug != "" {
		basePart += "-" + wtSlug
	}
	for attempt := 0; attempt < 1000; attempt++ {
		suffix := "-" + shortHash
		if attempt > 0 {
			suffix += "-" + strconv.Itoa(attempt+1)
		}
		maxPrefix := 48 - len(suffix)
		prefix := basePart
		if len(prefix) > maxPrefix {
			prefix = strings.TrimRight(prefix[:maxPrefix], "-_")
		}
		if prefix == "" {
			prefix = "note"
		}
		cand := "conflict/" + prefix + suffix
		if !TopicRegexp.MatchString(cand) {
			cand = "conflict/note" + suffix
		}
		var count int
		if err := tx.QueryRow("SELECT COUNT(*) FROM notes WHERE topic=?", cand).Scan(&count); err != nil {
			return "", err
		}
		if count == 0 {
			return cand, nil
		}
	}
	return "", fmt.Errorf("unable to allocate conflict topic for %q", originalTopic)
}

func sanitizeTopicSegment(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(raw) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			prevDash = false
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-_")
}

func listUnresolvedConflicts(db *sql.DB, topics []string) ([]Conflict, error) {
	hasTable, err := hasTableNamed(db, "memory_conflicts")
	if err != nil || !hasTable {
		return nil, err
	}
	query := `SELECT c.original_topic, c.conflict_topic, c.source_worktree, n.revision, n.title, n.note, n.shared
		FROM memory_conflicts c
		JOIN notes n ON n.topic = c.conflict_topic AND n.superseded_by IS NULL
		WHERE c.resolved = 0`
	var args []any
	if len(topics) > 0 {
		placeholders := strings.Repeat("?,", len(topics))
		placeholders = strings.TrimSuffix(placeholders, ",")
		query += " AND (c.original_topic IN (" + placeholders + ") OR c.conflict_topic IN (" + placeholders + "))"
		for _, t := range topics {
			args = append(args, t)
		}
		for _, t := range topics {
			args = append(args, t)
		}
	}
	query += " ORDER BY c.original_topic ASC, c.conflict_topic ASC"
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var conflicts []Conflict
	for rows.Next() {
		var c Conflict
		var sharedInt int
		if err := rows.Scan(&c.OriginalTopic, &c.ConflictTopic, &c.SourceWorktree, &c.SourceRevision, &c.Title, &c.Note, &sharedInt); err != nil {
			return nil, err
		}
		c.Shared = sharedInt != 0
		conflicts = append(conflicts, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return slices.Clip(conflicts), nil
}

func hasTableNamed(db *sql.DB, name string) (bool, error) {
	var found string
	err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
