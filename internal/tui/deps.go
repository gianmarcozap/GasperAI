package tui

import (
	"database/sql"
	"io"
	"os"

	"github.com/gianmarcozap/GasperAI/internal/doctor"
	"github.com/gianmarcozap/GasperAI/internal/memorin"
	"github.com/gianmarcozap/GasperAI/internal/state"
	"github.com/gianmarcozap/GasperAI/internal/workflow"
)

const (
	stateDirEnv                = state.StateDirEnv
	hostAntigravity            = workflow.HostAntigravity
	hostCodex                  = workflow.HostCodex
	hostClaude                 = workflow.HostClaude
	projectBriefName           = workflow.ProjectBriefName
	gasperaiProfileSkillMarker = workflow.GasperaiProfileSkillMarker
)

type (
	profile              = workflow.Profile
	role                 = workflow.Role
	configuration        = workflow.Configuration
	taskRecord           = workflow.TaskRecord
	workspaceTaskSummary = workflow.WorkspaceTaskSummary
	syncResult           = workflow.SyncResult
)

func taskDirectory(root, id string) (string, error) {
	return state.TaskDirectory(root, id)
}

func requireUnredirected(path string) error {
	return state.RequireUnredirected(path)
}

func canonicalLocation(path string) (string, error) {
	return state.CanonicalLocation(path)
}

func openMemorinStore(root string, create bool) (*sql.DB, error) {
	return memorin.OpenStore(root, create)
}

func setupConfigPreview(host string) (configuration, error) {
	return workflow.SetupConfigPreview(host)
}

func readWorkspaceConfig(root string) (configuration, error) {
	return workflow.ReadWorkspaceConfig(root)
}

func loadWorkspaceProfiles(root string) (configuration, []string, error) {
	return workflow.LoadWorkspaceProfiles(root)
}

func switchConfigDefaultProfile(root, profileName string) (configuration, error) {
	return workflow.SwitchConfigDefaultProfile(root, profileName)
}

func updateProfileOrchestratorPolicy(root, profileName, policy string) (string, string, error) {
	return workflow.UpdateProfileOrchestratorPolicy(root, profileName, policy)
}

func updateProfileControlledEngineering(root, profileName, value string) (bool, string, error) {
	return workflow.UpdateProfileControlledEngineering(root, profileName, value)
}

func saveGlobalProfile(root, profileName string, p profile) (string, error) {
	return workflow.SaveGlobalProfile(root, profileName, p)
}

func runDoctorJSON(root string, probe bool, out io.Writer) (int, error) {
	args := []string{}
	if probe {
		args = append(args, "--probe")
	}
	return doctor.RunCLI(root, args, out)
}

func listWorkspaceTasks(root string) ([]workspaceTaskSummary, error) {
	return workflow.ListWorkspaceTasks(root)
}

func switchTaskProfile(root, dir, selected string, out io.Writer) error {
	return workflow.SwitchTaskProfile(root, dir, selected, out)
}

func sortedProfileNames(profiles map[string]profile) []string {
	return workflow.SortedProfileNames(profiles)
}

func sortedRoleNames(roles map[string]role) []string {
	return workflow.SortedRoleNames(roles)
}

func formatRoleAssignment(name string, r role) string {
	return workflow.FormatRoleAssignment(name, r)
}

func projectBriefExistsOnDisk(root string) bool {
	return workflow.ProjectBriefExistsOnDisk(root)
}

func syncWorkspace(root string) (syncResult, error) {
	return workflow.SyncWorkspace(root)
}

func workspaceVersionStatus(root string) (string, string, bool) {
	return workflow.WorkspaceVersionStatus(root)
}

func runWorkspaceSetup(root string, args []string, out io.Writer) error {
	return workflow.RunWorkspaceSetup(root, args, out)
}

func setupFileExists(path string) (bool, error) {
	return workflow.SetupFileExists(path)
}

func readJSON(path string, target any) error {
	return workflow.ReadJSON(path, target)
}

func writeJSON(dir, name string, value any) error {
	return workflow.WriteJSON(dir, name, value)
}

func writeAtomicTextFile(path, content string, perm os.FileMode) error {
	return workflow.WriteAtomicTextFile(path, content, perm)
}

func initProject(root, mode string, out io.Writer) error {
	return workflow.InitProject(root, mode, out)
}

func loadProfile(root, selected string) (string, profile, error) {
	return workflow.LoadProfile(root, selected)
}

func validLiveModelID(model string) bool {
	return workflow.LiveModelID(model)
}

func supportedHost(host string) bool {
	return workflow.SupportedHost(host)
}

var discoverAntigravityModels = doctor.DiscoverAntigravityModels

// Launch starts the interactive GasperAI Bubble Tea Control Center.
func Launch(root string, stdout, stderr io.Writer) error {
	return launchTUI(root, stdout, stderr)
}
