package backend

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

var (
	reCreateIndex      = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\b`)
	reConcurrently     = regexp.MustCompile(`(?i)\bCONCURRENTLY\b`)
	reDestructiveDrop  = regexp.MustCompile(`(?i)\b(?:DROP\s+TABLE|DROP\s+COLUMN|TRUNCATE\s+TABLE|TRUNCATE\s+[A-Za-z_"])\b`)
	reAddColNotNull    = regexp.MustCompile(`(?i)\bADD\s+(?:COLUMN\s+)?[^\n;]*\bNOT\s+NULL\b`)
	reDefaultClause    = regexp.MustCompile(`(?i)\bDEFAULT\b`)
	reAlterTable       = regexp.MustCompile(`(?i)\bALTER\s+TABLE\b`)
	reLockTimeoutGuard = regexp.MustCompile(`(?i)\block_timeout\b`)
)

// RunDBGate statically audits SQL migration files for zero-downtime and data-loss
// hazards (PostgreSQL/MySQL/SQLite compatible) with zero external tools.
// When changedFiles is non-nil (--changed-only), only files present in changedFiles are audited.
func RunDBGate(root, taskID string, cfg Config, changedFiles map[string]bool) ([]Finding, int, error) {
	return RunDBGateAtCommit(root, taskID, "", cfg, changedFiles)
}

// RunDBGateAtCommit audits SQL migration files directly from a pinned Git
// commit when commit is non-empty, avoiding live worktree reads. When commit is
// empty, it walks and reads migration files from the live workspace.
func RunDBGateAtCommit(root, taskID, commit string, cfg Config, changedFiles map[string]bool) ([]Finding, int, error) {
	if cfg.MigrationsDir == "" {
		return nil, 0, nil
	}

	var findings []Finding
	checkedFiles := 0
	reverify := buildReverifyCmd(taskID, "db", "")

	if commit != "" {
		files, err := worktree.ListCommitFiles(root, commit, cfg.MigrationsDir)
		if err != nil {
			return nil, 0, err
		}
		for _, file := range files {
			if !strings.EqualFold(stdpath.Ext(file.Path), ".sql") {
				continue
			}
			if changedFiles != nil && !changedFiles[file.Path] {
				continue
			}
			raw, readErr := worktree.ReadCommitBlob(root, file.Blob)
			if readErr != nil {
				return nil, checkedFiles, readErr
			}
			checkedFiles++
			findings = append(findings, auditMigrationSQL(file.Path, raw, reverify)...)
		}
		passed := 0
		if checkedFiles > 0 && countBlockers(findings) == 0 {
			passed = checkedFiles
		}
		return findings, passed, nil
	}

	migRoot := filepath.Join(root, filepath.FromSlash(cfg.MigrationsDir))
	info, err := os.Stat(migRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if !info.IsDir() {
		return nil, 0, nil
	}

	err = filepath.WalkDir(migRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), ".sql") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if changedFiles != nil && !changedFiles[rel] {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		checkedFiles++
		findings = append(findings, auditMigrationSQL(rel, raw, reverify)...)
		return nil
	})
	if err != nil {
		return nil, checkedFiles, err
	}

	passed := 0
	if checkedFiles > 0 && countBlockers(findings) == 0 {
		passed = checkedFiles
	}
	return findings, passed, nil
}

func auditMigrationSQL(rel string, raw []byte, reverify string) []Finding {
	// Skip explicit down-migration files for destructive drop checks.
	lowerName := strings.ToLower(stdpath.Base(rel))
	isDownMigration := strings.Contains(lowerName, ".down.") || strings.HasSuffix(lowerName, "_down.sql")

	var findings []Finding
	content := string(raw)
	lines := strings.Split(content, "\n")
	hasAlter := false
	hasLockTimeout := reLockTimeoutGuard.MatchString(content)

	for idx, rawLine := range lines {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}

		// Allow explicit developer suppression via `-- gasper:allow DB001` on same or previous line.
		prevLine := ""
		if idx > 0 {
			prevLine = lines[idx-1]
		}
		allow := func(code string) bool {
			needle := "gasper:allow " + code
			return strings.Contains(rawLine, needle) || strings.Contains(prevLine, needle)
		}

		if reCreateIndex.MatchString(trimmed) && !reConcurrently.MatchString(trimmed) && !allow("DB001") {
			findings = append(findings, Finding{
				ID:          "DB001_INDEX_LOCK",
				Gate:        "db",
				Severity:    SeverityBlocker,
				File:        rel,
				Line:        lineNo,
				Evidence:    truncateEvidence(trimmed),
				Directive:   fmt.Sprintf("Rewrite line %d in %s to use CREATE INDEX CONCURRENTLY (or add '-- gasper:allow DB001' if targeting SQLite/offline maintenance).", lineNo, rel),
				ReverifyCmd: reverify,
			})
		}

		if !isDownMigration && reDestructiveDrop.MatchString(trimmed) && !allow("DB002") {
			findings = append(findings, Finding{
				ID:          "DB002_DESTRUCTIVE_DROP",
				Gate:        "db",
				Severity:    SeverityBlocker,
				File:        rel,
				Line:        lineNo,
				Evidence:    truncateEvidence(trimmed),
				Directive:   fmt.Sprintf("Avoid destructive DROP/TRUNCATE on line %d of %s in a single-step deploy (use expand-and-contract, or explicitly confirm with '-- gasper:allow DB002').", lineNo, rel),
				ReverifyCmd: reverify,
			})
		}

		if reAddColNotNull.MatchString(trimmed) && !reDefaultClause.MatchString(trimmed) && !allow("DB003") {
			findings = append(findings, Finding{
				ID:          "DB003_NOT_NULL_NO_DEFAULT",
				Gate:        "db",
				Severity:    SeverityBlocker,
				File:        rel,
				Line:        lineNo,
				Evidence:    truncateEvidence(trimmed),
				Directive:   fmt.Sprintf("Add a DEFAULT value or make the new column nullable first on line %d of %s, then backfill and enforce NOT NULL.", lineNo, rel),
				ReverifyCmd: reverify,
			})
		}

		if reAlterTable.MatchString(trimmed) {
			hasAlter = true
		}
	}

	if hasAlter && !hasLockTimeout && !strings.Contains(content, "gasper:allow DB004") {
		findings = append(findings, Finding{
			ID:          "DB004_MISSING_LOCK_TIMEOUT",
			Gate:        "db",
			Severity:    SeverityWarning,
			File:        rel,
			Line:        1,
			Evidence:    "ALTER TABLE without SET lock_timeout guard",
			Directive:   fmt.Sprintf("Consider adding `SET lock_timeout = '2s';` at the top of %s so table locks fail fast instead of queueing production traffic.", rel),
			ReverifyCmd: reverify,
		})
	}
	return findings
}

func truncateEvidence(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 140 {
		return s[:137] + "..."
	}
	return s
}

func countBlockers(findings []Finding) int {
	n := 0
	for _, f := range findings {
		if f.Severity == SeverityBlocker {
			n++
		}
	}
	return n
}
