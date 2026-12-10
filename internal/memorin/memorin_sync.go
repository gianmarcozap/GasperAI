package memorin

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/state"
)

const (
	DefaultSharedMemoryFile = "GASPER_MEMORY.md"
	sharedMemoryMarker      = "<!-- gasperai:memory/v1 -->"
)

type ExportResult struct {
	File     string   `json:"file"`
	Exported int      `json:"exported"`
	Topics   []string `json:"topics"`
}

type ImportResult struct {
	File      string   `json:"file"`
	Imported  int      `json:"imported"`
	Unchanged int      `json:"unchanged"`
	Topics    []string `json:"topics"`
}

func parseSyncFileArg(command, sub string, args []string) (string, error) {
	if len(args) == 0 {
		return DefaultSharedMemoryFile, nil
	}
	if len(args) != 2 || args[0] != "--file" || strings.TrimSpace(args[1]) == "" {
		return "", fmt.Errorf("%s %s accepts only optional --file RELATIVE_PATH", command, sub)
	}
	rel := filepath.Clean(strings.TrimSpace(args[1]))
	if !filepath.IsLocal(rel) || rel == "." {
		return "", fmt.Errorf("%s %s --file must be a relative workspace path", command, sub)
	}
	return rel, nil
}

func runMemorinExport(root, command string, args []string, out io.Writer) error {
	relFile, err := parseSyncFileArg(command, "export", args)
	if err != nil {
		return err
	}
	workspace, err := state.CanonicalLocation(root)
	if err != nil {
		return err
	}
	target := filepath.Join(workspace, relFile)
	if err := state.RequireUnredirected(target); err != nil {
		return err
	}

	var notes []Note
	db, err := OpenStore(root, false)
	if err != nil {
		return err
	}
	if db != nil {
		defer db.Close()
		notes, err = listSharedNotes(db)
		if err != nil {
			return err
		}
	}

	content := renderSharedMemoryMarkdown(notes)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}

	topics := make([]string, 0, len(notes))
	for _, n := range notes {
		topics = append(topics, n.Topic)
	}
	return encodeJSON(out, ExportResult{
		File:     filepath.ToSlash(relFile),
		Exported: len(notes),
		Topics:   topics,
	})
}

func runMemorinImport(root, command string, args []string, out io.Writer) error {
	relFile, err := parseSyncFileArg(command, "import", args)
	if err != nil {
		return err
	}
	workspace, err := state.CanonicalLocation(root)
	if err != nil {
		return err
	}
	source := filepath.Join(workspace, relFile)
	if err := state.RequireUnredirected(source); err != nil {
		return err
	}
	regular, err := regularFile(source)
	if err != nil {
		return err
	}
	if !regular {
		return fmt.Errorf("shared memory file %q not found or not a regular file", relFile)
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	parsed, err := parseSharedMemoryMarkdown(string(raw))
	if err != nil {
		return err
	}

	db, err := OpenStore(root, true)
	if err != nil {
		return err
	}
	defer db.Close()

	res := ImportResult{
		File:   filepath.ToSlash(relFile),
		Topics: make([]string, 0, len(parsed)),
	}
	for _, entry := range parsed {
		existing, shared, err := findMemorinTopicWithShared(db, entry.Topic)
		if err == nil && existing.Title == entry.Title && existing.Note == entry.Note && shared {
			res.Unchanged++
			res.Topics = append(res.Topics, entry.Topic)
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		n := Note{
			Topic:  entry.Topic,
			Title:  entry.Title,
			Note:   entry.Note,
			Shared: true,
		}
		if err := saveMemorinNote(db, &n, memorinVector{}); err != nil {
			return err
		}
		res.Imported++
		res.Topics = append(res.Topics, entry.Topic)
	}
	return encodeJSON(out, res)
}

func listSharedNotes(db *sql.DB) ([]Note, error) {
	rows, err := db.Query("SELECT " + memorinColumns + " FROM notes n WHERE " + memorinCurrentPredicate + " AND n.shared=1 ORDER BY n.topic ASC")
	if err != nil {
		return nil, err
	}
	var notes []Note
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.Topic, &n.Title, &n.Note, &n.Revision); err != nil {
			rows.Close()
			return nil, err
		}
		n.Shared = true
		notes = append(notes, n)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	return notes, nil
}

func findMemorinTopicWithShared(db *sql.DB, topic string) (Note, bool, error) {
	var note Note
	var sharedInt int
	err := db.QueryRow("SELECT "+memorinColumns+",n.shared FROM notes n WHERE n.topic=? AND "+memorinCurrentPredicate, topic).
		Scan(&note.Topic, &note.Title, &note.Note, &note.Revision, &sharedInt)
	note.Shared = sharedInt != 0
	return note, note.Shared, err
}

func renderSharedMemoryMarkdown(notes []Note) string {
	var b strings.Builder
	b.WriteString(sharedMemoryMarker + "\n")
	b.WriteString("# GasperAI Shared Memory\n\n")
	b.WriteString("<!-- Managed by `gasperai memorin export`. Update via `gasperai memorin save TOPIC TITLE NOTE --shared`. -->\n")
	if len(notes) == 0 {
		b.WriteString("\n_No shared notes exported yet._\n")
		return b.String()
	}
	for _, n := range notes {
		b.WriteString("\n## " + n.Topic + "\n")
		b.WriteString("**Title:** " + n.Title + "\n\n")
		b.WriteString(strings.TrimSpace(n.Note) + "\n")
	}
	return b.String()
}

func parseSharedMemoryMarkdown(raw string) ([]Note, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != sharedMemoryMarker {
		return nil, fmt.Errorf("shared memory file must start with %s", sharedMemoryMarker)
	}
	var notes []Note
	seen := make(map[string]bool)
	var current *Note
	var bodyLines []string

	flush := func() error {
		if current == nil {
			return nil
		}
		current.Note = strings.TrimSpace(strings.Join(bodyLines, "\n"))
		if current.Title == "" || len(current.Title) > 200 || current.Note == "" || len(current.Note) > 4000 {
			return fmt.Errorf("invalid shared memory entry for topic %q: requires title (<=200B) and note (<=4000B)", current.Topic)
		}
		notes = append(notes, *current)
		current = nil
		bodyLines = nil
		return nil
	}

	for _, line := range lines[1:] {
		if strings.HasPrefix(line, "## ") {
			if err := flush(); err != nil {
				return nil, err
			}
			topic := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if !TopicRegexp.MatchString(topic) {
				return nil, fmt.Errorf("invalid shared memory topic %q", topic)
			}
			if seen[topic] {
				return nil, fmt.Errorf("duplicate shared memory topic %q", topic)
			}
			seen[topic] = true
			current = &Note{Topic: topic, Shared: true}
			continue
		}
		if current == nil {
			continue
		}
		if current.Title == "" && strings.HasPrefix(line, "**Title:**") {
			current.Title = strings.TrimSpace(strings.TrimPrefix(line, "**Title:**"))
			continue
		}
		bodyLines = append(bodyLines, line)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return notes, nil
}
