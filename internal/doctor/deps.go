package doctor

import (
	"context"
	"io"

	"github.com/gianmarcozap/GasperAI/internal/catalog"
	"github.com/gianmarcozap/GasperAI/internal/state"
	"github.com/gianmarcozap/GasperAI/internal/workflow"
)

const (
	hostAntigravity = workflow.HostAntigravity
	hostCodex       = workflow.HostCodex
	hostClaude      = catalog.HostClaude

	minAntigravityVersion = catalog.MinAntigravityVersion
	minCodexVersion       = catalog.MinCodexVersion
	minClaudeVersion      = catalog.MinClaudeVersion
)

var (
	antigravityRequiredFlags = catalog.AntigravityRequiredFlags
	codexRequiredExecFlags   = catalog.CodexRequiredExecFlags
	claudeRequiredFlags      = catalog.ClaudeRequiredFlags
)

type (
	semver             = catalog.SemVer
	profile            = workflow.Profile
	roleResult         = workflow.RoleResult
	workspaceSetupSpec = workflow.WorkspaceSetupSpec
	taskDiagnosis      = workflow.TaskDiagnosis
)

func parseSemver(s string) (semver, bool) {
	return catalog.ParseSemVer(s)
}

func extractSemver(s string) (semver, bool) {
	return catalog.ExtractSemVer(s)
}

func semverAtLeast(version, minimum string) (semver, bool) {
	return catalog.SemVerAtLeast(version, minimum)
}

func missingCapabilityFlags(helpText string, required []string) []string {
	return catalog.MissingCapabilityFlags(helpText, required)
}

func canonicalLocation(path string) (string, error) {
	return state.CanonicalLocation(path)
}

func requireUnredirected(path string) error {
	return state.RequireUnredirected(path)
}

func encodeJSON(w io.Writer, value any) error {
	return workflow.EncodeJSON(w, value)
}

func loadProfile(root, selected string) (string, profile, error) {
	return workflow.LoadProfile(root, selected)
}

func sortedRoleNames(roles map[string]workflow.Role) []string {
	return workflow.SortedRoleNames(roles)
}

func workspaceSetupFor(args []string) (workspaceSetupSpec, error) {
	return workflow.WorkspaceSetupFor(args)
}

func workspaceSetupForbidden(spec workspaceSetupSpec) []string {
	return workflow.WorkspaceSetupForbidden(spec)
}

func workspaceSetupGuidanceFile(spec workspaceSetupSpec) string {
	return workflow.WorkspaceSetupGuidanceFile(spec)
}

func workspaceSetupSkillRootDir(spec workspaceSetupSpec) string {
	return workflow.WorkspaceSetupSkillRootDir(spec)
}

func workspaceSetupBlock(spec workspaceSetupSpec) string {
	return workflow.WorkspaceSetupBlock(spec)
}

func workspaceSetupMarker(spec workspaceSetupSpec) string {
	return workflow.WorkspaceSetupMarker(spec)
}

func withWorkspaceSetupBlock(spec workspaceSetupSpec, block string) workspaceSetupSpec {
	return workflow.WithWorkspaceSetupBlock(spec, block)
}

func applyProfileDirectivesBlock(block, marker string, p profile) string {
	return workflow.ApplyProfileDirectivesBlock(block, marker, p)
}

func locateClaudeBinary() (string, error) {
	return workflow.LocateClaudeBinary()
}

func validLiveModelID(model string) bool {
	return workflow.LiveModelID(model)
}

func planAgentsGuidanceSync(path string, spec workspaceSetupSpec) (string, bool, error) {
	return workflow.PlanAgentsGuidanceSync(path, spec)
}

func planProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath string) (bool, error) {
	return workflow.PlanProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath)
}

func validTaskID(id string) bool {
	return workflow.ValidTaskID(id)
}

func diagnoseTask(root, id string) (taskDiagnosis, error) {
	return workflow.DiagnoseTask(root, id)
}

// Public API for tui and cli packages.

func RunCLI(root string, args []string, out io.Writer) (int, error) {
	return runDoctorCLI(root, args, out)
}

func DiscoverAntigravityModels(root string, fallback []string) []string {
	return discoverAntigravityModels(root, fallback)
}

func defaultRunDoctorLiveProbe(ctx context.Context, root, host, executable, model, effort string) (roleResult, error) {
	return workflow.RunHostPrompt(ctx, root, host, executable, model, effort, "Reply with just the word OK")
}
