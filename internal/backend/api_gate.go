package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

// RunAPIGate executes:
//  1. Live HTTP contract probes against baseURL for every configured endpoint.
//  2. OpenAPI JSON breaking-change diff against git HEAD (when openapi_spec is configured).
func RunAPIGate(root, taskID, baseURL string, cfg Config) ([]Finding, int, error) {
	baseCommit := ""
	if worktree.IsGitRepo(root) {
		baseCommit = "HEAD"
	}
	return RunAPIGateAtCommit(root, taskID, baseURL, baseCommit, "", cfg)
}

// RunAPIGateAtCommit executes live HTTP probes (when baseURL and endpoints are
// configured) and the static OpenAPI JSON diff. When commit is non-empty, the
// current spec is read directly from commit and the previous spec from
// baseCommit via Git objects; Git read errors fail the check while a spec
// absent from baseCommit is treated as newly added.
func RunAPIGateAtCommit(root, taskID, baseURL, baseCommit, commit string, cfg Config) ([]Finding, int, error) {
	var findings []Finding
	passed := 0
	reverify := buildReverifyCmd(taskID, "api", baseURL)

	// 1. Live HTTP contract checks
	if strings.TrimSpace(baseURL) != "" && len(cfg.Endpoints) > 0 {
		client := &http.Client{Timeout: 8 * time.Second}
		for _, ep := range cfg.Endpoints {
			endpointLabel := fmt.Sprintf("%s %s", strings.ToUpper(ep.Method), ep.Path)
			var actorHeaders map[string]string
			if ep.Actor != "" {
				actorHeaders = cfg.Actors[ep.Actor]
			}
			status, body, err := fetchEndpoint(client, baseURL, ep, actorHeaders)
			if err != nil {
				findings = append(findings, Finding{
					ID:          "API000_UNREACHABLE",
					Gate:        "api",
					Severity:    SeverityBlocker,
					Endpoint:    endpointLabel,
					Evidence:    fmt.Sprintf("HTTP request failed: %v", err),
					Directive:   fmt.Sprintf("Start your local backend server at %s and ensure %s responds cleanly.", baseURL, endpointLabel),
					ReverifyCmd: reverify,
				})
				continue
			}

			expected := ep.ExpectStatus
			if expected == 0 {
				expected = http.StatusOK
			}
			if status != expected {
				findings = append(findings, Finding{
					ID:          "API001_STATUS_MISMATCH",
					Gate:        "api",
					Severity:    SeverityBlocker,
					Endpoint:    endpointLabel,
					Evidence:    fmt.Sprintf("Received HTTP %d (expected %d).", status, expected),
					Directive:   fmt.Sprintf("Fix %s handler so it returns HTTP %d (currently returning %d).", endpointLabel, expected, status),
					ReverifyCmd: reverify,
				})
				continue
			}

			if len(ep.RequiredFields) > 0 {
				var parsed any
				if err := json.Unmarshal(body, &parsed); err != nil {
					findings = append(findings, Finding{
						ID:          "API002_INVALID_JSON",
						Gate:        "api",
						Severity:    SeverityBlocker,
						Endpoint:    endpointLabel,
						Evidence:    fmt.Sprintf("Response body is not valid JSON: %v", err),
						Directive:   fmt.Sprintf("Ensure %s returns a valid JSON response matching required fields: %s.", endpointLabel, strings.Join(ep.RequiredFields, ", ")),
						ReverifyCmd: reverify,
					})
					continue
				}
				missing := findMissingFields(parsed, ep.RequiredFields)
				if len(missing) > 0 {
					findings = append(findings, Finding{
						ID:          "API002_MISSING_FIELD",
						Gate:        "api",
						Severity:    SeverityBlocker,
						Endpoint:    endpointLabel,
						Evidence:    fmt.Sprintf("Missing required JSON field(s): %s", strings.Join(missing, ", ")),
						Directive:   fmt.Sprintf("Restore or include required JSON field(s) [%s] in the response of %s to avoid breaking clients.", strings.Join(missing, ", "), endpointLabel),
						ReverifyCmd: reverify,
					})
					continue
				}
			}
			passed++
		}
	}

	// 2. OpenAPI JSON breaking-change diff against the comparison commit
	if cfg.OpenAPISpec != "" && strings.HasSuffix(strings.ToLower(cfg.OpenAPISpec), ".json") {
		var curRaw []byte
		var err error
		if commit != "" {
			curRaw, err = worktree.ReadCommitFile(root, commit, cfg.OpenAPISpec)
			if err != nil {
				return nil, 0, fmt.Errorf("read OpenAPI spec %q from commit %s: %w", cfg.OpenAPISpec, commit, err)
			}
		} else {
			specPath := filepath.Join(root, filepath.FromSlash(cfg.OpenAPISpec))
			curRaw, err = os.ReadFile(specPath)
			if err != nil {
				return nil, 0, fmt.Errorf("read OpenAPI spec: %w", err)
			}
		}
		var prevRaw []byte
		if baseCommit == "" {
			if commit != "" {
				return nil, 0, fmt.Errorf("read base OpenAPI spec %q: missing comparison base commit", cfg.OpenAPISpec)
			}
			prevRaw = []byte("{}")
		} else {
			prevRaw, err = worktree.ReadCommitFile(root, baseCommit, cfg.OpenAPISpec)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					prevRaw = []byte("{}") // A genuinely new spec has no earlier contract.
				} else {
					return nil, 0, fmt.Errorf("read base OpenAPI spec %q from commit %s: %w", cfg.OpenAPISpec, baseCommit, err)
				}
			}
		}
		oaFindings, err := CompareOpenAPIJSON(prevRaw, curRaw, cfg.OpenAPISpec, reverify)
		if err != nil {
			return nil, 0, err
		}
		findings = append(findings, oaFindings...)
		if len(oaFindings) == 0 {
			passed++
		}
	}

	return findings, passed, nil
}

// CompareOpenAPIJSON detects breaking changes between two OpenAPI 3.x JSON documents:
// removed paths, removed HTTP methods, or removed schema properties in components.schemas.
func CompareOpenAPIJSON(oldJSON, newJSON []byte, specFile, reverify string) ([]Finding, error) {
	var oldDoc, newDoc map[string]any
	if err := json.Unmarshal(oldJSON, &oldDoc); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(newJSON, &newDoc); err != nil {
		return nil, err
	}

	var findings []Finding

	// Check removed paths and methods
	oldPaths, _ := oldDoc["paths"].(map[string]any)
	newPaths, _ := newDoc["paths"].(map[string]any)
	pathKeys := sortedKeys(oldPaths)
	for _, p := range pathKeys {
		oldMethods, ok := oldPaths[p].(map[string]any)
		if !ok {
			continue
		}
		newMethods, exists := newPaths[p].(map[string]any)
		if !exists {
			findings = append(findings, Finding{
				ID:          "API003_BREAKING_OPENAPI",
				Gate:        "api",
				Severity:    SeverityBlocker,
				File:        specFile,
				Endpoint:    p,
				Evidence:    fmt.Sprintf("Path %q was removed from %s.", p, specFile),
				Directive:   fmt.Sprintf("Restore path %q in %s or version the endpoint (e.g. /v2) to prevent breaking existing clients.", p, specFile),
				ReverifyCmd: reverify,
			})
			continue
		}
		for _, m := range sortedKeys(oldMethods) {
			if _, ok := newMethods[m]; !ok {
				ep := fmt.Sprintf("%s %s", strings.ToUpper(m), p)
				findings = append(findings, Finding{
					ID:          "API003_BREAKING_OPENAPI",
					Gate:        "api",
					Severity:    SeverityBlocker,
					File:        specFile,
					Endpoint:    ep,
					Evidence:    fmt.Sprintf("Operation %s was removed from %s.", ep, specFile),
					Directive:   fmt.Sprintf("Restore %s in %s or deprecate it instead of removing it directly.", ep, specFile),
					ReverifyCmd: reverify,
				})
			}
		}
	}

	// Check removed properties in components.schemas
	oldSchemas := nestedMap(oldDoc, "components", "schemas")
	newSchemas := nestedMap(newDoc, "components", "schemas")
	for _, schemaName := range sortedKeys(oldSchemas) {
		oldProps := nestedMap(oldSchemas, schemaName, "properties")
		if len(oldProps) == 0 {
			continue
		}
		newProps := nestedMap(newSchemas, schemaName, "properties")
		for _, prop := range sortedKeys(oldProps) {
			if _, ok := newProps[prop]; !ok {
				findings = append(findings, Finding{
					ID:          "API003_BREAKING_OPENAPI",
					Gate:        "api",
					Severity:    SeverityBlocker,
					File:        specFile,
					Evidence:    fmt.Sprintf("Schema %q removed property %q in %s.", schemaName, prop, specFile),
					Directive:   fmt.Sprintf("Keep property %q on schema %q (mark deprecated if retiring) so frontend/mobile clients do not break.", prop, schemaName),
					ReverifyCmd: reverify,
				})
			}
		}
	}

	return findings, nil
}

func fetchEndpoint(client *http.Client, baseURL string, ep EndpointSpec, actorHeaders map[string]string) (int, []byte, error) {
	method := strings.ToUpper(strings.TrimSpace(ep.Method))
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader
	if ep.Body != nil {
		raw, err := json.Marshal(ep.Body)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	url := strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(ep.Path, "/")
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return 0, nil, err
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
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	return resp.StatusCode, body, err
}

func findMissingFields(parsed any, fields []string) []string {
	var missing []string
	for _, path := range fields {
		if !hasJSONPath(parsed, strings.Split(path, ".")) {
			missing = append(missing, path)
		}
	}
	return missing
}

func hasJSONPath(cur any, parts []string) bool {
	if len(parts) == 0 {
		return true
	}
	switch v := cur.(type) {
	case map[string]any:
		next, ok := v[parts[0]]
		if !ok {
			return false
		}
		return hasJSONPath(next, parts[1:])
	case []any:
		if len(v) == 0 {
			return false
		}
		return hasJSONPath(v[0], parts)
	default:
		return false
	}
}

func nestedMap(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
