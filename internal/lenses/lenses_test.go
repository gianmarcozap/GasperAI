package lenses

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildPromptInjectsContext(t *testing.T) {
	for _, kind := range ValidKinds {
		prompt, err := BuildPrompt(kind, Context{
			TaskID:       "feat-auth",
			Objective:    "Add JWT refresh rotation",
			ProjectBrief: "Go + Next.js + Playwright",
			Criteria:     []string{"Expired access token returns 401"},
		})
		if err != nil {
			t.Fatalf("BuildPrompt(%s): %v", kind, err)
		}
		if !strings.Contains(prompt, "feat-auth") || !strings.Contains(prompt, "Playwright") {
			t.Fatalf("prompt for %s missing injected context", kind)
		}
	}
}

func TestValidateAnalystGate(t *testing.T) {
	valid := `{"objective":"Rotate JWT refresh tokens","acceptance_criteria":["Expired token returns 401 and redirects"],"preserve":["Existing login endpoint"],"edge_cases":["Reused refresh token revokes family"],"open_questions":[]}`
	if _, err := ValidateAnalyst([]byte(valid)); err != nil {
		t.Fatalf("valid analyst failed: %v", err)
	}

	withOpenQ := `{"objective":"Rotate JWT","acceptance_criteria":["Expired token returns 401"],"open_questions":["Which TTL?"]}`
	if _, err := ValidateAnalyst([]byte(withOpenQ)); err == nil || !strings.Contains(err.Error(), "open_questions") {
		t.Fatalf("expected open_questions rejection, got %v", err)
	}

	vague := `{"objective":"Fix auth","acceptance_criteria":["works"],"open_questions":[]}`
	if _, err := ValidateAnalyst([]byte(vague)); err == nil || !strings.Contains(err.Error(), "too vague") {
		t.Fatalf("expected vague rejection, got %v", err)
	}
}

func TestValidateArchitectGateChecksDiskFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "auth.go"), []byte("package auth\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	valid := `{"files":[{"path":"auth.go","action":"modify","reason":"Add rotation"},{"path":"auth_test.go","action":"create","reason":"Unit tests"}],"contracts":["POST /refresh"],"invariants":["Access token stays 15m"],"risk":"high","scripts":["go test ./..."]}`
	if _, err := ValidateArchitect([]byte(valid), root); err != nil {
		t.Fatalf("valid architect failed: %v", err)
	}

	missing := `{"files":[{"path":"nonexistent.go","action":"modify","reason":"Hallucinated"}],"invariants":["Keep API"],"risk":"standard"}`
	if _, err := ValidateArchitect([]byte(missing), root); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected missing-file rejection, got %v", err)
	}
}

func TestValidatePlannerGateDetectsCycles(t *testing.T) {
	valid := `{"slices":[{"id":"schema","title":"DB schema","depends_on":[],"files":["db.go"],"acceptance":["Schema migrated"],"isolation":"inline"},{"id":"api","title":"API endpoints","depends_on":["schema"],"files":["api.go"],"acceptance":["Refresh endpoint works"],"isolation":"worktree"}]}`
	if _, err := ValidatePlanner([]byte(valid)); err != nil {
		t.Fatalf("valid planner failed: %v", err)
	}

	cyclic := `{"slices":[{"id":"a","title":"A","depends_on":["b"],"files":["a.go"],"acceptance":["A done"],"isolation":"worktree"},{"id":"b","title":"B","depends_on":["a"],"files":["b.go"],"acceptance":["B done"],"isolation":"worktree"}]}`
	if _, err := ValidatePlanner([]byte(cyclic)); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle rejection, got %v", err)
	}
}

func TestValidateQAGateEnforcesCriterionCoverage(t *testing.T) {
	criteria := []string{"Expired token returns 401", "Login flow succeeds in browser"}
	valid := `{"coverage":[{"criterion":"Expired token returns 401","test_type":"unit","tier":"fast","runner":"jest","test_target":"auth.test.ts","edge_cases":["malformed token"]},{"criterion":"Login flow succeeds in browser","test_type":"e2e","tier":"e2e","runner":"playwright","test_target":"e2e/login.spec.ts","edge_cases":["wrong password"]}]}`
	if _, err := ValidateQA([]byte(valid), criteria); err != nil {
		t.Fatalf("valid QA failed: %v", err)
	}

	incomplete := `{"coverage":[{"criterion":"Expired token returns 401","test_type":"unit","tier":"fast","runner":"jest","test_target":"auth.test.ts"}]}`
	if _, err := ValidateQA([]byte(incomplete), criteria); err == nil || !strings.Contains(err.Error(), "not covered") {
		t.Fatalf("expected uncovered criterion rejection, got %v", err)
	}

	if got := ClassifyCheckTier("package.json#test:e2e", []string{"npx", "playwright", "test"}); got != "e2e" {
		t.Fatalf("expected e2e tier, got %q", got)
	}
	if got := ClassifyCheckTier("go.mod#go.test", []string{"go", "test", "./..."}); got != "fast" {
		t.Fatalf("expected fast tier, got %q", got)
	}
}
