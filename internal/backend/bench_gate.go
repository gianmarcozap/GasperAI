package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// BaselineStore persists per-endpoint p95 latency and payload baselines at gasper/backend-baseline.json.
type BaselineStore struct {
	UpdatedAt string                      `json:"updated_at"`
	Endpoints map[string]EndpointBaseline `json:"endpoints"`
}

// EndpointBaseline stores the approved performance snapshot for one endpoint.
type EndpointBaseline struct {
	P95Ms        float64 `json:"p95_ms"`
	AvgPayloadKB float64 `json:"avg_payload_kb"`
}

// RunBenchGate executes a native Go concurrent HTTP benchmark for every endpoint
// with a BenchSpec, detects latency/payload/error regressions, and optionally
// updates gasper/backend-baseline.json.
func RunBenchGate(root, taskID, baseURL string, cfg Config, saveBaseline bool) ([]Finding, []BenchMetric, int, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, nil, 0, nil
	}

	baseline := loadBaseline(root)
	var findings []Finding
	var metrics []BenchMetric
	passed := 0
	reverify := buildReverifyCmd(taskID, "bench", baseURL)

	transport := &http.Transport{
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     30 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
	}
	defer transport.CloseIdleConnections()

	for _, ep := range cfg.Endpoints {
		if ep.Bench == nil {
			continue
		}
		reqs := ep.Bench.Requests
		if reqs <= 0 {
			reqs = 40
		}
		conc := ep.Bench.Concurrency
		if conc <= 0 {
			conc = 8
		}
		if conc > reqs {
			conc = reqs
		}

		var actorHeaders map[string]string
		if ep.Actor != "" {
			actorHeaders = cfg.Actors[ep.Actor]
		}
		endpointLabel := fmt.Sprintf("%s %s", strings.ToUpper(ep.Method), ep.Path)

		// Warm-up (2 requests) to exclude cold-start jitter.
		for i := 0; i < 2; i++ {
			_, _, _ = benchOnce(client, baseURL, ep, actorHeaders)
		}

		latencies := make([]float64, 0, reqs)
		var totalBytes int64
		errCount := 0
		var mu sync.Mutex

		jobs := make(chan struct{}, reqs)
		for i := 0; i < reqs; i++ {
			jobs <- struct{}{}
		}
		close(jobs)

		expected := ep.ExpectStatus
		if expected == 0 {
			expected = http.StatusOK
		}

		startAll := time.Now()
		var wg sync.WaitGroup
		for w := 0; w < conc; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range jobs {
					durMs, nBytes, status, err := benchOnceTimed(client, baseURL, ep, actorHeaders)
					mu.Lock()
					latencies = append(latencies, durMs)
					totalBytes += nBytes
					if err != nil || status != expected {
						errCount++
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		elapsed := time.Since(startAll).Seconds()
		if elapsed <= 0 {
			elapsed = 0.001
		}

		sort.Float64s(latencies)
		p50 := round2(percentile(latencies, 50))
		p95 := round2(percentile(latencies, 95))
		p99 := round2(percentile(latencies, 99))
		rps := round2(float64(reqs) / elapsed)
		errRate := round2(float64(errCount) * 100.0 / float64(reqs))
		avgKB := round2((float64(totalBytes) / float64(reqs)) / 1024.0)

		m := BenchMetric{
			Endpoint:     endpointLabel,
			Requests:     reqs,
			Concurrency:  conc,
			P50Ms:        p50,
			P95Ms:        p95,
			P99Ms:        p99,
			RPS:          rps,
			ErrorRatePct: errRate,
			AvgPayloadKB: avgKB,
		}

		epBlockers := 0
		if errRate > 0 {
			epBlockers++
			findings = append(findings, Finding{
				ID:          "BENCH004_ERROR_RATE",
				Gate:        "bench",
				Severity:    SeverityBlocker,
				Endpoint:    endpointLabel,
				Evidence:    fmt.Sprintf("error_rate=%.2f%% (%d/%d failed under concurrency=%d)", errRate, errCount, reqs, conc),
				Directive:   fmt.Sprintf("Fix concurrency/connection errors on %s (check DB pool limits, race conditions, or unhandled exceptions) until error_rate is 0%%.", endpointLabel),
				ReverifyCmd: reverify,
			})
		}

		if ep.Bench.MaxP95Ms > 0 && p95 > ep.Bench.MaxP95Ms {
			epBlockers++
			findings = append(findings, Finding{
				ID:          "BENCH001_P95_BUDGET",
				Gate:        "bench",
				Severity:    SeverityBlocker,
				Endpoint:    endpointLabel,
				Evidence:    fmt.Sprintf("p95=%.2fms exceeded budget %.2fms (p50=%.2fms, p99=%.2fms)", p95, ep.Bench.MaxP95Ms, p50, p99),
				Directive:   fmt.Sprintf("Optimize %s to stay under %.0fms p95: inspect SQL query plans for N+1 queries or missing indexes, and avoid blocking operations in the handler.", endpointLabel, ep.Bench.MaxP95Ms),
				ReverifyCmd: reverify,
			})
		}

		if ep.Bench.MaxPayloadKB > 0 && avgKB > ep.Bench.MaxPayloadKB {
			epBlockers++
			findings = append(findings, Finding{
				ID:          "BENCH003_PAYLOAD_BLOAT",
				Gate:        "bench",
				Severity:    SeverityBlocker,
				Endpoint:    endpointLabel,
				Evidence:    fmt.Sprintf("avg_payload=%.2fKB exceeded budget %.2fKB", avgKB, ep.Bench.MaxPayloadKB),
				Directive:   fmt.Sprintf("Reduce response payload on %s below %.0fKB: enforce pagination (limit/cursor) and project only required fields instead of SELECT *.", endpointLabel, ep.Bench.MaxPayloadKB),
				ReverifyCmd: reverify,
			})
		}

		if base, ok := baseline.Endpoints[endpointLabel]; ok && base.P95Ms > 0 {
			bVal := round2(base.P95Ms)
			deltaPct := round2(((p95 - base.P95Ms) / base.P95Ms) * 100.0)
			m.BaselineP95Ms = &bVal
			m.DeltaP95Pct = &deltaPct
			// Require both >30% relative slowdown AND >15ms absolute delta to avoid OS jitter false positives.
			if deltaPct > 30.0 && (p95-base.P95Ms) > 15.0 {
				epBlockers++
				findings = append(findings, Finding{
					ID:          "BENCH002_P95_REGRESSION",
					Gate:        "bench",
					Severity:    SeverityBlocker,
					Endpoint:    endpointLabel,
					Evidence:    fmt.Sprintf("p95=%.2fms regressed +%.1f%% vs baseline %.2fms", p95, deltaPct, bVal),
					Directive:   fmt.Sprintf("Investigate latency regression on %s (+%.1f%% vs baseline %.2fms): profile DB queries, loops, or serialization changes introduced in this diff.", endpointLabel, deltaPct, bVal),
					ReverifyCmd: reverify,
				})
			}
		}

		metrics = append(metrics, m)
		if epBlockers == 0 {
			passed++
			if saveBaseline {
				baseline.Endpoints[endpointLabel] = EndpointBaseline{
					P95Ms:        p95,
					AvgPayloadKB: avgKB,
				}
			}
		}
	}

	if saveBaseline && len(metrics) > 0 && countBlockers(findings) == 0 {
		_ = writeBaseline(root, baseline)
	}

	return findings, metrics, passed, nil
}

func benchOnce(client *http.Client, baseURL string, ep EndpointSpec, actorHeaders map[string]string) (int64, int, error) {
	_, n, s, err := benchOnceTimed(client, baseURL, ep, actorHeaders)
	return n, s, err
}

func benchOnceTimed(client *http.Client, baseURL string, ep EndpointSpec, actorHeaders map[string]string) (float64, int64, int, error) {
	method := strings.ToUpper(strings.TrimSpace(ep.Method))
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader
	if ep.Body != nil {
		raw, err := json.Marshal(ep.Body)
		if err != nil {
			return 0, 0, 0, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	url := strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(ep.Path, "/")
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return 0, 0, 0, err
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
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return float64(time.Since(start).Microseconds()) / 1000.0, 0, 0, err
	}
	defer resp.Body.Close()
	n, readErr := io.Copy(io.Discard, resp.Body)
	durMs := float64(time.Since(start).Microseconds()) / 1000.0
	return durMs, n, resp.StatusCode, readErr
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := (p / 100.0) * float64(len(sorted)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return sorted[lo]
	}
	frac := rank - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func loadBaseline(root string) BaselineStore {
	store := BaselineStore{Endpoints: map[string]EndpointBaseline{}}
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(BaselineRelPath)))
	if err != nil {
		return store
	}
	_ = json.Unmarshal(raw, &store)
	if store.Endpoints == nil {
		store.Endpoints = map[string]EndpointBaseline{}
	}
	return store
}

func writeBaseline(root string, store BaselineStore) error {
	store.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	p := filepath.Join(root, filepath.FromSlash(BaselineRelPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(p, raw, 0o644)
}
