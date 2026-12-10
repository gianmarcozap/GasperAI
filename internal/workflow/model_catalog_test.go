package workflow

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestHandoffValidatesPinnedWorkerAgainstLocalCatalog(t *testing.T) {
	root := fixture(t)
	write(t, root, "gasperai.json", `{"default_profile":"local","profiles":{"local":{"host":"codex","roles":{"orchestrator":{"model":"fixture-orchestrator"},"worker":{"model":"fixture-worker","effort":"medium"}}}}}`)
	write(t, root, "Makefile", "test:\n\tgo test ./...\n")
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Implement once")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock is restored once")
	before := invoke(t, root, 0, "resume", "stock")
	for _, tt := range []struct{ name, catalog, status, failure string }{
		{"supported even with API flag false", `{"models":[{"slug":"fixture-worker","supported_in_api":false,"supported_reasoning_levels":[{"effort":"medium"}]}]}`, "supported", ""},
		{"unsupported", `{"models":[{"slug":"fixture-worker","supported_reasoning_levels":[{"effort":"high"},{"effort":"low"},{"effort":"high"}]}]}`, "", `"medium"; advertised efforts: low, high`},
		{"model missing", `{"models":[{"slug":"fixture-orchestrator","supported_reasoning_levels":[{"effort":"medium"}]}]}`, "unknown", ""},
		{"efforts missing", `{"models":[{"slug":"fixture-worker"}]}`, "unknown", ""},
		{"only unrecognized efforts", `{"models":[{"slug":"fixture-worker","supported_reasoning_levels":[{"effort":"future"}]}]}`, "unknown", ""},
		{"duplicate model", `{"models":[{"slug":"fixture-worker"},{"slug":"fixture-worker"}]}`, "", "multiple entries"},
		{"invalid document", `{"not_models":[]}`, "", "models array"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			write(t, root, "catalog.json", tt.catalog)
			args := []string{"handoff", "stock", "--check", "Makefile:test", "--catalog", "catalog.json"}
			if tt.failure != "" {
				assertHandoffError(t, root, tt.failure, args...)
				return
			}
			raw := invoke(t, root, 0, args...)
			var got struct {
				handoffOutput
				EffortCompatibility string `json:"effort_compatibility"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got.EffortCompatibility != tt.status || got.Model != "fixture-worker" || got.Effort != "medium" ||
				len(got.Checks) != 1 || got.Checks[0].Source != "Makefile:test" {
				t.Fatalf("unexpected handoff: %s", raw)
			}
		})
	}
	assertHandoffError(t, root, "--catalog FILE", "handoff", "stock", "--catalog")
	assertHandoffError(t, root, "already selected", "handoff", "stock", "--catalog", "catalog.json", "--catalog", "catalog.json")
	if after := invoke(t, root, 0, "resume", "stock"); !bytes.Equal(before, after) {
		t.Fatalf("catalog validation changed saved state: %s", after)
	}
}

func TestHandoffCatalogDoesNotSelectAnUnconfiguredEffort(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock", "Implement once")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock is restored once")
	write(t, root, "catalog.json", `{"models":[{"slug":"gpt-6.2-sol","supported_reasoning_levels":[{"effort":"medium"}]}]}`)
	raw := invoke(t, root, 0, "handoff", "stock", "--catalog", "catalog.json")
	if !bytes.Contains(raw, []byte(`"effort_compatibility": "not_configured"`)) || bytes.Contains(raw, []byte(`"effort":`)) {
		t.Fatalf("expected no selected effort: %s", raw)
	}
}
