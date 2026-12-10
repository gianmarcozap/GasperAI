package pr

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

const (
	DefaultMaxFiles = 15
	DefaultMaxLines = 600
)

type CommandRunner func(dir, name string, args ...string) (string, error)

var RunCommand CommandRunner = defaultRunCommand

func defaultRunCommand(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

type DiffBudget struct {
	BaseRef        string `json:"base_ref,omitempty"`
	FilesChanged   int    `json:"files_changed"`
	Insertions     int    `json:"insertions"`
	Deletions      int    `json:"deletions"`
	MaxFiles       int    `json:"max_files"`
	MaxLines       int    `json:"max_lines"`
	Exceeded       bool   `json:"exceeded"`
	Recommendation string `json:"recommendation,omitempty"`
}

type CheckSummary struct {
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	Protection string `json:"protection,omitempty"`
}

type EvidenceSummary struct {
	TaskID        string
	Objective     string
	Branch        string
	BaseBranch    string
	Criteria      []string
	Checks        []CheckSummary
	ReviewOutcome string
	Commit        string
	BaseCommit    string
	Gates         []string
	Verified      bool
	Authorize     func() error
	DiffBudget    *DiffBudget
}

type CreateResult struct {
	URL             string      `json:"url"`
	Branch          string      `json:"branch"`
	BaseBranch      string      `json:"base_branch"`
	Draft           bool        `json:"draft"`
	DiffBudget      *DiffBudget `json:"diff_budget,omitempty"`
	UpstreamWarning string      `json:"upstream_warning,omitempty"`
}

type CheckItem struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
}

type StatusResult struct {
	URL     string      `json:"url,omitempty"`
	State   string      `json:"state"`
	Passed  int         `json:"passed"`
	Failed  int         `json:"failed"`
	Pending int         `json:"pending"`
	Checks  []CheckItem `json:"checks"`
}

// CheckDiffBudget inspects git diff --numstat against baseRef (or HEAD) and flags oversized PRs.
func CheckDiffBudget(repoDir, baseRef string, maxFiles, maxLines int) (DiffBudget, error) {
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	if maxLines <= 0 {
		maxLines = DefaultMaxLines
	}
	diffArgs := []string{"diff", "--numstat", "HEAD"}
	if strings.TrimSpace(baseRef) != "" {
		diffArgs = []string{"diff", "--numstat", strings.TrimSpace(baseRef) + "...HEAD"}
	}
	out, err := RunCommand(repoDir, "git", diffArgs...)
	if err != nil && baseRef != "" {
		// Fallback to local working diff if baseRef does not exist yet.
		out, err = RunCommand(repoDir, "git", "diff", "--numstat", "HEAD")
	}
	if err != nil {
		return DiffBudget{}, fmt.Errorf("compute diff budget: %w (%s)", err, out)
	}
	budget := DiffBudget{
		BaseRef:  strings.TrimSpace(baseRef),
		MaxFiles: maxFiles,
		MaxLines: maxLines,
	}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		budget.FilesChanged++
		if ins, err := strconv.Atoi(fields[0]); err == nil {
			budget.Insertions += ins
		}
		if del, err := strconv.Atoi(fields[1]); err == nil {
			budget.Deletions += del
		}
	}
	totalLines := budget.Insertions + budget.Deletions
	if budget.FilesChanged > maxFiles || totalLines > maxLines {
		budget.Exceeded = true
		budget.Recommendation = fmt.Sprintf(
			"Diff exceeds PR budget (%d/%d files, %d/%d lines); run `gasperai lens <id> planner` to decompose into smaller PR slices.",
			budget.FilesChanged, maxFiles, totalLines, maxLines,
		)
	}
	return budget, nil
}

// BuildBody renders a clean, evidence-backed GitHub PR description without AI attribution.
func BuildBody(ev EvidenceSummary) string {
	var b strings.Builder
	b.WriteString("## Summary\n")
	b.WriteString(strings.TrimSpace(ev.Objective) + "\n\n")

	if ev.Commit != "" {
		fmt.Fprintf(&b, "Candidate commit: `%s`\n\n", ev.Commit)
		if !ev.Verified {
			b.WriteString("Delivery evidence is incomplete for this draft.\n\n")
		} else if ev.BaseCommit != "" {
			fmt.Fprintf(&b, "Verified against base commit: `%s`\n\n", ev.BaseCommit)
		}
	}

	if len(ev.Criteria) > 0 {
		b.WriteString("## Acceptance Criteria\n")
		for _, c := range ev.Criteria {
			mark := "- [x] "
			if ev.Commit != "" && !ev.Verified {
				mark = "- [ ] "
			}
			b.WriteString(mark + strings.TrimSpace(c) + "\n")
		}
		b.WriteString("\n")
	}

	if len(ev.Checks) > 0 {
		b.WriteString("## Verification Evidence\n")
		b.WriteString("| Command | Exit Code | Protection |\n")
		b.WriteString("| :--- | :---: | :--- |\n")
		for _, c := range ev.Checks {
			prot := c.Protection
			if prot == "" {
				prot = "standard"
			}
			b.WriteString(fmt.Sprintf("| `%s` | `%d` | `%s` |\n", c.Command, c.ExitCode, prot))
		}
		b.WriteString("\n")
	}

	if len(ev.Gates) > 0 {
		b.WriteString("## Quality Gates\n\n")
		for _, gate := range ev.Gates {
			fmt.Fprintf(&b, "- `%s` passed\n", gate)
		}
		b.WriteString("\n")
	}

	if ev.ReviewOutcome != "" {
		b.WriteString("## Review Status\n")
		b.WriteString(fmt.Sprintf("- Local review verdict: **%s**\n\n", ev.ReviewOutcome))
	}

	if ev.DiffBudget != nil {
		b.WriteString("## Diff Size\n")
		b.WriteString(fmt.Sprintf("- Files changed: %d (+%d / -%d lines)\n", ev.DiffBudget.FilesChanged, ev.DiffBudget.Insertions, ev.DiffBudget.Deletions))
		if ev.DiffBudget.Exceeded && ev.DiffBudget.Recommendation != "" {
			b.WriteString("- Warning: " + ev.DiffBudget.Recommendation + "\n")
		}
	}

	return strings.TrimSpace(b.String()) + "\n"
}

// RemoteBase resolves the PR target from origin and makes its commit available
// for a local merge-base comparison without moving any local branch.
func RemoteBase(repoDir, branch string) (string, error) {
	ref := "refs/heads/" + branch
	out, err := RunCommand(repoDir, "git", "ls-remote", "--exit-code", "--refs", "origin", ref)
	if err != nil {
		return "", fmt.Errorf("resolve PR base on origin: %w (%s)", err, out)
	}
	var commit string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == ref {
			commit = fields[0]
			break
		}
	}
	if commit == "" {
		return "", fmt.Errorf("origin did not return an exact commit for PR base %q", branch)
	}
	if decoded, err := hex.DecodeString(commit); err != nil || (len(decoded) != 20 && len(decoded) != 32) {
		return "", fmt.Errorf("origin returned an invalid commit for PR base %q", branch)
	}
	if _, err := RunCommand(repoDir, "git", "cat-file", "-e", commit+"^{commit}"); err != nil {
		if out, err := RunCommand(repoDir, "git", "fetch", "--no-tags", "origin", ref); err != nil {
			return "", fmt.Errorf("fetch PR base: %w (%s)", err, out)
		}
		if _, err := RunCommand(repoDir, "git", "cat-file", "-e", commit+"^{commit}"); err != nil {
			return "", fmt.Errorf("origin base %q changed during fetch; retry PR creation", branch)
		}
	}
	return commit, nil
}

// Create pushes the task branch and opens an evidence-backed Pull Request via `gh pr create`.
func Create(repoDir string, ev EvidenceSummary, draft bool) (CreateResult, error) {
	branch := strings.TrimSpace(ev.Branch)
	if branch == "" || branch == "main" || branch == "master" {
		return CreateResult{}, fmt.Errorf("pr create requires a non-default feature branch (got %q)", branch)
	}
	base := strings.TrimSpace(ev.BaseBranch)
	if base == "" {
		base = "main"
	}
	refspec := branch
	if ev.Commit != "" {
		refspec = ev.Commit + ":refs/heads/" + branch
	}
	if ev.Authorize != nil {
		if err := ev.Authorize(); err != nil {
			return CreateResult{}, err
		}
	}
	if out, err := RunCommand(repoDir, "git", "push", "-u", "origin", refspec); err != nil {
		return CreateResult{}, fmt.Errorf("git push failed: %w (%s)", err, out)
	}
	// Git only adds upstream tracking with -u when the push source is a branch.
	// Keep the push pinned to the verified commit and set tracking separately.
	var upstreamWarning string
	if ev.Commit != "" {
		if out, err := RunCommand(repoDir, "git", "branch", "--set-upstream-to=origin/"+branch, "--", branch); err != nil {
			upstreamWarning = fmt.Sprintf("set branch upstream: %v (%s)", err, out)
		}
	}
	title := strings.TrimSpace(ev.Objective)
	if title == "" {
		title = ev.TaskID
	}
	if len(title) > 72 {
		title = title[:69] + "..."
	}
	body := BuildBody(ev)
	initialBody := body
	if ev.Commit != "" {
		pending := ev
		pending.Verified, pending.Checks, pending.Gates, pending.ReviewOutcome = false, nil, nil, ""
		initialBody = BuildBody(pending)
	}
	args := []string{"pr", "create", "--base", base, "--head", branch, "--title", title, "--body", initialBody}
	if draft || ev.Commit != "" {
		args = append(args, "--draft")
	}
	out, err := RunCommand(repoDir, "gh", args...)
	if err != nil {
		return CreateResult{}, fmt.Errorf("gh pr create failed: %w (%s)", err, out)
	}
	url := ""
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "http://") {
			url = trimmed
		}
	}
	if url == "" {
		url = strings.TrimSpace(out)
	}
	result := CreateResult{
		URL:             url,
		Branch:          branch,
		BaseBranch:      base,
		Draft:           draft || ev.Commit != "",
		DiffBudget:      ev.DiffBudget,
		UpstreamWarning: upstreamWarning,
	}
	if ev.Commit == "" {
		return result, nil
	}
	if _, err := confirmPRDelivery(repoDir, url, ev); err != nil {
		return result, err
	}
	if out, err := RunCommand(repoDir, "gh", "pr", "edit", url, "--body", body); err != nil {
		return result, fmt.Errorf("update draft %s with verification evidence: %w (%s)", url, err, out)
	}
	if draft {
		return result, nil
	}
	if _, err := confirmPRDelivery(repoDir, url, ev); err != nil {
		_, resetErr := RunCommand(repoDir, "gh", "pr", "edit", url, "--body", initialBody)
		return result, errors.Join(err, resetErr)
	}
	readyOut, readyErr := RunCommand(repoDir, "gh", "pr", "ready", url)
	if readyErr != nil {
		readyErr = fmt.Errorf("mark draft %s ready: %w (%s)", url, readyErr, readyOut)
	}
	// A failed response can follow a successful remote state change.
	remote, confirmErr := confirmPRDelivery(repoDir, url, ev)
	result.Draft = remote.IsDraft != nil && *remote.IsDraft
	if confirmErr == nil && remote.IsDraft != nil && !result.Draft {
		return result, nil
	}
	if confirmErr == nil {
		result.Draft = true
		if readyErr != nil {
			return result, readyErr
		}
		return result, fmt.Errorf("GitHub did not confirm that PR %s is ready", url)
	}
	_, resetErr := RunCommand(repoDir, "gh", "pr", "edit", url, "--body", initialBody)
	if result.Draft {
		return result, errors.Join(confirmErr, readyErr, resetErr)
	}
	_, undoErr := RunCommand(repoDir, "gh", "pr", "ready", url, "--undo")
	if undoErr == nil {
		result.Draft = true
		return result, errors.Join(confirmErr, readyErr, resetErr)
	}
	if out, closeErr := RunCommand(repoDir, "gh", "pr", "close", url); closeErr != nil {
		return result, errors.Join(confirmErr, readyErr, resetErr, undoErr, fmt.Errorf("could not retract PR %s: %w (%s)", url, closeErr, out))
	}
	return result, errors.Join(confirmErr, readyErr, resetErr, fmt.Errorf("closed PR %s after conversion to draft failed: %w", url, undoErr))
}

type pullRequestState struct {
	Head    string `json:"headRefOid"`
	Base    string `json:"baseRefOid"`
	IsDraft *bool  `json:"isDraft"`
}

func confirmPRDelivery(repoDir, url string, ev EvidenceSummary) (pullRequestState, error) {
	var state pullRequestState
	out, err := RunCommand(repoDir, "gh", "pr", "view", url, "--json", "headRefOid,baseRefOid,isDraft")
	if err != nil {
		return state, fmt.Errorf("read the commits of PR %s: %w (%s)", url, err, out)
	}
	if err := json.Unmarshal([]byte(out), &state); err != nil {
		return pullRequestState{}, fmt.Errorf("decode the state of PR %s: %w", url, err)
	}
	if state.Head != ev.Commit {
		return state, fmt.Errorf("PR %s head is %s, expected verified commit %s", url, state.Head, ev.Commit)
	}
	if ev.BaseCommit != "" && state.Base != ev.BaseCommit {
		return state, fmt.Errorf("PR %s base is %s, expected %s; reassess gate evidence against the new base", url, state.Base, ev.BaseCommit)
	}
	if ev.Authorize != nil {
		return state, ev.Authorize()
	}
	return state, nil
}

// Status queries GitHub Actions CI checks for a PR URL or branch via `gh pr view`.
func Status(repoDir, target string, watch bool) (StatusResult, error) {
	if strings.TrimSpace(target) == "" {
		return StatusResult{}, errors.New("pr status requires a PR URL or branch")
	}
	if watch {
		_, _ = RunCommand(repoDir, "gh", "pr", "checks", target, "--watch", "--interval", "10")
	}
	out, err := RunCommand(repoDir, "gh", "pr", "view", target, "--json", "url,state,statusCheckRollup")
	if err != nil {
		return StatusResult{}, fmt.Errorf("gh pr view failed: %w (%s)", err, out)
	}
	var payload struct {
		URL               string `json:"url"`
		State             string `json:"state"`
		StatusCheckRollup []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		return StatusResult{}, fmt.Errorf("decode gh pr view output: %w", err)
	}
	res := StatusResult{
		URL:    payload.URL,
		State:  payload.State,
		Checks: make([]CheckItem, 0, len(payload.StatusCheckRollup)),
	}
	for _, c := range payload.StatusCheckRollup {
		item := CheckItem{
			Name:       c.Name,
			Status:     strings.ToLower(c.Status),
			Conclusion: strings.ToLower(c.Conclusion),
		}
		res.Checks = append(res.Checks, item)
		switch item.Conclusion {
		case "success", "skipped", "neutral":
			res.Passed++
		case "failure", "timed_out", "cancelled", "action_required":
			res.Failed++
		default:
			res.Pending++
		}
	}
	return res, nil
}
