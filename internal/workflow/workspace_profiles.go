package workflow

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type workspaceTaskSummary struct {
	ID          string          `json:"id"`
	Objective   string          `json:"objective,omitempty"`
	NextStep    string          `json:"next_step,omitempty"`
	ProfileName string          `json:"profile_name,omitempty"`
	Host        string          `json:"host,omitempty"`
	Roles       map[string]role `json:"roles,omitempty"`
	Legacy      bool            `json:"legacy,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at,omitzero"`
	Err         string          `json:"error,omitempty"`
}

func setupConfigPreview(host string) (configuration, error) {
	var raw string
	switch host {
	case hostAntigravity:
		raw = antigravitySetupConfig
	case hostCodex:
		raw = codexSetupConfig
	case hostClaude:
		raw = claudeSetupConfig
	default:
		return configuration{}, fmt.Errorf("unsupported host %q", host)
	}
	var cfg configuration
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return configuration{}, err
	}
	return cfg, nil
}

func readWorkspaceConfig(root string) (configuration, error) {
	workspace, err := canonicalLocation(root)
	if err != nil {
		return configuration{}, err
	}
	path := filepath.Join(workspace, "gasperai.json")
	if err := requireUnredirected(path); err != nil {
		return configuration{}, err
	}
	var cfg configuration
	if err := readJSON(path, &cfg); err != nil {
		return configuration{}, err
	}
	return cfg, nil
}

func loadWorkspaceProfiles(root string) (configuration, []string, error) {
	defaultName, merged, _, valid, _, err := loadMergedProfiles(root)
	if err != nil {
		return configuration{}, nil, err
	}
	return configuration{
		DefaultProfile: defaultName,
		Profiles:       merged,
	}, valid, nil
}

func loadMergedProfiles(root string) (string, map[string]profile, map[string]string, []string, string, error) {
	wsCfg, wsErr := readWorkspaceConfig(root)
	if wsErr != nil && !errors.Is(wsErr, os.ErrNotExist) {
		return "", nil, nil, nil, "", wsErr
	}
	globalCat, catalogPath, globalErr := readGlobalProfiles(root)
	if wsErr != nil && globalErr != nil {
		return "", nil, nil, nil, "", wsErr
	}

	merged := make(map[string]profile)
	sources := make(map[string]string)

	if globalErr == nil {
		for name, p := range globalCat.Profiles {
			if name == "-" {
				continue
			}
			if validateProfile(name, p) == nil {
				merged[name] = p
				sources[name] = "global"
			}
		}
	}
	if wsErr == nil {
		for name, p := range wsCfg.Profiles {
			if name == "-" {
				continue
			}
			if validateProfile(name, p) == nil {
				merged[name] = p
				if sources[name] == "global" {
					sources[name] = "workspace+global"
				} else {
					sources[name] = "workspace"
				}
			}
		}
	}

	defaultProfile := wsCfg.DefaultProfile
	if defaultProfile == "" {
		defaultProfile = globalCat.DefaultProfile
	}

	valid := sortedProfileNames(merged)
	if len(valid) == 0 {
		if wsErr != nil {
			return "", nil, nil, nil, catalogPath, wsErr
		}
		return defaultProfile, merged, sources, nil, catalogPath, errors.New("gasperai.json has no valid profiles")
	}
	return defaultProfile, merged, sources, valid, catalogPath, nil
}

func switchConfigDefaultProfile(root, profileName string) (configuration, error) {
	workspace, err := canonicalLocation(root)
	if err != nil {
		return configuration{}, err
	}
	configPath := filepath.Join(workspace, "gasperai.json")
	if err := requireUnredirected(configPath); err != nil {
		return configuration{}, err
	}
	exists, err := setupFileExists(configPath)
	if err != nil {
		return configuration{}, err
	}
	if !exists {
		return configuration{}, os.ErrNotExist
	}
	var cfg configuration
	if err := readJSON(configPath, &cfg); err != nil {
		return configuration{}, err
	}
	name, p, err := loadProfile(workspace, profileName)
	if err != nil {
		return configuration{}, err
	}
	cfg.DefaultProfile = name
	if err := writeJSON(workspace, "gasperai.json", cfg); err != nil {
		return configuration{}, err
	}
	_ = recordGlobalHostDefault(workspace, p.Host, name)
	return cfg, nil
}

func projectBriefExistsOnDisk(root string) bool {
	_, err := os.Lstat(filepath.Join(root, projectBriefName))
	return err == nil
}

func listWorkspaceTasks(root string) ([]workspaceTaskSummary, error) {
	workspace, err := canonicalLocation(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace: %w", err)
	}
	base := os.Getenv(stateDirEnv)
	if base == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("locate user config directory: %w", err)
		}
		base = filepath.Join(config, "GasperAI")
	}
	if !filepath.IsAbs(base) {
		return nil, fmt.Errorf("%s must be an absolute directory", stateDirEnv)
	}
	base, err = resolveOutsideWorkspace(workspace, base)
	if err != nil {
		return nil, fmt.Errorf("resolve state directory: %w", err)
	}

	key := sha256.Sum256([]byte(workspace))
	externalTasksDir := filepath.Join(base, "workspaces", fmt.Sprintf("%x", key), "tasks")
	if err := requireUnredirected(externalTasksDir); err != nil {
		return nil, err
	}
	if withinDirectory(workspace, externalTasksDir) || withinDirectory(externalTasksDir, workspace) {
		return nil, errStateInsideWorkspace
	}

	legacyTasksDir := filepath.Join(workspace, ".gasperai", "tasks")
	if err := requireUnredirected(legacyTasksDir); err != nil {
		return nil, err
	}

	candidateSet := make(map[string]struct{})
	for _, tasksRoot := range []string{externalTasksDir, legacyTasksDir} {
		ids, err := readTaskCandidateIDs(tasksRoot)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			candidateSet[id] = struct{}{}
		}
	}

	candidateIDs := make([]string, 0, len(candidateSet))
	for id := range candidateSet {
		candidateIDs = append(candidateIDs, id)
	}
	sort.Strings(candidateIDs)

	var tasks []workspaceTaskSummary
	for _, id := range candidateIDs {
		dir, err := taskDirectory(root, id)
		if err != nil {
			return nil, err
		}
		taskPath := filepath.Join(dir, "task.json")
		if err := requireUnredirected(taskPath); err != nil {
			return nil, err
		}
		summary := workspaceTaskSummary{
			ID:     id,
			Legacy: withinDirectory(workspace, dir),
		}
		info, err := os.Lstat(taskPath)
		if err != nil {
			summary.Err = err.Error()
			tasks = append(tasks, summary)
			continue
		}
		if !info.Mode().IsRegular() {
			summary.Err = fmt.Sprintf("task record is not a regular file: %s", taskPath)
			tasks = append(tasks, summary)
			continue
		}
		var rec taskRecord
		if err := readJSON(taskPath, &rec); err != nil {
			summary.Err = err.Error()
			tasks = append(tasks, summary)
			continue
		}
		if guide, err := readGuide(root, id); err == nil && guide != nil {
			rec.Objective = guide.Preparation.Objective
			rec.NextStep = guide.NextStep
		}
		summary.Objective = rec.Objective
		summary.NextStep = rec.NextStep
		summary.ProfileName = rec.ProfileName
		summary.Host = rec.Profile.Host
		summary.Roles = rec.Profile.Roles
		summary.UpdatedAt = info.ModTime()
		tasks = append(tasks, summary)
	}

	sort.Slice(tasks, func(i, j int) bool {
		if !tasks[i].UpdatedAt.Equal(tasks[j].UpdatedAt) {
			return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
		}
		return tasks[i].ID < tasks[j].ID
	})
	return tasks, nil
}

func readTaskCandidateIDs(tasksRoot string) ([]string, error) {
	info, err := os.Lstat(tasksRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("task state path is not a directory: %s", tasksRoot)
	}
	entries, err := os.ReadDir(tasksRoot)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		name := entry.Name()
		if !taskID.MatchString(name) || !filepath.IsLocal(name) {
			continue
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			ids = append(ids, name)
		}
	}
	return ids, nil
}

func sortedProfileNames(profiles map[string]profile) []string {
	preferred := map[string]int{
		"antigravity":          0,
		"antigravity-no-argon": 1,
		"antigravity-hydrogen": 2,
		"codex":                3,
		"claude":               4,
		"claude-sonnet":        5,
		"claude-opus":          6,
	}
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		pi, oki := preferred[names[i]]
		pj, okj := preferred[names[j]]
		switch {
		case oki && okj:
			return pi < pj
		case oki:
			return true
		case okj:
			return false
		default:
			return names[i] < names[j]
		}
	})
	return names
}

func sortedRoleNames(roles map[string]role) []string {
	preferred := map[string]int{
		"orchestrator": 0,
		"researcher":   1,
		"worker":       2,
		"reviewer":     3,
		"judge_a":      4,
		"judge_b":      5,
	}
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		pi, oki := preferred[names[i]]
		pj, okj := preferred[names[j]]
		switch {
		case oki && okj:
			return pi < pj
		case oki:
			return true
		case okj:
			return false
		default:
			return names[i] < names[j]
		}
	})
	return names
}

func formatRoleAssignment(name string, r role) string {
	if r.Effort != "" {
		return fmt.Sprintf("%-13s %s (effort: %s)", name+":", r.Model, r.Effort)
	}
	return fmt.Sprintf("%-13s %s", name+":", r.Model)
}
