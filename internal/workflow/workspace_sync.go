package workflow

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/version"
)

const gasperaiProfileSkillMarker = "<!-- gasperai:skill/profile/v1 -->"

const gasperaiProfileSkillContent = `---
name: gasperai-profile
description: Show the active GasperAI profile, list all selectable workspace and global profiles, and switch profiles interactively.
---
` + gasperaiProfileSkillMarker + `
# GasperAI Profile & Global Catalog

When the user invokes ` + "`/gasperai-profile`" + `, follow this interactive flow immediately:

1. Run ` + "`gasperai profile list`" + ` (it automatically detects the active host CLI — Antigravity, Codex, or Claude — and returns the profiles belonging to that host; pass ` + "`--all`" + ` if the user wants to see all hosts).
2. Show the user clearly:
   - The **detected host** and **currently active profile** (` + "`default_profile`" + `) for that host.
   - A concise Markdown table of **all selectable profiles** for that host (` + "`name`" + `, ` + "`source`" + `, ` + "`orchestrator`" + `, ` + "`worker`" + `, ` + "`researcher`" + `, ` + "`reviewer`" + `).
3. If the user already requested a profile name, switch right away; otherwise ask which profile they want to activate.
4. To switch:
   - Active profile (remembered per host in the global catalog): ` + "`gasperai profile use <PROFILE>`" + ` (and run ` + "`gasperai sync`" + ` if needed)
   - Global default across all repos: ` + "`gasperai profile use <PROFILE> --global`" + `
   - Existing task (same host): ` + "`gasperai switch-profile <ID> <PROFILE>`" + `

## Global Profile Catalog Commands

- Save a workspace profile to the global catalog: ` + "`gasperai profile save <PROFILE>`" + `
- Import profiles from a ` + "`gasperai.json`" + ` or GasperHub ` + "`profiles.json`" + `: ` + "`gasperai profile import [FILE] [--force]`" + `
- Delete a profile from the global catalog: ` + "`gasperai profile delete <PROFILE>`" + `
- List recent workspace tasks: ` + "`gasperai tasks`" + `
- Resync host guidance and this skill: ` + "`gasperai sync`" + `

Note: Switching ` + "`default_profile`" + ` updates subordinate role models immediately for subsequent commands and new tasks, while the host CLI controls the active interactive session model.
`

type syncResult struct {
	Host           string   `json:"host"`
	DefaultProfile string   `json:"default_profile"`
	Updated        []string `json:"updated"`
	Unchanged      []string `json:"unchanged"`
}

func runSyncCLI(root string, out io.Writer) error {
	result, err := syncWorkspace(root)
	if err != nil {
		return err
	}
	return encodeJSON(out, result)
}

func syncWorkspace(root string) (syncResult, error) {
	workspace, err := canonicalLocation(root)
	if err != nil {
		return syncResult{}, err
	}
	if err := requireUnredirected(filepath.Join(workspace, "gasperai.json")); err != nil {
		return syncResult{}, err
	}
	defaultProfile, p, err := loadProfile(workspace, "-")
	if err != nil {
		return syncResult{}, err
	}
	spec, err := workspaceSetupFor([]string{"--host", p.Host, "--scope", "workspace"})
	if err != nil {
		return syncResult{}, err
	}
	spec.block = applyProfileDirectivesBlock(spec.block, spec.marker, p)
	for _, name := range spec.forbidden {
		if _, err := os.Lstat(filepath.Join(workspace, name)); err == nil {
			return syncResult{}, fmt.Errorf("sync preserves existing %s; reconcile workspace guidance first", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return syncResult{}, err
		}
	}

	guidanceName := spec.guidanceFile
	if guidanceName == "" {
		guidanceName = "AGENTS.md"
	}
	skillRootName := spec.skillRootDir
	if skillRootName == "" {
		skillRootName = ".agents"
	}

	guidancePath := filepath.Join(workspace, guidanceName)
	nextGuide, guideChanged, err := planAgentsGuidanceSync(guidancePath, spec)
	if err != nil {
		return syncResult{}, err
	}

	agentsDir := filepath.Join(workspace, skillRootName)
	skillsDir := filepath.Join(agentsDir, "skills")
	skillDir := filepath.Join(skillsDir, "gasperai-profile")
	skillPath := filepath.Join(skillDir, "SKILL.md")
	skillChanged, err := planProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath)
	if err != nil {
		return syncResult{}, err
	}

	result := syncResult{
		Host:           p.Host,
		DefaultProfile: defaultProfile,
		Updated:        []string{},
		Unchanged:      []string{},
	}

	if guideChanged {
		if err := writeAtomicTextFile(guidancePath, nextGuide, 0o644); err != nil {
			return syncResult{}, err
		}
		result.Updated = append(result.Updated, guidanceName)
	} else {
		result.Unchanged = append(result.Unchanged, guidanceName)
	}

	skillRelPath := skillRootName + "/skills/gasperai-profile/SKILL.md"
	if skillChanged {
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			return syncResult{}, err
		}
		if err := writeAtomicTextFile(skillPath, gasperaiProfileSkillContent, 0o644); err != nil {
			return syncResult{}, err
		}
		result.Updated = append(result.Updated, skillRelPath)
	} else {
		result.Unchanged = append(result.Unchanged, skillRelPath)
	}

	if cfg, err := readWorkspaceConfig(workspace); err == nil && cfg.GasperAIVersion != version.Version {
		cfg.GasperAIVersion = version.Version
		_ = writeJSON(workspace, "gasperai.json", cfg)
	}

	return result, nil
}

// WorkspaceVersionStatus inspects whether an initialized workspace is behind the installed GasperAI binary.
func WorkspaceVersionStatus(root string) (currentVer string, targetVer string, needsUpdate bool) {
	targetVer = version.Version
	workspace, err := canonicalLocation(root)
	if err != nil {
		return "", targetVer, false
	}
	cfg, err := readWorkspaceConfig(workspace)
	if err != nil {
		return "", targetVer, false
	}
	_, p, err := loadProfile(workspace, "-")
	if err != nil {
		return "", targetVer, false
	}
	currentVer = strings.TrimSpace(cfg.GasperAIVersion)
	if currentVer != targetVer {
		return currentVer, targetVer, true
	}
	spec, err := workspaceSetupFor([]string{"--host", p.Host, "--scope", "workspace"})
	if err != nil {
		return currentVer, targetVer, false
	}
	spec.block = applyProfileDirectivesBlock(spec.block, spec.marker, p)
	guidanceName := spec.guidanceFile
	if guidanceName == "" {
		guidanceName = "AGENTS.md"
	}
	skillRootName := spec.skillRootDir
	if skillRootName == "" {
		skillRootName = ".agents"
	}
	if _, guideChanged, err := planAgentsGuidanceSync(filepath.Join(workspace, guidanceName), spec); err == nil && guideChanged {
		return currentVer, targetVer, true
	}
	agentsDir := filepath.Join(workspace, skillRootName)
	skillsDir := filepath.Join(agentsDir, "skills")
	skillDir := filepath.Join(skillsDir, "gasperai-profile")
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if skillChanged, err := planProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath); err == nil && skillChanged {
		return currentVer, targetVer, true
	}
	return currentVer, targetVer, false
}

func applyProfileDirectivesBlock(block, marker string, p profile) string {
	var rules strings.Builder
	nextRule := 4

	if policy, err := normalizeOrchestratorPolicy(p.OrchestratorPolicy); err == nil && policy == orchestratorPolicyDelegateOnly {
		hostFlag := "--live"
		switch p.Host {
		case hostAntigravity:
			hostFlag = "--use-antigravity"
		case hostCodex:
			hostFlag = "--use-codex"
		case hostClaude:
			hostFlag = "--use-claude"
		}
		fmt.Fprintf(&rules, "%d. **Orchestrator Policy (`delegate_only`):** In this active profile, the orchestrator MUST NOT edit source or test files directly. Plan the change, prepare `gasper/changes/<id>.md` (`start`, `prepare`, `route`, `lens`, `research`), dispatch `gasperai worker <id> %s --check \"<source>\"` to write code, and then run verification, review, and delivery.\n", nextRule, hostFlag)
		nextRule++
	}

	if p.ControlledEngineering {
		fmt.Fprintf(&rules, "%d. **Controlled Engineering & Less Braking (`controlled_engineering`):** Match existing codebase patterns and conventions before introducing anything new. Justify any new state, flag, lock, abstraction, or schema; keep edits to the smallest root-cause fix without speculative refactors. Complete all authorized, runnable steps (planning, implementation, checks, verification, review, and delivery) end-to-end without stopping prematurely for unnecessary confirmation. Always reply in the user's language while keeping code, identifiers, comments, and tests in English unless explicitly requested otherwise.\n", nextRule)
	}

	if rules.Len() == 0 {
		return block
	}
	closeMarker := "<!-- /" + marker + " -->"
	idx := strings.LastIndex(block, closeMarker)
	if idx < 0 {
		return block + "\n" + rules.String()
	}
	return block[:idx] + rules.String() + block[idx:]
}

func planAgentsGuidanceSync(guidancePath string, spec workspaceSetupSpec) (string, bool, error) {
	if err := requireUnredirected(guidancePath); err != nil {
		return "", false, err
	}
	exists, err := setupFileExists(guidancePath)
	if err != nil {
		return "", false, err
	}
	if !exists {
		return spec.block, true, nil
	}
	raw, err := os.ReadFile(guidancePath)
	if err != nil {
		return "", false, err
	}
	content := string(raw)
	if strings.Contains(content, "<!-- gentle-ai:") {
		return "", false, errors.New("sync preserves Gentle AI guidance; resolve workspace ownership first")
	}

	openMarker := "<!-- " + spec.marker + " -->"
	closeMarker := "<!-- /" + spec.marker + " -->"
	openCount := strings.Count(content, openMarker)
	closeCount := strings.Count(content, closeMarker)
	if openCount == 0 && closeCount == 0 {
		return content + "\n\n" + spec.block, true, nil
	}
	if openCount != 1 || closeCount != 1 {
		return "", false, errors.New("sync preserves an edited or ambiguous GasperAI block; review it manually")
	}
	openIdx := strings.Index(content, openMarker)
	closeIdx := strings.Index(content, closeMarker)
	if openIdx >= closeIdx {
		return "", false, errors.New("sync preserves an edited or ambiguous GasperAI block; review it manually")
	}
	endIdx := closeIdx + len(closeMarker)
	if strings.HasPrefix(content[endIdx:], "\r\n") {
		endIdx += 2
	} else if strings.HasPrefix(content[endIdx:], "\n") {
		endIdx++
	}
	next := content[:openIdx] + spec.block + content[endIdx:]
	return next, next != content, nil
}

func planProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath string) (bool, error) {
	for _, dir := range []string{agentsDir, skillsDir, skillDir} {
		if err := requireUnredirected(dir); err != nil {
			return false, err
		}
		info, err := os.Lstat(dir)
		if err == nil {
			if !info.IsDir() {
				return false, fmt.Errorf("sync requires a directory: %s", dir)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	if err := requireUnredirected(skillPath); err != nil {
		return false, err
	}
	exists, err := setupFileExists(skillPath)
	if err != nil {
		return false, err
	}
	if !exists {
		return true, nil
	}
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return false, err
	}
	if !strings.Contains(string(raw), gasperaiProfileSkillMarker) {
		return false, errors.New("sync preserves custom .agents/skills/gasperai-profile/SKILL.md without GasperAI marker")
	}
	return string(raw) != gasperaiProfileSkillContent, nil
}

func writeAtomicTextFile(path, content string, perm os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".sync-*")
	if err != nil {
		return err
	}
	tmpName := file.Name()
	defer os.Remove(tmpName)
	_, writeErr := io.WriteString(file, content)
	chmodErr := file.Chmod(perm)
	closeErr := file.Close()
	if err := errors.Join(writeErr, chmodErr, closeErr); err != nil {
		return err
	}
	return renameWithRetry(tmpName, path)
}
