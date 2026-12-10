package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

const (
	reviewExcerptBudget      = 160000
	researchExcerptBudget    = 64000
	maxReviewSingleFileBytes = 512 * 1024
)

var reviewIdentity = regexp.MustCompile(`^[a-f0-9]{64}$`)
var reviewReviewer = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type reviewFile struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
	Hash string `json:"sha256"`
}

type reviewSnapshot struct {
	Version   int          `json:"version"`
	Task      string       `json:"task_id"`
	Workspace string       `json:"workspace_key"`
	Risk      string       `json:"risk"`
	Commit    string       `json:"commit,omitempty"`
	TaskScope string       `json:"task_scope,omitempty"`
	Files     []reviewFile `json:"files"`
}

type reviewJudgment struct {
	Reviewer   string `json:"reviewer"`
	Verdict    string `json:"verdict"`
	Evidence   string `json:"evidence"`
	Host       string `json:"host,omitempty"`
	Profile    string `json:"profile,omitempty"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
	RecordedAt string `json:"recorded_at,omitempty"`
}

type reviewAbandonment struct {
	Candidate   string `json:"candidate"`
	Reason      string `json:"reason"`
	AbandonedAt string `json:"abandoned_at"`
}

type reviewReceipt struct {
	Candidate         string             `json:"candidate"`
	Snapshot          reviewSnapshot     `json:"snapshot"`
	Outcome           string             `json:"outcome"`
	Applicability     string             `json:"applicability"`
	CurrentApproval   bool               `json:"current_approval"`
	RequiredJudgments int                `json:"required_judgments"`
	ReceivedJudgments int                `json:"received_judgments"`
	ExcerptBytes      int                `json:"excerpt_bytes,omitempty"`
	ExcerptBudget     int                `json:"excerpt_budget,omitempty"`
	WillTruncate      bool               `json:"will_truncate,omitempty"`
	Judgments         []reviewJudgment   `json:"judgments,omitempty"`
	Abandonment       *reviewAbandonment `json:"abandonment,omitempty"`
}

func runLocalReview(root, dir string, args []string, out io.Writer) error {
	return runLocalReviewWith(root, dir, args, out, nil)
}

func runLocalReviewWith(root, dir string, args []string, out io.Writer, execute func(string, role, string) (roleResult, error)) error {
	if len(args) < 2 {
		return errors.New("review requires freeze, submit, run, status, or abandon")
	}
	if err := requireSeparateWorkerState(root, dir); err != nil {
		return err
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}
	target, err := newReviewTarget(root, task.ID)
	if err != nil {
		return err
	}
	base := filepath.Join(dir, "reviews")
	switch args[0] {
	case "freeze":
		if len(args) < 3 || (args[1] != "standard" && args[1] != "high") {
			return errors.New("review freeze requires standard|high FILE [FILE ...]")
		}
		commit, err := worktree.CleanCommit(root)
		if err != nil {
			return err
		}
		files, err := freezeReviewFiles(root, args[2:])
		if err != nil {
			return err
		}
		scope := ""
		if commit != "" {
			scope, err = reviewTaskScope(root, dir, task)
			if err != nil {
				return err
			}
			after, err := worktree.CleanCommit(root)
			if err != nil {
				return err
			}
			if after != commit {
				return errors.New("the task checkout changed while freezing review; retry on the committed candidate")
			}
		}
		snapshot := reviewSnapshot{Version: 1, Task: task.ID, Workspace: target.workspaceKey, Risk: args[1], Commit: commit, TaskScope: scope, Files: files}
		id := snapshotIdentity(snapshot)
		path := filepath.Join(base, id)
		if err := requireUnredirected(path); err != nil {
			return err
		}
		if err := os.MkdirAll(base, 0o700); err != nil {
			return err
		}
		if err := os.Mkdir(path, 0o700); err == nil {
			if err := writeJSON(path, "snapshot.json", snapshot); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return err
		}
		return emitReviewReceipt(target, path, id, out)
	case "submit", "status", "run", "abandon":
		if !reviewIdentity.MatchString(args[1]) {
			return errors.New("review requires an exact candidate fingerprint")
		}
		path := filepath.Join(base, args[1])
		if err := requireUnredirected(path); err != nil {
			return err
		}
		if args[0] == "status" && len(args) == 2 {
			return emitReviewReceipt(target, path, args[1], out)
		}
		if args[0] == "abandon" {
			if len(args) != 4 || args[2] != "--reason" {
				return errors.New("review abandon requires CANDIDATE --reason REASON")
			}
			reason := strings.TrimSpace(args[3])
			if reason == "" || len(reason) > 2048 {
				return errors.New("review abandon requires a non-empty --reason (2,048 bytes max)")
			}
			return abandonLocalReview(target, path, args[1], reason, out)
		}
		if args[0] == "submit" && len(args) == 5 {
			judgment := reviewJudgment{
				Reviewer:   strings.ToLower(strings.TrimSpace(args[2])),
				Verdict:    args[3],
				Evidence:   strings.TrimSpace(args[4]),
				RecordedAt: time.Now().UTC().Format(time.RFC3339),
			}
			if !validReviewJudgment(judgment) {
				return errors.New("review submit requires REVIEWER approve|reject and non-empty EVIDENCE (2,048 bytes max)")
			}
			return submitLocalReview(target, path, args[1], judgment, out)
		}
		if args[0] == "run" {
			if len(args) != 3 {
				return errors.New("review run requires CANDIDATE --live|--use-antigravity|--use-codex|--use-claude")
			}
			if _, ok := parseLiveHostFlag(args[2]); !ok {
				return errors.New("review run requires CANDIDATE --live|--use-antigravity|--use-codex|--use-claude")
			}
			return runAutomatedReview(target, dir, path, args[1], args[2], task, out, execute)
		}
	}
	return errors.New("invalid review command or arguments")
}

func snapshotIdentity(snapshot reviewSnapshot) string {
	encoded, _ := json.Marshal(snapshot)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func freezeReviewFiles(root string, names []string) ([]reviewFile, error) {
	if len(names) == 0 || len(names) > 128 {
		return nil, errors.New("review requires between 1 and 128 files")
	}
	workspace, err := canonicalLocation(root)
	if err != nil {
		return nil, err
	}
	files := make([]reviewFile, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !filepath.IsLocal(name) {
			return nil, fmt.Errorf("review input must be a relative workspace file: %q", name)
		}
		path := filepath.Join(workspace, name)
		if err := requireUnredirected(path); err != nil {
			return nil, fmt.Errorf("review input %q: %w", name, err)
		}
		canonical, err := canonicalLocation(path)
		if err != nil {
			return nil, err
		}
		relative, err := filepath.Rel(workspace, canonical)
		if err != nil || !filepath.IsLocal(relative) {
			return nil, fmt.Errorf("review input is outside the workspace: %q", name)
		}
		portable := filepath.ToSlash(relative)
		if seen[portable] {
			return nil, fmt.Errorf("duplicate review input: %q", name)
		}
		seen[portable] = true
		meta, err := os.Lstat(canonical)
		if err != nil || !meta.Mode().IsRegular() {
			return nil, fmt.Errorf("review input must be an existing regular file: %q", name)
		}
		if meta.Size() > maxReviewSingleFileBytes {
			return nil, fmt.Errorf("review input %q exceeds the %d-byte single-file read limit (%d bytes); split or exclude generated artifacts before freezing", name, maxReviewSingleFileBytes, meta.Size())
		}
		digest, err := inputDigest(workspace, relative)
		if err != nil {
			return nil, err
		}
		after, err := os.Lstat(canonical)
		if err != nil || !os.SameFile(meta, after) || meta.Mode() != after.Mode() ||
			meta.Size() != after.Size() || !meta.ModTime().Equal(after.ModTime()) {
			return nil, fmt.Errorf("review input changed while hashing: %q", name)
		}
		files = append(files, reviewFile{portable, uint32(meta.Mode()), digest})
	}
	slices.SortFunc(files, func(a, b reviewFile) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

func isReservedWindowsName(name string) bool {
	base := strings.ToUpper(strings.TrimSpace(name))
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func validReviewJudgment(judgment reviewJudgment) bool {
	return reviewReviewer.MatchString(judgment.Reviewer) &&
		!isReservedWindowsName(judgment.Reviewer) &&
		filepath.IsLocal(judgment.Reviewer+".json") &&
		(judgment.Verdict == "approve" || judgment.Verdict == "reject") &&
		strings.TrimSpace(judgment.Evidence) != "" && len(judgment.Evidence) <= 2048
}

func readEvidenceFile(path string, dest any) error {
	regular, err := regularFile(path)
	if err != nil {
		return err
	}
	if !regular {
		return errors.New("review record missing or not a regular file")
	}
	return readJSON(path, dest)
}

type reviewTarget struct {
	root, task, workspaceKey string
}

func newReviewTarget(root, taskID string) (reviewTarget, error) {
	workspace, err := canonicalLocation(root)
	if err != nil {
		return reviewTarget{}, err
	}
	key := sha256.Sum256([]byte(workspace))
	return reviewTarget{root: workspace, task: taskID, workspaceKey: hex.EncodeToString(key[:])}, nil
}

func reviewTaskScope(root, dir string, task taskRecord) (string, error) {
	prepared, err := taskPreparation(root, dir, &task)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(struct {
		Objective string
		Prepared  *preparation
	}{task.Objective, prepared})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func readReviewReceipt(target reviewTarget, path, id string) (reviewReceipt, []reviewJudgment, error) {
	report := reviewReceipt{Candidate: id, Outcome: "pending", Applicability: "historical", RequiredJudgments: 1}
	if err := readEvidenceFile(filepath.Join(path, "snapshot.json"), &report.Snapshot); err != nil {
		return report, nil, err
	}
	snapshot := report.Snapshot
	if snapshot.Version != 1 || snapshot.Task != target.task || snapshot.Workspace != target.workspaceKey || snapshotIdentity(snapshot) != id ||
		(snapshot.Risk != "standard" && snapshot.Risk != "high") {
		return report, nil, errors.New("review snapshot does not match its identity")
	}
	if snapshot.Risk == "high" {
		report.RequiredJudgments = 2
	}
	files := make([]string, 0, len(snapshot.Files))
	for _, file := range snapshot.Files {
		files = append(files, file.Path)
	}
	commitMatches := snapshot.Commit == ""
	if !commitMatches {
		commit, err := worktree.CleanCommit(target.root)
		if err != nil {
			return report, nil, err
		}
		commitMatches = commit == snapshot.Commit
	}
	if commitMatches && snapshot.TaskScope != "" {
		dir := filepath.Dir(filepath.Dir(path))
		var task taskRecord
		if err := readEvidenceFile(filepath.Join(dir, "task.json"), &task); err != nil {
			return report, nil, err
		}
		scope, err := reviewTaskScope(target.root, dir, task)
		if err != nil {
			return report, nil, err
		}
		commitMatches = scope == snapshot.TaskScope
	}
	if current, err := freezeReviewFiles(target.root, files); commitMatches && err == nil && slices.Equal(current, snapshot.Files) {
		report.Applicability = "current"
		totalBytes := 0
		for _, f := range snapshot.Files {
			if info, statErr := os.Lstat(filepath.Join(target.root, filepath.FromSlash(f.Path))); statErr == nil && info.Mode().IsRegular() {
				totalBytes += int(info.Size())
			}
		}
		report.ExcerptBytes = totalBytes
		report.ExcerptBudget = reviewExcerptBudget
		report.WillTruncate = totalBytes > reviewExcerptBudget
	}
	votes := filepath.Join(path, "judgments")
	if err := requireUnredirected(votes); err != nil {
		return report, nil, err
	}
	entries, err := os.ReadDir(votes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return report, nil, err
	}
	var decisions []reviewJudgment
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var judgment reviewJudgment
		if err := readEvidenceFile(filepath.Join(votes, entry.Name()), &judgment); err != nil {
			return report, nil, err
		}
		if !validReviewJudgment(judgment) || entry.Name() != judgment.Reviewer+".json" {
			return report, nil, errors.New("invalid recorded review judgment")
		}
		decisions = append(decisions, judgment)
	}
	report.ReceivedJudgments = len(decisions)
	if len(decisions) > report.RequiredJudgments {
		return report, nil, errors.New("too many recorded review judgments")
	}
	if len(decisions) == report.RequiredJudgments {
		report.Judgments = decisions
		switch {
		case len(decisions) == 2 && decisions[0].Verdict != decisions[1].Verdict:
			report.Outcome = "disputed"
		case decisions[0].Verdict == "approve":
			report.Outcome = "approved"
		default:
			report.Outcome = "rejected"
		}
	}
	abandonPath := filepath.Join(path, "abandon.json")
	if err := requireUnredirected(abandonPath); err != nil {
		return report, nil, err
	}
	if _, statErr := os.Lstat(abandonPath); statErr == nil {
		var ab reviewAbandonment
		if err := readEvidenceFile(abandonPath, &ab); err != nil {
			return report, nil, err
		}
		if ab.Candidate != id || strings.TrimSpace(ab.Reason) == "" {
			return report, nil, errors.New("invalid recorded review abandonment")
		}
		report.Abandonment = &ab
		report.Outcome = "abandoned"
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return report, nil, statErr
	}
	report.CurrentApproval = report.Outcome == "approved" && report.Applicability == "current"
	return report, decisions, nil
}

func emitReviewReceipt(target reviewTarget, path, id string, out io.Writer) error {
	report, _, err := readReviewReceipt(target, path, id)
	if err != nil {
		return err
	}
	return encodeJSON(out, report)
}

func readTaskReviewReceipts(root, dir, taskID string) ([]reviewReceipt, error) {
	reviewDir := filepath.Join(dir, "reviews")
	if err := requireUnredirected(reviewDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(reviewDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	target, err := newReviewTarget(root, taskID)
	if err != nil {
		return nil, err
	}
	var receipts []reviewReceipt
	for _, entry := range entries {
		if !entry.IsDir() || !reviewIdentity.MatchString(entry.Name()) {
			continue
		}
		receipt, _, err := readReviewReceipt(target, filepath.Join(reviewDir, entry.Name()), entry.Name())
		if err != nil {
			continue
		}
		receipts = append(receipts, receipt)
	}
	slices.SortFunc(receipts, func(a, b reviewReceipt) int {
		if a.Applicability != b.Applicability {
			if a.Applicability == "current" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Candidate, b.Candidate)
	})
	return receipts, nil
}

func submitLocalReview(target reviewTarget, path, id string, judgment reviewJudgment, out io.Writer) error {
	lock := filepath.Join(path, "submit.lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("another review submission is active or was interrupted; no judgment was written")
		}
		return err
	}
	defer os.Remove(lock)
	report, judgments, err := readReviewReceipt(target, path, id)
	if err != nil {
		return err
	}
	if report.Applicability != "current" {
		return errors.New("candidate is not current; freeze the changed files before reviewing")
	}
	if report.Outcome == "abandoned" {
		return errors.New("candidate review has been abandoned; freeze a new candidate")
	}
	if report.Outcome != "pending" {
		return errors.New("candidate review is already complete")
	}
	for _, previous := range judgments {
		if previous.Reviewer == judgment.Reviewer {
			return errors.New("reviewer already submitted a judgment for this candidate")
		}
	}
	dir := filepath.Join(path, "judgments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeJSON(dir, judgment.Reviewer+".json", judgment); err != nil {
		return err
	}
	return emitReviewReceipt(target, path, id, out)
}

func abandonLocalReview(target reviewTarget, path, id, reason string, out io.Writer) error {
	report, _, err := readReviewReceipt(target, path, id)
	if err != nil {
		return err
	}
	if report.Outcome == "approved" {
		return errors.New("cannot abandon an already approved candidate")
	}
	if report.Outcome == "abandoned" {
		return emitReviewReceipt(target, path, id, out)
	}
	ab := reviewAbandonment{
		Candidate:   id,
		Reason:      reason,
		AbandonedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := writeJSON(path, "abandon.json", ab); err != nil {
		return err
	}
	return emitReviewReceipt(target, path, id, out)
}

type reviewFileExcerpt struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256,omitempty"`
	Content   string `json:"content,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

func runAutomatedReview(target reviewTarget, dir, path, id, liveFlag string, task taskRecord, out io.Writer, execute func(string, role, string) (roleResult, error)) error {
	if err := validateLiveHostFlag(liveFlag, task.Profile.Host); err != nil {
		return err
	}
	report, judgments, err := readReviewReceipt(target, path, id)
	if err != nil {
		return err
	}
	if report.Applicability != "current" {
		return errors.New("candidate is not current; freeze the changed files before reviewing")
	}
	if report.Outcome == "abandoned" {
		return errors.New("candidate review has been abandoned; freeze a new candidate")
	}
	if report.Outcome != "pending" {
		return emitReviewReceipt(target, path, id, out)
	}
	roles := []string{"reviewer"}
	if report.Snapshot.Risk == "high" {
		roles = []string{"judge_a", "judge_b"}
	}
	submitted := make(map[string]bool, len(judgments))
	for _, j := range judgments {
		submitted[j.Reviewer] = true
	}
	var pending []string
	for _, name := range roles {
		assigned := task.Profile.Roles[name]
		if !liveModelID.MatchString(assigned.Model) {
			return fmt.Errorf("review requires a valid pinned %s model", name)
		}
		if !validRoleEffort(task.Profile.Host, assigned.Effort) {
			return fmt.Errorf("review requires a supported %s effort value", name)
		}
		if !submitted[name] {
			pending = append(pending, name)
		}
	}
	if len(pending) == 0 {
		return emitReviewReceipt(target, path, id, out)
	}
	prepped, err := taskPreparation(target.root, dir, &task)
	if err != nil {
		return err
	}
	excerpts := readReviewExcerpts(target.root, report.Snapshot.Files, reviewExcerptBudget)
	payloadData := struct {
		TaskID                string              `json:"task_id"`
		Candidate             string              `json:"candidate"`
		Risk                  string              `json:"risk"`
		ControlledEngineering bool                `json:"controlled_engineering,omitempty"`
		Objective             string              `json:"objective"`
		Criteria              []string            `json:"acceptance_criteria,omitempty"`
		Preserve              []string            `json:"preserve,omitempty"`
		Files                 []reviewFileExcerpt `json:"files"`
	}{
		TaskID:                task.ID,
		Candidate:             id,
		Risk:                  report.Snapshot.Risk,
		ControlledEngineering: task.Profile.ControlledEngineering,
		Objective:             task.Objective,
		Files:                 excerpts,
	}
	if prepped != nil {
		payloadData.Criteria = prepped.Criteria
		payloadData.Preserve = prepped.Preserve
	}
	payload, err := json.Marshal(payloadData)
	if err != nil {
		return err
	}
	if execute == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		execFn, err := newLiveRoleExecutor(ctx, target.root, dir, task.Profile.Host)
		if err != nil {
			return err
		}
		execute = func(roleName string, r role, prompt string) (roleResult, error) {
			return execFn(roleName, r, prompt, false)
		}
	}
	prompts := make([]string, len(pending))
	for i, roleName := range pending {
		reviewInstructions := fmt.Sprintf(
			"Subordinate Review role (%s). CRITICAL: In headless print mode, shell commands (run_command) and MCP tools (call_mcp_tool) are denied and immediately abort your turn; use ONLY the inline file excerpts below or read_file (make ZERO run_command, edit_file, write_file, or call_mcp_tool calls). Do NOT invoke gasperai or delegate. Evaluate the frozen candidate files independently against the objective, acceptance criteria, and preserve rules. Verify each acceptance criterion has real, non-tautological test coverage (reject empty or vacuous tests). Classify findings by severity: REJECT ONLY for concrete blocking defects (correctness bugs, security flaws, broken preserve rules, or missing/vacuous coverage of an acceptance criterion). Do NOT reject for style nits, optional refactors, or test-philosophy preferences — approve those and note them briefly as advisory after APPROVE:. Reply in English with a single verdict line starting with APPROVE: <evidence> or REJECT: <evidence>.",
			roleName,
		)
		if task.Profile.ControlledEngineering {
			reviewInstructions += " Controlled Engineering check: verify edits match existing codebase patterns and check for unjustified complexity, speculative abstractions, or unrequested state, flags, locks, or schemas (reject if materially bloated or violating scope/preserve rules; otherwise note minor bloat as advisory)."
		}
		prompt := fmt.Sprintf("%s\n\nAssignment JSON:\n%s", reviewInstructions, string(payload))
		if len(prompt) > maxAntigravityPrompt {
			return fmt.Errorf("Antigravity review prompt exceeds %d bytes", maxAntigravityPrompt)
		}
		prompts[i] = prompt
	}

	type judgeOutcome struct {
		judgment reviewJudgment
		err      error
	}
	outcomes := make([]judgeOutcome, len(pending))
	var wg sync.WaitGroup
	for i, roleName := range pending {
		wg.Add(1)
		go func(idx int, name string, r role, prompt string) {
			defer wg.Done()
			res, err := execute(name, r, prompt)
			if err != nil {
				outcomes[idx] = judgeOutcome{err: fmt.Errorf("%s review execution: %w", name, err)}
				return
			}
			judgment, err := parseModelReviewJudgment(name, res.Message)
			if err != nil {
				outcomes[idx] = judgeOutcome{err: fmt.Errorf("%s review output: %w", name, err)}
				return
			}
			judgment.Host = task.Profile.Host
			judgment.Profile = task.ProfileName
			judgment.Model = r.Model
			judgment.Effort = r.Effort
			judgment.RecordedAt = time.Now().UTC().Format(time.RFC3339)
			outcomes[idx] = judgeOutcome{judgment: judgment}
		}(i, roleName, task.Profile.Roles[roleName], prompts[i])
	}
	wg.Wait()

	var valid []reviewJudgment
	var errs []error
	for _, o := range outcomes {
		if o.err != nil {
			errs = append(errs, o.err)
			continue
		}
		valid = append(valid, o.judgment)
	}
	for i, judgment := range valid {
		dest := io.Discard
		if len(errs) == 0 && i == len(valid)-1 {
			dest = out
		}
		if err := submitLocalReview(target, path, id, judgment, dest); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func readReferenceExcerpts(root string, refs []changeReference, maxTotal int) []reviewFileExcerpt {
	out := make([]reviewFileExcerpt, len(refs))
	for i, ref := range refs {
		out[i] = reviewFileExcerpt{Path: ref.Path}
	}
	fillFairExcerpts(root, out, maxTotal)
	return out
}

func readReviewExcerpts(root string, files []reviewFile, maxTotal int) []reviewFileExcerpt {
	out := make([]reviewFileExcerpt, len(files))
	for i, f := range files {
		out[i] = reviewFileExcerpt{Path: f.Path, SHA256: f.Hash}
	}
	fillFairExcerpts(root, out, maxTotal)
	return out
}

func fillFairExcerpts(root string, excerpts []reviewFileExcerpt, maxTotal int) {
	type candidate struct {
		idx      int
		raw      []byte
		assigned bool
	}
	candidates := make([]candidate, 0, len(excerpts))
	for i := range excerpts {
		fullPath := filepath.Join(root, filepath.FromSlash(excerpts[i].Path))
		raw, err := os.ReadFile(fullPath)
		if err != nil || !utf8.Valid(raw) {
			continue
		}
		candidates = append(candidates, candidate{idx: i, raw: raw})
	}
	if len(candidates) == 0 {
		return
	}
	remaining := max(maxTotal, 0)
	remainingCount := len(candidates)
	for remainingCount > 0 {
		share := remaining / remainingCount
		progressed := false
		for i := range candidates {
			if candidates[i].assigned {
				continue
			}
			if len(candidates[i].raw) <= share {
				excerpts[candidates[i].idx].Content = string(candidates[i].raw)
				remaining -= len(candidates[i].raw)
				candidates[i].assigned = true
				remainingCount--
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	if remainingCount == 0 {
		return
	}
	quotaBase := remaining / remainingCount
	extra := remaining % remainingCount
	for i := range candidates {
		if candidates[i].assigned {
			continue
		}
		quota := quotaBase
		if extra > 0 {
			quota++
			extra--
		}
		raw := candidates[i].raw
		if quota >= len(raw) {
			excerpts[candidates[i].idx].Content = string(raw)
			continue
		}
		cut := quota
		for cut > 0 && !utf8.RuneStart(raw[cut]) {
			cut--
		}
		excerpts[candidates[i].idx].Content = string(raw[:cut])
		excerpts[candidates[i].idx].Truncated = true
	}
}

func parseModelReviewJudgment(reviewer, text string) (reviewJudgment, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	tryParse := func(line string) (reviewJudgment, bool) {
		cleaned := strings.TrimSpace(strings.NewReplacer("**", "", "__", "", "`", "").Replace(line))
		cleaned = strings.TrimLeft(cleaned, "-*> ")
		upper := strings.ToUpper(cleaned)
		var verdict, prefix string
		switch {
		case strings.HasPrefix(upper, "APPROVE:"):
			verdict, prefix = "approve", cleaned[len("APPROVE:"):]
		case strings.HasPrefix(upper, "REJECT:"):
			verdict, prefix = "reject", cleaned[len("REJECT:"):]
		default:
			return reviewJudgment{}, false
		}
		evidence := strings.TrimSpace(prefix)
		if evidence == "" {
			return reviewJudgment{}, false
		}
		if len(evidence) > 2000 {
			cut := 2000
			for cut > 0 && !utf8.RuneStart(evidence[cut]) {
				cut--
			}
			evidence = strings.TrimSpace(evidence[:cut])
		}
		j := reviewJudgment{Reviewer: reviewer, Verdict: verdict, Evidence: evidence}
		if !validReviewJudgment(j) {
			return reviewJudgment{}, false
		}
		return j, true
	}
	for _, line := range lines {
		if j, ok := tryParse(line); ok {
			return j, nil
		}
	}
	if j, ok := tryParse(text); ok {
		return j, nil
	}
	return reviewJudgment{}, errors.New("expected verdict line starting with APPROVE: <evidence> or REJECT: <evidence>")
}
