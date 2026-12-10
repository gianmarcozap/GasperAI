package workflow

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHandoffMemorinIncludesOnlyCurrentDecisionFromTheSameProject(t *testing.T) {
	root := fixture(t)
	other := t.TempDir()
	const topic = "inventory/cancel"
	save := func(repo, key, title, note string) { invoke(t, repo, 0, "memorin", "save", key, title, note) }
	open := func(id string) {
		invoke(t, root, 0, "start", id, "-", "Restore stock", "Implement the next step")
		invoke(t, root, 0, "prepare", id, "--accept", "Restore stock once")
	}
	open("first")
	save(root, topic, "Original rule", "Historical content")
	open("second")
	before := invoke(t, root, 0, "handoff", "second")
	save(root, topic, "Current rule", "The queue may deliver messages twice")
	save(other, topic, "Foreign rule", "This belongs to another project")
	save(other, "inventory/private", "Foreign only", "Never include in the current project")
	save(root, "inventory/oversized", "Long rule", strings.Repeat("a", 1025))
	if after := invoke(t, root, 0, "handoff", "second"); !bytes.Equal(before, after) {
		t.Fatalf("plain handoff changed after notes were saved: %s", after)
	}
	out := invoke(t, root, 0, "handoff", "second", "--memory-topic", topic)
	var plain, augmented map[string]json.RawMessage
	if err := json.Unmarshal(before, &plain); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &augmented); err != nil {
		t.Fatal(err)
	}
	var note struct {
		Topic, Title, Note string
		Revision           int
	}
	if err := json.Unmarshal(augmented["memory_context"], &note); err != nil ||
		note.Topic != topic || note.Title != "Current rule" || note.Revision != 2 ||
		note.Note != "The queue may deliver messages twice" {
		t.Fatalf("unexpected memory context: %s (%v)", out, err)
	}
	delete(augmented, "memory_context")
	if !reflect.DeepEqual(plain, augmented) {
		t.Fatalf("memory modified the existing assignment: %s", out)
	}
	for _, tc := range []struct {
		message string
		args    []string
	}{
		{"not found", []string{"--memory-topic", "inventory/private"}},
		{"not found", []string{"--memory-topic", "inventory/missing"}},
		{"already selected", []string{"--memory-topic", topic, "--memory-topic", topic}},
		{"handoff limit", []string{"--memory-topic", "inventory/oversized"}},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(root, append([]string{"handoff", "second"}, tc.args...), &stdout, &stderr); code != 1 ||
			stdout.Len() != 0 || !bytes.Contains(stderr.Bytes(), []byte(tc.message)) {
			t.Fatalf("invalid memory selection returned %d %q %q", code, &stdout, &stderr)
		}
	}
}

func TestWorktreeTaskHandoffRetrievesMainMemorinAndIsolatesClones(t *testing.T) {
	mainRepo := initWorkflowGitRepo(t)
	const topic = "arch/shared-worktree"
	invoke(t, mainRepo, 0, "memorin", "save", topic, "Main decision", "Always resolve Memorin via primary repo checkout", "--shared")

	const id = "wt-mem"
	invoke(t, mainRepo, 0, "start", id, "-", "Use shared memory in worktree", "Inspect handoff", "--worktree")
	t.Cleanup(func() { invoke(t, mainRepo, 0, "finish", id, "--discard") })
	invoke(t, mainRepo, 0, "prepare", id, "--accept", "Worktree handoff receives main Memorin note")

	dir := fixtureTaskDir(t, mainRepo, id)
	var rec taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.WorktreePath == "" {
		t.Fatalf("expected worktree path for %s", id)
	}

	// Both main checkout and linked worktree retrieve the note saved in main via handoff --memory-topic.
	for _, caller := range []struct {
		name string
		dir  string
	}{
		{"main", mainRepo},
		{"worktree", rec.WorktreePath},
	} {
		out := invoke(t, caller.dir, 0, "handoff", id, "--memory-topic", topic)
		var payload struct {
			Memory *struct {
				Topic    string `json:"topic"`
				Title    string `json:"title"`
				Note     string `json:"note"`
				Revision int    `json:"revision"`
			} `json:"memory_context"`
		}
		if err := json.Unmarshal(out, &payload); err != nil {
			t.Fatalf("%s handoff json: %v", caller.name, err)
		}
		if payload.Memory == nil || payload.Memory.Topic != topic || payload.Memory.Title != "Main decision" ||
			payload.Memory.Note != "Always resolve Memorin via primary repo checkout" || payload.Memory.Revision != 1 {
			t.Fatalf("%s handoff returned unexpected memory_context: %s", caller.name, out)
		}
	}

	// An independent clone of the same repository remains completely isolated.
	cloneRepo := filepath.Join(t.TempDir(), "separate-clone")
	gitTaskFixture(t, filepath.Dir(cloneRepo), "clone", mainRepo, cloneRepo)
	searchOut := invoke(t, cloneRepo, 0, "memorin", "search", topic)
	if strings.Contains(string(searchOut), "Always resolve Memorin") {
		t.Fatalf("independent clone unexpectedly read notes from mainRepo: %s", searchOut)
	}
}
