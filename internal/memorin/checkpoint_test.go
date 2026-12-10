package memorin

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gianmarcozap/GasperAI/internal/state"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

func TestCheckpointTopicDeterministicAndValid(t *testing.T) {
	short := CheckpointTopic("memorin-compaction")
	if short != "checkpoint/memorin-compaction" {
		t.Fatalf("CheckpointTopic short = %q, want %q", short, "checkpoint/memorin-compaction")
	}
	if !TopicRegexp.MatchString(short) {
		t.Fatalf("short topic %q does not match TopicRegexp", short)
	}

	exact48 := strings.Repeat("a", 48)
	exactTopic := CheckpointTopic(exact48)
	if exactTopic != "checkpoint/"+exact48 || !TopicRegexp.MatchString(exactTopic) {
		t.Fatalf("48-char topic = %q, must match TopicRegexp without hash", exactTopic)
	}

	longA := strings.Repeat("x", 49) + "-alpha"
	longB := strings.Repeat("x", 49) + "-bravo"
	topicA1 := CheckpointTopic(longA)
	topicA2 := CheckpointTopic(longA)
	topicB := CheckpointTopic(longB)
	if topicA1 != topicA2 {
		t.Fatalf("CheckpointTopic not deterministic: %q != %q", topicA1, topicA2)
	}
	if topicA1 == topicB {
		t.Fatalf("distinct long task IDs collided on topic %q", topicA1)
	}
	for _, id := range []string{longA, longB, strings.Repeat("z", 120), "", "---", "My/Task.1", "_leading"} {
		got := CheckpointTopic(id)
		if !TopicRegexp.MatchString(got) {
			t.Fatalf("CheckpointTopic(%q) = %q, does not match TopicRegexp", id, got)
		}
	}
}

func TestSaveAndLatestCheckpointRevisionsAndMissingStore(t *testing.T) {
	root := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv(state.StateDirEnv, stateDir)

	// Missing store must return nil, nil without creating memory directories.
	got, err := LatestCheckpoint(root, "task-missing")
	if err != nil || got != nil {
		t.Fatalf("LatestCheckpoint on missing store = (%+v, %v), want (nil, nil)", got, err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "memory")); !os.IsNotExist(err) {
		t.Fatalf("LatestCheckpoint created memory directory on missing store: %v", err)
	}

	// Non-git directory save creates revision 1 with empty git metadata.
	saved1, err := SaveCheckpoint(root, Checkpoint{
		TaskID:    "task-alpha",
		Summary:   "Implemented checkpoint parser",
		Next:      "Wire CLI command",
		Decisions: "Store compact JSON payload in note",
		Blockers:  "None",
		Files:     []string{"internal/memorin/checkpoint.go", "internal/memorin/memorin.go", "internal/memorin/checkpoint.go"},
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint rev 1 failed: %v", err)
	}
	if saved1.Revision != 1 || saved1.Topic != "checkpoint/task-alpha" || saved1.Branch != "" || saved1.Commit != "" || saved1.SavedAt == "" {
		t.Fatalf("unexpected rev 1 checkpoint: %+v", saved1)
	}
	if len(saved1.Files) != 2 {
		t.Fatalf("expected deduplicated files, got %+v", saved1.Files)
	}

	// Missing topic in existing store must return nil, nil.
	missingTopic, err := LatestCheckpoint(root, "other-task")
	if err != nil || missingTopic != nil {
		t.Fatalf("LatestCheckpoint on missing topic = (%+v, %v), want (nil, nil)", missingTopic, err)
	}

	// Update checkpoint to revision 2.
	saved2, err := SaveCheckpoint(root, Checkpoint{
		TaskID:  "task-alpha",
		Summary: "Wired CLI and workflow bridge",
		Next:    "Add integration tests",
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint rev 2 failed: %v", err)
	}
	if saved2.Revision != 2 || saved2.Topic != saved1.Topic {
		t.Fatalf("expected revision 2 under same topic, got %+v", saved2)
	}

	latest, err := LatestCheckpoint(root, "task-alpha")
	if err != nil || latest == nil {
		t.Fatalf("LatestCheckpoint failed: %v", err)
	}
	if latest.Revision != 2 || latest.Summary != "Wired CLI and workflow bridge" || latest.Next != "Add integration tests" {
		t.Fatalf("unexpected latest checkpoint: %+v", latest)
	}
}

func TestSaveCheckpointCapturesGitMetadataAndLongTaskID(t *testing.T) {
	t.Setenv(state.StateDirEnv, t.TempDir())
	repo := initMemorinGitRepo(t)
	head1, err := worktree.Commit(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	longID := "feature-very-long-task-identifier-exceeding-forty-eight-characters-1"
	cp1, err := SaveCheckpoint(repo, Checkpoint{
		TaskID:  longID,
		Summary: "Initial commit checkpoint",
		Next:    "Create feature branch",
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint failed: %v", err)
	}
	if cp1.Branch != "main" || cp1.Commit != head1 || !TopicRegexp.MatchString(cp1.Topic) {
		t.Fatalf("unexpected git metadata or topic: %+v (want branch=main commit=%s)", cp1, head1)
	}

	runMemorinGit(t, repo, "checkout", "-b", "feat/checkpoints")
	if err := os.WriteFile(filepath.Join(repo, "note.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runMemorinGit(t, repo, "add", "note.txt")
	runMemorinGit(t, repo, "commit", "-m", "second commit")
	head2, err := worktree.Commit(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	cp2, err := SaveCheckpoint(repo, Checkpoint{
		TaskID:  longID,
		Summary: "Updated after second commit",
		Files:   []string{"note.txt"},
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint rev 2 failed: %v", err)
	}
	if cp2.Revision != 2 || cp2.Branch != "feat/checkpoints" || cp2.Commit != head2 {
		t.Fatalf("unexpected rev 2 git metadata: %+v (want branch=feat/checkpoints commit=%s)", cp2, head2)
	}

	latest, err := LatestCheckpoint(repo, longID)
	if err != nil || latest == nil {
		t.Fatalf("LatestCheckpoint failed: %v", err)
	}
	if latest.Revision != 2 || latest.Branch != "feat/checkpoints" || latest.Commit != head2 || latest.Topic != cp1.Topic {
		t.Fatalf("latest checkpoint mismatch: %+v", latest)
	}
}

func TestSaveCheckpointEnforcesMaxNoteBytes(t *testing.T) {
	t.Setenv(state.StateDirEnv, t.TempDir())
	root := t.TempDir()

	saved, err := SaveCheckpoint(root, Checkpoint{
		TaskID:    "huge-checkpoint",
		Summary:   strings.Repeat("é", 1500),
		Next:      strings.Repeat("n", 1000),
		Decisions: strings.Repeat("d", 2000),
		Blockers:  strings.Repeat("b", 1500),
		Files:     []string{"a.go", "b.go", "c.go"},
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint oversized payload failed: %v", err)
	}

	db, err := OpenStore(root, false)
	if err != nil || db == nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	defer db.Close()
	note, err := findMemorinTopic(db, saved.Topic)
	if err != nil {
		t.Fatalf("findMemorinTopic failed: %v", err)
	}
	if len(note.Note) > checkpointMaxNoteBytes {
		t.Fatalf("stored note length = %d, want <= %d", len(note.Note), checkpointMaxNoteBytes)
	}
	if !utf8.ValidString(note.Note) {
		t.Fatalf("stored note is not valid UTF-8")
	}

	latest, err := LatestCheckpoint(root, "huge-checkpoint")
	if err != nil || latest == nil {
		t.Fatalf("LatestCheckpoint failed: %v", err)
	}
	if latest.Summary != saved.Summary || !utf8.ValidString(latest.Summary) {
		t.Fatalf("round-tripped oversized checkpoint mismatch")
	}
}

func TestMemorinCheckpointCLIAndAliasValidation(t *testing.T) {
	t.Setenv(state.StateDirEnv, t.TempDir())
	root := t.TempDir()

	// Usage error must mention checkpoint and not create a store.
	var out bytes.Buffer
	if err := Run(root, "memorin", nil, &out); err == nil || !strings.Contains(err.Error(), "checkpoint") {
		t.Fatalf("expected usage error mentioning checkpoint, got %v", err)
	}

	invalidCases := [][]string{
		{"checkpoint"},
		{"checkpoint", "only-task"},
		{"checkpoint", "", "summary"},
		{"checkpoint", "   ", "summary"},
		{"checkpoint", "UPPERCASE", "summary"},
		{"checkpoint", "bad/slash", "summary"},
		{"checkpoint", "../escape", "summary"},
		{"checkpoint", "-leading", "summary"},
		{"checkpoint", "task-1", "   "},
		{"checkpoint", "task-1", "--next"},
		{"checkpoint", "task-1", "summary", "--unknown", "val"},
		{"checkpoint", "task-1", "summary", "--next=val"},
		{"checkpoint", "task-1", "summary", "extra"},
		{"checkpoint", "task-1", "summary", "--next"},
		{"checkpoint", "task-1", "summary", "--next", "  "},
		{"checkpoint", "task-1", "summary", "--files", " , "},
		{"checkpoint", "task-1", "summary", "--next", "a", "--next", "b"},
		{"checkpoint", "task-1", "summary", "--decisions", "a", "--decisions", "b"},
		{"checkpoint", "task-1", "summary", "--blockers", "a", "--blockers", "b"},
		{"checkpoint", "task-1", "summary", "--files", "a.go", "--files", "b.go"},
	}
	for _, args := range invalidCases {
		out.Reset()
		if err := Run(root, "memorin", args, &out); err == nil {
			t.Errorf("expected error for args %v, got nil (stdout=%q)", args, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(os.Getenv(state.StateDirEnv), "memory")); !os.IsNotExist(err) {
		t.Fatalf("invalid checkpoint CLI calls created memory directory: %v", err)
	}

	// Valid invocations under both memorin and memory aliases.
	repo := initMemorinGitRepo(t)
	head, err := worktree.Commit(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := Run(repo, "memorin", []string{
		"checkpoint", "cli-task", "Saved initial slice",
		"--next", "Add tests",
		"--decisions", "Keep JSON compact",
		"--blockers", "Waiting on review",
		"--files", "a.go, b.go",
	}, &out); err != nil {
		t.Fatalf("memorin checkpoint failed: %v", err)
	}
	var cp1 Checkpoint
	if err := json.Unmarshal(out.Bytes(), &cp1); err != nil {
		t.Fatalf("invalid Checkpoint JSON: %v\n%s", err, out.String())
	}
	if cp1.TaskID != "cli-task" || cp1.Revision != 1 || cp1.Branch != "main" || cp1.Commit != head ||
		cp1.Summary != "Saved initial slice" || cp1.Next != "Add tests" ||
		cp1.Decisions != "Keep JSON compact" || cp1.Blockers != "Waiting on review" ||
		len(cp1.Files) != 2 || cp1.Files[0] != "a.go" || cp1.Files[1] != "b.go" {
		t.Fatalf("unexpected CLI checkpoint rev 1: %+v", cp1)
	}

	out.Reset()
	if err := Run(repo, "memory", []string{"checkpoint", "cli-task", "Updated via alias", "--next", "Run verify"}, &out); err != nil {
		t.Fatalf("memory checkpoint alias failed: %v", err)
	}
	var cp2 Checkpoint
	if err := json.Unmarshal(out.Bytes(), &cp2); err != nil {
		t.Fatalf("invalid alias Checkpoint JSON: %v\n%s", err, out.String())
	}
	if cp2.Revision != 2 || cp2.Summary != "Updated via alias" || cp2.Next != "Run verify" {
		t.Fatalf("unexpected alias checkpoint rev 2: %+v", cp2)
	}
}
