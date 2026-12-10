package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const runtimeHostEnv = "GASPERAI_HOST"

type globalProfilesCatalog struct {
	DefaultProfile       string             `json:"default_profile,omitempty"`
	DefaultProfilesByHost map[string]string  `json:"default_profiles_by_host,omitempty"`
	Profiles             map[string]profile `json:"profiles"`
}

// detectRuntimeHost identifies the active AI host CLI from explicit override
// (GASPERAI_HOST) or host-injected environment variables.
func detectRuntimeHost() string {
	if explicit := strings.ToLower(strings.TrimSpace(os.Getenv(runtimeHostEnv))); supportedHost(explicit) {
		return explicit
	}
	if os.Getenv("ANTIGRAVITY_AGENT") != "" || os.Getenv("ANTIGRAVITY_CONVERSATION_ID") != "" ||
		os.Getenv("ANTIGRAVITY_AGENTAPI_EXE") != "" || os.Getenv("GEMINI_CLI") != "" {
		return hostAntigravity
	}
	if os.Getenv("CODEX_THREAD_ID") != "" || os.Getenv("CODEX_SANDBOX") != "" || os.Getenv("CODEX_SHELL") != "" {
		return hostCodex
	}
	if os.Getenv("CLAUDECODE") != "" || os.Getenv("CLAUDE_CODE_ENTRYPOINT") != "" || os.Getenv("CLAUDE_CODE_SESSION_ID") != "" {
		return hostClaude
	}
	return ""
}

type profileImportResult struct {
	CatalogPath string   `json:"catalog_path"`
	Imported    []string `json:"imported"`
	Skipped     []string `json:"skipped"`
}

func validateProfile(name string, p profile) error {
	if strings.TrimSpace(name) == "" || name == "-" {
		return fmt.Errorf("invalid profile name %q", name)
	}
	if !supportedHost(p.Host) || strings.TrimSpace(p.Roles["orchestrator"].Model) == "" || strings.TrimSpace(p.Roles["worker"].Model) == "" {
		return fmt.Errorf("profile %q must configure a supported host (codex, antigravity, claude) with orchestrator and worker models", name)
	}
	if _, err := normalizeOrchestratorPolicy(p.OrchestratorPolicy); err != nil {
		return err
	}
	for key, value := range p.Roles {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value.Model) == "" {
			return errors.New("every configured role requires a name and model")
		}
	}
	return nil
}

func parseControlledEngineeringValue(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1":
		return true, nil
	case "off", "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("unsupported controlled_engineering value %q (expected on|off, true|false, or 1|0)", raw)
	}
}

func updateProfileOrchestratorPolicy(root, name, policy string) (string, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "-" {
		return "", "", errors.New("profile policy requires an explicit profile name, not \"-\"")
	}
	norm, err := normalizeOrchestratorPolicy(policy)
	if err != nil {
		return "", "", err
	}
	scope, err := updateProfileField(root, "policy", name, func(p *profile) {
		p.OrchestratorPolicy = norm
	})
	if err != nil {
		return "", "", err
	}
	return norm, scope, nil
}

func updateProfileControlledEngineering(root, name, value string) (bool, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "-" {
		return false, "", errors.New("profile controlled requires an explicit profile name, not \"-\"")
	}
	enabled, err := parseControlledEngineeringValue(value)
	if err != nil {
		return false, "", err
	}
	scope, err := updateProfileField(root, "controlled", name, func(p *profile) {
		p.ControlledEngineering = enabled
	})
	if err != nil {
		return false, "", err
	}
	return enabled, scope, nil
}

func updateProfileField(root, command, name string, mutate func(*profile)) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "-" {
		return "", fmt.Errorf("profile %s requires an explicit profile name, not \"-\"", command)
	}
	updatedWorkspace := false
	updatedGlobal := false

	workspace, err := canonicalLocation(root)
	if err != nil {
		return "", err
	}
	if wsCfg, wsErr := readWorkspaceConfig(workspace); wsErr == nil {
		if p, ok := wsCfg.Profiles[name]; ok {
			mutate(&p)
			if err := validateProfile(name, p); err != nil {
				return "", err
			}
			wsCfg.Profiles[name] = p
			if err := writeJSON(workspace, "gasperai.json", wsCfg); err != nil {
				return "", err
			}
			updatedWorkspace = true
		}
	} else if !errors.Is(wsErr, os.ErrNotExist) {
		return "", wsErr
	}

	if cat, _, gErr := readGlobalProfiles(workspace); gErr == nil {
		if p, ok := cat.Profiles[name]; ok {
			mutate(&p)
			if err := validateProfile(name, p); err != nil {
				return "", err
			}
			cat.Profiles[name] = p
			if _, err := writeGlobalProfiles(workspace, cat); err != nil {
				return "", err
			}
			updatedGlobal = true
		}
	}

	switch {
	case updatedWorkspace && updatedGlobal:
		return "workspace+global", nil
	case updatedWorkspace:
		return "workspace", nil
	case updatedGlobal:
		return "global", nil
	default:
		return "", fmt.Errorf("profile %q not found in workspace or global catalog", name)
	}
}

func globalProfilesBaseDir(root string) (string, error) {
	base := os.Getenv(stateDirEnv)
	if base == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("locate user config directory: %w", err)
		}
		base = filepath.Join(config, "GasperAI")
	}
	if !filepath.IsAbs(base) {
		return "", fmt.Errorf("%s must be an absolute directory", stateDirEnv)
	}
	if strings.TrimSpace(root) != "" {
		workspace, err := canonicalLocation(root)
		if err != nil {
			return "", fmt.Errorf("resolve workspace: %w", err)
		}
		base, err = resolveOutsideWorkspace(workspace, base)
		if err != nil {
			return "", fmt.Errorf("resolve state directory: %w", err)
		}
		if withinDirectory(workspace, base) || withinDirectory(base, workspace) {
			return "", errStateInsideWorkspace
		}
	}
	return base, nil
}

func globalProfilesPath(root string) (string, error) {
	base, err := globalProfilesBaseDir(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(base, "profiles.json")
	if err := requireUnredirected(path); err != nil {
		return "", err
	}
	return path, nil
}

func readGlobalProfiles(root string) (globalProfilesCatalog, string, error) {
	path, err := globalProfilesPath(root)
	if err != nil {
		return globalProfilesCatalog{}, "", err
	}
	var cat globalProfilesCatalog
	err = readJSON(path, &cat)
	if errors.Is(err, os.ErrNotExist) {
		return globalProfilesCatalog{Profiles: map[string]profile{}}, path, nil
	}
	if err != nil {
		return globalProfilesCatalog{}, path, err
	}
	if cat.Profiles == nil {
		cat.Profiles = map[string]profile{}
	}
	if cat.DefaultProfilesByHost == nil {
		cat.DefaultProfilesByHost = map[string]string{}
	}
	return cat, path, nil
}

func writeGlobalProfiles(root string, cat globalProfilesCatalog) (string, error) {
	path, err := globalProfilesPath(root)
	if err != nil {
		return "", err
	}
	if cat.Profiles == nil {
		cat.Profiles = map[string]profile{}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := writeJSON(dir, filepath.Base(path), cat); err != nil {
		return "", err
	}
	return path, nil
}

func saveGlobalProfile(root, name string, p profile) (string, error) {
	if err := validateProfile(name, p); err != nil {
		return "", err
	}
	cat, _, err := readGlobalProfiles(root)
	if err != nil {
		return "", err
	}
	cat.Profiles[name] = p
	return writeGlobalProfiles(root, cat)
}

func deleteGlobalProfile(root, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "-" {
		return "", fmt.Errorf("invalid profile name %q", name)
	}
	cat, _, err := readGlobalProfiles(root)
	if err != nil {
		return "", err
	}
	if _, ok := cat.Profiles[name]; !ok {
		return "", fmt.Errorf("global profile %q not found", name)
	}
	delete(cat.Profiles, name)
	if cat.DefaultProfile == name {
		cat.DefaultProfile = ""
	}
	for host, chosen := range cat.DefaultProfilesByHost {
		if chosen == name {
			delete(cat.DefaultProfilesByHost, host)
		}
	}
	return writeGlobalProfiles(root, cat)
}

func recordGlobalHostDefault(root, host, name string) error {
	if !supportedHost(host) || strings.TrimSpace(name) == "" || name == "-" {
		return nil
	}
	cat, _, err := readGlobalProfiles(root)
	if err != nil {
		return err
	}
	if cat.DefaultProfilesByHost == nil {
		cat.DefaultProfilesByHost = map[string]string{}
	}
	cat.DefaultProfilesByHost[host] = name
	_, err = writeGlobalProfiles(root, cat)
	return err
}

func resolveDefaultForHost(host, fallbackDefault string, byHost map[string]string, merged map[string]profile) string {
	if supportedHost(host) {
		if name := strings.TrimSpace(byHost[host]); name != "" {
			if p, ok := merged[name]; ok && p.Host == host {
				return name
			}
		}
		if fallbackDefault != "" {
			if p, ok := merged[fallbackDefault]; ok && p.Host == host {
				return fallbackDefault
			}
		}
		for _, name := range sortedProfileNames(merged) {
			if merged[name].Host == host {
				return name
			}
		}
	}
	return fallbackDefault
}

func switchGlobalDefaultProfile(root, name string) (globalProfilesCatalog, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "-" {
		return globalProfilesCatalog{}, "", errors.New("profile use requires an explicit profile name, not \"-\"")
	}
	cat, _, err := readGlobalProfiles(root)
	if err != nil {
		return globalProfilesCatalog{}, "", err
	}
	p, ok := cat.Profiles[name]
	if !ok {
		// If present in workspace config, promote it into global catalog on --global switch.
		if wsCfg, wsErr := readWorkspaceConfig(root); wsErr == nil {
			if wsP, wsOK := wsCfg.Profiles[name]; wsOK {
				if err := validateProfile(name, wsP); err != nil {
					return globalProfilesCatalog{}, "", err
				}
				cat.Profiles[name] = wsP
				p = wsP
				ok = true
			}
		}
	}
	if !ok {
		return globalProfilesCatalog{}, "", fmt.Errorf("global profile %q not found", name)
	}
	if err := validateProfile(name, p); err != nil {
		return globalProfilesCatalog{}, "", err
	}
	cat.DefaultProfile = name
	if cat.DefaultProfilesByHost == nil {
		cat.DefaultProfilesByHost = map[string]string{}
	}
	cat.DefaultProfilesByHost[p.Host] = name
	path, err := writeGlobalProfiles(root, cat)
	if err != nil {
		return globalProfilesCatalog{}, "", err
	}
	return cat, path, nil
}

// parseImportProfilesFile reads profiles from either GasperAI map format
// (gasperai.json / profiles.json) or GasperHub array format.
func parseImportProfilesFile(raw []byte) (map[string]profile, string, error) {
	var probe struct {
		DefaultProfile string          `json:"default_profile"`
		Profiles       json.RawMessage `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, "", fmt.Errorf("parse profiles JSON: %w", err)
	}
	trimmed := strings.TrimSpace(string(probe.Profiles))
	if trimmed == "" || trimmed == "null" {
		return nil, "", errors.New("import file has no profiles field")
	}
	out := map[string]profile{}
	defaultName := strings.TrimSpace(probe.DefaultProfile)

	if strings.HasPrefix(trimmed, "{") {
		var byName map[string]profile
		if err := json.Unmarshal(probe.Profiles, &byName); err != nil {
			return nil, "", fmt.Errorf("parse profiles map: %w", err)
		}
		for name, p := range byName {
			out[name] = p
		}
		return out, defaultName, nil
	}

	if strings.HasPrefix(trimmed, "[") {
		var list []struct {
			Name    string `json:"name"`
			Host    string `json:"host"`
			Default bool   `json:"default"`
			Roles   []struct {
				Role   string `json:"role"`
				Model  string `json:"model"`
				Effort string `json:"effort,omitempty"`
			} `json:"roles"`
		}
		if err := json.Unmarshal(probe.Profiles, &list); err != nil {
			return nil, "", fmt.Errorf("parse profiles array: %w", err)
		}
		for _, item := range list {
			roles := make(map[string]role, len(item.Roles))
			for _, r := range item.Roles {
				roles[r.Role] = role{Model: r.Model, Effort: r.Effort}
			}
			out[item.Name] = profile{Host: item.Host, Roles: roles}
			if item.Default && defaultName == "" {
				defaultName = item.Name
			}
		}
		return out, defaultName, nil
	}

	return nil, "", errors.New("unsupported profiles format (expected object or array)")
}

func importGlobalProfiles(root, filePath string, force bool) (profileImportResult, error) {
	if strings.TrimSpace(filePath) == "" {
		workspace, err := canonicalLocation(root)
		if err != nil {
			return profileImportResult{}, err
		}
		filePath = filepath.Join(workspace, "gasperai.json")
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return profileImportResult{}, err
	}
	incoming, incomingDefault, err := parseImportProfilesFile(raw)
	if err != nil {
		return profileImportResult{}, err
	}
	cat, _, err := readGlobalProfiles(root)
	if err != nil {
		return profileImportResult{}, err
	}

	res := profileImportResult{
		Imported: []string{},
		Skipped:  []string{},
	}
	names := make([]string, 0, len(incoming))
	for name := range incoming {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		p := incoming[name]
		if err := validateProfile(name, p); err != nil {
			res.Skipped = append(res.Skipped, name)
			continue
		}
		if _, exists := cat.Profiles[name]; exists && !force {
			res.Skipped = append(res.Skipped, name)
			continue
		}
		cat.Profiles[name] = p
		res.Imported = append(res.Imported, name)
	}
	if cat.DefaultProfile == "" && incomingDefault != "" {
		if _, ok := cat.Profiles[incomingDefault]; ok {
			cat.DefaultProfile = incomingDefault
		}
	}
	path, err := writeGlobalProfiles(root, cat)
	if err != nil {
		return profileImportResult{}, err
	}
	res.CatalogPath = path
	return res, nil
}
