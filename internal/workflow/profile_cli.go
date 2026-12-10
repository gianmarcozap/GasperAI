package workflow

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

type profileSummary struct {
	Name                  string          `json:"name"`
	Host                  string          `json:"host"`
	OrchestratorPolicy    string          `json:"orchestrator_policy,omitempty"`
	ControlledEngineering bool            `json:"controlled_engineering,omitempty"`
	Source                string          `json:"source,omitempty"`
	Default               bool            `json:"default"`
	Roles                 map[string]role `json:"roles"`
}

func runProfileCLI(root string, args []string, out io.Writer) error {
	const profileUsage = "profile requires list [--host HOST] [--all], use PROFILE [--global], policy PROFILE balanced|delegate_only, controlled PROFILE on|off, save PROFILE, delete PROFILE, or import [FILE] [--force]"
	if len(args) == 0 {
		return errors.New(profileUsage)
	}
	switch args[0] {
	case "list":
		var hostFilter string
		showAll := false
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--all":
				showAll = true
			case "--host":
				if i+1 >= len(args) {
					return errors.New(profileUsage)
				}
				i++
				hostFilter = strings.ToLower(strings.TrimSpace(args[i]))
				if !supportedHost(hostFilter) {
					return fmt.Errorf("unsupported host %q (expected antigravity, codex, or claude)", args[i])
				}
			default:
				return errors.New(profileUsage)
			}
		}
		if showAll && hostFilter != "" {
			return errors.New("profile list cannot combine --all and --host")
		}
		fallbackDefault, merged, sources, names, catalogPath, err := loadMergedProfiles(root)
		if err != nil {
			return err
		}
		globalCat, _, _ := readGlobalProfiles(root)
		detectedHost := detectRuntimeHost()
		effectiveHost := hostFilter
		if !showAll && effectiveHost == "" {
			effectiveHost = detectedHost
		}

		// Filter to the active/requested host when profiles exist for it; if --host was explicit, always filter.
		filtered := make([]string, 0, len(names))
		if effectiveHost != "" {
			for _, name := range names {
				if merged[name].Host == effectiveHost {
					filtered = append(filtered, name)
				}
			}
		}
		activeHost := effectiveHost
		if hostFilter == "" && len(filtered) == 0 {
			filtered = names
			if !showAll {
				activeHost = ""
			}
		}

		activeDefault := resolveDefaultForHost(activeHost, fallbackDefault, globalCat.DefaultProfilesByHost, merged)
		profiles := make([]profileSummary, 0, len(filtered))
		for _, name := range filtered {
			p := merged[name]
			policy, _ := normalizeOrchestratorPolicy(p.OrchestratorPolicy)
			profiles = append(profiles, profileSummary{
				Name:                  name,
				Host:                  p.Host,
				OrchestratorPolicy:    policy,
				ControlledEngineering: p.ControlledEngineering,
				Source:                sources[name],
				Default:               name == activeDefault,
				Roles:                 p.Roles,
			})
		}
		return encodeJSON(out, struct {
			DetectedHost          string            `json:"detected_host,omitempty"`
			ActiveHost            string            `json:"active_host,omitempty"`
			DefaultProfile        string            `json:"default_profile"`
			DefaultProfilesByHost map[string]string `json:"default_profiles_by_host,omitempty"`
			CatalogPath           string            `json:"catalog_path,omitempty"`
			Profiles              []profileSummary  `json:"profiles"`
		}{
			DetectedHost:          detectedHost,
			ActiveHost:            activeHost,
			DefaultProfile:        activeDefault,
			DefaultProfilesByHost: globalCat.DefaultProfilesByHost,
			CatalogPath:           catalogPath,
			Profiles:              profiles,
		})
	case "use":
		if len(args) < 2 || len(args) > 3 || strings.TrimSpace(args[1]) == "" {
			return errors.New(profileUsage)
		}
		globalOnly := false
		if len(args) == 3 {
			if args[2] != "--global" {
				return errors.New(profileUsage)
			}
			globalOnly = true
		}
		targetName := strings.TrimSpace(args[1])
		if targetName == "-" {
			return errors.New("profile use requires an explicit profile name, not \"-\"")
		}
		if globalOnly {
			cat, catalogPath, err := switchGlobalDefaultProfile(root, targetName)
			if err != nil {
				return err
			}
			active := cat.Profiles[cat.DefaultProfile]
			return encodeJSON(out, struct {
				DefaultProfile string          `json:"default_profile"`
				Scope          string          `json:"scope"`
				CatalogPath    string          `json:"catalog_path,omitempty"`
				Host           string          `json:"host"`
				Roles          map[string]role `json:"roles"`
			}{
				DefaultProfile: cat.DefaultProfile,
				Scope:          "global",
				CatalogPath:    catalogPath,
				Host:           active.Host,
				Roles:          active.Roles,
			})
		}
		cfg, err := switchConfigDefaultProfile(root, targetName)
		if err != nil {
			return err
		}
		_, active, err := loadProfile(root, cfg.DefaultProfile)
		if err != nil {
			return err
		}
		return encodeJSON(out, struct {
			DefaultProfile string          `json:"default_profile"`
			Host           string          `json:"host"`
			Roles          map[string]role `json:"roles"`
		}{
			DefaultProfile: cfg.DefaultProfile,
			Host:           active.Host,
			Roles:          active.Roles,
		})
	case "policy":
		if len(args) != 3 || strings.TrimSpace(args[1]) == "" || strings.TrimSpace(args[2]) == "" {
			return errors.New(profileUsage)
		}
		policy, updatedScope, err := updateProfileOrchestratorPolicy(root, args[1], args[2])
		if err != nil {
			return err
		}
		return encodeJSON(out, struct {
			Profile            string `json:"profile"`
			OrchestratorPolicy string `json:"orchestrator_policy"`
			Scope              string `json:"scope"`
		}{
			Profile:            strings.TrimSpace(args[1]),
			OrchestratorPolicy: policy,
			Scope:              updatedScope,
		})
	case "controlled":
		if len(args) != 3 || strings.TrimSpace(args[1]) == "" || strings.TrimSpace(args[2]) == "" {
			return errors.New(profileUsage)
		}
		enabled, updatedScope, err := updateProfileControlledEngineering(root, args[1], args[2])
		if err != nil {
			return err
		}
		return encodeJSON(out, struct {
			Profile               string `json:"profile"`
			ControlledEngineering bool   `json:"controlled_engineering"`
			Scope                 string `json:"scope"`
		}{
			Profile:               strings.TrimSpace(args[1]),
			ControlledEngineering: enabled,
			Scope:                 updatedScope,
		})
	case "save":
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
			return errors.New(profileUsage)
		}
		targetName := strings.TrimSpace(args[1])
		if targetName == "-" {
			return errors.New("profile save requires an explicit profile name, not \"-\"")
		}
		wsCfg, err := readWorkspaceConfig(root)
		if err != nil {
			return err
		}
		p, ok := wsCfg.Profiles[targetName]
		if !ok {
			return fmt.Errorf("workspace profile %q not found in gasperai.json", targetName)
		}
		catalogPath, err := saveGlobalProfile(root, targetName, p)
		if err != nil {
			return err
		}
		return encodeJSON(out, struct {
			Saved       string          `json:"saved"`
			CatalogPath string          `json:"catalog_path"`
			Host        string          `json:"host"`
			Roles       map[string]role `json:"roles"`
		}{
			Saved:       targetName,
			CatalogPath: catalogPath,
			Host:        p.Host,
			Roles:       p.Roles,
		})
	case "delete":
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
			return errors.New(profileUsage)
		}
		targetName := strings.TrimSpace(args[1])
		catalogPath, err := deleteGlobalProfile(root, targetName)
		if err != nil {
			return err
		}
		return encodeJSON(out, struct {
			Deleted     string `json:"deleted"`
			CatalogPath string `json:"catalog_path"`
		}{
			Deleted:     targetName,
			CatalogPath: catalogPath,
		})
	case "import":
		var filePath string
		force := false
		for _, arg := range args[1:] {
			if arg == "--force" {
				force = true
			} else if strings.HasPrefix(arg, "-") {
				return errors.New(profileUsage)
			} else if filePath == "" {
				filePath = arg
			} else {
				return errors.New(profileUsage)
			}
		}
		res, err := importGlobalProfiles(root, filePath, force)
		if err != nil {
			return err
		}
		return encodeJSON(out, res)
	default:
		return errors.New(profileUsage)
	}
}

func runTasksCLI(root string, out io.Writer) error {
	workspace, err := canonicalLocation(root)
	if err != nil {
		return fmt.Errorf("resolve workspace: %w", err)
	}
	tasks, err := listWorkspaceTasks(root)
	if err != nil {
		return err
	}
	if tasks == nil {
		tasks = []workspaceTaskSummary{}
	}
	return encodeJSON(out, struct {
		Workspace string                 `json:"workspace"`
		Tasks     []workspaceTaskSummary `json:"tasks"`
	}{
		Workspace: workspace,
		Tasks:     tasks,
	})
}
