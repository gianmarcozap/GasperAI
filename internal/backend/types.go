package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Severity distinguishes hard blockers from advisory warnings.
type Severity string

const (
	SeverityBlocker Severity = "blocker"
	SeverityWarning Severity = "warning"
)

// Evidence source labels emitted in Report.GateSource and Report.CheckSource.
const (
	SourceCommit       = "commit"
	SourceWorktree     = "worktree"
	SourceExternalHTTP = "external_http"
	SourceSkipped      = "skipped"
)

// Finding is an Actionable Failure Packet designed for both humans and AI agents.
// Every finding carries concrete evidence, an imperative directive, and the exact
// command to re-run after applying the fix.
type Finding struct {
	ID          string   `json:"id"`
	Gate        string   `json:"gate"`
	Severity    Severity `json:"severity"`
	File        string   `json:"file,omitempty"`
	Line        int      `json:"line,omitempty"`
	Endpoint    string   `json:"endpoint,omitempty"`
	Evidence    string   `json:"evidence"`
	Directive   string   `json:"directive"`
	ReverifyCmd string   `json:"reverify_cmd"`
}

// BenchMetric captures latency, throughput, payload weight, and baseline delta.
type BenchMetric struct {
	Endpoint      string   `json:"endpoint"`
	Requests      int      `json:"requests"`
	Concurrency   int      `json:"concurrency"`
	P50Ms         float64  `json:"p50_ms"`
	P95Ms         float64  `json:"p95_ms"`
	P99Ms         float64  `json:"p99_ms"`
	RPS           float64  `json:"rps"`
	ErrorRatePct  float64  `json:"error_rate_pct"`
	AvgPayloadKB  float64  `json:"avg_payload_kb"`
	BaselineP95Ms *float64 `json:"baseline_p95_ms,omitempty"`
	DeltaP95Pct   *float64 `json:"delta_p95_pct,omitempty"`
}

// Summary aggregates gate outcomes.
type Summary struct {
	Blockers int `json:"blockers"`
	Warnings int `json:"warnings"`
	Passed   int `json:"passed"`
}

// Report is the top-level structured output of `gasperai backend check`.
type Report struct {
	Status       string            `json:"status"`
	TaskID       string            `json:"task_id,omitempty"`
	Timestamp    string            `json:"timestamp"`
	GatesRun     []string          `json:"gates_run"`
	BaseCommit   string            `json:"base_commit,omitempty"`
	GateStatus   map[string]string `json:"gate_status,omitempty"`
	GateSource   map[string]string `json:"gate_source,omitempty"`
	CheckSource  map[string]string `json:"check_source,omitempty"`
	Summary      Summary           `json:"summary"`
	BenchMetrics []BenchMetric     `json:"bench_metrics,omitempty"`
	Findings     []Finding         `json:"findings"`
	ReceiptHash  string            `json:"receipt_hash"`
}

// Finalize computes counts, status, timestamp, and a deterministic SHA-256 receipt.
func (r *Report) Finalize() {
	if r.Timestamp == "" {
		r.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	if r.GatesRun == nil {
		r.GatesRun = []string{}
	}
	blockers := 0
	warnings := 0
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
	} else if r.Summary.Passed == 0 || len(r.GateStatus) > 0 && !hasPassedGate(r.GateStatus) {
		r.Status = "SKIPPED"
	} else {
		r.Status = "PASS"
	}
	r.ReceiptHash = ""
	raw, _ := json.Marshal(r)
	sum := sha256.Sum256(raw)
	r.ReceiptHash = hex.EncodeToString(sum[:])
}

func buildReverifyCmd(taskID, gate, baseURL string) string {
	parts := []string{"gasperai", "backend", "check"}
	if strings.TrimSpace(taskID) != "" {
		parts = append(parts, strings.TrimSpace(taskID))
	}
	if gate != "" {
		parts = append(parts, "--only", gate)
	}
	if strings.TrimSpace(baseURL) != "" && (gate == "api" || gate == "sec" || gate == "bench") {
		parts = append(parts, "--url", strings.TrimSpace(baseURL))
	}
	return fmt.Sprintf("%s", strings.Join(parts, " "))
}

func hasPassedGate(statuses map[string]string) bool {
	for _, status := range statuses {
		if status == "PASS" {
			return true
		}
	}
	return false
}
