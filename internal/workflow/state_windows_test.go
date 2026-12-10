package workflow

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateRejectsWindowsJunctionIntoWorkspace(t *testing.T) {
	if testing.Short() {
		t.Skip("uses PowerShell to create a local junction")
	}
	root := fixture(t)
	link := filepath.Join(t.TempDir(), "state-junction")
	createStateJunction(t, link, root)
	assertUnsafeStatePathRejected(t, root, link, root)
}

func TestStateRejectsWindowsJunctionOutOfWorkspace(t *testing.T) {
	if testing.Short() {
		t.Skip("uses PowerShell to create a local junction")
	}
	root := fixture(t)
	link := filepath.Join(root, "state-junction")
	target := t.TempDir()
	createStateJunction(t, link, target)
	assertUnsafeStatePathRejected(t, root, link, target)
}

func createStateJunction(t *testing.T, link, target string) {
	t.Helper()
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"$ErrorActionPreference='Stop'; New-Item -ItemType Junction -Path $env:GASPERAI_TEST_LINK -Value $env:GASPERAI_TEST_TARGET | Out-Null")
	cmd.Env = append(os.Environ(), "GASPERAI_TEST_LINK="+link, "GASPERAI_TEST_TARGET="+target)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot create an isolated junction: %v: %s", err, output)
	}
	t.Cleanup(func() {
		if err := os.Remove(link); err != nil {
			t.Errorf("remove test junction without following it: %v", err)
		}
	})
}

func assertUnsafeStatePathRejected(t *testing.T, root, link, target string) {
	t.Helper()
	t.Setenv("GASPERAI_STATE_DIR", link)
	var out, stderr bytes.Buffer
	if code := run(root, []string{"start", "stock", "-", "Restore stock", "Prepare"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "outside the workspace") {
		t.Fatalf("path crossing the workspace through a junction should be refused: %d %s", code, &stderr)
	}
	if _, err := os.Stat(filepath.Join(target, "workspaces")); !os.IsNotExist(err) {
		t.Fatalf("junction destination was modified: %v", err)
	}
}
