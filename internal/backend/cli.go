package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

const backendUsage = `Usage:
  gasperai backend init [--force]
  gasperai backend check [TASK_ID] [--base REF] [--only db,api,sec,bench] [--url URL] [--changed-only] [--save-baseline]
`

// RunCLI handles `gasperai backend <subcommand> ...`.
func RunCLI(root string, args []string, stdout io.Writer) (int, error) {
	return RunCLIWithBase(root, "", args, stdout)
}

func RunCLIWithBase(root, base string, args []string, stdout io.Writer) (int, error) {
	return RunCLIAtCommit(root, base, "", args, stdout)
}

// RunCLIAtCommit executes backend subcommands, pinning static migration reads,
// config loading, and comparison diffs to commit when commit is non-empty.
func RunCLIAtCommit(root, base, commit string, args []string, stdout io.Writer) (int, error) {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		fmt.Fprint(stdout, backendUsage)
		return 0, nil
	}
	switch args[0] {
	case "init":
		return runInit(root, args[1:], stdout)
	case "check":
		return runCheck(root, base, commit, args[1:], stdout)
	default:
		return 2, fmt.Errorf("unknown backend subcommand %q\n%s", args[0], backendUsage)
	}
}

func runInit(root string, args []string, stdout io.Writer) (int, error) {
	force := false
	for _, arg := range args {
		if arg == "--force" {
			force = true
			continue
		}
		return 2, fmt.Errorf("unknown backend init argument %q\n%s", arg, backendUsage)
	}
	path, cfg, err := InitConfig(root, force)
	if err != nil {
		return 1, err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{
		"status":         "initialized",
		"config_path":    path,
		"migrations_dir": cfg.MigrationsDir,
		"openapi_spec":   cfg.OpenAPISpec,
		"base_url":       cfg.BaseURL,
	}); err != nil {
		return 1, err
	}
	return 0, nil
}

func runCheck(root, base, commit string, args []string, stdout io.Writer) (int, error) {
	var taskID, onlySpec, urlOverride string
	saveBaseline := false
	changedOnly := false

	for i := 0; i < len(args); {
		switch args[i] {
		case "--only":
			if i+1 >= len(args) {
				return 2, errors.New("--only requires a comma-separated list of gates (db,api,sec,bench)")
			}
			onlySpec = args[i+1]
			i += 2
		case "--url":
			if i+1 >= len(args) {
				return 2, errors.New("--url requires a base URL (e.g. http://localhost:8080)")
			}
			urlOverride = args[i+1]
			i += 2
		case "--base":
			if i+1 >= len(args) {
				return 2, errors.New("--base requires a Git ref")
			}
			base = args[i+1]
			i += 2
		case "--changed-only":
			changedOnly = true
			i++
		case "--save-baseline":
			saveBaseline = true
			i++
		default:
			if taskID == "" && args[i] != "" && args[i][0] != '-' {
				taskID = args[i]
				i++
				continue
			}
			return 2, fmt.Errorf("unknown backend check argument %q\n%s", args[i], backendUsage)
		}
	}

	cfg, _, err := LoadConfigAtCommit(root, commit)
	if err != nil {
		return 1, err
	}

	headRef := "HEAD"
	if commit != "" {
		headRef = commit
	}
	baseCommit, err := worktree.MergeBase(root, headRef, base)
	if err != nil {
		return 1, err
	}
	var changedFiles map[string]bool
	if changedOnly {
		if commit != "" {
			changedFiles, err = worktree.ChangedFilesBetween(root, baseCommit, commit)
		} else {
			changedFiles, err = worktree.ChangedFiles(root, baseCommit)
		}
		if err != nil {
			return 1, err
		}
	}

	baseURL := strings.TrimSpace(urlOverride)
	if baseURL == "" {
		baseURL = strings.TrimSpace(cfg.BaseURL)
	}

	gates, err := resolveGates(onlySpec, baseURL, cfg)
	if err != nil {
		return 2, err
	}

	report := Report{
		TaskID:     taskID,
		GatesRun:   gates,
		BaseCommit: baseCommit,
		GateStatus: make(map[string]string, len(gates)),
		GateSource: make(map[string]string, len(gates)),
	}

	for _, g := range gates {
		var findings []Finding
		var passed int
		switch g {
		case "db":
			findings, passed, err = RunDBGateAtCommit(root, taskID, commit, cfg, changedFiles)
			if commit != "" {
				report.GateSource[g] = SourceCommit
			} else {
				report.GateSource[g] = SourceWorktree
			}
		case "api":
			findings, passed, err = RunAPIGateAtCommit(root, taskID, baseURL, baseCommit, commit, cfg)
			gateSource, checkSources := apiGateProvenance(baseURL, commit, cfg)
			if gateSource != "" {
				report.GateSource[g] = gateSource
			}
			recordCheckSources(&report, checkSources)
		case "sec":
			var details SecGateDetails
			findings, passed, details, err = RunSecGateAtCommit(root, taskID, baseURL, commit, cfg, changedFiles)
			if err == nil {
				gateSource, checkSources := secGateProvenance(commit, details)
				if gateSource != "" {
					report.GateSource[g] = gateSource
				}
				recordCheckSources(&report, checkSources)
			}
		case "bench":
			findings, report.BenchMetrics, passed, err = RunBenchGate(root, taskID, baseURL, cfg, saveBaseline)
			report.GateSource[g] = SourceExternalHTTP
		}
		if err != nil {
			findings = append(findings, Finding{
				ID: "GATE_EXECUTION_FAILED", Gate: g, Severity: SeverityBlocker,
				Evidence: err.Error(), Directive: "Resolve the gate execution error and rerun the check.",
				ReverifyCmd: buildReverifyCmd(taskID, g, baseURL),
			})
		}
		status := "SKIPPED"
		switch {
		case countBlockers(findings) > 0:
			status = "FAIL"
		case passed > 0 && !needsLiveURL(g, baseURL, cfg):
			status = "PASS"
		}
		report.GateStatus[g] = status
		report.Findings = append(report.Findings, findings...)
		report.Summary.Passed += passed
	}
	report.Finalize()

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		return 1, err
	}
	if report.Status == "FAIL" {
		return 1, nil
	}
	return 0, nil
}

func resolveGates(onlySpec, baseURL string, cfg Config) ([]string, error) {
	valid := []string{"db", "api", "sec", "bench"}
	if strings.TrimSpace(onlySpec) != "" {
		var selected []string
		for _, part := range strings.Split(onlySpec, ",") {
			g := strings.ToLower(strings.TrimSpace(part))
			if g == "" {
				continue
			}
			if !slices.Contains(valid, g) {
				return nil, fmt.Errorf("unknown backend gate %q (allowed: db, api, sec, bench)", g)
			}
			if !slices.Contains(selected, g) {
				selected = append(selected, g)
			}
		}
		if len(selected) == 0 {
			return nil, errors.New("--only requires at least one gate (db, api, sec, bench)")
		}
		return uniqueSortedGates(selected), nil
	}

	var gates []string
	if cfg.MigrationsDir != "" {
		gates = append(gates, "db")
	}
	if baseURL != "" && len(cfg.Endpoints) > 0 || cfg.OpenAPISpec != "" {
		gates = append(gates, "api")
	}
	gates = append(gates, "sec")
	if baseURL != "" {
		for _, ep := range cfg.Endpoints {
			if ep.Bench != nil {
				gates = append(gates, "bench")
				break
			}
		}
	}
	return uniqueSortedGates(gates), nil
}

func needsLiveURL(gate, baseURL string, cfg Config) bool {
	if baseURL != "" {
		return false
	}
	for _, endpoint := range cfg.Endpoints {
		if gate == "api" || (gate == "sec" && len(endpoint.AuthMatrix) > 0) || (gate == "bench" && endpoint.Bench != nil) {
			return true
		}
	}
	return false
}

func apiGateProvenance(baseURL, commit string, cfg Config) (string, map[string]string) {
	hasHTTP := strings.TrimSpace(baseURL) != "" && len(cfg.Endpoints) > 0
	hasSpec := cfg.OpenAPISpec != "" && strings.HasSuffix(strings.ToLower(cfg.OpenAPISpec), ".json")
	specSource := SourceWorktree
	if commit != "" {
		specSource = SourceCommit
	}
	checks := map[string]string{}
	if hasHTTP {
		checks["api.http"] = SourceExternalHTTP
	}
	if hasSpec {
		checks["api.openapi"] = specSource
	}
	switch {
	case hasHTTP && hasSpec:
		return specSource + "+" + SourceExternalHTTP, checks
	case hasHTTP:
		return SourceExternalHTTP, checks
	case hasSpec:
		return specSource, checks
	default:
		return "", nil
	}
}

func recordCheckSources(report *Report, sources map[string]string) {
	if len(sources) == 0 {
		return
	}
	if report.CheckSource == nil {
		report.CheckSource = make(map[string]string, len(sources))
	}
	for k, v := range sources {
		report.CheckSource[k] = v
	}
}

func secGateProvenance(commit string, details SecGateDetails) (string, map[string]string) {
	staticSource := SourceWorktree
	if commit != "" {
		staticSource = SourceCommit
	}
	checks := map[string]string{}
	if details.ScannedFiles > 0 {
		checks["sec.secrets"] = staticSource
	} else {
		checks["sec.secrets"] = SourceSkipped
	}
	hasHTTP := details.HTTPProbes > 0
	if hasHTTP {
		checks["sec.http"] = SourceExternalHTTP
	}
	switch {
	case details.ScannedFiles > 0 && hasHTTP:
		return staticSource + "+" + SourceExternalHTTP, checks
	case details.ScannedFiles > 0:
		return staticSource, checks
	case hasHTTP:
		return SourceExternalHTTP, checks
	default:
		return "", checks
	}
}
