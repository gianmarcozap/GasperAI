package tui

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gianmarcozap/GasperAI/internal/workflow"
)

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	write(t, root, "gasperai.json", `{"default_profile":"balanced","profiles":{"balanced":{"host":"codex","roles":{"orchestrator":{"model":"gpt-6.2-astra","effort":"high"},"worker":{"model":"gpt-6.2-sol"},"researcher":{"model":"gpt-6.1-terra"}}}}}`)
	return root
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func projectBrief(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, projectBriefName))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func fixtureTaskDir(t *testing.T, root, id string) string {
	t.Helper()
	dir, err := taskDirectory(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func invoke(t *testing.T, root string, want int, args ...string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if got := workflow.Run(root, args, &stdout, &stderr); got != want {
		t.Fatalf("%v: exit = %d, want %d; stderr: %s", args, got, want, &stderr)
	}
	return stdout.Bytes()
}

var antigravitySetupConfig = func() string {
	cfg, err := workflow.SetupConfigPreview(workflow.HostAntigravity)
	if err != nil {
		panic(err)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(raw) + "\n"
}()

func TestTUISetupCustomRefreshAntigravityModels(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())

	orig := discoverAntigravityModels
	t.Cleanup(func() { discoverAntigravityModels = orig })
	discoverAntigravityModels = func(_ string, fallback []string) []string {
		return append(slices.Clone(fallback), "gemini-5-flash-live")
	}

	m := newTUIModel(root)
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Setup (Host)
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Antigravity -> Profile
	for i := 0; i < 3; i++ {
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown}) // Custom Profile
	}
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // Custom step
	m, _ = sendRune(m, 'r')
	if m.statusErr || !strings.Contains(m.statusMsg, "Loaded") {
		t.Fatalf("expected live model refresh status, got err=%v msg=%q", m.statusErr, m.statusMsg)
	}
	if !slices.Contains(m.setup.activeHost().Models, "gemini-5-flash-live") {
		t.Fatalf("expected discovered model in activeHost.Models: %v", m.setup.activeHost().Models)
	}
}
