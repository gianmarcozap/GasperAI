package tui

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/gianmarcozap/GasperAI/internal/version"
)

var launchTUI = runTUI

func runTUI(root string, stdout, _ io.Writer) error {
	program := tea.NewProgram(newTUIModel(root), tea.WithAltScreen(), tea.WithOutput(stdout))
	_, err := program.Run()
	return err
}

type tuiView int

const (
	tuiViewMenu tuiView = iota
	tuiViewSetup
	tuiViewProfile
	tuiViewSync
	tuiViewUpgrade
	tuiViewDoctor
)

type tuiMenuItem struct {
	title       string
	description string
	view        tuiView
}

var tuiMenuItems = []tuiMenuItem{
	{title: "Install", description: "Guided setup: Host, Profile (A/B/C or Custom), Memorin, Project Brief, and CLI skill", view: tuiViewSetup},
	{title: "Configure Profiles", description: "Switch workspace/global profiles, toggle balanced/delegate_only policy, or switch task profile", view: tuiViewProfile},
	{title: "Sync Workspace", description: "Synchronize AGENTS.md and workspace skills (.agents/skills/gasperai-profile) with active profile", view: tuiViewSync},
	{title: "Upgrade GasperAI", description: "Rebuild or pull & upgrade the installed gasperai binary from the source repository", view: tuiViewUpgrade},
	{title: "Doctor & Diagnostics", description: "Inspect binary PATH, workspace sync status, and Antigravity/Codex/Claude host readiness", view: tuiViewDoctor},
}

type tuiModel struct {
	root   string
	view   tuiView
	width  int
	height int

	statusMsg string
	statusErr bool

	menuCursor int

	setup setupState

	profileTarget     int // 0 = gasperai.json default_profile, 1 = task profile
	profileNames      []string
	profileConfig     configuration
	profileCursor     int
	profileLoadErr    string
	profileTasks      []workspaceTaskSummary
	profileTaskCursor int
	tasksErr          string

	syncHost         string
	syncProfile      string
	syncAgentsExists bool
	syncSkillExists  bool
	syncLoadErr      string
	lastSync         *syncResult

	upgradeCursor    int
	upgradeRepoDir   string
	upgradeTarget    string
	upgradeDetectErr string
	upgradeOutput    string

	workspaceOutdated     bool
	workspaceVersion      string
	updatePromptDismissed bool

	doctorReport *doctorViewReport
	doctorErr    string
	doctorProbed bool
}

func newTUIModel(root string) tuiModel {
	m := tuiModel{
		root:   root,
		view:   tuiViewMenu,
		width:  96,
		height: 30,
		setup:  newSetupState(),
	}
	m.setup.briefExists = projectBriefExistsOnDisk(root)
	if cfg, err := readWorkspaceConfig(root); err == nil {
		m.profileConfig = cfg
	}
	m.refreshWorkspaceUpdateStatus()
	return m
}

func (m *tuiModel) refreshWorkspaceUpdateStatus() {
	cur, _, needs := workspaceVersionStatus(m.root)
	m.workspaceVersion = cur
	m.workspaceOutdated = needs
}

func (m tuiModel) Init() tea.Cmd {
	return nil
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		if m.view == tuiViewSetup && m.setup.editing {
			return m.updateSetupKeyMsg(msg)
		}
		key := msg.String()
		switch key {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "esc":
			if m.view == tuiViewSetup {
				m.handleSetupEsc()
				return m, nil
			}
			if m.view != tuiViewMenu {
				m.view = tuiViewMenu
				m.statusMsg = ""
				m.statusErr = false
				if cfg, err := readWorkspaceConfig(m.root); err == nil {
					m.profileConfig = cfg
				}
			}
			return m, nil
		}

		switch m.view {
		case tuiViewMenu:
			return m.updateMenu(key)
		case tuiViewSetup:
			return m.updateSetupKeyMsg(msg)
		case tuiViewProfile:
			return m.updateProfile(key)
		case tuiViewSync:
			return m.updateSync(key)
		case tuiViewUpgrade:
			return m.updateUpgrade(key)
		case tuiViewDoctor:
			return m.updateDoctor(key)
		}
	}
	return m, nil
}

func (m tuiModel) updateMenu(key string) (tea.Model, tea.Cmd) {
	if m.workspaceOutdated && !m.updatePromptDismissed {
		switch key {
		case "y", "Y", "u", "U":
			res, err := syncWorkspace(m.root)
			if err != nil {
				m.statusMsg = "Workspace update failed: " + err.Error()
				m.statusErr = true
				return m, nil
			}
			if cfg, err := readWorkspaceConfig(m.root); err == nil {
				m.profileConfig = cfg
			}
			m.refreshWorkspaceUpdateStatus()
			m.updatePromptDismissed = false
			m.lastSync = &res
			m.statusMsg = fmt.Sprintf("Workspace updated to GasperAI v%s.", version.Version)
			m.statusErr = false
			return m, nil
		case "n", "N":
			m.updatePromptDismissed = true
			m.statusMsg = "Skipped workspace update for this session."
			m.statusErr = false
			return m, nil
		}
	}
	switch key {
	case "up", "k":
		if m.menuCursor > 0 {
			m.menuCursor--
		}
	case "down", "j":
		if m.menuCursor < len(tuiMenuItems)-1 {
			m.menuCursor++
		}
	case "1", "2", "3", "4", "5":
		idx := int(key[0] - '1')
		m.menuCursor = idx
		m.enterView(tuiMenuItems[idx].view)
	case "enter", " ":
		m.enterView(tuiMenuItems[m.menuCursor].view)
	}
	return m, nil
}

func (m *tuiModel) enterView(target tuiView) {
	m.view = target
	m.statusMsg = ""
	m.statusErr = false
	switch target {
	case tuiViewSetup:
		m.setup = newSetupState()
		m.setup.briefExists = projectBriefExistsOnDisk(m.root)
	case tuiViewProfile:
		m.loadProfileView()
	case tuiViewSync:
		m.lastSync = nil
		m.loadSyncView()
	case tuiViewUpgrade:
		m.upgradeOutput = ""
		m.loadUpgradeView()
	case tuiViewDoctor:
		m.loadDoctorView(false)
	}
}

func (m tuiModel) updateProfile(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "tab":
		m.profileTarget = (m.profileTarget + 1) % 2
		m.statusMsg = ""
		m.statusErr = false
	case "left", "h":
		if m.profileTarget == 1 && m.profileTaskCursor > 0 {
			m.profileTaskCursor--
		}
	case "right", "l":
		if m.profileTarget == 1 && m.profileTaskCursor < len(m.profileTasks)-1 {
			m.profileTaskCursor++
		}
	case "up", "k":
		if m.profileCursor > 0 {
			m.profileCursor--
		}
	case "down", "j":
		if m.profileCursor < len(m.profileNames)-1 {
			m.profileCursor++
		}
	case "r":
		m.loadProfileView()
		m.statusMsg = "Reloaded profiles and tasks."
		m.statusErr = false
	case "p":
		if len(m.profileNames) == 0 {
			return m, nil
		}
		selected := m.profileNames[m.profileCursor]
		nextPol := "delegate_only"
		if m.profileConfig.Profiles[selected].OrchestratorPolicy == "delegate_only" {
			nextPol = "balanced"
		}
		m.updateProfileSetting(selected, func() (string, error) {
			norm, scope, err := updateProfileOrchestratorPolicy(m.root, selected, nextPol)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Set %s orchestrator_policy to %s (%s). Run Sync to update AGENTS.md.", selected, norm, scope), nil
		})
	case "c":
		if len(m.profileNames) == 0 {
			return m, nil
		}
		selected := m.profileNames[m.profileCursor]
		nextVal := "on"
		if m.profileConfig.Profiles[selected].ControlledEngineering {
			nextVal = "off"
		}
		m.updateProfileSetting(selected, func() (string, error) {
			enabled, scope, err := updateProfileControlledEngineering(m.root, selected, nextVal)
			if err != nil {
				return "", err
			}
			stateLabel := "off"
			if enabled {
				stateLabel = "on"
			}
			return fmt.Sprintf("Set %s controlled_engineering to %s (%s). Run Sync to update AGENTS.md.", selected, stateLabel, scope), nil
		})
	case "g":
		if len(m.profileNames) == 0 {
			return m, nil
		}
		selected := m.profileNames[m.profileCursor]
		p := m.profileConfig.Profiles[selected]
		catalogPath, err := saveGlobalProfile(m.root, selected, p)
		if err != nil {
			m.statusMsg = err.Error()
			m.statusErr = true
			return m, nil
		}
		m.statusMsg = fmt.Sprintf("Saved %s to global catalog (%s).", selected, catalogPath)
		m.statusErr = false
	case "enter":
		if len(m.profileNames) == 0 {
			if m.profileLoadErr != "" {
				m.statusMsg = m.profileLoadErr
			} else {
				m.statusMsg = "No valid profiles available in gasperai.json."
			}
			m.statusErr = true
			return m, nil
		}
		selected := m.profileNames[m.profileCursor]
		if m.profileTarget == 0 {
			cfg, err := switchConfigDefaultProfile(m.root, selected)
			if err != nil {
				m.statusMsg = err.Error()
				m.statusErr = true
				return m, nil
			}
			m.profileConfig = cfg
			m.statusMsg = fmt.Sprintf("Switched gasperai.json default_profile to %s.", selected)
			m.statusErr = false
			return m, nil
		}
		if m.tasksErr != "" {
			m.statusMsg = m.tasksErr
			m.statusErr = true
			return m, nil
		}
		if len(m.profileTasks) == 0 {
			m.statusMsg = "No workspace tasks available to switch."
			m.statusErr = true
			return m, nil
		}
		task := m.profileTasks[m.profileTaskCursor]
		dir, err := taskDirectory(m.root, task.ID)
		if err == nil {
			var out bytes.Buffer
			err = switchTaskProfile(m.root, dir, selected, &out)
		}
		if err != nil {
			m.statusMsg = err.Error()
			m.statusErr = true
			return m, nil
		}
		prevTaskID := task.ID
		m.loadProfileView()
		for i, item := range m.profileTasks {
			if item.ID == prevTaskID {
				m.profileTaskCursor = i
				break
			}
		}
		if idx := slices.Index(m.profileNames, selected); idx >= 0 {
			m.profileCursor = idx
		}
		m.statusMsg = fmt.Sprintf("Switched task %s profile to %s.", prevTaskID, selected)
		m.statusErr = false
	}
	return m, nil
}

func (m *tuiModel) updateProfileSetting(selected string, apply func() (string, error)) {
	msg, err := apply()
	if err != nil {
		m.statusMsg = err.Error()
		m.statusErr = true
		return
	}
	m.loadProfileView()
	if idx := slices.Index(m.profileNames, selected); idx >= 0 {
		m.profileCursor = idx
	}
	m.statusMsg = msg
	m.statusErr = false
}

func (m tuiModel) updateSync(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "r":
		m.loadSyncView()
		m.statusMsg = "Refreshed workspace sync status."
		m.statusErr = false
	case "enter", " ":
		res, err := syncWorkspace(m.root)
		m.loadSyncView()
		if err != nil {
			m.lastSync = nil
			m.statusMsg = err.Error()
			m.statusErr = true
			return m, nil
		}
		m.lastSync = &res
		if cfg, err := readWorkspaceConfig(m.root); err == nil {
			m.profileConfig = cfg
		}
		m.statusMsg = fmt.Sprintf("Synced workspace (%s / %s): %d updated, %d unchanged.",
			res.Host, res.DefaultProfile, len(res.Updated), len(res.Unchanged))
		m.statusErr = false
	}
	return m, nil
}

func (m *tuiModel) loadProfileView() {
	m.profileLoadErr = ""
	m.profileNames = nil
	cfg, names, err := loadWorkspaceProfiles(m.root)
	if err != nil {
		m.profileLoadErr = err.Error()
	} else {
		m.profileConfig = cfg
		m.profileNames = names
		if idx := slices.Index(names, cfg.DefaultProfile); idx >= 0 {
			m.profileCursor = idx
		} else {
			m.profileCursor = 0
		}
	}
	m.tasksErr = ""
	tasks, err := listWorkspaceTasks(m.root)
	if err != nil {
		m.tasksErr = err.Error()
		m.profileTasks = nil
	} else {
		m.profileTasks = tasks
		if m.profileTaskCursor >= len(tasks) {
			m.profileTaskCursor = 0
		}
	}
}

func (m *tuiModel) loadSyncView() {
	m.syncLoadErr = ""
	m.syncHost = ""
	m.syncProfile = ""
	m.syncAgentsExists = false
	m.syncSkillExists = false

	if workspace, err := canonicalLocation(m.root); err != nil {
		m.syncLoadErr = err.Error()
	} else {
		if exists, err := setupFileExists(filepath.Join(workspace, "AGENTS.md")); err == nil {
			m.syncAgentsExists = exists
		}
		skillPath := filepath.Join(workspace, ".agents", "skills", "gasperai-profile", "SKILL.md")
		if exists, err := setupFileExists(skillPath); err == nil {
			m.syncSkillExists = exists
		}
		if err := requireUnredirected(filepath.Join(workspace, "gasperai.json")); err != nil {
			m.syncLoadErr = err.Error()
		} else if name, p, err := loadProfile(workspace, "-"); err != nil {
			m.syncLoadErr = err.Error()
		} else {
			m.syncProfile = name
			m.syncHost = p.Host
		}
	}
}

func (m tuiModel) View() string {
	styles := newTUIStyles(m.width)
	var sections []string
	sections = append(sections, m.renderHeader(styles))

	switch m.view {
	case tuiViewMenu:
		sections = append(sections, m.renderMenu(styles))
	case tuiViewSetup:
		sections = append(sections, m.renderSetup(styles))
	case tuiViewProfile:
		sections = append(sections, m.renderProfile(styles))
	case tuiViewSync:
		sections = append(sections, m.renderSync(styles))
	case tuiViewUpgrade:
		sections = append(sections, m.renderUpgrade(styles))
	case tuiViewDoctor:
		sections = append(sections, m.renderDoctor(styles))
	}

	if m.statusMsg != "" {
		if m.statusErr {
			sections = append(sections, styles.errBanner.Render("Error: "+m.statusMsg))
		} else {
			sections = append(sections, styles.okBanner.Render(m.statusMsg))
		}
	}

	sections = append(sections, m.renderFooter(styles))
	return lipgloss.JoinVertical(lipgloss.Left, sections...)
}

const gasperASCIILogo = "" +
	"  /\\       /\\  \n" +
	" /  \\_____/  \\ \n" +
	"/ /\\       /\\ \\\n" +
	"|   O     O   |\n" +
	">\\    (_)    /<\n" +
	"  \\   \\_/   /  \n" +
	"   `-------`   "

type tuiStyles struct {
	logo      lipgloss.Style
	header    lipgloss.Style
	badge     lipgloss.Style
	section   lipgloss.Style
	panel     lipgloss.Style
	selected  lipgloss.Style
	normal    lipgloss.Style
	muted     lipgloss.Style
	okBanner  lipgloss.Style
	errBanner lipgloss.Style
	footer    lipgloss.Style
	panelW    int
}

func newTUIStyles(width int) tuiStyles {
	if width <= 0 {
		width = 96
	}
	panelW := min(max(width-4, 56), 108)
	return tuiStyles{
		logo:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("208")).Padding(0, 0),
		header:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("62")).Padding(0, 1),
		badge:     lipgloss.NewStyle().Foreground(lipgloss.Color("230")).Background(lipgloss.Color("24")).Padding(0, 1),
		section:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81")),
		panel:     lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("63")).Padding(0, 1).Width(panelW),
		selected:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212")),
		normal:    lipgloss.NewStyle().Foreground(lipgloss.Color("252")),
		muted:     lipgloss.NewStyle().Foreground(lipgloss.Color("244")),
		okBanner:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42")),
		errBanner: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196")),
		footer:    lipgloss.NewStyle().Foreground(lipgloss.Color("243")),
		panelW:    panelW,
	}
}

func (m tuiModel) viewTitle() string {
	switch m.view {
	case tuiViewSetup:
		return "Install"
	case tuiViewProfile:
		return "Configure Profiles"
	case tuiViewSync:
		return "Sync Workspace"
	case tuiViewUpgrade:
		return "Upgrade GasperAI"
	case tuiViewDoctor:
		return "Doctor & Diagnostics"
	default:
		return "Main Menu"
	}
}

func (m tuiModel) renderHeader(s tuiStyles) string {
	profileLabel := "none"
	if m.profileConfig.DefaultProfile != "" {
		profileLabel = m.profileConfig.DefaultProfile
	}
	title := s.header.Render("GasperAI v" + version.Version)
	viewBadge := s.badge.Render(m.viewTitle())
	compactMeta := s.muted.Render(fmt.Sprintf("workspace: %s  |  default_profile: %s", m.root, profileLabel))
	if (m.view == tuiViewMenu || m.view == tuiViewSetup) && (m.height == 0 || m.height >= 24) {
		return lipgloss.JoinVertical(lipgloss.Left, gasperBrailleLogo, "", lipgloss.JoinHorizontal(lipgloss.Center, title, " ", viewBadge), compactMeta)
	}
	return lipgloss.JoinVertical(lipgloss.Left, lipgloss.JoinHorizontal(lipgloss.Center, title, " ", viewBadge), compactMeta)
}

func (m tuiModel) renderFooter(s tuiStyles) string {
	switch m.view {
	case tuiViewMenu:
		return s.footer.Render("up/down move  |  1-5 jump  |  enter open  |  q quit")
	case tuiViewSetup:
		return m.renderSetupFooter(s)
	case tuiViewProfile:
		return s.footer.Render("tab target  |  up/down profile  |  p policy  |  c controlled  |  g save global  |  enter apply  |  esc back")
	case tuiViewSync:
		return s.footer.Render("enter sync workspace  |  r refresh  |  esc back  |  q quit")
	case tuiViewUpgrade:
		return s.footer.Render("up/down select action  |  enter run upgrade  |  r refresh  |  esc back  |  q quit")
	case tuiViewDoctor:
		return s.footer.Render("r refresh doctor  |  p live probe  |  esc back  |  q quit")
	default:
		return s.footer.Render("esc back  |  q quit")
	}
}

func (m tuiModel) renderMenu(s tuiStyles) string {
	var panels []string
	if m.workspaceOutdated && !m.updatePromptDismissed {
		curLabel := "legacy (< v" + version.Version + ")"
		if m.workspaceVersion != "" {
			curLabel = "v" + m.workspaceVersion
		}
		updateRows := []string{
			s.section.Render("Workspace Update Available"),
			s.normal.Render(fmt.Sprintf("This project is configured for GasperAI %s (installed binary: v%s).", curLabel, version.Version)),
			s.selected.Render("Update workspace guidance & skills now?  [y] Yes, update   |   [n] Later"),
		}
		panels = append(panels, s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, updateRows...)))
	}
	var rows []string
	rows = append(rows, s.section.Render("Select an action"))
	for i, item := range tuiMenuItems {
		cursor := "  "
		style := s.normal
		if i == m.menuCursor {
			cursor = "> "
			style = s.selected
		}
		line := style.Render(fmt.Sprintf("%s%d. %s", cursor, i+1, item.title))
		desc := s.muted.Render("     " + item.description)
		rows = append(rows, line, desc)
	}
	panels = append(panels, s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)))
	return lipgloss.JoinVertical(lipgloss.Left, panels...)
}

func (m tuiModel) renderProfile(s tuiStyles) string {
	var targetRows []string
	targetRows = append(targetRows, s.section.Render("Switch Target (Tab to toggle)"))
	cfgLabel := "  [ ] gasperai.json default_profile"
	taskLabel := "  [ ] Existing Task (switchTaskProfile)"
	if m.profileTarget == 0 {
		cfgLabel = "> [x] gasperai.json default_profile"
	} else {
		taskLabel = "> [x] Existing Task (switchTaskProfile)"
	}
	targetRows = append(targetRows, m.styleIf(s, m.profileTarget == 0, cfgLabel))
	targetRows = append(targetRows, m.styleIf(s, m.profileTarget == 1, taskLabel))

	if m.profileTarget == 0 {
		cur := m.profileConfig.DefaultProfile
		if cur == "" {
			cur = "unset"
		}
		targetRows = append(targetRows, s.muted.Render("Active default_profile: "+cur))
	} else {
		switch {
		case m.tasksErr != "":
			targetRows = append(targetRows, s.errBanner.Render("Tasks error: "+m.tasksErr))
		case len(m.profileTasks) == 0:
			targetRows = append(targetRows, s.muted.Render("No workspace tasks found."))
		default:
			t := m.profileTasks[m.profileTaskCursor]
			targetRows = append(targetRows, s.normal.Render(fmt.Sprintf("Task (%d/%d): %s [profile=%s, host=%s]",
				m.profileTaskCursor+1, len(m.profileTasks), t.ID, t.ProfileName, t.Host)))
			if t.Objective != "" {
				targetRows = append(targetRows, s.muted.Render("Objective: "+t.Objective))
			}
		}
	}

	var profileRows []string
	profileRows = append(profileRows, s.section.Render("Available Profiles in gasperai.json"))
	if m.profileLoadErr != "" {
		profileRows = append(profileRows, s.errBanner.Render(m.profileLoadErr))
	} else if len(m.profileNames) == 0 {
		profileRows = append(profileRows, s.muted.Render("No valid profiles found."))
	} else {
		for i, name := range m.profileNames {
			p := m.profileConfig.Profiles[name]
			cursor := "  "
			style := s.normal
			if i == m.profileCursor {
				cursor = "> "
				style = s.selected
			}
			tags := ""
			if name == m.profileConfig.DefaultProfile {
				tags += " [default]"
			}
			pol := p.OrchestratorPolicy
			if pol == "" {
				pol = "balanced"
			}
			tags += " [" + pol + "]"
			if p.ControlledEngineering {
				tags += " [controlled]"
			}
			profileRows = append(profileRows, style.Render(fmt.Sprintf("%s%s (%s)%s", cursor, name, p.Host, tags)))
		}
		selected := m.profileNames[m.profileCursor]
		p := m.profileConfig.Profiles[selected]
		profileRows = append(profileRows, s.muted.Render("--- Roles for "+selected+" ---"))
		for _, roleName := range sortedRoleNames(p.Roles) {
			profileRows = append(profileRows, s.normal.Render("  "+formatRoleAssignment(roleName, p.Roles[roleName])))
		}
	}

	profileRows = append(profileRows, "", s.muted.Render("Tip: switch profiles from CLI/chat anytime via 'gasperai profile use <PROFILE>' or 'gasperai profile list'."))

	return lipgloss.JoinVertical(
		lipgloss.Left,
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, targetRows...)),
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, profileRows...)),
	)
}

func (m tuiModel) renderSync(s tuiStyles) string {
	hostLabel := "unset"
	if m.syncHost != "" {
		hostLabel = m.syncHost
	}
	profileLabel := "unset"
	if m.syncProfile != "" {
		profileLabel = m.syncProfile
	}
	fileState := func(exists bool) string {
		if exists {
			return "present"
		}
		return "missing"
	}

	var statusRows []string
	statusRows = append(statusRows,
		s.section.Render("Workspace Sync Status"),
		s.normal.Render("Host:            "+hostLabel),
		s.normal.Render("default_profile: "+profileLabel),
		s.muted.Render("Managed Files:"),
		s.normal.Render("  AGENTS.md: "+fileState(m.syncAgentsExists)),
		s.normal.Render("  .agents/skills/gasperai-profile/SKILL.md: "+fileState(m.syncSkillExists)),
	)
	if m.syncLoadErr != "" {
		statusRows = append(statusRows, s.errBanner.Render("Config error: "+m.syncLoadErr))
	}
	statusRows = append(statusRows, "", s.selected.Render("Press Enter to sync AGENTS.md and workspace skills with the active profile."))

	panels := []string{s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, statusRows...))}
	if m.lastSync != nil {
		var resultRows []string
		resultRows = append(resultRows, s.section.Render("Last Sync Result"))
		if len(m.lastSync.Updated) == 0 {
			resultRows = append(resultRows, s.muted.Render("Updated: none"))
		} else {
			resultRows = append(resultRows, s.normal.Render("Updated:"))
			for _, f := range m.lastSync.Updated {
				resultRows = append(resultRows, s.selected.Render("  + "+f))
			}
		}
		if len(m.lastSync.Unchanged) == 0 {
			resultRows = append(resultRows, s.muted.Render("Unchanged: none"))
		} else {
			resultRows = append(resultRows, s.normal.Render("Unchanged:"))
			for _, f := range m.lastSync.Unchanged {
				resultRows = append(resultRows, s.muted.Render("  = "+f))
			}
		}
		panels = append(panels, s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, resultRows...)))
	}
	return lipgloss.JoinVertical(lipgloss.Left, panels...)
}

func (m tuiModel) styleIf(s tuiStyles, active bool, text string) string {
	if active {
		return s.selected.Render(text)
	}
	return s.normal.Render(text)
}
