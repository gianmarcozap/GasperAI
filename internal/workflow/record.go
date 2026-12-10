package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type role struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

const (
	orchestratorPolicyBalanced     = "balanced"
	orchestratorPolicyDelegateOnly = "delegate_only"
)

type profile struct {
	Host                  string          `json:"host"`
	OrchestratorPolicy    string          `json:"orchestrator_policy,omitempty"`
	ControlledEngineering bool            `json:"controlled_engineering,omitempty"`
	Roles                 map[string]role `json:"roles"`
}

func normalizeOrchestratorPolicy(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "", orchestratorPolicyBalanced:
		return orchestratorPolicyBalanced, nil
	case orchestratorPolicyDelegateOnly:
		return orchestratorPolicyDelegateOnly, nil
	default:
		return "", fmt.Errorf("unsupported orchestrator_policy %q (expected balanced or delegate_only)", raw)
	}
}

type configuration struct {
	GasperAIVersion string             `json:"gasperai_version,omitempty"`
	DefaultProfile  string             `json:"default_profile"`
	Profiles        map[string]profile `json:"profiles"`
}

type taskRecord struct {
	ID             string  `json:"id"`
	Objective      string  `json:"objective"`
	NextStep       string  `json:"next_step"`
	ProfileName    string  `json:"profile_name"`
	Profile        profile `json:"profile"`
	WorktreePath   string  `json:"worktree_path,omitempty"`
	WorktreeBranch string  `json:"worktree_branch,omitempty"`
	BaseBranch     string  `json:"base_branch,omitempty"`
	PRURL          string  `json:"pr_url,omitempty"`
	MergedCommit   string  `json:"merged_commit,omitempty"`
}

func findTaskDirectory(root, id string) (string, string, error) {
	dir, err := taskDirectory(root, id)
	if err != nil {
		return root, "", err
	}
	if _, err := os.Stat(filepath.Join(dir, "task.json")); !errors.Is(err, os.ErrNotExist) {
		return root, dir, err
	}
	if !worktree.IsGitRepo(root) {
		return root, dir, nil
	}
	primary, linked, err := worktree.WorktreePaths(root)
	if err != nil {
		return root, dir, err
	}
	candidates := append([]string{primary}, linked...)
	for _, candidate := range candidates {
		if sameCheckout(candidate, root) {
			continue
		}
		candidateDir, err := taskDirectory(candidate, id)
		if err != nil {
			return root, "", err
		}
		var record taskRecord
		err = readJSON(filepath.Join(candidateDir, "task.json"), &record)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return root, "", err
		}
		if record.WorktreePath != "" && sameCheckout(record.WorktreePath, root) {
			return candidate, candidateDir, nil
		}
	}
	return root, dir, nil
}

func sameCheckout(a, b string) bool {
	left, leftErr := canonicalLocation(a)
	right, rightErr := canonicalLocation(b)
	if leftErr != nil || rightErr != nil {
		return false
	}
	relative, err := filepath.Rel(left, right)
	return err == nil && relative == "."
}

func taskCheckout(root string, task taskRecord) (string, error) {
	if task.WorktreePath == "" {
		return root, nil
	}
	expected, err := worktree.Path(root, task.ID)
	if err != nil {
		return "", err
	}
	if err := requireUnredirected(task.WorktreePath); err != nil {
		return "", err
	}
	if !sameCheckout(expected, task.WorktreePath) || !worktree.IsGitRepo(task.WorktreePath) {
		return "", fmt.Errorf("task %q worktree is unavailable at %s", task.ID, task.WorktreePath)
	}
	branch, err := worktree.CurrentBranch(task.WorktreePath)
	if err != nil || branch != task.WorktreeBranch {
		return "", fmt.Errorf("task %q requires its worktree branch %q at %s", task.ID, task.WorktreeBranch, task.WorktreePath)
	}
	return task.WorktreePath, nil
}

func startTask(root, dir string, args []string, useWorktree bool) (*worktree.Info, error) {
	name, p, err := loadProfile(root, args[2])
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	task := taskRecord{ID: args[1], Objective: args[3], NextStep: args[4], ProfileName: name, Profile: p}
	var wtInfo *worktree.Info
	if useWorktree {
		info, err := worktree.Create(root, args[1])
		if err != nil {
			_ = os.Remove(dir)
			return nil, err
		}
		task.WorktreePath = info.Path
		task.WorktreeBranch = info.Branch
		task.BaseBranch = info.BaseBranch
		wtInfo = &info
	}
	if err := writeJSON(dir, "task.json", task); err != nil {
		if wtInfo != nil {
			_, _ = worktree.Finish(root, args[1], wtInfo.Path, wtInfo.Branch, wtInfo.BaseBranch, "discard", "", nil)
		}
		_ = os.Remove(dir)
		return nil, err
	}
	return wtInfo, nil
}

func finishTask(root, dir string, args []string, out io.Writer) error {
	if len(args) != 1 || (args[0] != "--merge" && args[0] != "--discard") {
		return errors.New("finish requires --merge or --discard")
	}
	mode := strings.TrimPrefix(args[0], "--")
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	var candidate string
	var authorize func() error
	if mode == "merge" && task.WorktreePath != "" {
		checkout, err := taskCheckout(root, task)
		if err != nil {
			return err
		}
		candidate, err = worktree.CleanCommit(checkout)
		if err != nil {
			return err
		}
		base := deliveryBase(checkout, task)
		authorize = func() error { return authorizeDelivery(checkout, dir, task, base, candidate) }
	}
	res, err := worktree.Finish(root, task.ID, task.WorktreePath, task.WorktreeBranch, task.BaseBranch, mode, candidate, authorize)
	if err != nil {
		return err
	}
	task.WorktreePath = ""
	task.WorktreeBranch = ""
	task.BaseBranch = ""
	if res.Merged {
		task.MergedCommit = candidate
	}
	if err := writeJSON(dir, "task.json", task); err != nil {
		return err
	}
	return encodeJSON(out, res)
}

func switchTaskProfile(root, dir, profileName string, out io.Writer) error {
	if err := requireSeparateWorkerState(root, dir); err != nil {
		return err
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	name, p, err := loadProfile(root, profileName)
	if err != nil {
		return err
	}
	if p.Host != task.Profile.Host {
		return fmt.Errorf("cannot switch task host from %q to %q", task.Profile.Host, p.Host)
	}
	task.ProfileName = name
	task.Profile = p
	if err := writeJSON(dir, "task.json", task); err != nil {
		return err
	}
	return encodeJSON(out, task)
}

func loadProfile(root, name string) (string, profile, error) {
	var config configuration
	wsErr := readJSON(filepath.Join(root, "gasperai.json"), &config)
	if wsErr != nil && !errors.Is(wsErr, os.ErrNotExist) {
		return "", profile{}, wsErr
	}
	globalCat, _, globalErr := readGlobalProfiles(root)
	if wsErr != nil && globalErr != nil {
		return "", profile{}, wsErr
	}
	if name == "-" {
		fallback := config.DefaultProfile
		if fallback == "" {
			fallback = globalCat.DefaultProfile
		}
		merged := make(map[string]profile)
		if globalErr == nil {
			for k, v := range globalCat.Profiles {
				if validateProfile(k, v) == nil {
					merged[k] = v
				}
			}
		}
		if wsErr == nil {
			for k, v := range config.Profiles {
				if validateProfile(k, v) == nil {
					merged[k] = v
				}
			}
		}
		name = resolveDefaultForHost(detectRuntimeHost(), fallback, globalCat.DefaultProfilesByHost, merged)
	}
	if wsErr == nil {
		if p, ok := config.Profiles[name]; ok {
			if err := validateProfile(name, p); err != nil {
				return "", profile{}, err
			}
			return name, p, nil
		}
	}
	if globalErr == nil {
		if p, ok := globalCat.Profiles[name]; ok {
			if err := validateProfile(name, p); err != nil {
				return "", profile{}, err
			}
			return name, p, nil
		}
	}
	if wsErr != nil && len(globalCat.Profiles) == 0 {
		return "", profile{}, wsErr
	}
	return "", profile{}, fmt.Errorf("profile %q must configure a supported host (codex, antigravity, claude) with orchestrator and worker models", name)
}

func checkpointTask(root, dir, next string) error {
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	id := filepath.Base(dir)
	guide, err := readGuide(root, id)
	if err != nil {
		return err
	}
	if guide != nil {
		return writeGuide(root, id, guide, guide.Preparation, next, []string{"### Next Step"})
	}
	task.NextStep = next
	return writeJSON(dir, "task.json", task)
}

type portableHandoff struct {
	Version               int      `json:"version"`
	TaskID                string   `json:"task_id"`
	Objective             string   `json:"objective"`
	NextStep              string   `json:"next_step"`
	Branch                string   `json:"branch,omitempty"`
	BaseBranch            string   `json:"base_branch,omitempty"`
	Candidate             string   `json:"candidate,omitempty"`
	TaskProfile           string   `json:"task_profile,omitempty"`
	TaskHost              string   `json:"task_host,omitempty"`
	RuntimeHost           string   `json:"runtime_host,omitempty"`
	HostMismatch          bool     `json:"host_mismatch,omitempty"`
	Criteria              []string `json:"acceptance_criteria,omitempty"`
	Preserve              []string `json:"preserve,omitempty"`
	ReusableChecks        int      `json:"reusable_checks"`
	TotalChecks           int      `json:"total_checks"`
	ReviewStatus          string   `json:"review_status,omitempty"`
	DeliveryStatus        string   `json:"delivery_status,omitempty"`
	PendingActions        []string `json:"pending_actions,omitempty"`
	RecommendedCmd        string   `json:"recommended_command,omitempty"`
	LastCheckpointSummary string   `json:"last_checkpoint_summary,omitempty"`
	CheckpointRevision    int      `json:"checkpoint_revision,omitempty"`
}

func selectCurrentReviewStatus(reviews []reviewReceipt) string {
	hasHigh := false
	for _, r := range reviews {
		if r.Applicability == "current" && r.Snapshot.Risk == "high" {
			hasHigh = true
			break
		}
	}
	outcomePriority := func(outcome string) int {
		switch outcome {
		case "rejected":
			return 4
		case "disputed":
			return 3
		case "pending":
			return 2
		case "approved":
			return 1
		default:
			return 0
		}
	}
	best := ""
	bestRank := -1
	for _, r := range reviews {
		if r.Applicability != "current" {
			continue
		}
		if hasHigh && r.Snapshot.Risk != "high" {
			continue
		}
		if rank := outcomePriority(r.Outcome); rank > bestRank {
			best = r.Outcome
			bestRank = rank
		}
	}
	if best == "" && len(reviews) > 0 {
		return "historical"
	}
	return best
}

func buildPortableHandoff(root string, record taskRecord, candidate string, prepared *preparation, checks []resumedCheck, reviews []reviewReceipt, delivery *deliveryReport) portableHandoff {
	checkpoint, _ := latestMemorinCheckpoint(root, record.ID)
	return buildPortableHandoffWithCheckpoint(root, record, candidate, prepared, checks, reviews, delivery, checkpoint)
}

func buildPortableHandoffWithCheckpoint(root string, record taskRecord, candidate string, prepared *preparation, checks []resumedCheck, reviews []reviewReceipt, delivery *deliveryReport, checkpoint *memorinCheckpoint) portableHandoff {
	runtimeHost := detectRuntimeHost()
	branch := record.WorktreeBranch
	if branch == "" && worktree.IsGitRepo(root) {
		if currentBranch, err := worktree.CurrentBranch(root); err == nil {
			branch = currentBranch
		}
	}
	reusable := 0
	for _, c := range checks {
		if c.Reusable {
			reusable++
		}
	}
	handoff := portableHandoff{
		Version:        1,
		TaskID:         record.ID,
		Objective:      record.Objective,
		NextStep:       record.NextStep,
		Branch:         branch,
		BaseBranch:     record.BaseBranch,
		Candidate:      candidate,
		TaskProfile:    record.ProfileName,
		TaskHost:       record.Profile.Host,
		RuntimeHost:    runtimeHost,
		HostMismatch:   runtimeHost != "" && record.Profile.Host != "" && runtimeHost != record.Profile.Host,
		ReusableChecks: reusable,
		TotalChecks:    len(checks),
		ReviewStatus:   selectCurrentReviewStatus(reviews),
	}
	if checkpoint != nil {
		handoff.LastCheckpointSummary = checkpoint.Summary
		handoff.CheckpointRevision = checkpoint.Revision
	}
	if prepared != nil {
		handoff.Criteria = prepared.Criteria
		handoff.Preserve = prepared.Preserve
	}
	if delivery != nil {
		handoff.DeliveryStatus = delivery.Status
		for _, req := range delivery.Requirements {
			if req.Status != "passed" && req.Next != "" {
				handoff.PendingActions = append(handoff.PendingActions, req.Next)
			}
		}
	}
	switch {
	case handoff.HostMismatch:
		handoff.RecommendedCmd = fmt.Sprintf("Continue on host %s (profile %s) or start a new task on %s", record.Profile.Host, record.ProfileName, runtimeHost)
	case len(handoff.PendingActions) > 0:
		handoff.RecommendedCmd = handoff.PendingActions[0]
	case delivery != nil && delivery.Status == "ready":
		if record.WorktreePath != "" {
			handoff.RecommendedCmd = fmt.Sprintf("gasperai finish %s --merge", record.ID)
		} else if record.PRURL != "" {
			handoff.RecommendedCmd = fmt.Sprintf("gasperai pr %s status", record.ID)
		} else {
			handoff.RecommendedCmd = fmt.Sprintf("gasperai pr %s create", record.ID)
		}
	}
	return handoff
}

func resumeTask(root, dir string, out io.Writer) error {
	var record taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &record); err != nil {
		return err
	}
	candidate, err := worktree.CleanCommit(root)
	if err != nil {
		return err
	}
	results, err := readChecks(root, dir, candidate)
	if err != nil {
		return err
	}
	simulation, err := readSimulation(dir)
	if err != nil {
		return err
	}
	probe, err := readProbe(dir)
	if err != nil {
		return err
	}
	prepared, err := taskPreparation(root, dir, &record)
	if err != nil {
		return err
	}
	research, err := readResearch(dir)
	if err != nil {
		return err
	}
	work, err := readWork(dir)
	if err != nil {
		return err
	}
	reviews, err := readTaskReviewReceipts(root, dir, record.ID)
	if err != nil {
		return err
	}
	var delivery, prDelivery *deliveryReport
	if record.MergedCommit != "" {
		delivery = &deliveryReport{Checkout: root, Candidate: record.MergedCommit, Status: "merged"}
	} else if worktree.IsGitRepo(root) {
		report, err := assessDelivery(root, dir, record, deliveryBase(root, record), candidate, prepared)
		if err != nil {
			return err
		}
		delivery = &report
		prDelivery, err = resumePRDelivery(root, dir, record, prepared, report)
		if err != nil {
			return err
		}
	}
	checkpoint, err := latestMemorinCheckpoint(root, record.ID)
	if err != nil {
		return err
	}
	handoff := buildPortableHandoffWithCheckpoint(root, record, candidate, prepared, results, reviews, delivery, checkpoint)
	return encodeJSON(out, struct {
		Task            taskRecord         `json:"task"`
		Checks          []resumedCheck     `json:"checks"`
		Reviews         []reviewReceipt    `json:"reviews,omitempty"`
		Simulation      *simulationReport  `json:"simulation,omitempty"`
		Probe           *probeReport       `json:"probe,omitempty"`
		Preparation     *preparation       `json:"preparation,omitempty"`
		Research        *researchReport    `json:"research,omitempty"`
		Work            *workReport        `json:"work,omitempty"`
		Checkpoint      *memorinCheckpoint `json:"checkpoint,omitempty"`
		Delivery        *deliveryReport    `json:"delivery,omitempty"`
		PRDelivery      *deliveryReport    `json:"pr_delivery,omitempty"`
		PortableHandoff portableHandoff    `json:"portable_handoff"`
	}{
		Task:            record,
		Checks:          results,
		Reviews:         reviews,
		Simulation:      simulation,
		Probe:           probe,
		Preparation:     prepared,
		Research:        research,
		Work:            work,
		Checkpoint:      checkpoint,
		Delivery:        delivery,
		PRDelivery:      prDelivery,
		PortableHandoff: handoff,
	})
}

func taskPreparation(root, dir string, task *taskRecord) (*preparation, error) {
	guide, err := readGuide(root, filepath.Base(dir))
	if err != nil {
		return nil, err
	}
	if guide != nil {
		task.Objective, task.NextStep = guide.Preparation.Objective, guide.NextStep
		return &guide.Preparation, nil
	}
	return readPreparation(dir)
}

// These flags describe this view of history; never persist them in a receipt.
type resumedCheck struct {
	checkResult
	LatestAttempt bool `json:"latest_attempt"`
	Reusable      bool `json:"reusable"`
}

func readChecks(root, dir, candidate string) ([]resumedCheck, error) {
	results, err := readCheckEvidence(dir)
	if err != nil {
		return nil, err
	}
	isGit := worktree.IsGitRepo(root)
	rows := make([]resumedCheck, len(results))
	latest := make(map[string]int)
	for i, result := range results {
		result.Applicability = "historical"
		if (!isGit || candidate != "") && result.Candidate == candidate && result.InputsStable && result.ExitCode != nil && inputsMatch(root, result.Inputs) && envMatches(result.Env) {
			result.Applicability = "inputs_match"
		}
		rows[i].checkResult = result
		// JSON keeps argument boundaries and sorts the input map's keys.
		// Candidate-bound declared checks group attempts by source and candidate
		// so resume check flags stay consistent with assessDeclaredChecks.
		var keyPayload any = []any{result.Candidate, result.Isolation, result.Argv, result.Inputs, result.Env}
		if result.Source != "" && result.Candidate != "" {
			keyPayload = []any{"declared", result.Source, result.Candidate}
		}
		key, err := json.Marshal(keyPayload)
		if err != nil {
			return nil, err
		}
		if j, ok := latest[string(key)]; !ok || takesCheckPrecedence(&result, &results[j]) {
			latest[string(key)] = i
		}
	}
	for _, i := range latest {
		rows[i].LatestAttempt = true
		rows[i].Reusable = rows[i].Applicability == "inputs_match" && isPassingCheck(&results[i])
	}
	return rows, nil
}

func readCheckEvidence(dir string) ([]checkResult, error) {
	results := []checkResult{}
	checkDir := filepath.Join(dir, "checks")
	entries, err := os.ReadDir(checkDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var result checkResult
		if err := readJSON(filepath.Join(checkDir, entry.Name()), &result); err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

func readJSON(path string, dest any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func encodeJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func writeJSON(dir, name string, value any) error {
	file, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = encodeJSON(file, value)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if name == "" {
		name = strings.TrimPrefix(filepath.Base(file.Name()), ".write-") + ".json"
	}
	return renameWithRetry(file.Name(), filepath.Join(dir, name))
}
