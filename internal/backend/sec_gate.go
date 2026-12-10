package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	stdpath "path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type secretRule struct {
	name string
	re   *regexp.Regexp
}

var secretRules = []secretRule{
	{name: "AWS Access Key", re: regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{name: "GitHub Token", re: regexp.MustCompile(`\b(?:ghp_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9_]{22,})\b`)},
	{name: "Stripe Live Secret", re: regexp.MustCompile(`\bsk_live_[A-Za-z0-9]{20,}\b`)},
	{name: "Slack Token", re: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)},
	{name: "Private Key PEM", re: regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----`)},
	{name: "Hardcoded Secret Assignment", re: regexp.MustCompile(`(?i)\b(?:api_key|secret_key|jwt_secret|db_password|private_key)\s*[:=]\s*["'][A-Za-z0-9_\-\/+=]{16,}["']`)},
}

var skipSecDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	".next":        true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
}

// SecGateDetails reports which sub-checks actually ran inside RunSecGateAtCommit.
type SecGateDetails struct {
	ScannedFiles int
	HTTPProbes   int
}

// RunSecGate performs:
//  1. Static secret scanning across workspace source files (zero external tools).
//  2. Dynamic HTTP Auth / BOLA matrix probing when base_url and auth_matrix are configured.
//
// When changedFiles is non-nil (--changed-only), static scanning only checks files in changedFiles.
func RunSecGate(root, taskID, baseURL string, cfg Config, changedFiles map[string]bool) ([]Finding, int, error) {
	findings, passed, _, err := RunSecGateAtCommit(root, taskID, baseURL, "", cfg, changedFiles)
	return findings, passed, err
}

// RunSecGateAtCommit runs static secret scanning against commit blobs in a single
// batched Git stream when commit is non-empty, preserving live worktree reads
// when commit is empty, followed by optional dynamic HTTP Auth / BOLA probing.
func RunSecGateAtCommit(root, taskID, baseURL, commit string, cfg Config, changedFiles map[string]bool) ([]Finding, int, SecGateDetails, error) {
	var findings []Finding
	var details SecGateDetails
	passed := 0
	reverify := buildReverifyCmd(taskID, "sec", baseURL)

	// 1. Static secret scan
	var staticFindings []Finding
	var scannedFiles int
	var err error
	if commit != "" {
		staticFindings, scannedFiles, err = scanSecretsAtCommit(root, commit, reverify, changedFiles)
	} else {
		staticFindings, scannedFiles, err = scanSecrets(root, reverify, changedFiles)
	}
	if err != nil {
		return nil, 0, details, err
	}
	details.ScannedFiles = scannedFiles
	findings = append(findings, staticFindings...)
	if scannedFiles > 0 && countBlockers(staticFindings) == 0 {
		passed++
	}

	// 2. Dynamic Auth / BOLA Matrix
	if strings.TrimSpace(baseURL) != "" {
		client := &http.Client{Timeout: 8 * time.Second}
		for _, ep := range cfg.Endpoints {
			if len(ep.AuthMatrix) == 0 {
				continue
			}
			actors := make([]string, 0, len(ep.AuthMatrix))
			for a := range ep.AuthMatrix {
				actors = append(actors, a)
			}
			sort.Strings(actors)

			for _, actor := range actors {
				details.HTTPProbes++
				expectedStatus := ep.AuthMatrix[actor]
				status, probeErr := probeEndpoint(client, baseURL, ep, cfg.Actors[actor])
				endpointLabel := fmt.Sprintf("%s %s", strings.ToUpper(ep.Method), ep.Path)
				if probeErr != nil {
					findings = append(findings, Finding{
						ID:          "SEC000_PROBE_ERROR",
						Gate:        "sec",
						Severity:    SeverityBlocker,
						Endpoint:    endpointLabel,
						Evidence:    fmt.Sprintf("actor=%q request failed: %v", actor, probeErr),
						Directive:   fmt.Sprintf("Ensure the backend server is reachable at %s and %s handles requests cleanly.", baseURL, endpointLabel),
						ReverifyCmd: reverify,
					})
					continue
				}
				if status == expectedStatus {
					passed++
					continue
				}

				id := "SEC003_AUTH_BYPASS"
				directive := fmt.Sprintf("Enforce authentication middleware on %s so actor %q receives HTTP %d instead of %d.", endpointLabel, actor, expectedStatus, status)
				if actor != "anon" && (expectedStatus == http.StatusForbidden || expectedStatus == http.StatusNotFound) && status >= 200 && status < 300 {
					id = "SEC002_BOLA_LEAK"
					directive = fmt.Sprintf("Enforce object-level ownership/tenant authorization on %s so actor %q cannot access another user's resource (expected HTTP %d, got %d).", endpointLabel, actor, expectedStatus, status)
				}
				findings = append(findings, Finding{
					ID:          id,
					Gate:        "sec",
					Severity:    SeverityBlocker,
					Endpoint:    endpointLabel,
					Evidence:    fmt.Sprintf("Actor %q received HTTP %d (expected %d).", actor, status, expectedStatus),
					Directive:   directive,
					ReverifyCmd: reverify,
				})
			}
		}
	}

	return findings, passed, details, nil
}

func scanSecretsAtCommit(root, commit, reverify string, changedFiles map[string]bool) ([]Finding, int, error) {
	files, err := worktree.ListCommitFiles(root, commit, "")
	if err != nil {
		return nil, 0, err
	}
	eligible := make([]worktree.CommitFile, 0, len(files))
	for _, f := range files {
		if changedFiles != nil && !changedFiles[f.Path] {
			continue
		}
		if shouldSkipSecPath(f.Path) {
			continue
		}
		if f.Size <= 0 || f.Size > 512*1024 {
			continue
		}
		eligible = append(eligible, f)
	}
	if len(eligible) == 0 {
		return nil, 0, nil
	}

	var findings []Finding
	scanned := 0
	err = worktree.ForEachCommitBlob(root, eligible, func(f worktree.CommitFile, raw []byte) error {
		if len(raw) == 0 || bytes.IndexByte(raw, 0) >= 0 {
			return nil
		}
		scanned++
		findings = append(findings, scanSecretContent(f.Path, raw, reverify)...)
		return nil
	})
	return findings, scanned, err
}

func scanSecrets(root, reverify string, changedFiles map[string]bool) ([]Finding, int, error) {
	var findings []Finding
	scanned := 0

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipSecDirs[name] {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(root, path)
			relSlash := filepath.ToSlash(rel)
			if relSlash == "gasper/changes" || strings.HasPrefix(relSlash, ".gasperai") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if changedFiles != nil && !changedFiles[rel] {
			return nil
		}
		if shouldSkipSecPath(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 || info.Size() > 512*1024 {
			return nil
		}

		raw, err := os.ReadFile(path)
		if err != nil || bytes.IndexByte(raw, 0) >= 0 {
			return nil
		}
		scanned++
		findings = append(findings, scanSecretContent(rel, raw, reverify)...)
		return nil
	})
	return findings, scanned, err
}

func shouldSkipSecPath(relSlash string) bool {
	if relSlash == "gasper/changes" || strings.HasPrefix(relSlash, "gasper/changes/") || strings.HasPrefix(relSlash, ".gasperai") {
		return true
	}
	parts := strings.Split(relSlash, "/")
	for _, seg := range parts[:len(parts)-1] {
		if skipSecDirs[seg] {
			return true
		}
	}
	lower := strings.ToLower(parts[len(parts)-1])
	return strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg") ||
		strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".db") ||
		strings.HasSuffix(lower, ".sqlite") || strings.HasSuffix(lower, ".lock") ||
		lower == "package-lock.json" || lower == "go.sum"
}

func scanSecretContent(rel string, raw []byte, reverify string) []Finding {
	sev := SeverityBlocker
	if isTestFile(rel) {
		sev = SeverityWarning
	}
	var findings []Finding
	lines := strings.Split(string(raw), "\n")
	for idx, line := range lines {
		if strings.Contains(line, "gasper:allow SEC001") {
			continue
		}
		// Skip placeholders like ${VAR} or example/dummy values
		if strings.Contains(line, "${") || strings.Contains(strings.ToLower(line), "example") {
			continue
		}
		for _, rule := range secretRules {
			if rule.re.MatchString(line) {
				findings = append(findings, Finding{
					ID:          "SEC001_HARDCODED_SECRET",
					Gate:        "sec",
					Severity:    sev,
					File:        rel,
					Line:        idx + 1,
					Evidence:    fmt.Sprintf("%s detected on line %d (value redacted)", rule.name, idx+1),
					Directive:   fmt.Sprintf("Remove hardcoded %s at %s:%d, rotate the credential if real, and load it from an environment variable.", rule.name, rel, idx+1),
					ReverifyCmd: reverify,
				})
				break
			}
		}
	}
	return findings
}

func isTestFile(relSlash string) bool {
	lower := strings.ToLower(relSlash)
	if strings.Contains(lower, "/__tests__/") || strings.Contains(lower, "/testdata/") || strings.HasPrefix(lower, "testdata/") {
		return true
	}
	base := stdpath.Base(lower)
	return strings.HasSuffix(base, "_test.go") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.")
}

func probeEndpoint(client *http.Client, baseURL string, ep EndpointSpec, actorHeaders map[string]string) (int, error) {
	method := strings.ToUpper(strings.TrimSpace(ep.Method))
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader
	if ep.Body != nil {
		raw, err := json.Marshal(ep.Body)
		if err != nil {
			return 0, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	url := strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(ep.Path, "/")
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return 0, err
	}
	if ep.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range ExpandHeaders(ep.Headers) {
		req.Header.Set(k, v)
	}
	for k, v := range ExpandHeaders(actorHeaders) {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}
