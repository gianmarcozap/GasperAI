package memorin

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

const (
	checkpointTopicPrefix   = "checkpoint/"
	checkpointMaxNoteBytes  = 4000
	checkpointMaxTitleBytes = 200
)

var checkpointTaskIDRegexp = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)

// Checkpoint stores a structured pre-compaction task snapshot in Memorín.
type Checkpoint struct {
	TaskID    string   `json:"task_id"`
	Topic     string   `json:"topic"`
	Revision  int      `json:"revision"`
	Branch    string   `json:"branch,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Summary   string   `json:"summary"`
	Next      string   `json:"next,omitempty"`
	Decisions string   `json:"decisions,omitempty"`
	Blockers  string   `json:"blockers,omitempty"`
	Files     []string `json:"files,omitempty"`
	SavedAt   string   `json:"saved_at,omitempty"`
}

type checkpointPayload struct {
	Version   int      `json:"v"`
	TaskID    string   `json:"task_id"`
	Branch    string   `json:"branch,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Summary   string   `json:"summary"`
	Next      string   `json:"next,omitempty"`
	Decisions string   `json:"decisions,omitempty"`
	Blockers  string   `json:"blockers,omitempty"`
	Files     []string `json:"files,omitempty"`
	SavedAt   string   `json:"saved_at,omitempty"`
}

// CheckpointTopic returns a deterministic Memorín topic for taskID that always matches TopicRegexp.
// When len(taskID) > 48 (or sanitization alters it), a deterministic hash suffix is appended.
func CheckpointTopic(taskID string) string {
	trimmed := strings.TrimSpace(taskID)
	slug := sanitizeTopicSegment(trimmed)
	if len(trimmed) <= 48 && slug != "" && slug == trimmed {
		cand := checkpointTopicPrefix + slug
		if TopicRegexp.MatchString(cand) {
			return cand
		}
	}
	sum := sha256.Sum256([]byte(taskID))
	suffix := fmt.Sprintf("-%x", sum)[:9]
	maxPrefix := 48 - len(suffix)
	prefix := slug
	if len(prefix) > maxPrefix {
		prefix = strings.TrimRight(prefix[:maxPrefix], "-_")
	}
	if prefix == "" {
		prefix = "task"
	}
	cand := checkpointTopicPrefix + prefix + suffix
	if !TopicRegexp.MatchString(cand) {
		return checkpointTopicPrefix + "task" + suffix
	}
	return cand
}

// SaveCheckpoint captures Git branch and HEAD commit best-effort and stores a
// structured parseable note (<= 4000 bytes) under the task's checkpoint topic.
func SaveCheckpoint(root string, cp Checkpoint) (Checkpoint, error) {
	cp.TaskID = strings.TrimSpace(cp.TaskID)
	if !checkpointTaskIDRegexp.MatchString(cp.TaskID) || !filepath.IsLocal(cp.TaskID) {
		return Checkpoint{}, errors.New("checkpoint requires a valid lowercase task ID (a-z, 0-9, -, _)")
	}
	cp.Summary = strings.TrimSpace(cp.Summary)
	if cp.Summary == "" {
		return Checkpoint{}, errors.New("checkpoint requires a non-empty summary")
	}
	cp.Next = strings.TrimSpace(cp.Next)
	cp.Decisions = strings.TrimSpace(cp.Decisions)
	cp.Blockers = strings.TrimSpace(cp.Blockers)
	cp.Files = normalizeCheckpointFiles(cp.Files)
	cp.Branch = strings.TrimSpace(cp.Branch)
	cp.Commit = strings.TrimSpace(cp.Commit)
	cp.SavedAt = strings.TrimSpace(cp.SavedAt)

	if worktree.IsGitRepo(root) {
		if cp.Branch == "" {
			if branch, err := worktree.CurrentBranch(root); err == nil {
				cp.Branch = strings.TrimSpace(branch)
			}
		}
		if cp.Commit == "" {
			if commit, err := worktree.Commit(root, "HEAD"); err == nil {
				cp.Commit = strings.TrimSpace(commit)
			}
		}
	}
	if cp.SavedAt == "" {
		cp.SavedAt = time.Now().UTC().Format(time.RFC3339)
	}

	cp.Topic = CheckpointTopic(cp.TaskID)
	noteBody, err := marshalCheckpointNote(&cp)
	if err != nil {
		return Checkpoint{}, err
	}
	title := truncateUTF8("Checkpoint: "+cp.TaskID, checkpointMaxTitleBytes)

	db, err := OpenStore(root, true)
	if err != nil {
		return Checkpoint{}, err
	}
	defer db.Close()

	note := Note{
		Topic: cp.Topic,
		Title: title,
		Note:  noteBody,
	}
	if err := saveMemorinNote(db, &note, memorinVector{}); err != nil {
		return Checkpoint{}, err
	}
	cp.Revision = note.Revision
	return cp, nil
}

// LatestCheckpoint returns the latest saved checkpoint for taskID, or (nil, nil)
// when the workspace store or checkpoint topic does not exist.
func LatestCheckpoint(root, taskID string) (*Checkpoint, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, nil
	}
	db, err := OpenStore(root, false)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, nil
	}
	defer db.Close()

	topic := CheckpointTopic(taskID)
	note, err := findMemorinTopic(db, topic)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cp, err := parseCheckpointNote(note, taskID)
	if err != nil {
		return nil, err
	}
	return &cp, nil
}

func runMemorinCheckpoint(root, command string, args []string, out io.Writer) error {
	cp, err := parseCheckpointArgs(command, args)
	if err != nil {
		return err
	}
	saved, err := SaveCheckpoint(root, cp)
	if err != nil {
		return err
	}
	return encodeJSON(out, saved)
}

func parseCheckpointArgs(command string, args []string) (Checkpoint, error) {
	if len(args) < 2 {
		return Checkpoint{}, fmt.Errorf("%s checkpoint requires TASK_ID SUMMARY [--next NEXT] [--decisions TEXT] [--blockers TEXT] [--files FILE1,FILE2]", command)
	}
	taskID := strings.TrimSpace(args[0])
	if !checkpointTaskIDRegexp.MatchString(taskID) || !filepath.IsLocal(taskID) {
		return Checkpoint{}, fmt.Errorf("%s checkpoint requires a valid lowercase task ID (a-z, 0-9, -, _)", command)
	}
	summary := strings.TrimSpace(args[1])
	if summary == "" || strings.HasPrefix(summary, "--") {
		return Checkpoint{}, fmt.Errorf("%s checkpoint requires a non-empty SUMMARY", command)
	}
	cp := Checkpoint{
		TaskID:  taskID,
		Summary: summary,
	}
	seen := make(map[string]bool)
	for i := 2; i < len(args); {
		flag := args[i]
		switch flag {
		case "--next", "--decisions", "--blockers", "--files":
			if seen[flag] {
				return Checkpoint{}, fmt.Errorf("%s checkpoint accepts %s at most once", command, flag)
			}
			if i+1 >= len(args) {
				return Checkpoint{}, fmt.Errorf("%s checkpoint requires a value after %s", command, flag)
			}
			val := strings.TrimSpace(args[i+1])
			if val == "" {
				return Checkpoint{}, fmt.Errorf("%s checkpoint %s cannot be empty", command, flag)
			}
			seen[flag] = true
			switch flag {
			case "--next":
				cp.Next = val
			case "--decisions":
				cp.Decisions = val
			case "--blockers":
				cp.Blockers = val
			case "--files":
				files := parseCheckpointFilesFlag(val)
				if len(files) == 0 {
					return Checkpoint{}, fmt.Errorf("%s checkpoint --files requires at least one file path", command)
				}
				cp.Files = files
			}
			i += 2
		default:
			return Checkpoint{}, fmt.Errorf("%s checkpoint accepts only [--next NEXT] [--decisions TEXT] [--blockers TEXT] [--files FILE1,FILE2]", command)
		}
	}
	return cp, nil
}

func parseCheckpointFilesFlag(raw string) []string {
	parts := strings.Split(raw, ",")
	return normalizeCheckpointFiles(parts)
}

func normalizeCheckpointFiles(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(files))
	out := make([]string, 0, len(files))
	for _, f := range files {
		trimmed := strings.TrimSpace(f)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func marshalCheckpointNote(cp *Checkpoint) (string, error) {
	encode := func() ([]byte, error) {
		return json.Marshal(checkpointPayload{
			Version:   1,
			TaskID:    cp.TaskID,
			Branch:    cp.Branch,
			Commit:    cp.Commit,
			Summary:   cp.Summary,
			Next:      cp.Next,
			Decisions: cp.Decisions,
			Blockers:  cp.Blockers,
			Files:     cp.Files,
			SavedAt:   cp.SavedAt,
		})
	}

	data, err := encode()
	if err != nil {
		return "", err
	}
	for len(data) > checkpointMaxNoteBytes && len(cp.Files) > 0 {
		cp.Files = cp.Files[:len(cp.Files)-1]
		if len(cp.Files) == 0 {
			cp.Files = nil
		}
		if data, err = encode(); err != nil {
			return "", err
		}
	}
	for _, field := range []*string{&cp.Blockers, &cp.Decisions, &cp.Next} {
		for len(data) > checkpointMaxNoteBytes && *field != "" {
			excess := len(data) - checkpointMaxNoteBytes
			target := len(*field) - excess
			if target <= 4 {
				*field = ""
			} else {
				*field = truncateUTF8(*field, target)
			}
			if data, err = encode(); err != nil {
				return "", err
			}
		}
	}
	for len(data) > checkpointMaxNoteBytes && len(cp.Summary) > 1 {
		excess := len(data) - checkpointMaxNoteBytes
		target := len(cp.Summary) - excess
		if target < 1 {
			target = 1
		}
		nextSummary := truncateUTF8(cp.Summary, target)
		if len(nextSummary) >= len(cp.Summary) {
			nextSummary = sliceUTF8(cp.Summary, len(cp.Summary)-1)
		}
		cp.Summary = nextSummary
		if data, err = encode(); err != nil {
			return "", err
		}
	}
	if len(data) > checkpointMaxNoteBytes {
		return "", fmt.Errorf("checkpoint note exceeds %d bytes", checkpointMaxNoteBytes)
	}
	return string(data), nil
}

func parseCheckpointNote(note Note, fallbackTaskID string) (Checkpoint, error) {
	var payload checkpointPayload
	if err := json.Unmarshal([]byte(note.Note), &payload); err != nil {
		return Checkpoint{}, fmt.Errorf("parse checkpoint %q: %w", note.Topic, err)
	}
	taskID := strings.TrimSpace(payload.TaskID)
	if taskID == "" {
		taskID = fallbackTaskID
	}
	return Checkpoint{
		TaskID:    taskID,
		Topic:     note.Topic,
		Revision:  note.Revision,
		Branch:    payload.Branch,
		Commit:    payload.Commit,
		Summary:   payload.Summary,
		Next:      payload.Next,
		Decisions: payload.Decisions,
		Blockers:  payload.Blockers,
		Files:     payload.Files,
		SavedAt:   payload.SavedAt,
	}, nil
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "..."
	if maxBytes <= len(ellipsis) {
		return sliceUTF8(s, maxBytes)
	}
	return sliceUTF8(s, maxBytes-len(ellipsis)) + ellipsis
}

func sliceUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := 0
	for idx, r := range s {
		step := utf8.RuneLen(r)
		if step < 0 {
			step = 1
		}
		if idx+step > maxBytes {
			break
		}
		end = idx + step
	}
	return s[:end]
}
