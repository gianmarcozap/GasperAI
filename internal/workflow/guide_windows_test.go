package workflow

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuideRejectsJunctionReadAndWrite(t *testing.T) {
	if testing.Short() {
		t.Skip("uses PowerShell to create a local junction")
	}
	root := fixture(t)
	invoke(t, root, 0, "start", "stock", "-", "Restore stock once", "Prepare the fix")
	parent := filepath.Join(root, "gasper")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	createStateJunction(t, filepath.Join(parent, "changes"), target)

	for _, args := range [][]string{{"handoff", "stock"}, {"prepare", "stock", "--accept", "Restore stock once"}} {
		var out, stderr bytes.Buffer
		if code := run(root, args, &out, &stderr); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "redirect") {
			t.Fatalf("%v did not refuse redirected guide: exit=%d out=%s err=%s", args, code, &out, &stderr)
		}
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("redirected guide destination was modified: %v (%v)", entries, err)
	}
}
