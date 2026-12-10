package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerPreflightAcceptsDefaultLayoutWithoutClaimingSandboxProof(t *testing.T) {
	root := fixture(t)
	useTestWindowsConfig(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Prepare change")
	before := invoke(t, root, 0, "resume", "stock")
	output := invoke(t, root, 0, "worker-preflight", "stock")
	var result struct {
		Status              string
		LiveWorkerEnabled   *bool `json:"live_worker_enabled"`
		ExecSandboxVerified *bool `json:"exec_sandbox_verified"`
	}
	if err := json.Unmarshal(output, &result); err != nil || result.Status != "layout_eligible" || result.LiveWorkerEnabled == nil || *result.LiveWorkerEnabled ||
		result.ExecSandboxVerified == nil || *result.ExecSandboxVerified {
		t.Fatalf("unexpected preflight status: %s (%v)", output, err)
	}
	if after := invoke(t, root, 0, "resume", "stock"); !bytes.Equal(before, after) {
		t.Fatalf("preflight changed the task: %s", after)
	}
}

func TestWorkerPreflightRejectsCustomAndLegacyState(t *testing.T) {
	t.Run("custom external state", func(t *testing.T) {
		root := fixture(t)
		invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Prepare change")
		assertWorkerPreflightRefused(t, root, "GASPERAI_STATE_DIR")
		invoke(t, root, 0, "resume", "stock")
	})
	t.Run("legacy workspace state", func(t *testing.T) {
		root := fixture(t)
		useTestWindowsConfig(t)
		legacy := seedLegacyTask(t, root)
		assertWorkerPreflightRefused(t, root, "outside the worker workspace")
		invoke(t, root, 0, "resume", "stock")
		if _, err := os.Stat(filepath.Join(legacy, "work")); !os.IsNotExist(err) {
			t.Fatalf("preflight created a worker attempt: %v", err)
		}
	})
}

func TestWorkerPreflightRejectsDefaultConfigUnderTemporaryRoot(t *testing.T) {
	root := fixture(t)
	temp := useTestWindowsConfig(t)
	t.Setenv("APPDATA", filepath.Join(temp, "redirected-configuration"))
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Prepare change")
	assertWorkerPreflightRefused(t, root, "temporary")
	invoke(t, root, 0, "resume", "stock")
}

func TestWorkerPreflightRejectsAppDataJunctionInTemporaryRoot(t *testing.T) {
	if testing.Short() {
		t.Skip("uses PowerShell to create a local junction")
	}
	root := fixture(t)
	temp := useTestWindowsConfig(t)
	link := filepath.Join(temp, "redirected-appdata")
	createStateJunction(t, link, os.Getenv("APPDATA"))
	t.Setenv("APPDATA", link)
	invoke(t, root, 0, "start", "stock", "-", "Restore inventory", "Prepare change")
	before := invoke(t, root, 0, "resume", "stock")
	assertWorkerPreflightRefused(t, root, "temporary")
	if after := invoke(t, root, 0, "resume", "stock"); !bytes.Equal(before, after) {
		t.Fatalf("preflight modified the task: %s", after)
	}
}

func useTestWindowsConfig(t *testing.T) string {
	t.Helper()
	config := t.TempDir()
	temp := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", "")
	t.Setenv("APPDATA", config)
	t.Setenv("TEMP", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TMPDIR", temp)
	return temp
}

func assertWorkerPreflightRefused(t *testing.T, root, reason string) {
	t.Helper()
	var out, stderr bytes.Buffer
	code := run(root, []string{"worker-preflight", "stock"}, &out, &stderr)
	if code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), reason) {
		t.Fatalf("expected refusal %q, got %d, stdout: %s, stderr: %s", reason, code, &out, &stderr)
	}
}
