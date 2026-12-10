package workflow

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLockedCheckPreventsTransientWrite(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture subprocess")
	}
	root := fixture(t)
	write(t, root, "input.txt", "original")
	invoke(t, root, 0, "start", "audit", "-", "Check inputs", "Prepare")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GASPER_TRANSIENT_FIXTURE", "1")
	args := []string{"check", "audit", "input.txt", "--", exe, "-test.run=^TestTransientWriteFixture$"}
	invoke(t, root, 0, args...)
	observed := func(want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(root, "observed.txt"))
		if err != nil || string(got) != want {
			t.Fatalf("observed %q, want %q: %v", got, want, err)
		}
	}
	observed("changed")
	args[0] = "check-locked"
	invoke(t, root, 0, args...)
	observed("original")
	if !bytes.Contains(invoke(t, root, 0, "resume", "audit"), []byte(`"input_protection": "windows_read_lock"`)) {
		t.Fatal("missing lock evidence")
	}
	write(t, root, "input.txt", "released")
}

func TestTransientWriteFixture(t *testing.T) {
	if os.Getenv("GASPER_TRANSIENT_FIXTURE") != "1" {
		return
	}
	err := os.WriteFile("input.txt", []byte("changed"), 0600)
	b, e := os.ReadFile("input.txt")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile("observed.txt", b, 0600); e != nil {
		t.Fatal(e)
	}
	if err == nil {
		if e = os.WriteFile("input.txt", []byte("original"), 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestLockedVerifyRunsFreshAndRefusesConflictingWriter(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture subprocess")
	}
	root := fixture(t)
	write(t, root, "stock.txt", "1")
	write(t, root, "Makefile", "test:\n\tstock check\n")
	invoke(t, root, 0, "start", "stock", "-", "Check stock", "Prepare")
	invoke(t, root, 0, "prepare", "stock", "--accept", "Stock equals one")
	installInventoryCheckFixture(t)
	invoke(t, root, 0, "verify", "stock", "Makefile:test", "stock.txt")
	args := []string{"verify", "stock", "--locked", "Makefile:test", "stock.txt"}
	f, err := os.OpenFile(filepath.Join(root, "Makefile"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	invoke(t, root, 1, args...)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if out := invoke(t, root, 0, args...); bytes.Contains(out, []byte("Reused passing check")) {
		t.Fatal("locked verification reused cached evidence")
	}
	e, err := readCheckEvidence(fixtureTaskDir(t, root, "stock"))
	if err != nil || len(e) != 2 {
		t.Fatalf("unexpected receipts %v: %v", e, err)
	}
	var protected int
	for _, r := range e {
		if r.InputProtection == windowsReadLock {
			protected++
		}
	}
	if protected != 1 {
		t.Fatalf("expected one protected run, got %d", protected)
	}
}
