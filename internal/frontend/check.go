package frontend

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	stdpath "path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type Severity string

const (
	SeverityBlocker Severity = "blocker"
	SeverityWarning Severity = "warning"
)

// Evidence source labels emitted in Report.CheckSource.
const (
	SourceCommit   = "commit"
	SourceWorktree = "worktree"
	SourceSkipped  = "skipped"
)

var errNoFrontendPackage = errors.New("no frontend package.json detected")

// Finding is an Actionable Failure Packet for frontend verification gates.
type Finding struct {
	ID          string   `json:"id"`
	Gate        string   `json:"gate"`
	Severity    Severity `json:"severity"`
	File        string   `json:"file,omitempty"`
	Line        int      `json:"line,omitempty"`
	Evidence    string   `json:"evidence"`
	Directive   string   `json:"directive"`
	ReverifyCmd string   `json:"reverify_cmd"`
}

type Summary struct {
	Blockers int `json:"blockers"`
	Warnings int `json:"warnings"`
	Passed   int `json:"passed"`
}

type Report struct {
	Status      string            `json:"status"`
	TaskID      string            `json:"task_id,omitempty"`
	BaseCommit  string            `json:"base_commit,omitempty"`
	FrontendDir string            `json:"frontend_dir"`
	HasDesignMD bool              `json:"has_design_md"`
	Timestamp   string            `json:"timestamp"`
	ChecksRun   []string          `json:"checks_run"`
	CheckSource map[string]string `json:"check_source,omitempty"`
	Summary     Summary           `json:"summary"`
	Findings    []Finding         `json:"findings"`
	ReceiptHash string            `json:"receipt_hash"`
}

func (r *Report) Finalize() {
	if r.Timestamp == "" {
		r.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	if r.ChecksRun == nil {
		r.ChecksRun = []string{}
	}
	blockers, warnings := 0, 0
	for _, f := range r.Findings {
		if f.Severity == SeverityBlocker {
			blockers++
		} else {
			warnings++
		}
	}
	r.Summary.Blockers = blockers
	r.Summary.Warnings = warnings
	if blockers > 0 {
		r.Status = "FAIL"
	} else if r.Summary.Passed == 0 {
		r.Status = "SKIPPED"
	} else {
		r.Status = "PASS"
	}
	r.ReceiptHash = ""
	raw, _ := json.Marshal(r)
	sum := sha256.Sum256(raw)
	r.ReceiptHash = hex.EncodeToString(sum[:])
}

var (
	reAPIMock     = regexp.MustCompile(`(?i)(?:vi|jest)\.mock\(\s*["'][^"']*(?:api|client|session|service)[^"']*["']`)
	reInlineStyle = regexp.MustCompile(`style=\{\{`)
)

var frontendDirCandidates = []string{
	".",
	"web/frontend",
	"frontend",
	"apps/web",
	"client",
}

// DetectFrontendDir finds the frontend workspace root containing package.json.
func DetectFrontendDir(root, override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		cand := override
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(root, cand)
		}
		if _, err := os.Stat(filepath.Join(cand, "package.json")); err != nil {
			return "", fmt.Errorf("no package.json found in %s", cand)
		}
		return cand, nil
	}
	for _, rel := range frontendDirCandidates {
		dir := root
		if rel != "." {
			dir = filepath.Join(root, filepath.FromSlash(rel))
		}
		if _, err := os.Stat(filepath.Join(dir, "package.json")); err == nil {
			return dir, nil
		}
	}
	return "", fmt.Errorf("%w in %s (use --dir PATH)", errNoFrontendPackage, root)
}

// DetectFrontendDirAtCommit resolves the frontend directory directly from a
// pinned Git commit when commit is non-empty, returning its repo-relative slash
// path and corresponding checkout path. When commit is empty, it falls back to
// DetectFrontendDir on the live workspace.
func DetectFrontendDirAtCommit(root, commit, override string) (string, string, error) {
	if commit == "" {
		feDir, err := DetectFrontendDir(root, override)
		if err != nil {
			return "", "", err
		}
		rel, err := filepath.Rel(root, feDir)
		if err != nil || rel == "" {
			rel = "."
		}
		return filepath.ToSlash(rel), feDir, nil
	}
	if strings.TrimSpace(override) != "" {
		rel, err := normalizeOverrideRel(root, override)
		if err != nil {
			return "", "", err
		}
		ok, err := worktree.HasRegularFile(root, commit, joinCommitRel(rel, "package.json"))
		if err != nil {
			return "", "", err
		}
		if !ok {
			return "", "", fmt.Errorf("no package.json found in %s at commit %s", rel, commit)
		}
		return rel, commitAbsDir(root, rel), nil
	}
	for _, rel := range frontendDirCandidates {
		ok, err := worktree.HasRegularFile(root, commit, joinCommitRel(rel, "package.json"))
		if err != nil {
			return "", "", err
		}
		if ok {
			return rel, commitAbsDir(root, rel), nil
		}
	}
	return "", "", fmt.Errorf("%w in %s at commit %s (use --dir PATH)", errNoFrontendPackage, root, commit)
}

// RequiredChecks returns the supported build-time checks for the default frontend.
func RequiredChecks(root string) (string, []string) {
	dir, err := DetectFrontendDir(root, "")
	if err != nil {
		return "", nil
	}
	var checks []string
	if _, err := os.Stat(filepath.Join(dir, "tsconfig.json")); err == nil {
		checks = append(checks, "tsc")
	}
	if hasNPMScript(dir, "build") {
		checks = append(checks, "build")
	}
	relative, _ := filepath.Rel(root, dir)
	return filepath.ToSlash(relative), checks
}

// RequiredChecksAtCommit inspects a pinned Git commit to determine the frontend
// directory, required build-time checks (tsc/build), and whether eligible static
// audit files exist in that commit. When commit is empty, it falls back to live
// workspace inspection.
func RequiredChecksAtCommit(root, commit string) (string, []string, bool, error) {
	if commit == "" {
		relDir, checks := RequiredChecks(root)
		if relDir == "" {
			return "", nil, false, nil
		}
		return relDir, checks, hasLiveStaticFiles(commitAbsDir(root, relDir)), nil
	}
	relDir, _, err := DetectFrontendDirAtCommit(root, commit, "")
	if err != nil {
		if errors.Is(err, errNoFrontendPackage) {
			return "", nil, false, nil
		}
		return "", nil, false, err
	}
	var checks []string
	hasTSConfig, err := worktree.HasRegularFile(root, commit, joinCommitRel(relDir, "tsconfig.json"))
	if err != nil {
		return "", nil, false, err
	}
	if hasTSConfig {
		checks = append(checks, "tsc")
	}
	pkgRaw, err := worktree.ReadCommitFile(root, commit, joinCommitRel(relDir, "package.json"))
	if err != nil {
		return "", nil, false, err
	}
	if hasNPMScriptBytes(pkgRaw, "build") {
		checks = append(checks, "build")
	}
	staticFiles, err := listEligibleStaticCommitFiles(root, commit, relDir, nil)
	if err != nil {
		return "", nil, false, err
	}
	return relDir, checks, len(staticFiles) > 0, nil
}

func HasDesignMD(root string) bool {
	_, err := os.Stat(filepath.Join(root, "DESIGN.md"))
	return err == nil
}

// HasDesignMDAtCommit reports whether DESIGN.md is a tracked regular file in commit.
func HasDesignMDAtCommit(root, commit string) (bool, error) {
	if commit == "" {
		return HasDesignMD(root), nil
	}
	return worktree.HasRegularFile(root, commit, "DESIGN.md")
}

// RunStaticAudit scans test files for API over-mocking and component files for
// excessive inline styles when the repository already defines DESIGN.md.
func RunStaticAudit(root, feDir, taskID string, hasDesignMD bool, changedFiles map[string]bool) ([]Finding, int, error) {
	relDir, err := filepath.Rel(root, feDir)
	if err != nil || relDir == "" {
		relDir = "."
	}
	return RunStaticAuditAtCommit(root, feDir, filepath.ToSlash(relDir), "", taskID, hasDesignMD, changedFiles)
}

// RunStaticAuditAtCommit scans frontend source files directly from batched Git
// blobs when commit is non-empty, or walks the live workspace when commit is empty.
func RunStaticAuditAtCommit(root, feDir, relFeDir, commit, taskID string, hasDesignMD bool, changedFiles map[string]bool) ([]Finding, int, error) {
	var findings []Finding
	scanned := 0
	reverify := buildReverifyCmd(taskID, feDir, root)

	if commit != "" {
		eligible, err := listEligibleStaticCommitFiles(root, commit, relFeDir, changedFiles)
		if err != nil {
			return nil, 0, err
		}
		if len(eligible) == 0 {
			return nil, 0, nil
		}
		err = worktree.ForEachCommitBlob(root, eligible, func(f worktree.CommitFile, raw []byte) error {
			scanned++
			findings = append(findings, auditStaticFile(f.Path, raw, hasDesignMD, reverify)...)
			return nil
		})
		return findings, scanned, err
	}

	srcDir := filepath.Join(feDir, "src")
	if _, err := os.Stat(srcDir); err != nil {
		srcDir = feDir
	}

	err := filepath.WalkDir(srcDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if isSkippedFrontendDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !isFrontendStaticSource(d.Name()) {
			return nil
		}

		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if changedFiles != nil && !changedFiles[rel] {
			return nil
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		scanned++
		findings = append(findings, auditStaticFile(rel, raw, hasDesignMD, reverify)...)
		return nil
	})
	return findings, scanned, err
}

func listEligibleStaticCommitFiles(root, commit, relFeDir string, changedFiles map[string]bool) ([]worktree.CommitFile, error) {
	srcRel := joinCommitRel(relFeDir, "src")
	hasSrc, err := worktree.HasCommitDir(root, commit, srcRel)
	if err != nil {
		return nil, err
	}
	scanRel := relFeDir
	if hasSrc {
		scanRel = srcRel
	}
	files, err := worktree.ListCommitFiles(root, commit, scanRel)
	if err != nil {
		return nil, err
	}
	eligible := make([]worktree.CommitFile, 0, len(files))
	for _, f := range files {
		if hasSkippedFrontendDirSegment(f.Path) {
			continue
		}
		if !isFrontendStaticSource(stdpath.Base(f.Path)) {
			continue
		}
		if changedFiles != nil && !changedFiles[f.Path] {
			continue
		}
		eligible = append(eligible, f)
	}
	return eligible, nil
}

func hasLiveStaticFiles(feDir string) bool {
	srcDir := filepath.Join(feDir, "src")
	if _, err := os.Stat(srcDir); err != nil {
		srcDir = feDir
	}
	found := false
	_ = filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if isSkippedFrontendDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if isFrontendStaticSource(d.Name()) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func isSkippedFrontendDir(name string) bool {
	return name == "node_modules" || name == "dist" || name == "build" || name == ".git"
}

func hasSkippedFrontendDirSegment(relSlash string) bool {
	parts := strings.Split(relSlash, "/")
	for _, seg := range parts[:len(parts)-1] {
		if isSkippedFrontendDir(seg) {
			return true
		}
	}
	return false
}

func isFrontendStaticSource(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".ts") || strings.HasSuffix(lower, ".tsx") ||
		strings.HasSuffix(lower, ".js") || strings.HasSuffix(lower, ".jsx")
}

func auditStaticFile(rel string, raw []byte, hasDesignMD bool, reverify string) []Finding {
	var findings []Finding
	lower := strings.ToLower(stdpath.Base(rel))
	text := string(raw)
	isTest := strings.Contains(lower, ".test.") || strings.Contains(lower, ".spec.")

	// 1. Over-mocking API layer detector
	if isTest {
		lines := strings.Split(text, "\n")
		for idx, line := range lines {
			if strings.Contains(line, "gasper:allow FE003") {
				continue
			}
			if reAPIMock.MatchString(line) {
				findings = append(findings, Finding{
					ID:          "FE003_OVER_MOCKING",
					Gate:        "frontend",
					Severity:    SeverityWarning,
					File:        rel,
					Line:        idx + 1,
					Evidence:    strings.TrimSpace(line),
					Directive:   fmt.Sprintf("Test %s mocks the API/session layer; ensure tsc --noEmit and an unmocked integration or browser smoke check verify real client signatures.", rel),
					ReverifyCmd: reverify,
				})
				break
			}
		}
		return findings
	}

	// 2. Design system drift detector (only when repo already has DESIGN.md)
	if hasDesignMD && (strings.HasSuffix(lower, ".tsx") || strings.HasSuffix(lower, ".jsx")) {
		if !strings.Contains(text, "gasper:allow FE004") {
			matches := reInlineStyle.FindAllStringIndex(text, -1)
			if len(matches) >= 5 {
				findings = append(findings, Finding{
					ID:          "FE004_DESIGN_DRIFT",
					Gate:        "frontend",
					Severity:    SeverityWarning,
					File:        rel,
					Line:        1,
					Evidence:    fmt.Sprintf("%d raw inline style={{...}} blocks detected while repository defines DESIGN.md", len(matches)),
					Directive:   fmt.Sprintf("Replace raw inline styles in %s with shared UI components and DESIGN.md tokens/CSS classes to prevent visual drift.", rel),
					ReverifyCmd: reverify,
				})
			}
		}
	}
	return findings
}

func normalizeOverrideRel(root, override string) (string, error) {
	cand := strings.TrimSpace(override)
	if filepath.IsAbs(cand) {
		rel, err := filepath.Rel(root, cand)
		if err != nil || !filepath.IsLocal(rel) {
			return "", errors.New("task frontend checks must run inside the task checkout")
		}
		return filepath.ToSlash(rel), nil
	}
	cleaned := filepath.Clean(filepath.FromSlash(cand))
	slashed := filepath.ToSlash(cleaned)
	if slashed == "." {
		return ".", nil
	}
	if !filepath.IsLocal(cleaned) || strings.HasPrefix(slashed, "/") {
		return "", errors.New("task frontend checks must run inside the task checkout")
	}
	return slashed, nil
}

func joinCommitRel(dir, elem string) string {
	if dir == "" || dir == "." {
		return elem
	}
	return strings.TrimSuffix(dir, "/") + "/" + elem
}

func commitAbsDir(root, relSlash string) string {
	if relSlash == "" || relSlash == "." {
		return root
	}
	return filepath.Join(root, filepath.FromSlash(relSlash))
}

// RunTypecheck executes `npx tsc --noEmit` in feDir when tsconfig.json exists.
func RunTypecheck(root, feDir, taskID string) (*Finding, bool) {
	if _, err := os.Stat(filepath.Join(feDir, "tsconfig.json")); err != nil {
		return nil, false
	}
	out, err := runNPMTool(feDir, "npx", "tsc", "--noEmit")
	if err == nil {
		return nil, true
	}
	return &Finding{
		ID:          "FE001_TYPECHECK_FAILED",
		Gate:        "frontend",
		Severity:    SeverityBlocker,
		Evidence:    trimOutput(out, 320),
		Directive:   "Fix all TypeScript type errors reported by `tsc --noEmit` (especially API client call signatures and prop types) before running mocked unit tests.",
		ReverifyCmd: buildReverifyCmd(taskID, feDir, root),
	}, true
}

// RunBuild executes `npm run build` in feDir when a build script exists in package.json.
func RunBuild(root, feDir, taskID string) (*Finding, bool) {
	if !hasNPMScript(feDir, "build") {
		return nil, false
	}
	out, err := runNPMTool(feDir, "npm", "run", "build")
	if err == nil {
		return nil, true
	}
	return &Finding{
		ID:          "FE002_BUILD_FAILED",
		Gate:        "frontend",
		Severity:    SeverityBlocker,
		Evidence:    trimOutput(out, 320),
		Directive:   "Fix the frontend production bundle error reported by `npm run build` before declaring the task ready.",
		ReverifyCmd: buildReverifyCmd(taskID, feDir, root),
	}, true
}

func hasNPMScript(feDir, name string) bool {
	raw, err := os.ReadFile(filepath.Join(feDir, "package.json"))
	if err != nil {
		return false
	}
	return hasNPMScriptBytes(raw, name)
}

func hasNPMScriptBytes(raw []byte, name string) bool {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return false
	}
	_, ok := pkg.Scripts[name]
	return ok
}

func runNPMTool(dir, tool string, args ...string) (string, error) {
	bin := tool
	if runtime.GOOS == "windows" {
		bin = tool + ".cmd"
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func trimOutput(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) > max {
		return s[:max-3] + "..."
	}
	return s
}

func buildReverifyCmd(taskID, feDir, root string) string {
	parts := []string{"gasperai", "frontend", "check"}
	if strings.TrimSpace(taskID) != "" {
		parts = append(parts, strings.TrimSpace(taskID))
	}
	if rel, err := filepath.Rel(root, feDir); err == nil && rel != "." && rel != "" {
		parts = append(parts, "--dir", filepath.ToSlash(rel))
	}
	return strings.Join(parts, " ")
}
