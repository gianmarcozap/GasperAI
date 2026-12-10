package workflow

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLensPreviewInjectsBriefMemoryAndGuide(t *testing.T) {
	root := fixture(t)
	write(t, root, projectBriefName, "# Project Brief\nStack: Go + Next.js + Playwright\n")
	write(t, root, "GASPER_MEMORY.md", "<!-- gasperai:memory/v1 -->\n## arch/auth\n**Title:** JWT\n\nShort-lived tokens.\n")
	invoke(t, root, 0, "start", "auth-lens", "-", "Add token rotation", "Run analyst lens")
	invoke(t, root, 0, "prepare", "auth-lens", "--accept", "Expired access token returns 401")

	for _, tc := range []struct {
		kind     string
		wantRole string
	}{
		{"analyst", "orchestrator"},
		{"architect", "orchestrator"},
		{"planner", "orchestrator"},
		{"qa", "reviewer"},
	} {
		raw := invoke(t, root, 0, "lens", "auth-lens", tc.kind)
		var rec lensReceipt
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatalf("lens %s JSON decode: %v", tc.kind, err)
		}
		if rec.Mode != "preview" || rec.Lens != tc.kind || rec.Role != tc.wantRole {
			t.Fatalf("unexpected lens receipt for %s: %+v", tc.kind, rec)
		}
		for _, want := range []string{"Playwright", "Short-lived tokens", "Expired access token returns 401"} {
			if !strings.Contains(rec.Prompt, want) {
				t.Fatalf("lens %s prompt missing %q", tc.kind, want)
			}
		}
	}

	// Unknown lens rejected.
	invoke(t, root, 1, "lens", "auth-lens", "unknown")
}
