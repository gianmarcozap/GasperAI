package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func sendKey(m tuiModel, key tea.KeyMsg) (tuiModel, tea.Cmd) {
	next, cmd := m.Update(key)
	return next.(tuiModel), cmd
}

func sendRune(m tuiModel, r rune) (tuiModel, tea.Cmd) {
	return sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
}

func TestTUIModelNavigationAndQuit(t *testing.T) {
	root := fixture(t)
	m := newTUIModel(root)
	if m.view != tuiViewMenu {
		t.Fatalf("initial view = %v, want menu", m.view)
	}
	view := m.View()
	for _, want := range []string{"Install", "Configure Profiles", "Sync Workspace", "Upgrade GasperAI", "Doctor & Diagnostics", "balanced", "⣠⣀", "1-5 jump"} {
		if !strings.Contains(view, want) {
			t.Fatalf("menu view missing %q:\n%s", want, view)
		}
	}

	var cmd tea.Cmd
	next, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	m = next.(tuiModel)
	if cmd != nil || m.width != 100 || m.height != 32 {
		t.Fatalf("window size not recorded: width=%d height=%d", m.width, m.height)
	}

	routes := []struct {
		name     string
		downs    int
		shortcut rune
		wantView tuiView
		wantText string
	}{
		{name: "install", downs: 0, shortcut: '1', wantView: tuiViewSetup, wantText: "Target Host"},
		{name: "profiles", downs: 1, shortcut: '2', wantView: tuiViewProfile, wantText: "Available Profiles"},
		{name: "sync", downs: 2, shortcut: '3', wantView: tuiViewSync, wantText: "Workspace Sync Status"},
		{name: "upgrade", downs: 3, shortcut: '4', wantView: tuiViewUpgrade, wantText: "Upgrade GasperAI Binary"},
		{name: "doctor", downs: 4, shortcut: '5', wantView: tuiViewDoctor, wantText: "Doctor & Host Diagnostics"},
	}

	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			cur := m
			for i := 0; i < tc.downs; i++ {
				cur, _ = sendKey(cur, tea.KeyMsg{Type: tea.KeyDown})
			}
			cur, _ = sendKey(cur, tea.KeyMsg{Type: tea.KeyEnter})
			if cur.view != tc.wantView {
				t.Fatalf("view = %v, want %v", cur.view, tc.wantView)
			}
			if rendered := cur.View(); !strings.Contains(rendered, tc.wantText) {
				t.Fatalf("rendered view missing %q:\n%s", tc.wantText, rendered)
			}
			cur, _ = sendKey(cur, tea.KeyMsg{Type: tea.KeyEsc})
			if cur.view != tuiViewMenu {
				t.Fatalf("esc did not return to menu: %v", cur.view)
			}

			jumped, _ := sendRune(m, tc.shortcut)
			if jumped.view != tc.wantView {
				t.Fatalf("shortcut %q view = %v, want %v", tc.shortcut, jumped.view, tc.wantView)
			}
		})
	}

	// Numeric shortcut '6' is not mapped on the 5-screen menu.
	ignored, _ := sendRune(m, '6')
	if ignored.view != tuiViewMenu {
		t.Fatalf("shortcut '6' changed view to %v, want menu", ignored.view)
	}

	_, cmd = sendRune(m, 'q')
	if cmd == nil {
		t.Fatal("q did not return quit command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg, got %T", cmd())
	}
}

func TestTUIWorkspaceSetupPreviewAndExecution(t *testing.T) {
	t.Run("antigravity preview and workspace install", func(t *testing.T) {
		root := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", stateDir)
		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // enter Install (Step 1: Host)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // select Antigravity -> Step 2: Profile

		preview := m.View()
		for _, want := range []string{
			"antigravity",
			"antigravity-no-argon",
			"antigravity-hydrogen",
			"gemini-4-argon-high",
			"gemini-4-neon-high",
			"gemini-4-hydrogen-high",
			"gemini-3.8-flash-high",
			"gemini-4-neon-medium",
		} {
			if !strings.Contains(preview, want) {
				t.Fatalf("antigravity preview missing %q:\n%s", want, preview)
			}
		}

		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // select Profile A -> Step 3: Extras
		if m.setup.step != setupStepExtras {
			t.Fatalf("step = %v, want setupStepExtras", m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // advance to Step 4: Confirm
		if m.setup.step != setupStepConfirm {
			t.Fatalf("step = %v, want setupStepConfirm", m.setup.step)
		}
		m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("setup execution should remain in TUI without quitting")
		}
		if m.statusErr || !strings.Contains(m.statusMsg, "Antigravity workspace is configured") {
			t.Fatalf("unexpected setup status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		if _, err := os.Stat(filepath.Join(root, "gasperai.json")); err != nil {
			t.Fatalf("gasperai.json missing: %v", err)
		}
		agents, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil || !strings.Contains(string(agents), "<!-- gasperai:antigravity -->") {
			t.Fatalf("AGENTS.md missing antigravity block: %v", err)
		}
		skill, err := os.ReadFile(filepath.Join(root, ".agents", "skills", "gasperai-profile", "SKILL.md"))
		if err != nil || !strings.Contains(string(skill), gasperaiProfileSkillMarker) {
			t.Fatalf("profile skill missing: %v", err)
		}
	})

	t.Run("codex preview, execution, and error stays in TUI", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // enter Install (Step 1: Host)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // highlight Codex
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // select Codex -> Step 2: Profile

		preview := m.View()
		for _, want := range []string{"codex", "gpt-6.2-sol", "effort: medium"} {
			if !strings.Contains(preview, want) {
				t.Fatalf("codex preview missing %q:\n%s", want, preview)
			}
		}

		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // select Profile A -> Step 3: Extras
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Step 4: Confirm
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if m.statusErr || !strings.Contains(m.statusMsg, "Codex workspace is configured") {
			t.Fatalf("unexpected codex setup status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}

		// Conflicting Gentle AI guidance surfaces error in-TUI without exiting.
		conflictRoot := t.TempDir()
		write(t, conflictRoot, "AGENTS.md", "<!-- gentle-ai:custom -->\n")
		cm := newTUIModel(conflictRoot)
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter}) // enter Install
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter}) // Antigravity -> Profile
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter}) // Profile A -> Extras
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyCtrlS}) // Extras -> Confirm
		cm, cmd := sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("failed setup should not quit TUI")
		}
		if !cm.statusErr || !strings.Contains(cm.statusMsg, "Gentle AI") {
			t.Fatalf("expected Gentle AI error in TUI, got err=%v msg=%q", cm.statusErr, cm.statusMsg)
		}
	})
}

func TestTUIProfileSwitcherConfigAndTask(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())

	var cfg configuration
	if err := json.Unmarshal([]byte(antigravitySetupConfig), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Profiles["custom-agy"] = profile{
		Host: hostAntigravity,
		Roles: map[string]role{
			"orchestrator": {Model: "gemini-4-neon-high"},
			"worker":       {Model: "gemini-4-hydrogen-high"},
		},
	}
	cfg.Profiles["codex-alt"] = profile{
		Host: hostCodex,
		Roles: map[string]role{
			"orchestrator": {Model: "gpt-6.2-sol"},
			"worker":       {Model: "gpt-6.2-sol"},
		},
	}
	if err := writeJSON(root, "gasperai.json", cfg); err != nil {
		t.Fatal(err)
	}

	invoke(t, root, 0, "start", "tui-task", "antigravity", "Test profile switching", "Check switch")

	m := newTUIModel(root)
	m, _ = sendRune(m, '2') // open Profile Switcher
	if m.view != tuiViewProfile {
		t.Fatalf("view = %v, want profile switcher", m.view)
	}

	rendered := m.View()
	for _, name := range []string{"antigravity", "antigravity-no-argon", "antigravity-hydrogen", "custom-agy", "codex-alt", "gasperai profile use <PROFILE>"} {
		if !strings.Contains(rendered, name) {
			t.Fatalf("profile switcher missing %q:\n%s", name, rendered)
		}
	}

	// Switch gasperai.json default_profile to antigravity-no-argon (index 1).
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.statusErr || !strings.Contains(m.statusMsg, "antigravity-no-argon") {
		t.Fatalf("default_profile switch failed: err=%v msg=%q", m.statusErr, m.statusMsg)
	}
	var updatedCfg configuration
	if err := readJSON(filepath.Join(root, "gasperai.json"), &updatedCfg); err != nil {
		t.Fatal(err)
	}
	if updatedCfg.DefaultProfile != "antigravity-no-argon" || len(updatedCfg.Profiles) != len(cfg.Profiles) {
		t.Fatalf("gasperai.json mismatch: default=%q profiles=%d", updatedCfg.DefaultProfile, len(updatedCfg.Profiles))
	}

	// Switch gasperai.json default_profile to custom-agy (last profile).
	for i := m.profileCursor; i < len(m.profileNames)-1; i++ {
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	wantLast := m.profileNames[m.profileCursor]
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if err := readJSON(filepath.Join(root, "gasperai.json"), &updatedCfg); err != nil {
		t.Fatal(err)
	}
	if updatedCfg.DefaultProfile != wantLast {
		t.Fatalf("default_profile = %q, want %q", updatedCfg.DefaultProfile, wantLast)
	}

	// Toggle target to existing task and switch task profile to antigravity-hydrogen.
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyTab})
	if m.profileTarget != 1 {
		t.Fatalf("profileTarget = %d, want 1", m.profileTarget)
	}
	hydrogenIdx := -1
	codexIdx := -1
	for i, name := range m.profileNames {
		if name == "antigravity-hydrogen" {
			hydrogenIdx = i
		}
		if name == "codex-alt" {
			codexIdx = i
		}
	}
	if hydrogenIdx < 0 || codexIdx < 0 {
		t.Fatalf("missing expected profiles in %v", m.profileNames)
	}
	for m.profileCursor > hydrogenIdx {
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyUp})
	}
	for m.profileCursor < hydrogenIdx {
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.statusErr || !strings.Contains(m.statusMsg, "tui-task") {
		t.Fatalf("task switch failed: err=%v msg=%q", m.statusErr, m.statusMsg)
	}
	var task taskRecord
	if err := readJSON(filepath.Join(fixtureTaskDir(t, root, "tui-task"), "task.json"), &task); err != nil {
		t.Fatal(err)
	}
	if task.ProfileName != "antigravity-hydrogen" {
		t.Fatalf("task profile = %q, want antigravity-hydrogen", task.ProfileName)
	}

	// Host mismatch error stays in-TUI and preserves task.json.
	for m.profileCursor > codexIdx {
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyUp})
	}
	for m.profileCursor < codexIdx {
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.statusErr || !strings.Contains(m.statusMsg, "cannot switch task host") {
		t.Fatalf("expected host mismatch error, got err=%v msg=%q", m.statusErr, m.statusMsg)
	}
	if err := readJSON(filepath.Join(fixtureTaskDir(t, root, "tui-task"), "task.json"), &task); err != nil {
		t.Fatal(err)
	}
	if task.ProfileName != "antigravity-hydrogen" {
		t.Fatalf("task profile mutated on error: %q", task.ProfileName)
	}
}

func TestTUISyncWorkspaceView(t *testing.T) {
	t.Run("displays status, syncs managed files, and reports updated vs unchanged", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		write(t, root, "gasperai.json", antigravitySetupConfig)

		m := newTUIModel(root)
		m, _ = sendRune(m, '3')
		if m.view != tuiViewSync {
			t.Fatalf("view = %v, want sync", m.view)
		}
		before := m.View()
		for _, want := range []string{"Host:", "antigravity", "AGENTS.md: missing", "SKILL.md: missing"} {
			if !strings.Contains(before, want) {
				t.Fatalf("sync view missing %q:\n%s", want, before)
			}
		}

		// First sync updates both AGENTS.md and SKILL.md.
		m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("sync action should stay in TUI without quitting")
		}
		if m.statusErr || !strings.Contains(m.statusMsg, "2 updated, 0 unchanged") {
			t.Fatalf("unexpected sync status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		afterFirst := m.View()
		for _, want := range []string{"AGENTS.md: present", "SKILL.md: present", "+ AGENTS.md", "+ .agents/skills/gasperai-profile/SKILL.md"} {
			if !strings.Contains(afterFirst, want) {
				t.Fatalf("sync result missing %q:\n%s", want, afterFirst)
			}
		}

		// Second sync reports both files unchanged.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.statusErr || !strings.Contains(m.statusMsg, "0 updated, 2 unchanged") {
			t.Fatalf("unexpected second sync status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		afterSecond := m.View()
		for _, want := range []string{"= AGENTS.md", "= .agents/skills/gasperai-profile/SKILL.md"} {
			if !strings.Contains(afterSecond, want) {
				t.Fatalf("second sync result missing %q:\n%s", want, afterSecond)
			}
		}
	})

	t.Run("surfaces safety errors cleanly inside TUI", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		write(t, root, "gasperai.json", antigravitySetupConfig)
		write(t, root, "AGENTS.md", "<!-- gentle-ai:custom -->\n")

		m := newTUIModel(root)
		m, _ = sendRune(m, '3')
		m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("sync error should not quit TUI")
		}
		if !m.statusErr || !strings.Contains(m.statusMsg, "Gentle AI") {
			t.Fatalf("expected Gentle AI safety error in TUI, got err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		if view := m.View(); !strings.Contains(view, "Gentle AI") {
			t.Fatalf("rendered sync view missing error:\n%s", view)
		}
	})
}

func TestTUIProfilePolicyToggleAndSaveGlobal(t *testing.T) {
	root := fixture(t)
	m := newTUIModel(root)
	m, _ = sendRune(m, '2')
	if m.view != tuiViewProfile {
		t.Fatalf("expected profile view, got %v", m.view)
	}
	if !strings.Contains(m.View(), "[balanced]") {
		t.Fatalf("expected [balanced] badge in profile view:\n%s", m.View())
	}

	// Toggle orchestrator_policy to delegate_only with 'p'.
	m, _ = sendRune(m, 'p')
	if m.statusErr || !strings.Contains(m.statusMsg, "delegate_only") {
		t.Fatalf("expected delegate_only status, got err=%v msg=%q", m.statusErr, m.statusMsg)
	}
	if !strings.Contains(m.View(), "[delegate_only]") {
		t.Fatalf("expected [delegate_only] badge after toggle:\n%s", m.View())
	}

	// Save selected profile to global catalog with 'g'.
	m, _ = sendRune(m, 'g')
	if m.statusErr || !strings.Contains(m.statusMsg, "Saved") {
		t.Fatalf("expected saved-to-global status, got err=%v msg=%q", m.statusErr, m.statusMsg)
	}
}

func TestTUIProfileControlledToggle(t *testing.T) {
	root := fixture(t)
	m := newTUIModel(root)
	m, _ = sendRune(m, '2')
	if m.view != tuiViewProfile {
		t.Fatalf("expected profile view, got %v", m.view)
	}
	initialView := m.View()
	if !strings.Contains(initialView, "c controlled") {
		t.Fatalf("expected 'c controlled' footer hint in profile view:\n%s", initialView)
	}
	if strings.Contains(initialView, "[controlled]") {
		t.Fatalf("did not expect [controlled] badge initially:\n%s", initialView)
	}

	// Toggle controlled_engineering on with 'c'.
	m, _ = sendRune(m, 'c')
	if m.statusErr || !strings.Contains(m.statusMsg, "controlled_engineering to on") {
		t.Fatalf("expected controlled_engineering on status, got err=%v msg=%q", m.statusErr, m.statusMsg)
	}
	if !strings.Contains(m.View(), "[controlled]") {
		t.Fatalf("expected [controlled] badge after toggling on:\n%s", m.View())
	}
	var cfg configuration
	if err := readJSON(filepath.Join(root, "gasperai.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Profiles[cfg.DefaultProfile].ControlledEngineering {
		t.Fatalf("expected persisted controlled_engineering=true on %q", cfg.DefaultProfile)
	}

	// Toggle controlled_engineering off with 'c'.
	m, _ = sendRune(m, 'c')
	if m.statusErr || !strings.Contains(m.statusMsg, "controlled_engineering to off") {
		t.Fatalf("expected controlled_engineering off status, got err=%v msg=%q", m.statusErr, m.statusMsg)
	}
	if strings.Contains(m.View(), "[controlled]") {
		t.Fatalf("expected [controlled] badge removed after toggling off:\n%s", m.View())
	}
	if err := readJSON(filepath.Join(root, "gasperai.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Profiles[cfg.DefaultProfile].ControlledEngineering {
		t.Fatalf("expected persisted controlled_engineering=false on %q", cfg.DefaultProfile)
	}
}
