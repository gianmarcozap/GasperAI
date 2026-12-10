package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

func TestResumeOmitsCheckpointWhenAbsent(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "no-cp", "-", "Verify omit behavior", "Continue")

	raw := invoke(t, root, 0, "resume", "no-cp")
	if bytes.Contains(raw, []byte(`"checkpoint"`)) ||
		bytes.Contains(raw, []byte(`"last_checkpoint_summary"`)) ||
		bytes.Contains(raw, []byte(`"checkpoint_revision"`)) {
		t.Fatalf("resume without checkpoint must omit checkpoint fields: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv(stateDirEnv), "memory")); !os.IsNotExist(err) {
		t.Fatalf("resume without checkpoint created memory directory: %v", err)
	}
}

func TestResumeSurfacesLatestCheckpointAndPortableHandoff(t *testing.T) {
	root := initWorkflowGitRepo(t)
	write(t, root, "gasperai.json", codexSetupConfig)
	write(t, root, "main.go", "package main\n")
	gitTaskFixture(t, root, "add", "gasperai.json", "main.go")
	gitTaskFixture(t, root, "commit", "-m", "initial commit")

	head, err := worktree.Commit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	branch, err := worktree.CurrentBranch(root)
	if err != nil {
		t.Fatal(err)
	}

	invoke(t, root, 0, "start", "cp-task", "-", "Survive compaction", "Implement checkpoint")
	invoke(t, root, 0, "memorin", "checkpoint", "cp-task", "Drafted checkpoint model", "--next", "Wire resume")
	invoke(t, root, 0, "memory", "checkpoint", "cp-task", "Wired resume surfacing",
		"--next", "Run tests",
		"--decisions", "Omit when nil",
		"--blockers", "None",
		"--files", "internal/workflow/record.go,internal/workflow/deps.go",
	)

	raw := invoke(t, root, 0, "resume", "cp-task")
	var resumed struct {
		Checkpoint      *memorinCheckpoint `json:"checkpoint"`
		PortableHandoff portableHandoff    `json:"portable_handoff"`
	}
	if err := json.Unmarshal(raw, &resumed); err != nil {
		t.Fatalf("unmarshal resume: %v\n%s", err, raw)
	}
	if resumed.Checkpoint == nil {
		t.Fatalf("expected checkpoint in resume output: %s", raw)
	}
	cp := resumed.Checkpoint
	if cp.TaskID != "cp-task" || cp.Revision != 2 || cp.Branch != branch || cp.Commit != head ||
		cp.Summary != "Wired resume surfacing" || cp.Next != "Run tests" ||
		cp.Decisions != "Omit when nil" || cp.Blockers != "None" ||
		len(cp.Files) != 2 || cp.SavedAt == "" {
		t.Fatalf("unexpected resumed checkpoint: %+v", cp)
	}
	h := resumed.PortableHandoff
	if h.LastCheckpointSummary != "Wired resume surfacing" || h.CheckpointRevision != 2 {
		t.Fatalf("unexpected portable_handoff checkpoint summary/revision: %+v", h)
	}
	handoffJSON, _ := json.Marshal(h)
	if bytes.Contains(handoffJSON, []byte(root)) {
		t.Fatalf("portable_handoff leaked workspace path %q: %s", root, handoffJSON)
	}

	// Direct buildPortableHandoff call must also surface checkpoint metadata.
	direct := buildPortableHandoff(root, taskRecord{ID: "cp-task", ProfileName: "codex", Profile: profile{Host: "codex"}}, head, nil, nil, nil, nil)
	if direct.LastCheckpointSummary != "Wired resume surfacing" || direct.CheckpointRevision != 2 {
		t.Fatalf("buildPortableHandoff missing checkpoint metadata: %+v", direct)
	}
}

func TestResumeWorktreeCheckpointSurfacing(t *testing.T) {
	root := initWorkflowGitRepo(t)
	write(t, root, "gasperai.json", antigravitySetupConfig)
	write(t, root, "app.go", "package main\n")
	gitTaskFixture(t, root, "add", "gasperai.json", "app.go")
	gitTaskFixture(t, root, "commit", "-m", "initial")

	invoke(t, root, 0, "start", "wt-cp", "-", "Worktree checkpoint survival", "Finish slice", "--worktree")
	var initial struct {
		Task taskRecord `json:"task"`
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "wt-cp"), &initial); err != nil {
		t.Fatal(err)
	}
	wtRoot := initial.Task.WorktreePath
	if wtRoot == "" {
		t.Fatal("expected worktree path for --worktree task")
	}

	write(t, wtRoot, "app.go", "package main\n// updated\n")
	gitTaskFixture(t, wtRoot, "add", "app.go")
	gitTaskFixture(t, wtRoot, "commit", "-m", "worktree commit")
	wtHead, err := worktree.Commit(wtRoot, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	// Save checkpoint inside the linked worktree.
	invoke(t, wtRoot, 0, "memorin", "checkpoint", "wt-cp", "Committed worktree changes", "--next", "Run verify --locked", "--files", "app.go")

	// Resume from BOTH primary checkout and linked worktree must surface the worktree checkpoint.
	for _, caller := range []struct {
		name string
		dir  string
	}{
		{"primary checkout", root},
		{"linked worktree", wtRoot},
	} {
		t.Run(caller.name, func(t *testing.T) {
			raw := invoke(t, caller.dir, 0, "resume", "wt-cp")
			var resumed struct {
				Checkpoint      *memorinCheckpoint `json:"checkpoint"`
				PortableHandoff portableHandoff    `json:"portable_handoff"`
			}
			if err := json.Unmarshal(raw, &resumed); err != nil {
				t.Fatalf("unmarshal resume: %v", err)
			}
			if resumed.Checkpoint == nil {
				t.Fatalf("expected worktree checkpoint in resume output: %s", raw)
			}
			if resumed.Checkpoint.Branch != "gasper/wt-cp" || resumed.Checkpoint.Commit != wtHead ||
				resumed.Checkpoint.Revision != 1 || resumed.Checkpoint.Summary != "Committed worktree changes" {
				t.Fatalf("unexpected worktree checkpoint: %+v", resumed.Checkpoint)
			}
			if resumed.PortableHandoff.LastCheckpointSummary != "Committed worktree changes" ||
				resumed.PortableHandoff.CheckpointRevision != 1 {
				t.Fatalf("unexpected portable_handoff: %+v", resumed.PortableHandoff)
			}
			handoffJSON, _ := json.Marshal(resumed.PortableHandoff)
			if bytes.Contains(handoffJSON, []byte(root)) || bytes.Contains(handoffJSON, []byte(wtRoot)) {
				t.Fatalf("portable_handoff leaked local paths: %s", handoffJSON)
			}
		})
	}
}

func TestSetupAndSyncIncludePreCompactionCheckpointGuidance(t *testing.T) {
	for _, tc := range []struct {
		host         string
		guidanceFile string
		marker       string
	}{
		{hostCodex, "AGENTS.md", "<!-- gasperai:codex -->"},
		{hostAntigravity, "AGENTS.md", "<!-- gasperai:antigravity -->"},
		{hostClaude, "CLAUDE.md", "<!-- gasperai:claude -->"},
	} {
		t.Run(tc.host, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv(stateDirEnv, t.TempDir())
			t.Setenv("APPDATA", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())

			invoke(t, root, 0, "setup", "--host", tc.host, "--scope", "workspace")
			invoke(t, root, 0, "sync")

			guide, err := os.ReadFile(filepath.Join(root, tc.guidanceFile))
			if err != nil {
				t.Fatal(err)
			}
			text := string(guide)
			for _, want := range []string{
				tc.marker,
				"Memory recall & save:",
				"gasperai memorin recent",
				"gasperai memorin checkpoint <id>",
				"gasperai resume <id>",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("%s missing %q:\n%s", tc.guidanceFile, want, text)
				}
			}

			// Second sync must be idempotent.
			var res syncResult
			if err := json.Unmarshal(invoke(t, root, 0, "sync"), &res); err != nil {
				t.Fatal(err)
			}
			if len(res.Updated) != 0 {
				t.Fatalf("expected second sync to be unchanged, got updated=%v", res.Updated)
			}
		})
	}
}
