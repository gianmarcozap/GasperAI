package tui

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/gianmarcozap/GasperAI/internal/version"
)

const errGasperAIRepoNotFound = "GasperAI source repository not found; run from the GasperAI repo or set GASPERAI_REPO_DIR"

type upgradeCommandRunner func(dir, name string, args ...string) (string, error)

var (
	runUpgradeCommand            upgradeCommandRunner = defaultRunUpgradeCommand
	findBlockingUpgradeProcesses                      = defaultFindBlockingUpgradeProcesses
	upgradeRenameFile                                 = os.Rename
)

func defaultFindBlockingUpgradeProcesses(target string) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	out, err := runUpgradeCommand("", "tasklist", "/FO", "CSV", "/NH")
	if err != nil {
		return nil
	}
	return parseBlockingUpgradeProcesses(out, filepath.Base(target), os.Getpid())
}

func parseBlockingUpgradeProcesses(csvOutput, targetBase string, selfPID int) []string {
	r := csv.NewReader(strings.NewReader(csvOutput))
	records, err := r.ReadAll()
	if err != nil {
		return nil
	}
	targetLower := strings.ToLower(strings.TrimSpace(targetBase))
	var found []string
	for _, rec := range records {
		if len(rec) < 2 {
			continue
		}
		img := strings.TrimSpace(rec[0])
		pidStr := strings.TrimSpace(rec[1])
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid == selfPID {
			continue
		}
		low := strings.ToLower(img)
		if low == targetLower || low == "gasperai.exe" || low == "gaspershell.exe" {
			found = append(found, fmt.Sprintf("%s (PID %d)", img, pid))
		}
	}
	return found
}

func defaultRunUpgradeCommand(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func detectGasperAIRepo(root string) (string, error) {
	candidate := strings.TrimSpace(os.Getenv("GASPERAI_REPO_DIR"))
	if candidate == "" {
		candidate = root
	}
	if candidate == "" {
		return "", errors.New(errGasperAIRepoNotFound)
	}
	repoDir, err := canonicalLocation(candidate)
	if err != nil {
		return "", errors.New(errGasperAIRepoNotFound)
	}
	goModPath := filepath.Join(repoDir, "go.mod")
	if err := requireUnredirected(goModPath); err != nil {
		return "", errors.New(errGasperAIRepoNotFound)
	}
	info, err := os.Lstat(goModPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New(errGasperAIRepoNotFound)
	}
	raw, err := os.ReadFile(goModPath)
	if err != nil {
		return "", errors.New(errGasperAIRepoNotFound)
	}
	modulePath := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "module" && len(fields) == 2 {
			modulePath = strings.Trim(fields[1], `"`)
			break
		}
	}
	if modulePath != "github.com/gianmarcozap/GasperAI" && modulePath != "gasperai" {
		return "", errors.New(errGasperAIRepoNotFound)
	}
	return repoDir, nil
}

func resolveGasperAIBinaryTarget(repoDir string) (string, error) {
	out, err := runUpgradeCommand(repoDir, "go", "env", "-json", "GOBIN", "GOPATH", "GOOS", "GOARCH", "GOHOSTOS", "GOHOSTARCH")
	if err != nil {
		return "", formatUpgradeCmdError("go env", out, err)
	}
	var env struct {
		GOBIN      string
		GOPATH     string
		GOOS       string
		GOARCH     string
		GOHOSTOS   string
		GOHOSTARCH string
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		return "", fmt.Errorf("read Go install directory: %w", err)
	}
	if (env.GOOS != "" && env.GOHOSTOS != "" && env.GOOS != env.GOHOSTOS) ||
		(env.GOARCH != "" && env.GOHOSTARCH != "" && env.GOARCH != env.GOHOSTARCH) {
		return "", fmt.Errorf("refusing cross-compiled upgrade (GOOS=%s GOARCH=%s, host=%s/%s); unset GOOS and GOARCH to install a runnable local binary", env.GOOS, env.GOARCH, env.GOHOSTOS, env.GOHOSTARCH)
	}

	binDir := env.GOBIN
	if binDir == "" {
		for _, entry := range filepath.SplitList(env.GOPATH) {
			if entry != "" {
				binDir = filepath.Join(entry, "bin")
				break
			}
		}
	}
	if !filepath.IsAbs(binDir) {
		return "", errors.New("Go install directory must be absolute; check GOBIN and GOPATH")
	}

	target := filepath.Join(binDir, version.BinaryName())
	if executable, lookupErr := version.LookupExecutable(); executable != "" && (lookupErr != nil || !version.MatchesExecutable(executable, target)) {
		return target, fmt.Errorf("gasperai resolves to %s, but Go installs to %s; align PATH and GOBIN or move the shadowing executable", executable, target)
	}
	return target, nil
}

func formatUpgradeCmdError(step, output string, err error) error {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return fmt.Errorf("%s failed: %w", step, err)
	}
	return fmt.Errorf("%s failed (%w): %s", step, err, trimmed)
}

func runGasperAIUpgrade(root string, pullFirst bool) (string, string, error) {
	repoDir, err := detectGasperAIRepo(root)
	if err != nil {
		return "", "", err
	}
	target, err := resolveGasperAIBinaryTarget(repoDir)
	if err != nil {
		return target, "", err
	}
	var outputs []string
	if pullFirst {
		pullOut, pullErr := runUpgradeCommand(repoDir, "git", "pull", "--ff-only")
		if trimmed := strings.TrimSpace(pullOut); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
		if pullErr != nil {
			return target, strings.Join(outputs, "\n"), formatUpgradeCmdError("git pull --ff-only", pullOut, pullErr)
		}
	}
	binDir := filepath.Dir(target)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return target, strings.Join(outputs, "\n"), fmt.Errorf("create install directory: %w", err)
	}
	stageDir, err := os.MkdirTemp(binDir, ".gasperai-upgrade-")
	if err != nil {
		return target, strings.Join(outputs, "\n"), fmt.Errorf("stage upgrade: %w", err)
	}
	defer os.Remove(stageDir)
	staged := filepath.Join(stageDir, version.BinaryName())
	defer os.Remove(staged)
	buildOut, buildErr := runUpgradeCommand(repoDir, "go", "build", "-buildvcs=false", "-o", staged, "./cmd/gasperai")
	if trimmed := strings.TrimSpace(buildOut); trimmed != "" {
		outputs = append(outputs, trimmed)
	}
	if buildErr != nil {
		return target, strings.Join(outputs, "\n"), formatUpgradeCmdError("go build -buildvcs=false", buildOut, buildErr)
	}
	if err := installStagedGasperAIBinary(staged, target); err != nil {
		return target, strings.Join(outputs, "\n"), fmt.Errorf("install upgrade: %w", err)
	}
	return target, strings.Join(outputs, "\n"), nil
}

func installStagedGasperAIBinary(staged, target string) error {
	err := upgradeRenameFile(staged, target)
	if runtime.GOOS != "windows" || err == nil {
		return err
	}

	// Windows can move a running executable aside even when it can't replace it.
	backup := target + ".previous"
	if backupErr := upgradeRenameFile(target, backup); backupErr != nil {
		// A different GasperAI process may still hold the previous backup.
		backup = staged + ".previous"
		if fallbackErr := upgradeRenameFile(target, backup); fallbackErr != nil {
			joined := errors.Join(err, backupErr, fallbackErr)
			if procs := findBlockingUpgradeProcesses(target); len(procs) > 0 {
				return fmt.Errorf("cannot replace %s while running processes hold it (%s); close them and retry: %w", filepath.Base(target), strings.Join(procs, ", "), joined)
			}
			return joined
		}
	}
	if replaceErr := upgradeRenameFile(staged, target); replaceErr != nil {
		if restoreErr := upgradeRenameFile(backup, target); restoreErr != nil {
			return errors.Join(replaceErr, fmt.Errorf("restore previous binary from %s: %w", backup, restoreErr))
		}
		if procs := findBlockingUpgradeProcesses(target); len(procs) > 0 {
			return fmt.Errorf("cannot replace %s while running processes hold it (%s); close them and retry: %w", filepath.Base(target), strings.Join(procs, ", "), replaceErr)
		}
		return replaceErr
	}
	// The running process may keep this backup locked until it exits.
	_ = os.Remove(backup)
	return nil
}

func (m *tuiModel) loadUpgradeView() {
	m.upgradeDetectErr = ""
	m.upgradeRepoDir = ""
	m.upgradeTarget = ""
	repoDir, err := detectGasperAIRepo(m.root)
	if err != nil {
		m.upgradeDetectErr = err.Error()
		return
	}
	m.upgradeRepoDir = repoDir
	target, err := resolveGasperAIBinaryTarget(repoDir)
	m.upgradeTarget = target
	if err != nil {
		m.upgradeDetectErr = err.Error()
	}
}

func (m tuiModel) updateUpgrade(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.upgradeCursor > 0 {
			m.upgradeCursor--
		}
	case "down", "j":
		if m.upgradeCursor < 1 {
			m.upgradeCursor++
		}
	case "tab":
		m.upgradeCursor = (m.upgradeCursor + 1) % 2
	case "r":
		m.loadUpgradeView()
		m.upgradeOutput = ""
		m.statusMsg = "Refreshed upgrade repository status."
		m.statusErr = false
	case "enter", " ":
		pullFirst := m.upgradeCursor == 1
		target, output, err := runGasperAIUpgrade(m.root, pullFirst)
		m.loadUpgradeView()
		if target != "" {
			m.upgradeTarget = target
		}
		m.upgradeOutput = output
		if err != nil {
			m.statusMsg = err.Error()
			m.statusErr = true
			return m, nil
		}
		actionLabel := "Rebuilt and installed"
		if pullFirst {
			actionLabel = "Pulled and upgraded"
		}
		m.statusMsg = fmt.Sprintf("%s GasperAI binary at %s.", actionLabel, target)
		if executable, _ := version.LookupExecutable(); executable == "" {
			m.statusMsg += fmt.Sprintf(" Add %s to PATH to launch it as gasperai.", filepath.Dir(target))
		}
		m.statusErr = false
	}
	return m, nil
}

func (m tuiModel) renderUpgrade(s tuiStyles) string {
	var rows []string
	rows = append(rows, s.section.Render("Upgrade GasperAI Binary"))
	if m.upgradeRepoDir != "" {
		rows = append(rows, s.normal.Render("Source repo:   "+m.upgradeRepoDir))
	} else {
		rows = append(rows, s.muted.Render("Source repo:   not detected"))
	}
	if m.upgradeTarget != "" {
		rows = append(rows, s.normal.Render("Target binary: "+m.upgradeTarget))
	} else {
		rows = append(rows, s.muted.Render("Target binary: unresolved"))
	}
	if m.upgradeDetectErr != "" {
		rows = append(rows, s.errBanner.Render(m.upgradeDetectErr))
	}
	rows = append(rows, "")

	options := []struct {
		label string
		desc  string
	}{
		{
			label: "Rebuild & Install (local source)",
			desc:  "Builds from local source, then replaces the install target.",
		},
		{
			label: "Pull & Upgrade (git pull --ff-only + build & install)",
			desc:  "Runs git pull --ff-only, then builds and replaces the install target.",
		},
	}
	for i, opt := range options {
		cursor := "  "
		style := s.normal
		if i == m.upgradeCursor {
			cursor = "> "
			style = s.selected
		}
		rows = append(rows, style.Render(cursor+opt.label))
		rows = append(rows, s.muted.Render("    "+opt.desc))
	}

	panels := []string{s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...))}
	if m.upgradeOutput != "" {
		outRows := []string{s.section.Render("Last Command Output")}
		for _, line := range strings.Split(m.upgradeOutput, "\n") {
			outRows = append(outRows, s.normal.Render(line))
		}
		panels = append(panels, s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, outRows...)))
	}
	return lipgloss.JoinVertical(lipgloss.Left, panels...)
}
