package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gianmarcozap/GasperAI/internal/version"
)

func TestTUIOutdatedWorkspacePromptAndOneKeyUpdate(t *testing.T) {
	root := t.TempDir()
	t.Setenv(stateDirEnv, t.TempDir())
	write(t, root, "gasperai.json", antigravitySetupConfig)

	// Opening TUI on a legacy workspace (no gasperai_version / missing AGENTS.md) shows update banner.
	m := newTUIModel(root)
	if !m.workspaceOutdated {
		t.Fatal("expected outdated workspace to be detected on TUI startup")
	}
	view := m.View()
	if !strings.Contains(view, "Workspace Update Available") || !strings.Contains(view, "v"+version.Version) {
		t.Fatalf("main menu view missing update prompt:\n%s", view)
	}

	// Pressing 'n' dismisses prompt without modifying workspace.
	mDismissed, _ := sendRune(m, 'n')
	if !mDismissed.updatePromptDismissed || strings.Contains(mDismissed.View(), "Workspace Update Available") {
		t.Fatalf("pressing 'n' did not dismiss update prompt")
	}

	// Pressing 'y' updates AGENTS.md, skills, and stamps gasperai_version.
	mUpdated, _ := sendRune(m, 'y')
	if mUpdated.statusErr || mUpdated.workspaceOutdated {
		t.Fatalf("expected clean update, got err=%v outdated=%v msg=%q", mUpdated.statusErr, mUpdated.workspaceOutdated, mUpdated.statusMsg)
	}
	if !strings.Contains(mUpdated.statusMsg, "v"+version.Version) {
		t.Fatalf("unexpected update status message: %q", mUpdated.statusMsg)
	}
	if _, err := os.Stat(filepath.Join(root, "AGENTS.md")); err != nil {
		t.Fatalf("AGENTS.md not created by TUI update: %v", err)
	}
	cfg, err := readWorkspaceConfig(root)
	if err != nil || cfg.GasperAIVersion != version.Version {
		t.Fatalf("gasperai_version = %q, want %q (err=%v)", cfg.GasperAIVersion, version.Version, err)
	}

	// Re-opening TUI on updated workspace no longer shows update prompt.
	mFresh := newTUIModel(root)
	if mFresh.workspaceOutdated {
		t.Fatal("fresh TUI should not show outdated prompt after update")
	}
}
