package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/catalog"
	"github.com/gianmarcozap/GasperAI/internal/version"
)

type doctorCommandRunner = catalog.HostCommandRunner

var runDoctorCommand doctorCommandRunner = catalog.DefaultRunHostCommand

type doctorHostLocator func(host, root string) (string, error)

var locateHostBinary doctorHostLocator = defaultLocateHostBinary

func defaultLocateHostBinary(host, _ string) (string, error) {
	switch host {
	case hostAntigravity:
		if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
			candidate := filepath.Join(local, "agy", "bin", "agy.exe")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
		return exec.LookPath("agy")
	case hostCodex:
		if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
			candidate := filepath.Join(local, "Programs", "OpenAI", "Codex", "bin", "codex.exe")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
		return exec.LookPath("codex")
	case hostClaude:
		return locateClaudeBinary()
	default:
		return "", fmt.Errorf("unknown host %q", host)
	}
}

type doctorLiveProbeRunner func(ctx context.Context, root, host, executable, model, effort string) (roleResult, error)

var runDoctorLiveProbe doctorLiveProbeRunner = defaultRunDoctorLiveProbe

func isModelCatalogHeader(id string) bool {
	switch strings.ToLower(id) {
	case "id", "model", "model_id", "name", "models":
		return true
	default:
		return false
	}
}

func parseAntigravityModels(output string) []string {
	var models []string
	seen := make(map[string]bool)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" {
			continue
		}
		id := line
		if cutID, _, ok := strings.Cut(line, "\t"); ok {
			id = strings.TrimSpace(cutID)
		}
		if id == "" || isModelCatalogHeader(id) || !validLiveModelID(id) || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, id)
	}
	return models
}

func mergeModelCatalog(fallback, discovered []string) []string {
	if len(discovered) == 0 {
		return slices.Clone(fallback)
	}
	merged := make([]string, 0, len(fallback)+len(discovered))
	seen := make(map[string]bool, len(fallback)+len(discovered))
	for _, id := range fallback {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		merged = append(merged, id)
	}
	for _, id := range discovered {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		merged = append(merged, id)
	}
	return merged
}

func discoverAntigravityModels(root string, fallback []string) []string {
	exe, err := locateHostBinary(hostAntigravity, root)
	if err != nil || strings.TrimSpace(exe) == "" {
		return slices.Clone(fallback)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := runDoctorCommand(ctx, root, exe, "models")
	if err != nil {
		return slices.Clone(fallback)
	}
	return mergeModelCatalog(fallback, parseAntigravityModels(out))
}

type doctorConfigStatus struct {
	Valid          bool     `json:"valid"`
	DefaultProfile string   `json:"default_profile,omitempty"`
	Host           string   `json:"host,omitempty"`
	Error          string   `json:"error,omitempty"`
	ModelWarnings  []string `json:"model_warnings,omitempty"`
}

type doctorSyncStatus struct {
	Status         string   `json:"status"`
	PendingUpdates []string `json:"pending_updates,omitempty"`
	Error          string   `json:"error,omitempty"`
}

type doctorHostStatus struct {
	Host                  string   `json:"host"`
	Status                string   `json:"status"`
	Executable            string   `json:"executable,omitempty"`
	Version               string   `json:"version,omitempty"`
	MinVersion            string   `json:"min_version,omitempty"`
	VersionOK             bool     `json:"version_ok"`
	MissingFlags          []string `json:"missing_flags,omitempty"`
	DiscoveredModelsCount int      `json:"discovered_models_count,omitempty"`
	Error                 string   `json:"error,omitempty"`
	Remediation           string   `json:"remediation,omitempty"`
}

type doctorProbeResult struct {
	Host        string `json:"host"`
	Model       string `json:"model,omitempty"`
	Ok          bool   `json:"ok"`
	DurationMS  int64  `json:"duration_ms"`
	Message     string `json:"message,omitempty"`
	Error       string `json:"error,omitempty"`
	Category    string `json:"category,omitempty"`
	Remediation string `json:"remediation,omitempty"`
}

type doctorBinaryStatus struct {
	Executable string `json:"executable,omitempty"`
	Resolved   string `json:"resolved,omitempty"`
	Warning    string `json:"warning,omitempty"`
}

func checkDoctorBinary() doctorBinaryStatus {
	current, _ := os.Executable()
	resolved, err := version.LookupExecutable()
	status := doctorBinaryStatus{Executable: current, Resolved: resolved}
	switch {
	case errors.Is(err, exec.ErrDot):
		status.Warning = "Command lookup found a GasperAI executable relative to the current directory"
	case resolved == "":
		status.Warning = "gasperai was not found on PATH"
	case current != "" && !version.MatchesExecutable(resolved, current):
		status.Warning = "The running executable differs from the gasperai command resolved by this process"
	}
	return status
}

type doctorReport struct {
	Binary        doctorBinaryStatus  `json:"binary"`
	Version       string              `json:"version"`
	Workspace     string              `json:"workspace"`
	Config        doctorConfigStatus  `json:"config"`
	Sync          doctorSyncStatus    `json:"sync"`
	Hosts         []doctorHostStatus  `json:"hosts"`
	Probe         *doctorProbeResult  `json:"probe,omitempty"`
	Probes        []doctorProbeResult `json:"probes,omitempty"`
	TaskDiagnosis *taskDiagnosis      `json:"task_diagnosis,omitempty"`
	Healthy       bool                `json:"healthy"`
}

const doctorUsage = "Usage: gasperai doctor [--probe] [--all-hosts] [--task ID]"

func runDoctorCLI(root string, args []string, out io.Writer) (int, error) {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		if _, err := fmt.Fprintln(out, doctorUsage); err != nil {
			return 1, err
		}
		return 0, nil
	}
	probe := false
	allHosts := false
	taskID := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--probe":
			probe = true
		case "--all-hosts":
			allHosts = true
		case "--task":
			if taskID != "" || i+1 >= len(args) {
				return 2, errors.New(doctorUsage)
			}
			i++
			if !validTaskID(args[i]) {
				return 2, errors.New(doctorUsage)
			}
			taskID = args[i]
		default:
			return 2, errors.New(doctorUsage)
		}
	}

	var taskDiag *taskDiagnosis
	if taskID != "" {
		diag, err := diagnoseTask(root, taskID)
		if err != nil {
			return 1, err
		}
		taskDiag = &diag
	}

	report := buildDoctorReportWithOptions(root, probe, allHosts)
	if taskDiag != nil {
		report.TaskDiagnosis = taskDiag
		report.Healthy = report.Healthy && taskDiag.Healthy
	}
	if err := encodeJSON(out, report); err != nil {
		return 1, err
	}
	return 0, nil
}

func buildDoctorReport(root string, probe bool) doctorReport {
	return buildDoctorReportWithOptions(root, probe, false)
}

func buildDoctorReportWithOptions(root string, probe, allHosts bool) doctorReport {
	binary := checkDoctorBinary()
	workspace, err := canonicalLocation(root)
	if err != nil {
		report := doctorReport{
			Binary:    binary,
			Version:   version.Version,
			Workspace: root,
			Config:    doctorConfigStatus{Valid: false, Error: err.Error()},
			Sync:      doctorSyncStatus{Status: "error", Error: err.Error()},
			Hosts: []doctorHostStatus{
				{Host: hostAntigravity, Status: "not_installed", MinVersion: minAntigravityVersion, Error: err.Error()},
				{Host: hostCodex, Status: "not_installed", MinVersion: minCodexVersion, Error: err.Error()},
				{Host: hostClaude, Status: "not_installed", MinVersion: minClaudeVersion, Error: err.Error()},
			},
			Healthy: false,
		}
		if probe {
			report.Probe = &doctorProbeResult{Host: hostAntigravity, Ok: false, Error: err.Error()}
		}
		return report
	}

	cfgStatus, activeProfile, cfgErr := checkDoctorConfig(workspace)
	syncStatus := checkDoctorSync(workspace, cfgStatus, activeProfile, cfgErr)

	agyStatus, discoveredModels := checkDoctorHost(workspace, hostAntigravity)
	codexStatus, _ := checkDoctorHost(workspace, hostCodex)
	claudeStatus, _ := checkDoctorHost(workspace, hostClaude)

	if cfgStatus.Valid && cfgStatus.Host == hostAntigravity && len(discoveredModels) > 0 {
		cfgStatus.ModelWarnings = checkAntigravityModelWarnings(cfgStatus.DefaultProfile, activeProfile, discoveredModels)
	}

	hosts := []doctorHostStatus{agyStatus, codexStatus, claudeStatus}
	activeHostReady := false
	for _, h := range hosts {
		if h.Host == cfgStatus.Host && h.Status == "ready" {
			activeHostReady = true
			break
		}
	}

	var probeRes *doctorProbeResult
	var probes []doctorProbeResult
	if probe {
		if allHosts {
			probes = executeAllHostProbes(workspace, cfgStatus, activeProfile, hosts)
			for i := range probes {
				if probes[i].Host == cfgStatus.Host {
					copyRes := probes[i]
					probeRes = &copyRes
					break
				}
			}
			if probeRes == nil && len(probes) > 0 {
				copyRes := probes[0]
				probeRes = &copyRes
			}
		} else {
			probeRes = executeDoctorProbe(workspace, cfgStatus, activeProfile, hosts)
		}
	}

	healthy := cfgStatus.Valid &&
		activeHostReady &&
		syncStatus.Status != "error" &&
		(!probe || (probeRes != nil && probeRes.Ok))

	return doctorReport{
		Binary:    binary,
		Version:   version.Version,
		Workspace: workspace,
		Config:    cfgStatus,
		Sync:      syncStatus,
		Hosts:     hosts,
		Probe:     probeRes,
		Probes:    probes,
		Healthy:   healthy,
	}
}

func checkDoctorConfig(workspace string) (doctorConfigStatus, profile, error) {
	configPath := filepath.Join(workspace, "gasperai.json")
	if err := requireUnredirected(configPath); err != nil {
		return doctorConfigStatus{Valid: false, Error: err.Error()}, profile{}, err
	}
	defaultProfile, p, err := loadProfile(workspace, "-")
	if err != nil {
		return doctorConfigStatus{Valid: false, Error: err.Error()}, profile{}, err
	}
	return doctorConfigStatus{
		Valid:          true,
		DefaultProfile: defaultProfile,
		Host:           p.Host,
	}, p, nil
}

func checkDoctorSync(workspace string, cfgStatus doctorConfigStatus, activeProfile profile, cfgErr error) doctorSyncStatus {
	if !cfgStatus.Valid {
		if errors.Is(cfgErr, os.ErrNotExist) {
			return doctorSyncStatus{
				Status:         "needs_sync",
				PendingUpdates: []string{"gasperai.json", "AGENTS.md", ".agents/skills/gasperai-profile/SKILL.md"},
			}
		}
		return doctorSyncStatus{Status: "error", Error: cfgStatus.Error}
	}

	spec, err := workspaceSetupFor([]string{"--host", activeProfile.Host, "--scope", "workspace"})
	if err != nil {
		return doctorSyncStatus{Status: "error", Error: err.Error()}
	}
	spec = withWorkspaceSetupBlock(spec, applyProfileDirectivesBlock(workspaceSetupBlock(spec), workspaceSetupMarker(spec), activeProfile))
	for _, name := range workspaceSetupForbidden(spec) {
		if _, err := os.Lstat(filepath.Join(workspace, name)); err == nil {
			return doctorSyncStatus{
				Status: "error",
				Error:  fmt.Sprintf("sync preserves existing %s; reconcile workspace guidance first", name),
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return doctorSyncStatus{Status: "error", Error: err.Error()}
		}
	}

	guidanceName := workspaceSetupGuidanceFile(spec)
	skillRootName := workspaceSetupSkillRootDir(spec)

	var pending []string
	_, guideChanged, err := planAgentsGuidanceSync(filepath.Join(workspace, guidanceName), spec)
	if err != nil {
		return doctorSyncStatus{Status: "error", Error: err.Error()}
	}
	if guideChanged {
		pending = append(pending, guidanceName)
	}

	agentsDir := filepath.Join(workspace, skillRootName)
	skillsDir := filepath.Join(agentsDir, "skills")
	skillDir := filepath.Join(skillsDir, "gasperai-profile")
	skillPath := filepath.Join(skillDir, "SKILL.md")
	skillChanged, err := planProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath)
	if err != nil {
		return doctorSyncStatus{Status: "error", Error: err.Error()}
	}
	if skillChanged {
		pending = append(pending, skillRootName+"/skills/gasperai-profile/SKILL.md")
	}

	if len(pending) > 0 {
		return doctorSyncStatus{Status: "needs_sync", PendingUpdates: pending}
	}
	return doctorSyncStatus{Status: "in_sync"}
}

type hostContract struct {
	minVersion    string
	helpArgs      []string
	requiredFlags []string
	comingSoon    bool
	discoverModel bool
}

func contractForHost(host string) hostContract {
	switch host {
	case hostAntigravity:
		return hostContract{
			minVersion:    minAntigravityVersion,
			helpArgs:      []string{"--help"},
			requiredFlags: antigravityRequiredFlags,
			discoverModel: true,
		}
	case hostCodex:
		return hostContract{
			minVersion:    minCodexVersion,
			helpArgs:      []string{"exec", "--help"},
			requiredFlags: codexRequiredExecFlags,
		}
	case hostClaude:
		return hostContract{
			minVersion:    minClaudeVersion,
			helpArgs:      []string{"--help"},
			requiredFlags: claudeRequiredFlags,
		}
	default:
		return hostContract{}
	}
}

func checkDoctorHost(workspace, host string) (doctorHostStatus, []string) {
	contract := contractForHost(host)
	status := doctorHostStatus{
		Host:       host,
		MinVersion: contract.minVersion,
	}

	exe, err := locateHostBinary(host, workspace)
	if err != nil || strings.TrimSpace(exe) == "" {
		if contract.comingSoon {
			status.Status = "coming_soon"
			return status, nil
		}
		status.Status = "not_installed"
		if err != nil {
			status.Error = err.Error()
		}
		status.Remediation = hostRemediation(host, status.Status, contract.minVersion)
		return status, nil
	}
	status.Executable = exe

	verCtx, verCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer verCancel()
	verOut, verErr := runDoctorCommand(verCtx, workspace, exe, "--version")
	if parsed, ok := extractSemver(verOut); ok {
		status.Version = parsed.String()
		if minV, minOK := parseSemver(contract.minVersion); minOK {
			status.VersionOK = parsed.AtLeast(minV)
		}
	}

	if contract.comingSoon {
		status.Status = "coming_soon"
		helpCtx, helpCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer helpCancel()
		if helpOut, helpErr := runDoctorCommand(helpCtx, workspace, exe, contract.helpArgs...); helpErr == nil {
			status.MissingFlags = missingCapabilityFlags(helpOut, contract.requiredFlags)
		}
		return status, nil
	}

	if verErr != nil {
		status.Status = "incompatible"
		status.Error = fmt.Sprintf("version check failed: %v", verErr)
		status.Remediation = hostRemediation(host, status.Status, contract.minVersion)
		return status, nil
	}
	if status.Version == "" {
		status.Status = "incompatible"
		status.Error = fmt.Sprintf("could not parse %s version from %q", host, strings.TrimSpace(verOut))
		status.Remediation = hostRemediation(host, status.Status, contract.minVersion)
		return status, nil
	}

	helpCtx, helpCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer helpCancel()
	helpOut, helpErr := runDoctorCommand(helpCtx, workspace, exe, contract.helpArgs...)
	if helpErr != nil {
		status.Status = "incompatible"
		status.Error = fmt.Sprintf("capability check failed: %v", helpErr)
		status.Remediation = hostRemediation(host, status.Status, contract.minVersion)
		return status, nil
	}
	missing := missingCapabilityFlags(helpOut, contract.requiredFlags)
	status.MissingFlags = missing

	if !status.VersionOK {
		status.Status = "outdated"
		status.Error = fmt.Sprintf("version %s is below minimum %s", status.Version, contract.minVersion)
		status.Remediation = hostRemediation(host, status.Status, contract.minVersion)
		return status, nil
	}
	if len(missing) > 0 {
		status.Status = "incompatible"
		status.Error = fmt.Sprintf("missing required flags: %s", strings.Join(missing, ", "))
		status.Remediation = hostRemediation(host, status.Status, contract.minVersion)
		return status, nil
	}
	status.Status = "ready"

	if !contract.discoverModel {
		return status, nil
	}
	modelsCtx, modelsCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer modelsCancel()
	modelsOut, modelsErr := runDoctorCommand(modelsCtx, workspace, exe, "models")
	if modelsErr != nil {
		return status, nil
	}
	discovered := parseAntigravityModels(modelsOut)
	status.DiscoveredModelsCount = len(discovered)
	return status, discovered
}

func checkAntigravityModelWarnings(profileName string, activeProfile profile, discovered []string) []string {
	if len(discovered) == 0 {
		return nil
	}
	known := make(map[string]bool, len(discovered))
	for _, id := range discovered {
		known[id] = true
	}
	var warnings []string
	for _, roleName := range sortedRoleNames(activeProfile.Roles) {
		r := activeProfile.Roles[roleName]
		model := strings.TrimSpace(r.Model)
		if model == "" || known[model] {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("profile %q role %q model %q was not found in live agy models catalog", profileName, roleName, model))
	}
	return warnings
}

func selectProbeRole(host string, p profile) (string, string) {
	for _, roleName := range []string{"researcher", "worker", "orchestrator"} {
		if r, ok := p.Roles[roleName]; ok && validLiveModelID(strings.TrimSpace(r.Model)) {
			return strings.TrimSpace(r.Model), strings.TrimSpace(r.Effort)
		}
	}
	switch host {
	case hostCodex:
		return "gpt-6.2-sol", "medium"
	case hostClaude:
		return "haiku", ""
	default:
		return "gemini-3.8-flash-high", ""
	}
}

func hostRemediation(host, status, minVersion string) string {
	switch status {
	case "not_installed":
		return fmt.Sprintf("Install the %s CLI (>= %s) and ensure it is available on PATH.", host, minVersion)
	case "outdated":
		return fmt.Sprintf("Upgrade the %s CLI to version %s or newer.", host, minVersion)
	case "incompatible":
		return fmt.Sprintf("Update or reinstall the %s CLI so all required GasperAI flags are supported.", host)
	default:
		return ""
	}
}

func classifyProbeError(host, errMsg string) (string, string) {
	lower := strings.ToLower(errMsg)
	switch {
	case strings.Contains(lower, "429") || strings.Contains(lower, "quota") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "exhausted") || strings.Contains(lower, "too many requests"):
		hint := "Switch to a lighter profile or wait for provider quota reset."
		if host == hostAntigravity {
			hint = "Quota exhausted on Antigravity; switch profile with `gasperai profile use antigravity-no-argon` or `antigravity-hydrogen`."
		} else if host == hostCodex {
			hint = "Quota exhausted on Codex; switch profile with `gasperai profile use codex-light`."
		}
		return "quota", hint
	case strings.Contains(lower, "401") || strings.Contains(lower, "403") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "unauthenticated") || strings.Contains(lower, "not logged in") || strings.Contains(lower, "api key") || strings.Contains(lower, "token expired") || strings.Contains(lower, "login"):
		return "auth", fmt.Sprintf("Re-authenticate the %s CLI (or verify your API key/session) and retry `gasperai doctor --probe`.", host)
	case strings.Contains(lower, "model not found") || strings.Contains(lower, "unknown model") || strings.Contains(lower, "invalid model") || strings.Contains(lower, "unsupported model"):
		return "model_unavailable", fmt.Sprintf("Configured model is unavailable on %s; inspect `gasperai profile list` and select a supported model.", host)
	case strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout"):
		return "timeout", fmt.Sprintf("Live probe to %s timed out; check network connectivity and retry.", host)
	case strings.Contains(lower, "permission") || strings.Contains(lower, "auto-denied") || strings.Contains(lower, "denied"):
		return "permission", fmt.Sprintf("Headless permission denied by %s; review host CLI permission rules.", host)
	default:
		return "execution_error", fmt.Sprintf("Inspect %s CLI logs/output and verify local setup with `gasperai doctor`.", host)
	}
}

func probeSingleHost(workspace string, hostStatus doctorHostStatus, p profile) doctorProbeResult {
	if hostStatus.Status != "ready" {
		return doctorProbeResult{
			Host:        hostStatus.Host,
			Ok:          false,
			Error:       fmt.Sprintf("%s host is not ready (status: %s)", hostStatus.Host, hostStatus.Status),
			Category:    "host_unavailable",
			Remediation: hostRemediation(hostStatus.Host, hostStatus.Status, hostStatus.MinVersion),
		}
	}
	model, effort := selectProbeRole(hostStatus.Host, p)
	probeCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	start := time.Now()
	res, err := runDoctorLiveProbe(probeCtx, workspace, hostStatus.Host, hostStatus.Executable, model, effort)
	dur := time.Since(start).Milliseconds()
	if err != nil {
		category, remediation := classifyProbeError(hostStatus.Host, err.Error())
		return doctorProbeResult{
			Host:        hostStatus.Host,
			Model:       model,
			Ok:          false,
			DurationMS:  dur,
			Error:       err.Error(),
			Category:    category,
			Remediation: remediation,
		}
	}
	return doctorProbeResult{
		Host:       hostStatus.Host,
		Model:      model,
		Ok:         true,
		DurationMS: dur,
		Message:    strings.TrimSpace(res.Message),
	}
}

func executeAllHostProbes(workspace string, cfgStatus doctorConfigStatus, activeProfile profile, hosts []doctorHostStatus) []doctorProbeResult {
	results := make([]doctorProbeResult, 0, len(hosts))
	for _, h := range hosts {
		p := profile{Host: h.Host}
		if cfgStatus.Valid && cfgStatus.Host == h.Host {
			p = activeProfile
		}
		results = append(results, probeSingleHost(workspace, h, p))
	}
	return results
}

func executeDoctorProbe(workspace string, cfgStatus doctorConfigStatus, activeProfile profile, hosts []doctorHostStatus) *doctorProbeResult {
	if !cfgStatus.Valid {
		return &doctorProbeResult{
			Host:        hostAntigravity,
			Ok:          false,
			Error:       "cannot probe without a valid workspace configuration: " + cfgStatus.Error,
			Category:    "config_invalid",
			Remediation: "Run `gasperai setup --host antigravity --scope workspace` or fix `gasperai.json`.",
		}
	}
	for _, h := range hosts {
		if h.Host == cfgStatus.Host {
			res := probeSingleHost(workspace, h, activeProfile)
			return &res
		}
	}
	return &doctorProbeResult{
		Host:     cfgStatus.Host,
		Ok:       false,
		Error:    fmt.Sprintf("unsupported probe host %q", cfgStatus.Host),
		Category: "host_unavailable",
	}
}
