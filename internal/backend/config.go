package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

const (
	ConfigRelPath   = "gasper/backend.json"
	BaselineRelPath = "gasper/backend-baseline.json"
)

// BenchSpec configures the lightweight concurrent HTTP benchmark for an endpoint.
type BenchSpec struct {
	Requests     int     `json:"requests,omitempty"`
	Concurrency  int     `json:"concurrency,omitempty"`
	MaxP95Ms     float64 `json:"max_p95_ms,omitempty"`
	MaxPayloadKB float64 `json:"max_payload_kb,omitempty"`
}

// EndpointSpec defines a stack-agnostic HTTP contract, auth matrix, and perf budget.
type EndpointSpec struct {
	Name           string            `json:"name"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Actor          string            `json:"actor,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Body           any               `json:"body,omitempty"`
	ExpectStatus   int               `json:"expect_status"`
	RequiredFields []string          `json:"required_fields,omitempty"`
	AuthMatrix     map[string]int    `json:"auth_matrix,omitempty"`
	Bench          *BenchSpec        `json:"bench,omitempty"`
}

// Config is the universal backend gate configuration stored at gasper/backend.json.
type Config struct {
	Version       string                       `json:"version"`
	BaseURL       string                       `json:"base_url,omitempty"`
	MigrationsDir string                       `json:"migrations_dir,omitempty"`
	OpenAPISpec   string                       `json:"openapi_spec,omitempty"`
	Actors        map[string]map[string]string `json:"actors,omitempty"`
	Endpoints     []EndpointSpec               `json:"endpoints,omitempty"`
}

// LoadConfig reads gasper/backend.json if present; if missing, returns an empty
// zero-config struct with auto-detected migrations/openapi paths so static gates
// (db, sec) still work out of the box.
func LoadConfig(root string) (Config, bool, error) {
	cfgPath := filepath.Join(root, filepath.FromSlash(ConfigRelPath))
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return autoDetectConfig(root), false, nil
		}
		return Config{}, false, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("parse %s: %w", ConfigRelPath, err)
	}
	if cfg.MigrationsDir == "" {
		cfg.MigrationsDir = detectMigrationsDir(root)
	}
	if cfg.OpenAPISpec == "" {
		cfg.OpenAPISpec = detectOpenAPISpec(root)
	}
	return cfg, true, nil
}

// LoadConfigAtCommit reads gasper/backend.json and auto-detected paths directly
// from a pinned Git commit when commit is non-empty. When commit is empty, it
// delegates to LoadConfig on the live workspace.
func LoadConfigAtCommit(root, commit string) (Config, bool, error) {
	if commit == "" {
		return LoadConfig(root)
	}
	data, err := worktree.ReadCommitFile(root, commit, ConfigRelPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg, autoErr := autoDetectConfigAtCommit(root, commit)
			return cfg, false, autoErr
		}
		return Config{}, false, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("parse %s: %w", ConfigRelPath, err)
	}
	if cfg.MigrationsDir == "" {
		dir, detectErr := detectMigrationsDirAtCommit(root, commit)
		if detectErr != nil {
			return Config{}, false, detectErr
		}
		cfg.MigrationsDir = dir
	}
	if cfg.OpenAPISpec == "" {
		spec, detectErr := detectOpenAPISpecAtCommit(root, commit)
		if detectErr != nil {
			return Config{}, false, detectErr
		}
		cfg.OpenAPISpec = spec
	}
	return cfg, true, nil
}

// InitConfig auto-detects project layout and writes a starter gasper/backend.json.
func InitConfig(root string, force bool) (string, Config, error) {
	cfgPath := filepath.Join(root, filepath.FromSlash(ConfigRelPath))
	if !force {
		if _, err := os.Stat(cfgPath); err == nil {
			return cfgPath, Config{}, fmt.Errorf("%s already exists (use --force to overwrite)", ConfigRelPath)
		}
	}
	cfg := autoDetectConfig(root)
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://localhost:8080"
	}
	cfg.Actors = map[string]map[string]string{
		"anon":   {},
		"user_a": {"Authorization": "Bearer ${GASPER_USER_A_TOKEN}"},
		"user_b": {"Authorization": "Bearer ${GASPER_USER_B_TOKEN}"},
		"admin":  {"Authorization": "Bearer ${GASPER_ADMIN_TOKEN}"},
	}
	cfg.Endpoints = []EndpointSpec{
		{
			Name:           "health",
			Method:         "GET",
			Path:           "/health",
			ExpectStatus:   200,
			RequiredFields: []string{"status"},
			AuthMatrix:     map[string]int{"anon": 200},
			Bench: &BenchSpec{
				Requests:     40,
				Concurrency:  8,
				MaxP95Ms:     150,
				MaxPayloadKB: 64,
			},
		},
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return "", Config{}, err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", Config{}, err
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		return "", Config{}, err
	}
	return cfgPath, cfg, nil
}

// DetectGates inspects a workspace with zero external calls and returns the
// recommended backend gates for `gasperai route`. Pure frontend repos return nil.
func DetectGates(root string) []string {
	cfg, hasConfig, err := LoadConfig(root)
	if err != nil {
		return nil
	}
	hasDB := cfg.MigrationsDir != "" && hasSQLFiles(filepath.Join(root, filepath.FromSlash(cfg.MigrationsDir)))
	return detectGatesFromConfig(cfg, hasConfig, hasDB)
}

// DetectGatesAtCommit inspects a pinned Git commit without reading live worktree
// files and returns the applicable backend gates along with the resolved config.
// When commit is empty, it falls back to the live workspace.
func DetectGatesAtCommit(root, commit string) ([]string, Config, error) {
	if commit == "" {
		cfg, hasConfig, err := LoadConfig(root)
		if err != nil {
			return nil, Config{}, err
		}
		hasDB := cfg.MigrationsDir != "" && hasSQLFiles(filepath.Join(root, filepath.FromSlash(cfg.MigrationsDir)))
		return detectGatesFromConfig(cfg, hasConfig, hasDB), cfg, nil
	}
	cfg, hasConfig, err := LoadConfigAtCommit(root, commit)
	if err != nil {
		return nil, Config{}, err
	}
	hasDB := false
	if cfg.MigrationsDir != "" {
		hasDB, err = hasSQLFilesAtCommit(root, commit, cfg.MigrationsDir)
		if err != nil {
			return nil, Config{}, err
		}
	}
	return detectGatesFromConfig(cfg, hasConfig, hasDB), cfg, nil
}

func detectGatesFromConfig(cfg Config, hasConfig, hasDB bool) []string {
	var gates []string
	if hasDB {
		gates = append(gates, "db")
	}
	if hasConfig {
		if len(cfg.Endpoints) > 0 || cfg.OpenAPISpec != "" {
			gates = append(gates, "api")
		}
		gates = append(gates, "sec")
		for _, ep := range cfg.Endpoints {
			if ep.Bench != nil {
				gates = append(gates, "bench")
				break
			}
		}
	} else if cfg.OpenAPISpec != "" {
		gates = append(gates, "api", "sec")
	} else if len(gates) > 0 {
		gates = append(gates, "sec")
	}
	return uniqueSortedGates(gates)
}

func uniqueSortedGates(in []string) []string {
	order := []string{"db", "api", "sec", "bench"}
	var out []string
	for _, g := range order {
		if slices.Contains(in, g) {
			out = append(out, g)
		}
	}
	return out
}

var migrationDirCandidates = []string{
	"migrations",
	"db/migrations",
	"prisma/migrations",
	"drizzle",
	"sql/migrations",
	"database/migrations",
}

var openAPISpecCandidates = []string{
	"openapi.json",
	"docs/openapi.json",
	"api/openapi.json",
	"swagger.json",
	"docs/swagger.json",
}

func autoDetectConfig(root string) Config {
	return Config{
		Version:       "1",
		MigrationsDir: detectMigrationsDir(root),
		OpenAPISpec:   detectOpenAPISpec(root),
	}
}

func autoDetectConfigAtCommit(root, commit string) (Config, error) {
	migDir, err := detectMigrationsDirAtCommit(root, commit)
	if err != nil {
		return Config{}, err
	}
	spec, err := detectOpenAPISpecAtCommit(root, commit)
	if err != nil {
		return Config{}, err
	}
	return Config{
		Version:       "1",
		MigrationsDir: migDir,
		OpenAPISpec:   spec,
	}, nil
}

func detectMigrationsDir(root string) string {
	for _, rel := range migrationDirCandidates {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Stat(full); err == nil && info.IsDir() {
			return rel
		}
	}
	return ""
}

func detectMigrationsDirAtCommit(root, commit string) (string, error) {
	for _, rel := range migrationDirCandidates {
		ok, err := worktree.HasCommitDir(root, commit, rel)
		if err != nil {
			return "", err
		}
		if ok {
			return rel, nil
		}
	}
	return "", nil
}

func detectOpenAPISpec(root string) string {
	for _, rel := range openAPISpecCandidates {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			return rel
		}
	}
	return ""
}

func detectOpenAPISpecAtCommit(root, commit string) (string, error) {
	for _, rel := range openAPISpecCandidates {
		ok, err := worktree.HasRegularFile(root, commit, rel)
		if err != nil {
			return "", err
		}
		if ok {
			return rel, nil
		}
	}
	return "", nil
}

func hasSQLFilesAtCommit(root, commit, dir string) (bool, error) {
	files, err := worktree.ListCommitFiles(root, commit, dir)
	if err != nil {
		return false, err
	}
	for _, file := range files {
		if strings.EqualFold(stdpath.Ext(file.Path), ".sql") {
			return true, nil
		}
	}
	return false, nil
}

func hasSQLFiles(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".sql") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// ExpandHeaders substitutes ${ENV_VAR} placeholders from the process environment.
func ExpandHeaders(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = os.ExpandEnv(v)
	}
	return out
}
