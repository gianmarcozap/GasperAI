package workflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/catalog"
	"github.com/gianmarcozap/GasperAI/internal/memorin"
	"github.com/gianmarcozap/GasperAI/internal/state"
)

const stateDirEnv = state.StateDirEnv

var errStateInsideWorkspace = state.ErrStateInsideWorkspace

func taskDirectory(root, id string) (string, error) {
	return state.TaskDirectory(root, id)
}

func requireUnredirected(path string) error {
	return state.RequireUnredirected(path)
}

func canonicalLocation(path string) (string, error) {
	return state.CanonicalLocation(path)
}

func withinDirectory(parent, path string) bool {
	return state.WithinDirectory(parent, path)
}

func resolveOutsideWorkspace(workspace, path string) (string, error) {
	return state.ResolveOutsideWorkspace(workspace, path)
}

func requireSeparateWorkerState(workspace, statePath string) error {
	return state.RequireSeparateWorkerState(workspace, statePath)
}

func lockInputs(root string, names []string) (func(), error) {
	return state.LockInputs(root, names)
}

func checkCodexEffort(path, model, effort string) (string, error) {
	return catalog.CheckCodexEffort(path, model, effort)
}

const (
	minAntigravityVersion = catalog.MinAntigravityVersion
	minCodexVersion       = catalog.MinCodexVersion
	minClaudeVersion      = catalog.MinClaudeVersion
)

var (
	codexEffortOrder         = catalog.CodexEffortOrder
	antigravityRequiredFlags = catalog.AntigravityRequiredFlags
	codexRequiredExecFlags   = catalog.CodexRequiredExecFlags
	claudeRequiredFlags      = catalog.ClaudeRequiredFlags
)

func semverAtLeast(version, minimum string) (catalog.SemVer, bool) {
	return catalog.SemVerAtLeast(version, minimum)
}

func missingCapabilityFlags(helpText string, required []string) []string {
	return catalog.MissingCapabilityFlags(helpText, required)
}

func runDoctorCommand(ctx context.Context, dir, executable string, args ...string) (string, error) {
	return catalog.RunHostCommand(ctx, dir, executable, args...)
}

type (
	memorinNote       = memorin.Note
	memorinMatches    = memorin.Matches
	memorinCheckpoint = memorin.Checkpoint
)

var memorinTopic = memorin.TopicRegexp

func runMemorin(root, command string, args []string, out io.Writer) error {
	return memorin.Run(root, command, args, out)
}

func openMemorinStore(root string, create bool) (*sql.DB, error) {
	return memorin.OpenStore(root, create)
}

func handoffMemorinNote(root, topic string) (memorin.Note, error) {
	return memorin.HandoffNote(root, topic)
}

func latestMemorinCheckpoint(root, taskID string) (*memorinCheckpoint, error) {
	return memorin.LatestCheckpoint(root, taskID)
}

// Exported types and functions for sibling internal packages (doctor, tui, cli).

const (
	HostAntigravity            = hostAntigravity
	HostCodex                  = hostCodex
	HostClaude                 = hostClaude
	ProjectBriefName           = projectBriefName
	GasperaiProfileSkillMarker = gasperaiProfileSkillMarker
)

type (
	Profile                 = profile
	Role                    = role
	Configuration           = configuration
	TaskRecord              = taskRecord
	ProfileSummary          = profileSummary
	WorkspaceTaskSummary    = workspaceTaskSummary
	SyncResult              = syncResult
	RoleResult              = roleResult
	ProbeClient             = probeClient
	WorkspaceSetupSpec      = workspaceSetupSpec
	TaskDiagnosis           = taskDiagnosis
	TaskFinding             = taskFinding
	TaskWorkerDiag          = taskWorkerDiag
	TaskResearchDiag        = taskResearchDiag
	TaskChecksDiag          = taskChecksDiag
	TaskReviewsDiag         = taskReviewsDiag
	TaskReviewRejection     = taskReviewRejection
	TaskDeliveryDiag        = taskDeliveryDiag
	TaskDeliveryRequirement = taskDeliveryRequirement
)

func ValidTaskID(id string) bool {
	return validTaskID(id)
}

func DiagnoseTask(root, id string) (TaskDiagnosis, error) {
	return diagnoseTask(root, id)
}

func EncodeJSON(w io.Writer, value any) error {
	return encodeJSON(w, value)
}

func ReadJSON(path string, target any) error {
	return readJSON(path, target)
}

func WriteJSON(dir, name string, value any) error {
	return writeJSON(dir, name, value)
}

func SetupFileExists(path string) (bool, error) {
	return setupFileExists(path)
}

func ReadWorkspaceConfig(root string) (Configuration, error) {
	return readWorkspaceConfig(root)
}

func SetupConfigPreview(host string) (Configuration, error) {
	return setupConfigPreview(host)
}

func LoadProfile(root, selected string) (string, Profile, error) {
	return loadProfile(root, selected)
}

func LoadWorkspaceProfiles(root string) (Configuration, []string, error) {
	return loadWorkspaceProfiles(root)
}

func SwitchConfigDefaultProfile(root, profileName string) (Configuration, error) {
	return switchConfigDefaultProfile(root, profileName)
}

func UpdateProfileOrchestratorPolicy(root, profileName, policy string) (string, string, error) {
	return updateProfileOrchestratorPolicy(root, profileName, policy)
}

func UpdateProfileControlledEngineering(root, profileName, value string) (bool, string, error) {
	return updateProfileControlledEngineering(root, profileName, value)
}

func SaveGlobalProfile(root, profileName string, p Profile) (string, error) {
	return saveGlobalProfile(root, profileName, p)
}

func ListWorkspaceTasks(root string) ([]WorkspaceTaskSummary, error) {
	return listWorkspaceTasks(root)
}

func SwitchTaskProfile(root, dir, selected string, out io.Writer) error {
	return switchTaskProfile(root, dir, selected, out)
}

func SortedProfileNames(profiles map[string]Profile) []string {
	return sortedProfileNames(profiles)
}

func SortedRoleNames(roles map[string]Role) []string {
	return sortedRoleNames(roles)
}

func FormatRoleAssignment(name string, r Role) string {
	return formatRoleAssignment(name, r)
}

func ProjectBriefExistsOnDisk(root string) bool {
	return projectBriefExistsOnDisk(root)
}

func SyncWorkspace(root string) (SyncResult, error) {
	return syncWorkspace(root)
}

func RunSyncCLI(root string, out io.Writer) error {
	return runSyncCLI(root, out)
}

func RunProfileCLI(root string, args []string, out io.Writer) error {
	return runProfileCLI(root, args, out)
}

func RunTasksCLI(root string, out io.Writer) error {
	return runTasksCLI(root, out)
}

func RunWorkspaceSetup(root string, args []string, out io.Writer) error {
	return runWorkspaceSetup(root, args, out)
}

func WorkspaceSetupFor(args []string) (WorkspaceSetupSpec, error) {
	return workspaceSetupFor(args)
}

func WorkspaceSetupForbidden(spec WorkspaceSetupSpec) []string {
	return spec.forbidden
}

func WorkspaceSetupGuidanceFile(spec WorkspaceSetupSpec) string {
	if spec.guidanceFile == "" {
		return "AGENTS.md"
	}
	return spec.guidanceFile
}

func WorkspaceSetupSkillRootDir(spec WorkspaceSetupSpec) string {
	if spec.skillRootDir == "" {
		return ".agents"
	}
	return spec.skillRootDir
}

func WorkspaceSetupBlock(spec WorkspaceSetupSpec) string {
	return spec.block
}

func WorkspaceSetupMarker(spec WorkspaceSetupSpec) string {
	return spec.marker
}

func WithWorkspaceSetupBlock(spec WorkspaceSetupSpec, block string) WorkspaceSetupSpec {
	spec.block = block
	return spec
}

func ApplyProfileDirectivesBlock(block, marker string, p Profile) string {
	return applyProfileDirectivesBlock(block, marker, p)
}

func LiveModelID(model string) bool {
	return liveModelID.MatchString(model)
}

func SupportedHost(host string) bool {
	return supportedHost(host)
}

func PlanAgentsGuidanceSync(path string, spec WorkspaceSetupSpec) (string, bool, error) {
	return planAgentsGuidanceSync(path, spec)
}

func PlanProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath string) (bool, error) {
	return planProfileSkillSync(agentsDir, skillsDir, skillDir, skillPath)
}

func WriteAtomicTextFile(path, content string, perm os.FileMode) error {
	return writeAtomicTextFile(path, content, perm)
}

func InitProject(root, mode string, out io.Writer) error {
	return initProject(root, mode, out)
}

func RunAntigravityPrompt(ctx context.Context, dir, executable, model, effort, prompt string) (RoleResult, error) {
	proc := antigravityProcess{
		executable:  executable,
		dir:         dir,
		idleTimeout: 30 * time.Second,
	}
	return proc.runPrompt(ctx, buildAntigravityCommand(model, effort, ""), prompt)
}

var taskID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Run executes all non-TUI, non-Doctor workflow CLI commands.
func Run(root string, args []string, stdout, stderr io.Writer) int {
	return RunWithProbe(root, args, stdout, stderr, ProbeClient{})
}

// RunWithProbe executes workflow commands with a custom probe client.
func RunWithProbe(root string, args []string, stdout, stderr io.Writer, client ProbeClient) int {
	return runWithProbe(root, args, stdout, stderr, client)
}

func run(root string, args []string, stdout, stderr io.Writer) int {
	return runWithProbe(root, args, stdout, stderr, probeClient{})
}

func runWithProbe(root string, args []string, stdout, stderr io.Writer, client probeClient) int {
	if len(args) > 0 && (args[0] == "memorin" || args[0] == "memory") {
		if err := runMemorin(root, args[0], args[1:], stdout); err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "setup" {
		if err := runWorkspaceSetup(root, args[1:], stdout); err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "sync" {
		if len(args) != 1 {
			fmt.Fprintln(stderr, "Usage: gasperai sync")
			return 2
		}
		if err := runSyncCLI(root, stdout); err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "profile" {
		if err := runProfileCLI(root, args[1:], stdout); err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "tasks" {
		if len(args) != 1 {
			fmt.Fprintln(stderr, "Usage: gasperai tasks")
			return 2
		}
		if err := runTasksCLI(root, stdout); err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "init" {
		if len(args) != 2 || (args[1] != "new" && args[1] != "legacy") {
			fmt.Fprintln(stderr, "Usage: gasperai init new|legacy")
			return 2
		}
		if err := initProject(root, args[1], stdout); err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
		return 0
	}
	if len(args) < 2 || !taskID.MatchString(args[1]) || !filepath.IsLocal(args[1]) {
		fmt.Fprintln(stderr, "Usage: gasperai <command> <id> ...")
		return 2
	}

	var dir string
	var err error
	if args[0] == "start" {
		dir, err = taskDirectory(root, args[1])
	} else {
		root, dir, err = findTaskDirectory(root, args[1])
	}
	if err != nil {
		fmt.Fprintln(stderr, "gasperai:", err)
		return 1
	}
	var code int
	taskRoot := root
	if args[0] != "start" && args[0] != "finish" {
		var record taskRecord
		err = readJSON(filepath.Join(dir, "task.json"), &record)
		if err == nil {
			taskRoot, err = taskCheckout(root, record)
		} else if errors.Is(err, os.ErrNotExist) {
			err = nil // Offline handoff preview also supports a portable change guide.
		}
		if err != nil {
			fmt.Fprintln(stderr, "gasperai:", err)
			return 1
		}
	}
	switch args[0] {
	case "start":
		useWorktree := false
		startArgs := args
		if len(args) == 6 && args[5] == "--worktree" {
			useWorktree = true
			startArgs = args[:5]
		}
		if len(startArgs) != 5 || strings.TrimSpace(startArgs[3]) == "" || strings.TrimSpace(startArgs[4]) == "" {
			err = errors.New("start requires ID, PROFILE, OBJECTIVE and NEXT_STEP [--worktree]")
			break
		}
		var wt *struct {
			Path, Branch string
			Node         bool
		}
		var info, startErr = startTask(root, dir, startArgs, useWorktree)
		err = startErr
		if err == nil && info != nil {
			wt = &struct {
				Path, Branch string
				Node         bool
			}{Path: info.Path, Branch: info.Branch, Node: info.NodeProject}
		}
		if err == nil {
			if wt != nil {
				fmt.Fprintf(stdout, "Started %s in worktree %s (branch %s).\n", args[1], wt.Path, wt.Branch)
				if wt.Node {
					fmt.Fprintln(stdout, "Note: package.json detected; node_modules is not copied into the worktree.")
				}
			} else {
				fmt.Fprintf(stdout, "Started %s.\n", args[1])
			}
		}
	case "finish":
		err = finishTask(root, dir, args[2:], stdout)
	case "pr":
		err = runPRCLI(root, dir, args[2:], stdout)
	case "switch-profile":
		if len(args) != 3 || strings.TrimSpace(args[2]) == "" {
			err = errors.New("switch-profile requires ID and PROFILE")
			break
		}
		err = switchTaskProfile(root, dir, args[2], stdout)
	case "checkpoint":
		if len(args) != 3 || strings.TrimSpace(args[2]) == "" {
			err = errors.New("checkpoint requires ID and NEXT_STEP")
			break
		}
		err = checkpointTask(taskRoot, dir, args[2])
		if err == nil {
			fmt.Fprintf(stdout, "Checkpoint saved for %s.\n", args[1])
		}
	case "resume":
		if len(args) != 2 {
			err = errors.New("resume requires ID")
			break
		}
		err = resumeTask(taskRoot, dir, stdout)
	case "check", "check-locked":
		code, err = runCheckMode(taskRoot, dir, args[2:], stdout, stderr, args[0] == "check-locked")
	case "simulate":
		err = runSimulation(taskRoot, dir, args[2:], stdout)
	case "probe":
		err = runProbe(taskRoot, dir, args[2:], stdout, client)
	case "prepare":
		err = runPrepare(taskRoot, dir, args[2:], stdout)
	case "handoff":
		err = runHandoff(taskRoot, dir, args[2:], stdout)
	case "route":
		err = runRoute(root, taskRoot, dir, args[2:], stdout)
	case "lens":
		err = runLens(taskRoot, dir, args[2:], stdout)
	case "research":
		err = runResearch(taskRoot, dir, args[2:], stdout)
	case "tdd":
		err = runTDD(taskRoot, dir, args[2:], stdout)
	case "review":
		err = runLocalReview(taskRoot, dir, args[2:], stdout)
	case "verify":
		code, err = runVerify(taskRoot, dir, args[2:], stdout, stderr)
	case "worker-preflight":
		err = runWorkerPreflight(taskRoot, dir, args[2:], stdout)
	case "worker":
		err = runLiveWorker(taskRoot, dir, args[2:], stdout)
	default:
		err = fmt.Errorf("unknown command %q", args[0])
	}
	if err != nil {
		fmt.Fprintln(stderr, "gasperai:", err)
		return 1
	}
	return code
}
