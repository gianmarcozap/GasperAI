package tui

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var setupProfileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

var setupBriefModes = []string{"skip", "new", "legacy"}

type setupWizardStep int

const (
	setupStepHost setupWizardStep = iota
	setupStepProfile
	setupStepCustom
	setupStepExtras
	setupStepConfirm
)

type setupPreset struct {
	Key     string
	Label   string
	Name    string
	Summary string
	Profile profile
}

type setupHostSpec struct {
	ID          string
	DisplayName string
	Available   bool
	StatusLabel string
	Roles       []string
	Models      []string
	Efforts     []string
	Presets     []setupPreset
}

type setupState struct {
	hosts            []setupHostSpec
	step             setupWizardStep
	hostCursor       int
	profileCursor    int
	customCursor     int
	extrasCursor     int
	customName       string
	customRoles      map[string]role
	editing          bool
	editBuffer       string
	selectedName     string
	selectedProfile  profile
	selectedIsCustom bool
	initMemorin      bool
	briefMode        string
	briefExists      bool
}

func newSetupState() setupState {
	return setupState{
		hosts:       buildSetupHostCatalog(),
		step:        setupStepHost,
		initMemorin: true,
		briefMode:   "skip",
	}
}

func buildSetupHostCatalog() []setupHostSpec {
	var agyPresets []setupPreset
	if cfg, err := setupConfigPreview(hostAntigravity); err == nil {
		specs := []struct {
			key     string
			name    string
			summary string
		}{
			{key: "A", name: "antigravity", summary: "Default balanced profile (Argon + Neon + Hydrogen)"},
			{key: "B", name: "antigravity-no-argon", summary: "Quota-safe profile (Neon + Hydrogen, no Argon)"},
			{key: "C", name: "antigravity-hydrogen", summary: "Hydrogen-focused profile"},
		}
		for _, item := range specs {
			if p, ok := cfg.Profiles[item.name]; ok {
				agyPresets = append(agyPresets, setupPreset{
					Key:     item.key,
					Label:   "Profile " + item.key,
					Name:    item.name,
					Summary: item.summary,
					Profile: cloneProfile(p),
				})
			}
		}
	}

	var codexPresets []setupPreset
	if cfg, err := setupConfigPreview(hostCodex); err == nil {
		if p, ok := cfg.Profiles["codex"]; ok {
			codexPresets = append(codexPresets, setupPreset{
				Key:     "A",
				Label:   "Profile A",
				Name:    "codex",
				Summary: "Default Codex profile (gpt-6.2-sol medium)",
				Profile: cloneProfile(p),
			})
		}
	}
	codexPresets = append(codexPresets,
		setupPreset{
			Key:     "B",
			Label:   "Profile B",
			Name:    "codex-astra",
			Summary: "High-reasoning orchestrator & dual judges (gpt-6.2-astra high)",
			Profile: profile{
				Host: hostCodex,
				Roles: map[string]role{
					"orchestrator": {Model: "gpt-6.2-astra", Effort: "high"},
					"researcher":   {Model: "gpt-6.1-terra"},
					"worker":       {Model: "gpt-6.2-sol", Effort: "medium"},
					"reviewer":     {Model: "gpt-6.2-sol", Effort: "medium"},
					"judge_a":      {Model: "gpt-6.2-astra", Effort: "high"},
					"judge_b":      {Model: "gpt-6.2-sol", Effort: "high"},
				},
			},
		},
		setupPreset{
			Key:     "C",
			Label:   "Profile C",
			Name:    "codex-light",
			Summary: "Lightweight fast profile (gpt-6.2-sol low)",
			Profile: profile{
				Host: hostCodex,
				Roles: map[string]role{
					"orchestrator": {Model: "gpt-6.2-sol", Effort: "low"},
					"researcher":   {Model: "gpt-6.1-terra"},
					"worker":       {Model: "gpt-6.2-sol", Effort: "low"},
					"reviewer":     {Model: "gpt-6.2-sol", Effort: "low"},
					"judge_a":      {Model: "gpt-6.2-sol", Effort: "medium"},
					"judge_b":      {Model: "gpt-6.1-terra"},
				},
			},
		},
	)

	var claudePresets []setupPreset
	if cfg, err := setupConfigPreview(hostClaude); err == nil {
		specs := []struct {
			key     string
			name    string
			summary string
		}{
			{key: "A", name: "claude", summary: "Default balanced profile (Opus + Sonnet + Haiku)"},
			{key: "B", name: "claude-sonnet", summary: "Fast & cost-efficient profile (Sonnet + Haiku)"},
			{key: "C", name: "claude-opus", summary: "Max-reasoning profile (Opus + Sonnet)"},
		}
		for _, item := range specs {
			if p, ok := cfg.Profiles[item.name]; ok {
				claudePresets = append(claudePresets, setupPreset{
					Key:     item.key,
					Label:   "Profile " + item.key,
					Name:    item.name,
					Summary: item.summary,
					Profile: cloneProfile(p),
				})
			}
		}
	}

	return []setupHostSpec{
		{
			ID:          hostAntigravity,
			DisplayName: "Antigravity (agy)",
			Available:   true,
			StatusLabel: "Active",
			Roles:       []string{"orchestrator", "researcher", "worker", "reviewer", "judge_a", "judge_b"},
			Models: []string{
				"gemini-4-argon-high",
				"gemini-4-neon-high",
				"gemini-4-neon-medium",
				"gemini-4-hydrogen-high",
				"gemini-4-hydrogen-medium",
				"gemini-3.8-flash-high",
			},
			Presets: agyPresets,
		},
		{
			ID:          hostCodex,
			DisplayName: "Codex",
			Available:   true,
			StatusLabel: "Active",
			Roles:       []string{"orchestrator", "researcher", "worker", "reviewer", "judge_a", "judge_b"},
			Models:      []string{"gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.1-terra"},
			Efforts:     []string{"", "low", "medium", "high"},
			Presets:     codexPresets,
		},
		{
			ID:          hostClaude,
			DisplayName: "Claude Code",
			Available:   true,
			StatusLabel: "Active",
			Roles:       []string{"orchestrator", "researcher", "worker", "reviewer", "judge_a", "judge_b"},
			Models:      []string{"opus", "sonnet", "haiku", "claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"},
			Efforts:     []string{"", "low", "medium", "high", "xhigh", "max"},
			Presets:     claudePresets,
		},
	}
}

func (s setupState) activeHost() setupHostSpec {
	if len(s.hosts) == 0 {
		return setupHostSpec{}
	}
	idx := min(max(s.hostCursor, 0), len(s.hosts)-1)
	return s.hosts[idx]
}

func (s *setupState) seedCustomProfile(host setupHostSpec) {
	s.customName = host.ID + "-custom"
	roles := make(map[string]role, len(host.Roles))
	if len(host.Presets) > 0 {
		for k, v := range host.Presets[0].Profile.Roles {
			roles[k] = v
		}
	}
	for _, roleName := range host.Roles {
		if existing, ok := roles[roleName]; ok && strings.TrimSpace(existing.Model) != "" {
			continue
		}
		fallback := ""
		if host.ID == hostCodex && roleName == "researcher" {
			fallback = "gpt-6.1-terra"
		} else if len(host.Models) > 0 {
			fallback = host.Models[0]
		}
		roles[roleName] = role{Model: fallback}
	}
	s.customRoles = roles
	s.customCursor = 0
	s.editing = false
	s.editBuffer = ""
}

func cloneRoles(src map[string]role) map[string]role {
	out := make(map[string]role, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneProfile(p profile) profile {
	return profile{
		Host:  p.Host,
		Roles: cloneRoles(p.Roles),
	}
}

func cycleChoice(choices []string, current string, delta int) string {
	if len(choices) == 0 {
		return current
	}
	idx := slices.Index(choices, current)
	if idx < 0 {
		if delta < 0 {
			return choices[len(choices)-1]
		}
		return choices[0]
	}
	next := (idx + delta) % len(choices)
	if next < 0 {
		next += len(choices)
	}
	return choices[next]
}

func validateCustomSetup(host setupHostSpec, name string, roles map[string]role) (string, profile, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "-" || !setupProfileNamePattern.MatchString(trimmedName) {
		return "", profile{}, errors.New("custom profile name must be 1-64 chars using lowercase letters, digits, '.', '_', or '-'")
	}
	cleaned := make(map[string]role, len(host.Roles))
	for _, roleName := range host.Roles {
		r := roles[roleName]
		model := strings.TrimSpace(r.Model)
		if model == "" {
			return "", profile{}, fmt.Errorf("role %q requires a non-empty model", roleName)
		}
		if !validLiveModelID(model) {
			return "", profile{}, fmt.Errorf("role %q model %q must be a valid model identifier", roleName, model)
		}
		effort := strings.TrimSpace(r.Effort)
		if effort != "" && len(host.Efforts) > 0 && !slices.Contains(host.Efforts, effort) {
			return "", profile{}, fmt.Errorf("role %q effort %q is not supported for %s", roleName, effort, host.DisplayName)
		}
		cleaned[roleName] = role{Model: model, Effort: effort}
	}
	return trimmedName, profile{Host: host.ID, Roles: cleaned}, nil
}

func validateWizardProfile(hostID, profileName string, p profile) error {
	if !supportedHost(hostID) || p.Host != hostID {
		return fmt.Errorf("unsupported setup host %q", hostID)
	}
	if profileName == "-" || !setupProfileNamePattern.MatchString(profileName) {
		return fmt.Errorf("invalid profile name %q", profileName)
	}
	if strings.TrimSpace(p.Roles["orchestrator"].Model) == "" || strings.TrimSpace(p.Roles["worker"].Model) == "" {
		return errors.New("profile requires non-empty orchestrator and worker models")
	}
	for roleName, r := range p.Roles {
		if strings.TrimSpace(roleName) == "" || strings.TrimSpace(r.Model) == "" {
			return errors.New("every configured role requires a name and model")
		}
		if !validLiveModelID(strings.TrimSpace(r.Model)) {
			return fmt.Errorf("role %q model %q must be a valid model identifier", roleName, r.Model)
		}
	}
	return nil
}

func applyWorkspaceSetupWizard(root, hostID, profileName string, selectedProfile profile) (string, error) {
	if err := validateWizardProfile(hostID, profileName, selectedProfile); err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := runWorkspaceSetup(root, []string{"--host", hostID, "--scope", "workspace"}, &out); err != nil {
		return "", err
	}
	workspace, err := canonicalLocation(root)
	if err != nil {
		return "", err
	}
	configPath := filepath.Join(workspace, "gasperai.json")
	if err := requireUnredirected(configPath); err != nil {
		return "", err
	}
	var cfg configuration
	if err := readJSON(configPath, &cfg); err != nil {
		return "", err
	}
	if cfg.Profiles == nil {
		cfg.Profiles = make(map[string]profile)
	}
	cfg.Profiles[profileName] = cloneProfile(selectedProfile)
	cfg.DefaultProfile = profileName
	if err := writeJSON(workspace, "gasperai.json", cfg); err != nil {
		return "", err
	}
	if _, _, err := loadProfile(workspace, profileName); err != nil {
		return "", err
	}
	baseMsg := strings.TrimSpace(out.String())
	if baseMsg == "" {
		return fmt.Sprintf("Workspace configured. Active default_profile: %s.", profileName), nil
	}
	return fmt.Sprintf("%s Active default_profile: %s.", baseMsg, profileName), nil
}

func initMemorinWorkspace(root string) error {
	db, err := openMemorinStore(root, true)
	if err != nil {
		return err
	}
	if db == nil {
		return errors.New("failed to initialize Memorin workspace store")
	}
	return db.Close()
}

func applyWorkspaceInstallWizard(root, hostID, profileName string, selectedProfile profile, initMemorin bool, briefMode string) (string, error) {
	switch briefMode {
	case "skip", "new", "legacy":
	default:
		return "", fmt.Errorf("unsupported project brief mode %q", briefMode)
	}
	setupMsg, err := applyWorkspaceSetupWizard(root, hostID, profileName, selectedProfile)
	if err != nil {
		return "", err
	}
	syncRes, err := syncWorkspace(root)
	if err != nil {
		return "", err
	}
	parts := []string{
		setupMsg,
		fmt.Sprintf("Skill sync: %d updated, %d unchanged.", len(syncRes.Updated), len(syncRes.Unchanged)),
	}
	if initMemorin {
		if err := initMemorinWorkspace(root); err != nil {
			return "", err
		}
		parts = append(parts, "Memorin store initialized.")
	} else {
		parts = append(parts, "Memorin store skipped.")
	}
	if briefMode == "new" || briefMode == "legacy" {
		var briefOut bytes.Buffer
		if err := initProject(root, briefMode, &briefOut); err != nil {
			return "", err
		}
		if text := strings.TrimSpace(briefOut.String()); text != "" {
			parts = append(parts, text)
		}
	} else {
		parts = append(parts, "Project brief skipped.")
	}
	return strings.Join(parts, " "), nil
}

func (m *tuiModel) handleSetupEsc() {
	m.statusMsg = ""
	m.statusErr = false
	switch m.setup.step {
	case setupStepConfirm:
		m.setup.step = setupStepExtras
	case setupStepExtras:
		if m.setup.selectedIsCustom {
			m.setup.step = setupStepCustom
		} else {
			m.setup.step = setupStepProfile
		}
	case setupStepCustom:
		m.setup.editing = false
		m.setup.editBuffer = ""
		m.setup.step = setupStepProfile
	case setupStepProfile:
		m.setup.step = setupStepHost
	default:
		m.view = tuiViewMenu
		if cfg, err := readWorkspaceConfig(m.root); err == nil {
			m.profileConfig = cfg
		}
	}
}

func (m tuiModel) updateSetupKeyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.setup.editing {
		return m.updateSetupEditKey(msg)
	}
	key := msg.String()
	switch m.setup.step {
	case setupStepHost:
		return m.updateSetupHostStep(key)
	case setupStepProfile:
		return m.updateSetupProfileStep(key)
	case setupStepCustom:
		return m.updateSetupCustomStep(key)
	case setupStepExtras:
		return m.updateSetupExtrasStep(key)
	case setupStepConfirm:
		return m.updateSetupConfirmStep(key)
	default:
		return m, nil
	}
}

func (m tuiModel) updateSetupHostStep(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k", "left", "h":
		if m.setup.hostCursor > 0 {
			m.setup.hostCursor--
		}
	case "down", "j", "right", "l":
		if m.setup.hostCursor < len(m.setup.hosts)-1 {
			m.setup.hostCursor++
		}
	case "tab":
		if len(m.setup.hosts) > 0 {
			m.setup.hostCursor = (m.setup.hostCursor + 1) % len(m.setup.hosts)
		}
	case "enter", " ":
		host := m.setup.activeHost()
		if !host.Available {
			if host.ID == "claude" {
				m.statusMsg = "Claude host support is coming soon; select Antigravity or Codex."
			} else {
				m.statusMsg = fmt.Sprintf("%s host support is coming soon; select Antigravity or Codex.", host.DisplayName)
			}
			m.statusErr = false
			return m, nil
		}
		m.statusMsg = ""
		m.statusErr = false
		m.setup.profileCursor = 0
		m.setup.step = setupStepProfile
	}
	return m, nil
}

func (m tuiModel) updateSetupProfileStep(key string) (tea.Model, tea.Cmd) {
	host := m.setup.activeHost()
	optionCount := len(host.Presets) + 1 // presets + Custom Profile
	switch key {
	case "up", "k":
		if m.setup.profileCursor > 0 {
			m.setup.profileCursor--
		}
	case "down", "j":
		if m.setup.profileCursor < optionCount-1 {
			m.setup.profileCursor++
		}
	case "tab":
		if optionCount > 0 {
			m.setup.profileCursor = (m.setup.profileCursor + 1) % optionCount
		}
	case "enter", " ":
		m.statusMsg = ""
		m.statusErr = false
		if m.setup.profileCursor < len(host.Presets) {
			preset := host.Presets[m.setup.profileCursor]
			m.setup.selectedName = preset.Name
			m.setup.selectedProfile = cloneProfile(preset.Profile)
			m.setup.selectedIsCustom = false
			m.setup.extrasCursor = 0
			m.setup.briefExists = projectBriefExistsOnDisk(m.root)
			m.setup.step = setupStepExtras
			return m, nil
		}
		m.setup.seedCustomProfile(host)
		m.setup.step = setupStepCustom
	}
	return m, nil
}

func (m tuiModel) updateSetupCustomStep(key string) (tea.Model, tea.Cmd) {
	host := m.setup.activeHost()
	totalRows := len(host.Roles) + 2 // row 0 = name, 1..N = roles, N+1 = continue
	continueRow := len(host.Roles) + 1

	switch key {
	case "up", "k":
		if m.setup.customCursor > 0 {
			m.setup.customCursor--
		}
	case "down", "j":
		if m.setup.customCursor < totalRows-1 {
			m.setup.customCursor++
		}
	case "tab":
		m.setup.customCursor = (m.setup.customCursor + 1) % totalRows
	case "left", "h":
		if m.setup.customCursor >= 1 && m.setup.customCursor <= len(host.Roles) {
			roleName := host.Roles[m.setup.customCursor-1]
			r := m.setup.customRoles[roleName]
			r.Model = cycleChoice(host.Models, r.Model, -1)
			m.setup.customRoles[roleName] = r
		}
	case "right", "l":
		if m.setup.customCursor >= 1 && m.setup.customCursor <= len(host.Roles) {
			roleName := host.Roles[m.setup.customCursor-1]
			r := m.setup.customRoles[roleName]
			r.Model = cycleChoice(host.Models, r.Model, 1)
			m.setup.customRoles[roleName] = r
		}
	case "t":
		if m.setup.customCursor >= 1 && m.setup.customCursor <= len(host.Roles) && len(host.Efforts) > 0 {
			roleName := host.Roles[m.setup.customCursor-1]
			r := m.setup.customRoles[roleName]
			r.Effort = cycleChoice(host.Efforts, r.Effort, 1)
			m.setup.customRoles[roleName] = r
		}
	case "r":
		if host.ID == hostAntigravity && m.setup.hostCursor >= 0 && m.setup.hostCursor < len(m.setup.hosts) {
			refreshed := discoverAntigravityModels(m.root, host.Models)
			m.setup.hosts = slices.Clone(m.setup.hosts)
			m.setup.hosts[m.setup.hostCursor].Models = refreshed
			m.statusMsg = fmt.Sprintf("Loaded %d Antigravity models.", len(refreshed))
			m.statusErr = false
		}
	case "e":
		if m.setup.customCursor == 0 {
			m.setup.editing = true
			m.setup.editBuffer = m.setup.customName
			m.statusMsg = ""
			m.statusErr = false
		} else if m.setup.customCursor >= 1 && m.setup.customCursor <= len(host.Roles) {
			roleName := host.Roles[m.setup.customCursor-1]
			m.setup.editing = true
			m.setup.editBuffer = m.setup.customRoles[roleName].Model
			m.statusMsg = ""
			m.statusErr = false
		}
	case "ctrl+s":
		return m.advanceCustomToExtras(host)
	case "enter", " ":
		if m.setup.customCursor == 0 {
			m.setup.editing = true
			m.setup.editBuffer = m.setup.customName
			m.statusMsg = ""
			m.statusErr = false
			return m, nil
		}
		if m.setup.customCursor >= 1 && m.setup.customCursor <= len(host.Roles) {
			roleName := host.Roles[m.setup.customCursor-1]
			m.setup.editing = true
			m.setup.editBuffer = m.setup.customRoles[roleName].Model
			m.statusMsg = ""
			m.statusErr = false
			return m, nil
		}
		if m.setup.customCursor == continueRow {
			return m.advanceCustomToExtras(host)
		}
	}
	return m, nil
}

func (m tuiModel) advanceCustomToExtras(host setupHostSpec) (tuiModel, tea.Cmd) {
	name, prof, err := validateCustomSetup(host, m.setup.customName, m.setup.customRoles)
	if err != nil {
		m.statusMsg = err.Error()
		m.statusErr = true
		return m, nil
	}
	m.statusMsg = ""
	m.statusErr = false
	m.setup.customName = name
	m.setup.selectedName = name
	m.setup.selectedProfile = prof
	m.setup.selectedIsCustom = true
	m.setup.extrasCursor = 0
	m.setup.briefExists = projectBriefExistsOnDisk(m.root)
	m.setup.step = setupStepExtras
	return m, nil
}

func (m tuiModel) updateSetupExtrasStep(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.setup.extrasCursor > 0 {
			m.setup.extrasCursor--
		}
	case "down", "j":
		if m.setup.extrasCursor < 2 {
			m.setup.extrasCursor++
		}
	case "tab":
		m.setup.extrasCursor = (m.setup.extrasCursor + 1) % 3
	case "left", "h":
		switch m.setup.extrasCursor {
		case 0:
			m.setup.initMemorin = !m.setup.initMemorin
		case 1:
			m.setup.briefMode = cycleChoice(setupBriefModes, m.setup.briefMode, -1)
		}
	case "right", "l", " ":
		switch m.setup.extrasCursor {
		case 0:
			m.setup.initMemorin = !m.setup.initMemorin
		case 1:
			m.setup.briefMode = cycleChoice(setupBriefModes, m.setup.briefMode, 1)
		case 2:
			if key == " " {
				return m.advanceExtrasToConfirm()
			}
		}
	case "enter":
		switch m.setup.extrasCursor {
		case 0:
			m.setup.initMemorin = !m.setup.initMemorin
		case 1:
			m.setup.briefMode = cycleChoice(setupBriefModes, m.setup.briefMode, 1)
		case 2:
			return m.advanceExtrasToConfirm()
		}
	case "ctrl+s":
		return m.advanceExtrasToConfirm()
	}
	return m, nil
}

func (m tuiModel) advanceExtrasToConfirm() (tuiModel, tea.Cmd) {
	m.statusMsg = ""
	m.statusErr = false
	m.setup.briefExists = projectBriefExistsOnDisk(m.root)
	m.setup.step = setupStepConfirm
	return m, nil
}

func (m tuiModel) updateSetupEditKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.setup.editing = false
		m.setup.editBuffer = ""
		m.statusMsg = ""
		m.statusErr = false
		return m, nil
	case tea.KeyEnter:
		host := m.setup.activeHost()
		value := strings.TrimSpace(m.setup.editBuffer)
		if m.setup.customCursor == 0 {
			m.setup.customName = value
		} else if m.setup.customCursor >= 1 && m.setup.customCursor <= len(host.Roles) {
			roleName := host.Roles[m.setup.customCursor-1]
			r := m.setup.customRoles[roleName]
			r.Model = value
			m.setup.customRoles[roleName] = r
		}
		m.setup.editing = false
		m.setup.editBuffer = ""
		m.statusMsg = ""
		m.statusErr = false
		return m, nil
	case tea.KeyBackspace, tea.KeyDelete:
		runes := []rune(m.setup.editBuffer)
		if len(runes) > 0 {
			m.setup.editBuffer = string(runes[:len(runes)-1])
		}
		return m, nil
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			if r >= 32 && r != 127 {
				m.setup.editBuffer += string(r)
			}
		}
		return m, nil
	default:
		if msg.Type == tea.KeySpace {
			m.setup.editBuffer += " "
		}
		return m, nil
	}
}

func (m tuiModel) updateSetupConfirmStep(key string) (tea.Model, tea.Cmd) {
	if key != "enter" && key != " " {
		return m, nil
	}
	host := m.setup.activeHost()
	msg, err := applyWorkspaceInstallWizard(m.root, host.ID, m.setup.selectedName, m.setup.selectedProfile, m.setup.initMemorin, m.setup.briefMode)
	m.setup.briefExists = projectBriefExistsOnDisk(m.root)
	if err != nil {
		m.statusMsg = err.Error()
		m.statusErr = true
		return m, nil
	}
	m.statusMsg = msg
	m.statusErr = false
	if cfg, err := readWorkspaceConfig(m.root); err == nil {
		m.profileConfig = cfg
	}
	return m, nil
}

func (m tuiModel) renderSetup(s tuiStyles) string {
	stepLabels := []struct {
		step  setupWizardStep
		label string
	}{
		{step: setupStepHost, label: "1. Host"},
		{step: setupStepProfile, label: "2. Profile"},
		{step: setupStepCustom, label: "2b. Custom"},
		{step: setupStepExtras, label: "3. Components"},
		{step: setupStepConfirm, label: "4. Install"},
	}
	var crumbParts []string
	for _, item := range stepLabels {
		if item.step == setupStepCustom && m.setup.step != setupStepCustom && !m.setup.selectedIsCustom {
			continue
		}
		if item.step == m.setup.step {
			crumbParts = append(crumbParts, s.selected.Render("["+item.label+"]"))
		} else {
			crumbParts = append(crumbParts, s.muted.Render(item.label))
		}
	}
	crumb := strings.Join(crumbParts, s.muted.Render("  ->  "))

	var body string
	switch m.setup.step {
	case setupStepHost:
		body = m.renderSetupHostStep(s)
	case setupStepProfile:
		body = m.renderSetupProfileStep(s)
	case setupStepCustom:
		body = m.renderSetupCustomStep(s)
	case setupStepExtras:
		body = m.renderSetupExtrasStep(s)
	case setupStepConfirm:
		body = m.renderSetupConfirmStep(s)
	}
	return lipgloss.JoinVertical(lipgloss.Left, crumb, body)
}

func (m tuiModel) renderSetupHostStep(s tuiStyles) string {
	var hostRows []string
	hostRows = append(hostRows, s.section.Render("Target Host (--scope workspace)"))
	for i, host := range m.setup.hosts {
		cursor := "  "
		style := s.normal
		if i == m.setup.hostCursor {
			cursor = "> "
			style = s.selected
		}
		line := fmt.Sprintf("%s%-20s [%s]", cursor, host.DisplayName, host.StatusLabel)
		if !host.Available && i != m.setup.hostCursor {
			style = s.muted
		}
		hostRows = append(hostRows, style.Render(line))
	}

	selected := m.setup.activeHost()
	var infoRows []string
	infoRows = append(infoRows, s.section.Render("Host Details: "+selected.DisplayName))
	if !selected.Available {
		infoRows = append(infoRows,
			s.muted.Render("Status: "+selected.StatusLabel),
			s.normal.Render("Claude host support is coming soon. Select Antigravity or Codex to continue."),
		)
	} else {
		infoRows = append(infoRows,
			s.normal.Render("Status: "+selected.StatusLabel),
			s.normal.Render("Roles: "+strings.Join(selected.Roles, ", ")),
			s.normal.Render(fmt.Sprintf("Presets: Profile A/B/C (%d presets) + Custom Profile", len(selected.Presets))),
			s.muted.Render("Press Enter to choose a preset or build a custom profile."),
		)
	}

	return lipgloss.JoinVertical(
		lipgloss.Left,
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, hostRows...)),
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, infoRows...)),
	)
}

func (m tuiModel) renderSetupProfileStep(s tuiStyles) string {
	host := m.setup.activeHost()
	var optionRows []string
	optionRows = append(optionRows, s.section.Render(fmt.Sprintf("Select Profile for %s", host.DisplayName)))
	for i, preset := range host.Presets {
		cursor := "  "
		style := s.normal
		if i == m.setup.profileCursor {
			cursor = "> "
			style = s.selected
		}
		optionRows = append(optionRows, style.Render(fmt.Sprintf("%s%s: %s", cursor, preset.Label, preset.Name)))
	}
	customIdx := len(host.Presets)
	customCursor := "  "
	customStyle := s.normal
	if m.setup.profileCursor == customIdx {
		customCursor = "> "
		customStyle = s.selected
	}
	optionRows = append(optionRows, customStyle.Render(customCursor+"Custom Profile (configure models per role)"))

	var previewRows []string
	if m.setup.profileCursor < len(host.Presets) {
		preset := host.Presets[m.setup.profileCursor]
		previewRows = append(previewRows,
			s.section.Render(fmt.Sprintf("%s Preview: %s [host=%s]", preset.Label, preset.Name, preset.Profile.Host)),
			s.muted.Render(preset.Summary),
		)
		for _, roleName := range sortedRoleNames(preset.Profile.Roles) {
			previewRows = append(previewRows, s.normal.Render("  "+formatRoleAssignment(roleName, preset.Profile.Roles[roleName])))
		}
	} else {
		previewRows = append(previewRows,
			s.section.Render("Custom Profile Builder"),
			s.normal.Render("Configure a custom profile name and select or edit models for each role:"),
			s.muted.Render("  Roles: "+strings.Join(host.Roles, ", ")),
			s.muted.Render("Press Enter to open the interactive role configurator."),
		)
	}

	return lipgloss.JoinVertical(
		lipgloss.Left,
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, optionRows...)),
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, previewRows...)),
	)
}

func (m tuiModel) renderSetupCustomStep(s tuiStyles) string {
	host := m.setup.activeHost()
	var rows []string
	rows = append(rows, s.section.Render(fmt.Sprintf("Custom Profile Builder (%s)", host.DisplayName)))

	nameCursor := "  "
	nameStyle := s.normal
	if m.setup.customCursor == 0 {
		nameCursor = "> "
		nameStyle = s.selected
	}
	nameValue := m.setup.customName
	if m.setup.editing && m.setup.customCursor == 0 {
		nameValue = "[" + m.setup.editBuffer + "_]"
	}
	rows = append(rows, nameStyle.Render(fmt.Sprintf("%s%-14s %s", nameCursor, "Profile Name:", nameValue)))

	for i, roleName := range host.Roles {
		rowIdx := i + 1
		cursor := "  "
		style := s.normal
		if m.setup.customCursor == rowIdx {
			cursor = "> "
			style = s.selected
		}
		r := m.setup.customRoles[roleName]
		val := r.Model
		if m.setup.editing && m.setup.customCursor == rowIdx {
			val = "[" + m.setup.editBuffer + "_]"
		} else if len(host.Efforts) > 0 {
			effortLabel := r.Effort
			if effortLabel == "" {
				effortLabel = "default"
			}
			val = fmt.Sprintf("%s (effort: %s)", r.Model, effortLabel)
		} else if r.Effort != "" {
			val = fmt.Sprintf("%s (effort: %s)", r.Model, r.Effort)
		}
		rows = append(rows, style.Render(fmt.Sprintf("%s%-14s %s", cursor, roleName+":", val)))
	}

	continueIdx := len(host.Roles) + 1
	continueCursor := "  "
	continueStyle := s.normal
	if m.setup.customCursor == continueIdx {
		continueCursor = "> "
		continueStyle = s.selected
	}
	rows = append(rows, "", continueStyle.Render(continueCursor+"Continue to Preview & Install"))

	var hintRows []string
	hintRows = append(hintRows, s.section.Render("Field Controls"))
	switch {
	case m.setup.editing:
		hintRows = append(hintRows,
			s.selected.Render("Inline editing active"),
			s.normal.Render("Type characters (including 'q'), Backspace to delete, Enter to confirm, Esc to cancel."),
		)
	case m.setup.customCursor == 0:
		hintRows = append(hintRows,
			s.normal.Render("Press Enter or e to edit the profile name."),
			s.muted.Render("Allowed: lowercase letters, digits, '.', '_', '-' (not '-')."),
		)
	case m.setup.customCursor >= 1 && m.setup.customCursor <= len(host.Roles):
		roleName := host.Roles[m.setup.customCursor-1]
		currentModel := m.setup.customRoles[roleName].Model
		var modelLabels []string
		for _, model := range host.Models {
			if model == currentModel {
				modelLabels = append(modelLabels, "["+model+"]")
			} else {
				modelLabels = append(modelLabels, model)
			}
		}
		hintRows = append(hintRows,
			s.normal.Render("Curated models: "+strings.Join(modelLabels, "  ")),
			s.muted.Render("left/right cycle model  |  e or enter edit model inline"+func() string {
				if len(host.Efforts) > 0 {
					return "  |  t cycle effort"
				}
				if host.ID == hostAntigravity {
					return "  |  r refresh models"
				}
				return ""
			}()),
		)
	default:
		hintRows = append(hintRows,
			s.normal.Render("Press Enter (or Ctrl+S from any row) to configure optional components."),
		)
	}

	return lipgloss.JoinVertical(
		lipgloss.Left,
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)),
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, hintRows...)),
	)
}

func (m tuiModel) renderSetupExtrasStep(s tuiStyles) string {
	var rows []string
	rows = append(rows, s.section.Render("Select Optional Workspace Components"))

	memCursor := "  "
	memStyle := s.normal
	if m.setup.extrasCursor == 0 {
		memCursor = "> "
		memStyle = s.selected
	}
	memValue := "[ ] Skip"
	if m.setup.initMemorin {
		memValue = "[x] Initialize workspace SQLite store"
	}
	rows = append(rows, memStyle.Render(fmt.Sprintf("%s%-34s %s", memCursor, "Memorin Store:", memValue)))

	briefCursor := "  "
	briefStyle := s.normal
	if m.setup.extrasCursor == 1 {
		briefCursor = "> "
		briefStyle = s.selected
	}
	briefValue := m.setup.briefMode
	if m.setup.briefExists {
		briefValue += " (already exists)"
	}
	rows = append(rows, briefStyle.Render(fmt.Sprintf("%s%-34s %s", briefCursor, "Project Brief (GASPER_PROJECT.md):", briefValue)))

	rows = append(rows, s.muted.Render("  Workspace Skill (.agents/skills/gasperai-profile/SKILL.md): synced automatically on install"))

	contCursor := "  "
	contStyle := s.normal
	if m.setup.extrasCursor == 2 {
		contCursor = "> "
		contStyle = s.selected
	}
	rows = append(rows, "", contStyle.Render(contCursor+"Continue to Review & Install"))

	var hintRows []string
	hintRows = append(hintRows, s.section.Render("Component Details"))
	switch m.setup.extrasCursor {
	case 0:
		hintRows = append(hintRows,
			s.normal.Render("Initializes the workspace Memorin SQLite database in GASPERAI_STATE_DIR."),
			s.muted.Render("Press left/right, Space, or Enter to toggle initialization."),
		)
	case 1:
		hintRows = append(hintRows,
			s.normal.Render("Modes: skip (do not create) | new (blank template) | legacy (scan repo signals)."),
			s.muted.Render("Press left/right, Space, or Enter to cycle mode."),
		)
	default:
		hintRows = append(hintRows,
			s.normal.Render("Press Enter (or Ctrl+S from any row) to review and install."),
		)
	}

	return lipgloss.JoinVertical(
		lipgloss.Left,
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)),
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, hintRows...)),
	)
}

func (m tuiModel) renderSetupConfirmStep(s tuiStyles) string {
	host := m.setup.activeHost()
	kindLabel := "Preset"
	if m.setup.selectedIsCustom {
		kindLabel = "Custom"
	}
	memorinLabel := "skip"
	if m.setup.initMemorin {
		memorinLabel = "initialize"
	}
	briefLabel := m.setup.briefMode
	if m.setup.briefExists && briefLabel != "skip" {
		briefLabel += " (already exists)"
	}
	var rows []string
	rows = append(rows,
		s.section.Render("Review & Install Workspace Configuration"),
		s.normal.Render(fmt.Sprintf("Host:            %s (%s)", host.DisplayName, host.ID)),
		s.selected.Render(fmt.Sprintf("Profile:         %s [%s]", m.setup.selectedName, kindLabel)),
		s.normal.Render(fmt.Sprintf("default_profile: %s", m.setup.selectedName)),
		s.muted.Render("Roles:"),
	)
	for _, roleName := range sortedRoleNames(m.setup.selectedProfile.Roles) {
		rows = append(rows, s.normal.Render("  "+formatRoleAssignment(roleName, m.setup.selectedProfile.Roles[roleName])))
	}
	rows = append(rows,
		s.muted.Render("Components:"),
		s.normal.Render("  GasperAI Core + Skill Sync (gasperai.json, AGENTS.md, .agents/skills/gasperai-profile/SKILL.md)"),
		s.normal.Render("  Memorin Store: "+memorinLabel),
		s.normal.Render("  Project Brief: "+briefLabel),
		"",
		s.muted.Render("Writes workspace files only; preserves existing profiles and global config."),
		s.selected.Render("Press Enter to install and activate, or Esc to go back."),
	)
	return s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

func (m tuiModel) renderSetupFooter(s tuiStyles) string {
	switch m.setup.step {
	case setupStepHost:
		return s.footer.Render("up/down select host  |  enter next  |  esc menu  |  q quit")
	case setupStepProfile:
		return s.footer.Render("up/down select profile  |  enter review or customize  |  esc back  |  q quit")
	case setupStepCustom:
		if m.setup.editing {
			return s.footer.Render("type text  |  backspace delete  |  enter apply  |  esc cancel edit")
		}
		return s.footer.Render("up/down row  |  left/right model  |  t effort  |  e edit  |  ctrl+s next  |  esc back")
	case setupStepExtras:
		return s.footer.Render("up/down row  |  left/right/space toggle  |  ctrl+s review  |  esc back  |  q quit")
	case setupStepConfirm:
		return s.footer.Render("enter install & activate  |  esc back  |  q quit")
	default:
		return s.footer.Render("esc back  |  q quit")
	}
}
