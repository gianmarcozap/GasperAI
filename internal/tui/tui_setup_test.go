package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func sendText(m tuiModel, text string) (tuiModel, tea.Cmd) {
	var cmd tea.Cmd
	for _, r := range text {
		m, cmd = sendRune(m, r)
	}
	return m, cmd
}

func clearEditBuffer(m tuiModel) tuiModel {
	n := len([]rune(m.setup.editBuffer)) + 2
	for i := 0; i < n; i++ {
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyBackspace})
	}
	return m
}

func TestSetupHostCatalogAndClaudeActive(t *testing.T) {
	catalog := buildSetupHostCatalog()
	if len(catalog) != 3 {
		t.Fatalf("catalog len = %d, want 3", len(catalog))
	}
	if catalog[0].ID != hostAntigravity || !catalog[0].Available {
		t.Fatalf("unexpected antigravity catalog entry: %+v", catalog[0])
	}
	if catalog[1].ID != hostCodex || !catalog[1].Available {
		t.Fatalf("unexpected codex catalog entry: %+v", catalog[1])
	}
	if catalog[2].ID != hostClaude || !catalog[2].Available || !strings.EqualFold(catalog[2].StatusLabel, "Active") {
		t.Fatalf("unexpected claude catalog entry: %+v", catalog[2])
	}
	if !supportedHost(hostClaude) {
		t.Fatal("supportedHost(\"claude\") must be true")
	}

	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	m := newTUIModel(root)
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // open Setup
	view := m.View()
	for _, want := range []string{"Antigravity (agy)", "Codex", "Claude Code", "Active"} {
		if !strings.Contains(view, want) {
			t.Fatalf("host step missing %q:\n%s", want, view)
		}
	}

	// Move to Claude Code and press Enter: advances to Profile step with Claude presets.
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
	m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("selecting Claude host should not quit TUI")
	}
	if m.setup.step != setupStepProfile {
		t.Fatalf("step = %v, want setupStepProfile", m.setup.step)
	}
	profileView := m.View()
	for _, want := range []string{"Profile A: claude", "Profile B: claude-sonnet", "Profile C: claude-opus"} {
		if !strings.Contains(profileView, want) {
			t.Fatalf("claude profile step missing %q:\n%s", want, profileView)
		}
	}
}

func TestSetupPresetInspectionAndInstall(t *testing.T) {
	t.Run("antigravity presets B and C inspect roles and install selected default_profile", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Antigravity -> Profile

		// Highlight Profile B (antigravity-no-argon).
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		viewB := m.View()
		for _, want := range []string{"Profile B: antigravity-no-argon", "orchestrator:", "gemini-4-neon-high", "judge_b:", "gemini-4-hydrogen-high"} {
			if !strings.Contains(viewB, want) {
				t.Fatalf("Profile B preview missing %q:\n%s", want, viewB)
			}
		}

		// Highlight Profile C (antigravity-hydrogen), then move back up to Profile B.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		viewC := m.View()
		for _, want := range []string{"Profile C: antigravity-hydrogen", "reviewer:", "gemini-4-hydrogen-medium"} {
			if !strings.Contains(viewC, want) {
				t.Fatalf("Profile C preview missing %q:\n%s", want, viewC)
			}
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyUp})
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Extras step
		if m.setup.step != setupStepExtras {
			t.Fatalf("step = %v, want setupStepExtras", m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm step
		if m.setup.step != setupStepConfirm {
			t.Fatalf("step = %v, want setupStepConfirm", m.setup.step)
		}
		if confirmView := m.View(); !strings.Contains(confirmView, "antigravity-no-argon [Preset]") {
			t.Fatalf("confirm view missing preset summary:\n%s", confirmView)
		}

		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if m.statusErr || !strings.Contains(m.statusMsg, "antigravity-no-argon") {
			t.Fatalf("install failed: err=%v msg=%q", m.statusErr, m.statusMsg)
		}

		var cfg configuration
		if err := readJSON(filepath.Join(root, "gasperai.json"), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.DefaultProfile != "antigravity-no-argon" {
			t.Fatalf("default_profile = %q, want antigravity-no-argon", cfg.DefaultProfile)
		}
		if len(cfg.Profiles) < 3 {
			t.Fatalf("expected existing antigravity presets preserved, got %d profiles", len(cfg.Profiles))
		}
		if _, err := os.Stat(filepath.Join(root, ".agents", "skills", "gasperai-profile", "SKILL.md")); err != nil {
			t.Fatalf("expected gasperai-profile skill synced during install: %v", err)
		}
	})

	t.Run("codex Profile B inspects roles and efforts and preserves existing profiles", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		seedCfg := configuration{
			DefaultProfile: "existing-custom",
			Profiles: map[string]profile{
				"existing-custom": {
					Host: hostCodex,
					Roles: map[string]role{
						"orchestrator": {Model: "gpt-6.2-sol", Effort: "low"},
						"worker":       {Model: "gpt-6.2-sol", Effort: "low"},
					},
				},
			},
		}
		if err := writeJSON(root, "gasperai.json", seedCfg); err != nil {
			t.Fatal(err)
		}

		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // Codex
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile step
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // Profile B (codex-astra)
		viewB := m.View()
		for _, want := range []string{"Profile B: codex-astra", "gpt-6.2-astra (effort: high)", "researcher:", "gpt-6.1-terra"} {
			if !strings.Contains(viewB, want) {
				t.Fatalf("Codex Profile B preview missing %q:\n%s", want, viewB)
			}
		}

		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown}) // Profile C (codex-light)
		if viewC := m.View(); !strings.Contains(viewC, "Profile C: codex-light") || !strings.Contains(viewC, "effort: low") {
			t.Fatalf("Codex Profile C preview missing expected details:\n%s", viewC)
		}

		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyUp})   // back to Profile B
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if m.statusErr || !strings.Contains(m.statusMsg, "codex-astra") {
			t.Fatalf("codex Profile B install failed: err=%v msg=%q", m.statusErr, m.statusMsg)
		}

		var updated configuration
		if err := readJSON(filepath.Join(root, "gasperai.json"), &updated); err != nil {
			t.Fatal(err)
		}
		if updated.DefaultProfile != "codex-astra" {
			t.Fatalf("default_profile = %q, want codex-astra", updated.DefaultProfile)
		}
		if _, ok := updated.Profiles["existing-custom"]; !ok {
			t.Fatal("existing-custom profile was deleted during setup install")
		}
		if got := updated.Profiles["codex-astra"].Roles["orchestrator"]; got.Model != "gpt-6.2-astra" || got.Effort != "high" {
			t.Fatalf("unexpected codex-astra orchestrator role: %+v", got)
		}
	})
}

func TestSetupCustomProfileBuilderAndInlineEdit(t *testing.T) {
	t.Run("antigravity custom profile cycling, inline editing with q and esc, validation, and install", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Antigravity -> Profile
		for i := 0; i < 3; i++ {
			m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown}) // move to Custom Profile
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // enter Custom step
		if m.setup.step != setupStepCustom {
			t.Fatalf("step = %v, want setupStepCustom", m.setup.step)
		}

		// Edit Profile Name inline; verify 'q' types into buffer instead of quitting, and Esc cancels.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if !m.setup.editing {
			t.Fatal("expected inline editing active on Profile Name")
		}
		var cmd tea.Cmd
		m, cmd = sendRune(m, 'q')
		if cmd != nil {
			t.Fatal("pressing 'q' while editing must not quit")
		}
		if !strings.HasSuffix(m.setup.editBuffer, "q") {
			t.Fatalf("editBuffer = %q, expected trailing 'q'", m.setup.editBuffer)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.setup.editing || m.setup.step != setupStepCustom || m.setup.customName != "antigravity-custom" {
			t.Fatalf("esc while editing should cancel edit cleanly: editing=%v step=%v name=%q", m.setup.editing, m.setup.step, m.setup.customName)
		}

		// Re-enter Profile Name edit, test invalid name '-', verify validation error on Continue.
		m, _ = sendRune(m, 'e')
		m = clearEditBuffer(m)
		m, _ = sendText(m, "-")
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS})
		if !m.statusErr || m.setup.step != setupStepCustom {
			t.Fatalf("expected invalid profile name '-' to fail validation on custom step: err=%v step=%v", m.statusErr, m.setup.step)
		}

		// Fix Profile Name to "qa-custom-q1".
		m, _ = sendRune(m, 'e')
		m = clearEditBuffer(m)
		m, _ = sendText(m, "qa-custom-q1")
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})

		// Move to orchestrator (row 1) and cycle curated model right once.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		before := m.setup.customRoles["orchestrator"].Model
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyRight})
		afterCycle := m.setup.customRoles["orchestrator"].Model
		if afterCycle == before {
			t.Fatalf("expected right arrow to cycle orchestrator model from %q", before)
		}

		// Move to worker (row 3) and edit inline to a custom model containing 'q'.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown}) // researcher
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown}) // worker
		m, _ = sendRune(m, 'e')
		m = clearEditBuffer(m)
		m, _ = sendText(m, "gemini-4-custom-q")
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if got := m.setup.customRoles["worker"].Model; got != "gemini-4-custom-q" {
			t.Fatalf("worker model = %q, want gemini-4-custom-q", got)
		}

		// Move to Continue row and press Enter -> Extras step -> Confirm step.
		for m.setup.customCursor < len(m.setup.activeHost().Roles)+1 {
			m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.setup.step != setupStepExtras || m.statusErr {
			t.Fatalf("failed advancing to extras: step=%v err=%v msg=%q", m.setup.step, m.statusErr, m.statusMsg)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS})
		if m.setup.step != setupStepConfirm || m.statusErr {
			t.Fatalf("failed advancing to confirm: step=%v err=%v msg=%q", m.setup.step, m.statusErr, m.statusMsg)
		}
		confirmView := m.View()
		for _, want := range []string{"qa-custom-q1 [Custom]", afterCycle, "gemini-4-custom-q"} {
			if !strings.Contains(confirmView, want) {
				t.Fatalf("confirm view missing %q:\n%s", want, confirmView)
			}
		}

		// Install and verify gasperai.json + AGENTS.md.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.statusErr || !strings.Contains(m.statusMsg, "qa-custom-q1") {
			t.Fatalf("custom install failed: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		var cfg configuration
		if err := readJSON(filepath.Join(root, "gasperai.json"), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.DefaultProfile != "qa-custom-q1" {
			t.Fatalf("default_profile = %q, want qa-custom-q1", cfg.DefaultProfile)
		}
		p, ok := cfg.Profiles["qa-custom-q1"]
		if !ok {
			t.Fatal("qa-custom-q1 missing from gasperai.json profiles")
		}
		if p.Roles["orchestrator"].Model != afterCycle || p.Roles["worker"].Model != "gemini-4-custom-q" {
			t.Fatalf("saved custom roles mismatch: %+v", p.Roles)
		}
		if _, ok := cfg.Profiles["antigravity"]; !ok {
			t.Fatal("default antigravity preset should remain in gasperai.json")
		}
	})

	t.Run("codex custom profile effort cycling", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // Codex
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile step
		for i := 0; i < 3; i++ {
			m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown}) // Custom Profile
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Custom step
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // orchestrator
		beforeEffort := m.setup.customRoles["orchestrator"].Effort
		m, _ = sendRune(m, 't') // cycle effort
		afterEffort := m.setup.customRoles["orchestrator"].Effort
		if afterEffort == beforeEffort {
			t.Fatalf("expected effort to cycle from %q", beforeEffort)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // jump to Extras
		if m.setup.step != setupStepExtras {
			t.Fatalf("step = %v, want setupStepExtras", m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // jump to Confirm
		if m.setup.step != setupStepConfirm {
			t.Fatalf("step = %v, want setupStepConfirm", m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if m.statusErr {
			t.Fatalf("codex custom install failed: %s", m.statusMsg)
		}
		var cfg configuration
		if err := readJSON(filepath.Join(root, "gasperai.json"), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.DefaultProfile != "codex-custom" || cfg.Profiles["codex-custom"].Roles["orchestrator"].Effort != afterEffort {
			t.Fatalf("unexpected codex-custom saved config: %+v", cfg)
		}
	})
}

func TestSetupEscNavigationAndErrorPreservation(t *testing.T) {
	t.Run("esc navigates cleanly backward one step at a time", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		m := newTUIModel(root)

		// Preset path: Confirm -> Extras -> Profile -> Host -> Menu.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup (Host)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		if m.setup.step != setupStepConfirm {
			t.Fatalf("step = %v, want confirm", m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.view != tuiViewSetup || m.setup.step != setupStepExtras {
			t.Fatalf("esc from confirm: view=%v step=%v", m.view, m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.view != tuiViewSetup || m.setup.step != setupStepProfile {
			t.Fatalf("esc from extras: view=%v step=%v", m.view, m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.view != tuiViewSetup || m.setup.step != setupStepHost {
			t.Fatalf("esc from profile: view=%v step=%v", m.view, m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.view != tuiViewMenu {
			t.Fatalf("esc from host: view=%v, want menu", m.view)
		}

		// Custom path: Confirm -> Extras -> Custom -> Profile.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup (Host)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile
		for i := 0; i < 3; i++ {
			m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Custom
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Extras
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		if m.setup.step != setupStepConfirm {
			t.Fatalf("step = %v, want confirm", m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.view != tuiViewSetup || m.setup.step != setupStepExtras {
			t.Fatalf("esc from custom confirm: view=%v step=%v", m.view, m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.view != tuiViewSetup || m.setup.step != setupStepCustom {
			t.Fatalf("esc from custom extras: view=%v step=%v", m.view, m.setup.step)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.view != tuiViewSetup || m.setup.step != setupStepProfile {
			t.Fatalf("esc from custom: view=%v step=%v", m.view, m.setup.step)
		}
	})

	t.Run("forbidden codex override and incompatible gasperai.json preserve existing files", func(t *testing.T) {
		// Forbidden AGENTS.override.md prevents Codex setup.
		overrideRoot := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		write(t, overrideRoot, "AGENTS.override.md", "existing override\n")

		m := newTUIModel(overrideRoot)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // Codex
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if !m.statusErr || !strings.Contains(m.statusMsg, "AGENTS.override.md") {
			t.Fatalf("expected override preservation error, got err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		if _, err := os.Stat(filepath.Join(overrideRoot, "gasperai.json")); !os.IsNotExist(err) {
			t.Fatalf("gasperai.json should not be created on failed setup: %v", err)
		}

		// Existing codex-only gasperai.json is preserved when antigravity setup fails.
		cfgRoot := t.TempDir()
		origCfg := `{"default_profile":"codex","profiles":{"codex":{"host":"codex","roles":{"orchestrator":{"model":"gpt-6.2-sol"},"worker":{"model":"gpt-6.2-sol"}}}}}`
		write(t, cfgRoot, "gasperai.json", origCfg)

		cm := newTUIModel(cfgRoot)
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter}) // Setup
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter}) // Antigravity -> Profile
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		cm, _ = sendKey(cm, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if !cm.statusErr || !strings.Contains(cm.statusMsg, "existing gasperai.json was preserved") {
			t.Fatalf("expected existing gasperai.json preserved error, got err=%v msg=%q", cm.statusErr, cm.statusMsg)
		}
		gotBytes, err := os.ReadFile(filepath.Join(cfgRoot, "gasperai.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotBytes) != origCfg {
			t.Fatalf("gasperai.json mutated on failed setup:\ngot:  %s\nwant: %s", string(gotBytes), origCfg)
		}
	})
}

func TestSetupExtrasMemorinBriefAndSkillSync(t *testing.T) {
	t.Run("default extras initializes memorin and skill sync while skipping brief", func(t *testing.T) {
		root := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", stateDir)

		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Host
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		if !m.setup.initMemorin || m.setup.briefMode != "skip" {
			t.Fatalf("unexpected default extras: initMemorin=%v briefMode=%q", m.setup.initMemorin, m.setup.briefMode)
		}
		// Advance via row 2 Continue + Enter.
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Confirm
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if m.statusErr {
			t.Fatalf("install failed: %s", m.statusMsg)
		}

		db, err := openMemorinStore(root, false)
		if err != nil || db == nil {
			t.Fatalf("expected Memorin SQLite DB initialized, got db=%v err=%v", db, err)
		}
		db.Close()

		if _, err := os.Stat(filepath.Join(root, "GASPER_PROJECT.md")); !os.IsNotExist(err) {
			t.Fatalf("GASPER_PROJECT.md should not be created when briefMode=skip: %v", err)
		}
		skill, err := os.ReadFile(filepath.Join(root, ".agents", "skills", "gasperai-profile", "SKILL.md"))
		if err != nil || !strings.Contains(string(skill), gasperaiProfileSkillMarker) {
			t.Fatalf("skill file missing or invalid: %v", err)
		}
	})

	t.Run("toggle memorin off and create new project brief", func(t *testing.T) {
		root := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", stateDir)

		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Host
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeySpace}) // Toggle Memorin off
		if m.setup.initMemorin {
			t.Fatal("expected initMemorin toggled off")
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // Brief row
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyRight}) // skip -> new
		if m.setup.briefMode != "new" {
			t.Fatalf("briefMode = %q, want new", m.setup.briefMode)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		if view := m.View(); !strings.Contains(view, "Memorin Store: skip") || !strings.Contains(view, "Project Brief: new") {
			t.Fatalf("confirm view missing component summary:\n%s", view)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if m.statusErr {
			t.Fatalf("install failed: %s", m.statusMsg)
		}

		if _, err := os.Stat(filepath.Join(stateDir, "memory")); !os.IsNotExist(err) {
			t.Fatalf("Memorin directory should not be created when skipped: %v", err)
		}
		if brief := projectBrief(t, root); !strings.Contains(brief, "## Project goal") {
			t.Fatalf("new project brief missing template content:\n%s", brief)
		}
	})

	t.Run("legacy brief discovery and existing brief preservation error", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		write(t, root, "go.mod", "module example.org/app\n")
		write(t, root, "app_test.go", "package main\n")

		m := newTUIModel(root)
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Host
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Profile
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})  // Brief row
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyLeft})  // skip -> legacy
		if m.setup.briefMode != "legacy" {
			t.Fatalf("briefMode = %q, want legacy", m.setup.briefMode)
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if m.statusErr {
			t.Fatalf("legacy install failed: %s", m.statusMsg)
		}
		brief := projectBrief(t, root)
		if !strings.Contains(brief, "go.mod") || !strings.Contains(brief, "app_test.go") {
			t.Fatalf("legacy brief missing repo signals:\n%s", brief)
		}

		// Re-running with GASPER_PROJECT.md already present shows notice and surfaces error when new/legacy selected.
		write(t, root, "GASPER_PROJECT.md", "Keep existing brief\n")
		m2 := newTUIModel(root)
		m2, _ = sendKey(m2, tea.KeyMsg{Type: tea.KeyEnter}) // Host
		m2, _ = sendKey(m2, tea.KeyMsg{Type: tea.KeyEnter}) // Profile
		m2, _ = sendKey(m2, tea.KeyMsg{Type: tea.KeyEnter}) // Extras
		if !strings.Contains(m2.View(), "(already exists)") {
			t.Fatalf("extras view missing already-exists notice:\n%s", m2.View())
		}
		m2, _ = sendKey(m2, tea.KeyMsg{Type: tea.KeyDown})  // Brief row
		m2, _ = sendKey(m2, tea.KeyMsg{Type: tea.KeyRight}) // new
		m2, _ = sendKey(m2, tea.KeyMsg{Type: tea.KeyCtrlS}) // Confirm
		m2, _ = sendKey(m2, tea.KeyMsg{Type: tea.KeyEnter}) // Install
		if !m2.statusErr || !strings.Contains(m2.statusMsg, "already exists") {
			t.Fatalf("expected existing brief error, got err=%v msg=%q", m2.statusErr, m2.statusMsg)
		}
		if got := projectBrief(t, root); got != "Keep existing brief\n" {
			t.Fatal("existing GASPER_PROJECT.md was modified")
		}
	})
}
