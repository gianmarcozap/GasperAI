package workflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/backend"
	"github.com/gianmarcozap/GasperAI/internal/frontend"
	"github.com/gianmarcozap/GasperAI/internal/worktree"
)

type gateReceipt struct {
	Candidate     string            `json:"candidate"`
	Base          string            `json:"base_commit"`
	BackendConfig string            `json:"backend_config,omitempty"`
	Backend       map[string]string `json:"backend,omitempty"`
	BackendSource map[string]string `json:"backend_source,omitempty"`
	BackendChecks map[string]string `json:"backend_check_source,omitempty"`
	Frontend      *frontend.Report  `json:"frontend,omitempty"`
	StartedAt     time.Time         `json:"started_at"`
}

// RunGate resolves named checks through task state. An unnamed check runs
// directly in the caller's checkout and does not record task evidence.
func RunGate(root, kind string, args []string, out io.Writer) (exitCode int, resultErr error) {
	run := backend.RunCLIWithBase
	if kind == "frontend" {
		run = frontend.RunCLIWithBase
	}
	options := inspectGateArguments(args)
	id := options.task
	if id == "" {
		return run(root, "", args, out)
	}
	if !taskID.MatchString(id) || !filepath.IsLocal(id) {
		return 2, fmt.Errorf("invalid task ID %q", id)
	}
	owner, dir, err := findTaskDirectory(root, id)
	if err != nil {
		return 1, err
	}
	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 1, fmt.Errorf("task %q not found; omit the task ID for a standalone check", id)
		}
		return 1, err
	}
	checkout, err := taskCheckout(owner, task)
	if err != nil {
		return 1, err
	}
	candidate, err := worktree.CleanCommit(checkout)
	if err != nil {
		return 1, err
	}
	base := task.BaseBranch
	if options.base != "" {
		base = options.base
	}
	if base == "" {
		base = deliveryBase(checkout, task)
	}
	start := time.Now().UTC()
	receipt := gateReceipt{Candidate: candidate, StartedAt: start}
	if candidate != "" && base != "" {
		if initialBase, err := worktree.MergeBase(checkout, candidate, base); err == nil {
			receipt.Base = initialBase
		}
	}
	var runErr error
	code := 1
	if kind == "backend" && candidate != "" {
		receipt.BackendConfig, _, runErr = backendConfigDigest(checkout)
	}
	var output bytes.Buffer
	if runErr == nil {
		if candidate != "" {
			if kind == "backend" {
				code, runErr = backend.RunCLIAtCommit(checkout, task.BaseBranch, candidate, args, &output)
			} else {
				code, runErr = frontend.RunCLIAtCommit(checkout, task.BaseBranch, candidate, args, &output)
			}
		} else {
			code, runErr = run(checkout, task.BaseBranch, args, &output)
		}
	}
	// Persist the outcome even when a caller closes its output pipe.
	defer func() {
		if _, err := io.Copy(out, bytes.NewReader(output.Bytes())); err != nil {
			exitCode, resultErr = 1, errors.Join(resultErr, err)
		}
	}()
	if candidate == "" || code == 2 || (options.saveBaseline && code == 0 && runErr == nil) {
		return code, runErr
	}
	var receiptErr error
	if runErr == nil {
		receiptErr = receipt.readReport(kind, output.Bytes())
		if receiptErr == nil && (options.saveBaseline || receipt.Base == "") {
			receipt.stripPassesForBaselineFailure(checkout, kind, base, options)
		}
	} else {
		receiptErr = receipt.recordFailure(checkout, kind, base, options)
	}
	if receiptErr == nil && (receipt.Base != "" || runErr != nil || code != 0) {
		if kind == "backend" && runErr == nil {
			actual, _, digestErr := backendConfigDigest(checkout)
			if digestErr != nil || actual != receipt.BackendConfig {
				receipt.Backend = map[string]string{"*": "FAIL"}
				runErr = errors.Join(runErr, digestErr, errors.New("backend configuration changed during the gate; rerun it"))
				code = 1
			}
		}
		receiptErr = storeGateReceipt(checkout, dir, kind, base, options, receipt)
	}
	if receiptErr != nil {
		return 1, errors.Join(runErr, receiptErr)
	}
	return code, runErr
}

type gateArguments struct {
	task, base, frontendDir, only string
	saveBaseline                  bool
}

func inspectGateArguments(args []string) gateArguments {
	var options gateArguments
	if len(args) < 2 || args[0] != "check" {
		return options
	}
	for i := 1; i < len(args); i++ {
		key := args[i]
		switch key {
		case "--base", "--dir", "--only", "--url":
			if i+1 == len(args) {
				return options
			}
			i++
			switch key {
			case "--base":
				options.base = args[i]
			case "--dir":
				options.frontendDir = args[i]
			case "--only":
				options.only = args[i]
			}
		case "--save-baseline":
			options.saveBaseline = true
		default:
			if options.task == "" && args[i] != "" && !strings.HasPrefix(args[i], "-") {
				options.task = args[i]
			}
		}
	}
	return options
}

func storeGateReceipt(root, dir, kind, base string, options gateArguments, receipt gateReceipt) error {
	evidence := filepath.Join(dir, "gates")
	if err := requireUnredirected(evidence); err != nil {
		return err
	}
	if err := os.MkdirAll(evidence, 0o700); err != nil {
		return err
	}
	after, err := worktree.CleanCommit(root)
	if err != nil || after != receipt.Candidate {
		failed := gateReceipt{
			Candidate: receipt.Candidate, Base: receipt.Base, BackendConfig: receipt.BackendConfig,
			BackendSource: receipt.BackendSource, BackendChecks: receipt.BackendChecks, StartedAt: receipt.StartedAt,
		}
		if recErr := failed.recordFailure(root, kind, base, options); recErr == nil {
			_ = writeJSON(evidence, "", failed)
		}
		if err != nil {
			return err
		}
		return errors.New("the task checkout changed during the gate; rerun it on the committed candidate")
	}
	return writeJSON(evidence, "", receipt)
}

func (receipt *gateReceipt) readReport(kind string, raw []byte) error {
	if kind == "backend" {
		var report backend.Report
		if err := json.Unmarshal(raw, &report); err != nil {
			return err
		}
		if report.BaseCommit != "" {
			receipt.Base = report.BaseCommit
		}
		receipt.Backend, receipt.BackendSource, receipt.BackendChecks = report.GateStatus, report.GateSource, report.CheckSource
	} else {
		var report frontend.Report
		if err := json.Unmarshal(raw, &report); err != nil {
			return err
		}
		if !filepath.IsLocal(report.FrontendDir) {
			return errors.New("task frontend checks must run inside the task checkout")
		}
		if report.BaseCommit != "" {
			receipt.Base = report.BaseCommit
		}
		receipt.Frontend = &report
	}
	return nil
}

func (receipt *gateReceipt) stripPassesForBaselineFailure(root, kind, base string, options gateArguments) {
	if kind == "backend" {
		filtered := map[string]string{}
		sources := map[string]string{}
		checks := map[string]string{}
		for gate, status := range receipt.Backend {
			if status != "PASS" {
				filtered[gate] = status
				if src := receipt.BackendSource[gate]; src != "" {
					sources[gate] = src
				}
				for key, src := range receipt.BackendChecks {
					if key == gate || strings.HasPrefix(key, gate+".") {
						checks[key] = src
					}
				}
			}
		}
		receipt.BackendSource, receipt.BackendChecks = sources, checks
		if len(filtered) > 0 {
			receipt.Backend = filtered
			return
		}
		_ = receipt.recordFailure(root, kind, base, options)
		return
	}
	if receipt.Frontend == nil || receipt.Frontend.Status == "PASS" {
		_ = receipt.recordFailure(root, kind, base, options)
	}
}

func (receipt *gateReceipt) recordFailure(root, kind, base string, options gateArguments) error {
	if receipt.Base == "" {
		if mergeBase, err := worktree.MergeBase(root, receipt.Candidate, base); err == nil {
			receipt.Base = mergeBase
		}
	}
	if kind == "backend" {
		receipt.Backend = map[string]string{}
		if strings.TrimSpace(options.only) == "" {
			receipt.Backend["*"] = "FAIL"
		} else {
			for _, gate := range strings.Split(options.only, ",") {
				receipt.Backend[strings.ToLower(strings.TrimSpace(gate))] = "FAIL"
			}
		}
		return nil
	}
	relDir, _, err := frontend.DetectFrontendDirAtCommit(root, receipt.Candidate, options.frontendDir)
	if err != nil {
		dir := options.frontendDir
		if dir == "" {
			dir, _ = frontend.DetectFrontendDir(root, "")
		} else if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		relative, _ := filepath.Rel(root, dir)
		relDir = filepath.ToSlash(relative)
	}
	receipt.Frontend = &frontend.Report{FrontendDir: relDir, Status: "FAIL"}
	return nil
}

func backendConfigDigest(root string) (string, bool, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(backend.ConfigRelPath)))
	if errors.Is(err, os.ErrNotExist) {
		return "automatic", false, nil
	}
	if err != nil {
		return "", false, err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), true, nil
}

func assessGates(root, dir, taskID string, changed map[string]bool, report *deliveryReport) error {
	var (
		backendGates []string
		cfg          backend.Config
		backendReady = true
	)
	configDigest, hasConfig, err := backendConfigDigest(root)
	if err != nil {
		report.Requirements = append(report.Requirements, deliveryRequirement{
			"backend:policy", "failed", "fix gasper/backend.json and rerun the applicable backend gates",
		})
		backendReady = false
	}
	if backendReady && hasConfig {
		tracked, err := worktree.HasRegularFile(root, report.Candidate, backend.ConfigRelPath)
		if err != nil {
			report.Requirements = append(report.Requirements, deliveryRequirement{
				"backend:policy", "failed",
				fmt.Sprintf("unable to read %s from commit %s (%v); verify repository integrity and rerun the applicable backend gates", backend.ConfigRelPath, report.Candidate, err),
			})
			backendReady = false
		} else if !tracked {
			report.Requirements = append(report.Requirements, deliveryRequirement{
				"backend:policy", "uncommitted",
				"remove the local override or commit gasper/backend.json with environment placeholders for credentials",
			})
		}
	}
	if backendReady {
		backendGates, cfg, err = backend.DetectGatesAtCommit(root, report.Candidate)
		if err != nil {
			var syntaxErr *json.SyntaxError
			var typeErr *json.UnmarshalTypeError
			if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
				report.Requirements = append(report.Requirements, deliveryRequirement{
					"backend:policy", "failed", "fix gasper/backend.json and rerun the applicable backend gates",
				})
			} else {
				report.Requirements = append(report.Requirements, deliveryRequirement{
					"backend:db", "failed",
					fmt.Sprintf("unable to read candidate %s from Git (%v); verify repository integrity and rerun gasperai backend check %s --base %s --only db", report.Candidate, err, taskID, report.Base),
				})
			}
			backendReady = false
		}
	}
	frontendDir, frontendChecks, hasFrontendStatic, feErr := frontend.RequiredChecksAtCommit(root, report.Candidate)
	gateDir := filepath.Join(dir, "gates")
	if err := requireUnredirected(gateDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(gateDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var receipts []gateReceipt
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var receipt gateReceipt
		if err := readEvidenceFile(filepath.Join(gateDir, entry.Name()), &receipt); err != nil {
			return err
		}
		receipts = append(receipts, receipt)
	}
	if backendReady {
		for _, gate := range backendGates {
			if gate == "db" {
				hasMigration, err := hasChangedMigration(root, report.Candidate, cfg.MigrationsDir, changed)
				if err != nil {
					report.addGate(deliveryRequirement{
						"backend:db", "failed",
						fmt.Sprintf("unable to inspect changed migrations in commit %s (%v); verify repository integrity and rerun gasperai backend check %s --base %s --only db", report.Candidate, err, taskID, report.Base),
					})
					continue
				}
				if !hasMigration {
					continue
				}
			}
			if gate == "api" && len(cfg.Endpoints) == 0 && !hasOpenAPIJSONSpec(cfg) {
				continue
			}
			req := deliveryRequirement{"backend:" + gate, "missing", fmt.Sprintf("gasperai backend check %s --base %s --only %s", taskID, report.Base, gate)}
			var latest *gateReceipt
			for i := range receipts {
				r := &receipts[i]
				status := r.Backend[gate]
				if status == "" {
					status = r.Backend["*"]
				}
				if status == "" {
					continue
				}
				req.Status = "stale"
				if r.Candidate == report.Candidate && (r.Base == report.BaseCommit || (r.Base == "" && status != "PASS")) {
					if latest == nil || takesGatePrecedence(r, latest, backendReceiptPassed(gate, cfg, configDigest, r), backendReceiptPassed(gate, cfg, configDigest, latest)) {
						latest = r
					}
				}
			}
			if latest != nil {
				status := latest.Backend[gate]
				if status == "" {
					status = latest.Backend["*"]
				}
				if status != "PASS" {
					req.Status = gateDeliveryStatus(status)
				} else if latest.Base != "" && latest.BackendConfig == configDigest && backendPassProvenanceValid(gate, cfg, latest) {
					req.Status = gateDeliveryStatus(status)
				}
			}
			report.addGate(req)
		}
	}
	if feErr != nil {
		report.addGate(deliveryRequirement{
			"frontend", "failed",
			fmt.Sprintf("unable to read frontend configuration from commit %s (%v); verify repository integrity and rerun gasperai frontend check %s --base %s", report.Candidate, feErr, taskID, report.Base),
		})
		return nil
	}
	if len(frontendChecks) > 0 && touchesFrontend(frontendDir, changed) {
		req := deliveryRequirement{"frontend", "missing", fmt.Sprintf("gasperai frontend check %s --base %s", taskID, report.Base)}
		var latest *gateReceipt
		for i := range receipts {
			r := &receipts[i]
			if r.Frontend == nil || (r.Frontend.FrontendDir != "" && r.Frontend.FrontendDir != frontendDir) {
				continue
			}
			req.Status = "stale"
			if r.Candidate == report.Candidate && (r.Base == report.BaseCommit || (r.Base == "" && r.Frontend.Status != "PASS")) {
				if latest == nil || takesGatePrecedence(r, latest, frontendReceiptPassed(frontendChecks, hasFrontendStatic, r), frontendReceiptPassed(frontendChecks, hasFrontendStatic, latest)) {
					latest = r
				}
			}
		}
		if latest != nil {
			req.Status = gateDeliveryStatus(latest.Frontend.Status)
			for _, check := range frontendChecks {
				if req.Status == "passed" && !slices.Contains(latest.Frontend.ChecksRun, check) {
					req.Status = "skipped"
				}
				if req.Status == "passed" && (check == "tsc" || check == "build") && latest.Frontend.CheckSource[check] != frontend.SourceWorktree {
					req.Status = "stale"
				}
			}
			if req.Status == "passed" && hasFrontendStatic && latest.Frontend.CheckSource["static"] != frontend.SourceCommit {
				req.Status = "stale"
			}
		}
		report.addGate(req)
	}
	return nil
}

func takesGatePrecedence(candidate, previous *gateReceipt, candidatePass, previousPass bool) bool {
	return candidate.StartedAt.After(previous.StartedAt) ||
		(candidate.StartedAt.Equal(previous.StartedAt) && !candidatePass && previousPass)
}

func backendReceiptPassed(gate string, cfg backend.Config, configDigest string, receipt *gateReceipt) bool {
	if receipt.Base == "" {
		return false
	}
	status := receipt.Backend[gate]
	if status == "" {
		status = receipt.Backend["*"]
	}
	return status == "PASS" && receipt.BackendConfig == configDigest && backendPassProvenanceValid(gate, cfg, receipt)
}

func frontendReceiptPassed(required []string, hasStatic bool, receipt *gateReceipt) bool {
	if receipt.Base == "" || receipt.Frontend == nil || receipt.Frontend.Status != "PASS" {
		return false
	}
	for _, check := range required {
		if !slices.Contains(receipt.Frontend.ChecksRun, check) {
			return false
		}
		if (check == "tsc" || check == "build") && receipt.Frontend.CheckSource[check] != frontend.SourceWorktree {
			return false
		}
	}
	return !hasStatic || receipt.Frontend.CheckSource["static"] == frontend.SourceCommit
}

func hasOpenAPIJSONSpec(cfg backend.Config) bool {
	return cfg.OpenAPISpec != "" && strings.EqualFold(filepath.Ext(cfg.OpenAPISpec), ".json")
}

func backendPassProvenanceValid(gate string, cfg backend.Config, receipt *gateReceipt) bool {
	switch gate {
	case "db":
		return receipt.BackendSource["db"] == backend.SourceCommit
	case "api":
		if hasOpenAPIJSONSpec(cfg) && receipt.BackendChecks["api.openapi"] != backend.SourceCommit {
			return false
		}
		if len(cfg.Endpoints) > 0 && receipt.BackendChecks["api.http"] != backend.SourceExternalHTTP {
			return false
		}
		return true
	case "sec":
		return receipt.BackendChecks["sec.secrets"] == backend.SourceCommit
	default:
		return true
	}
}

func hasChangedMigration(root, candidate, dir string, changed map[string]bool) (bool, error) {
	if dir == "" {
		return false, nil
	}
	prefix := filepath.ToSlash(filepath.Clean(dir))
	if prefix == "." {
		prefix = ""
	} else {
		prefix = strings.TrimSuffix(prefix, "/") + "/"
	}
	for path := range changed {
		if strings.HasPrefix(path, prefix) && strings.EqualFold(filepath.Ext(path), ".sql") {
			if candidate != "" {
				ok, err := worktree.HasRegularFile(root, candidate, path)
				if err != nil {
					return false, err
				}
				if ok {
					return true, nil
				}
				continue
			}
			if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path))); err == nil && info.Mode().IsRegular() {
				return true, nil
			}
		}
	}
	return false, nil
}

func touchesFrontend(dir string, changed map[string]bool) bool {
	for path := range changed {
		if dir == "." || strings.HasPrefix(path, dir+"/") {
			return true
		}
		switch path {
		case "package.json", "package-lock.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "yarn.lock", "bun.lock", "bun.lockb":
			return true
		}
	}
	return false
}

func gateDeliveryStatus(status string) string {
	switch status {
	case "PASS":
		return "passed"
	case "FAIL":
		return "failed"
	default:
		return "skipped"
	}
}

func (r *deliveryReport) addGate(requirement deliveryRequirement) {
	if requirement.Status == "passed" {
		r.gates = append(r.gates, requirement.Name)
		requirement.Next = ""
	}
	r.Requirements = append(r.Requirements, requirement)
}
