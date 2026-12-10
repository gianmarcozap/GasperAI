package tui

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type recordedUpgradeCall struct {
	dir  string
	name string
	args []string
}

func TestDetectGasperAIRepo(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T) (root string, envDir string, wantDir string)
		wantErrText string
	}{
		{
			name: "workspace with module gasperai",
			setup: func(t *testing.T) (string, string, string) {
				root := t.TempDir()
				write(t, root, "go.mod", "module gasperai\n\ngo 1.25.0\n")
				want, err := canonicalLocation(root)
				if err != nil {
					t.Fatal(err)
				}
				return root, "", want
			},
		},
		{
			name: "GASPERAI_REPO_DIR overrides non-repo workspace",
			setup: func(t *testing.T) (string, string, string) {
				root := t.TempDir()
				repo := t.TempDir()
				write(t, repo, "go.mod", "module github.com/gianmarcozap/GasperAI\r\n\r\ngo 1.25.0\r\n")
				want, err := canonicalLocation(repo)
				if err != nil {
					t.Fatal(err)
				}
				return root, repo, want
			},
		},
		{
			name: "go.mod with leading comments and go directive before module matches official module",
			setup: func(t *testing.T) (string, string, string) {
				root := t.TempDir()
				write(t, root, "go.mod", "// GasperAI module\ngo 1.25.0\n\nmodule github.com/gianmarcozap/GasperAI // official\n")
				want, err := canonicalLocation(root)
				if err != nil {
					t.Fatal(err)
				}
				return root, "", want
			},
		},
		{
			name: "missing go.mod",
			setup: func(t *testing.T) (string, string, string) {
				return t.TempDir(), "", ""
			},
			wantErrText: errGasperAIRepoNotFound,
		},
		{
			name: "other module in go.mod",
			setup: func(t *testing.T) (string, string, string) {
				root := t.TempDir()
				write(t, root, "go.mod", "module example.org/other\n")
				return root, "", ""
			},
			wantErrText: errGasperAIRepoNotFound,
		},
		{
			name: "module gasperai-fork does not match",
			setup: func(t *testing.T) (string, string, string) {
				root := t.TempDir()
				write(t, root, "go.mod", "module gasperai-fork\n")
				return root, "", ""
			},
			wantErrText: errGasperAIRepoNotFound,
		},
		{
			name: "invalid GASPERAI_REPO_DIR returns clean error",
			setup: func(t *testing.T) (string, string, string) {
				root := t.TempDir()
				write(t, root, "go.mod", "module gasperai\n")
				return root, filepath.Join(t.TempDir(), "does-not-exist"), ""
			},
			wantErrText: errGasperAIRepoNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, envDir, wantDir := tt.setup(t)
			t.Setenv("GASPERAI_REPO_DIR", envDir)
			got, err := detectGasperAIRepo(root)
			if tt.wantErrText != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrText) {
					t.Fatalf("err = %v, want %q", err, tt.wantErrText)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != wantDir {
				t.Fatalf("repoDir = %q, want %q", got, wantDir)
			}
		})
	}
}

func TestResolveGasperAIBinaryTarget(t *testing.T) {
	goBin, goPath := t.TempDir(), t.TempDir()
	goPaths := strings.Join([]string{goPath, t.TempDir()}, string(os.PathListSeparator))
	binName := "gasperai"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}

	original := runUpgradeCommand
	t.Cleanup(func() { runUpgradeCommand = original })
	runUpgradeCommand = func(_ string, _ string, _ ...string) (string, error) {
		data, err := json.Marshal(map[string]string{"GOBIN": goBin, "GOPATH": goPaths})
		return string(data), err
	}

	t.Run("prefers GOBIN", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		got, err := resolveGasperAIBinaryTarget(goPath)
		want := filepath.Join(goBin, binName)
		if err != nil || got != want {
			t.Fatalf("target = %q, err = %v; want %q", got, err, want)
		}
	})

	t.Run("reports a different executable on PATH", func(t *testing.T) {
		shadowDir := t.TempDir()
		shadow := filepath.Join(shadowDir, binName)
		if err := os.WriteFile(shadow, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", shadowDir)
		_, err := resolveGasperAIBinaryTarget(goPath)
		if err == nil || !strings.Contains(err.Error(), shadow) || !strings.Contains(err.Error(), filepath.Join(goBin, binName)) {
			t.Fatalf("expected both conflicting paths, got %v", err)
		}
	})

	t.Run("uses the first GOPATH entry without GOBIN", func(t *testing.T) {
		goBin = ""
		t.Setenv("PATH", t.TempDir())
		got, err := resolveGasperAIBinaryTarget(goPath)
		want := filepath.Join(goPath, "bin", binName)
		if err != nil || got != want {
			t.Fatalf("target = %q, err = %v; want %q", got, err, want)
		}
	})

	t.Run("refuses cross-compiled GOOS or GOARCH environment", func(t *testing.T) {
		prev := runUpgradeCommand
		t.Cleanup(func() { runUpgradeCommand = prev })
		runUpgradeCommand = func(_ string, _ string, _ ...string) (string, error) {
			data, err := json.Marshal(map[string]string{
				"GOBIN":      t.TempDir(),
				"GOPATH":     goPaths,
				"GOOS":       "linux",
				"GOARCH":     "arm64",
				"GOHOSTOS":   "windows",
				"GOHOSTARCH": "amd64",
			})
			return string(data), err
		}
		t.Setenv("PATH", t.TempDir())
		if _, err := resolveGasperAIBinaryTarget(goPath); err == nil || !strings.Contains(err.Error(), "cross-compiled upgrade") {
			t.Fatalf("expected cross-compiled upgrade refusal, got %v", err)
		}
	})
}

func TestUpgradeReplacesRunningWindowsBinary(t *testing.T) {
	if os.Getenv("GASPERAI_TEST_UPGRADE_CHILD") == "1" {
		var untilEOF [1]byte
		_, _ = os.Stdin.Read(untilEOF[:])
		return
	}
	if runtime.GOOS != "windows" || testing.Short() {
		t.Skip("requires a running Windows binary")
	}

	startGasperAI := func(target string) {
		t.Helper()
		child := exec.Command(target, "-test.run", "^TestUpgradeReplacesRunningWindowsBinary$")
		child.Env = append(os.Environ(), "GASPERAI_TEST_UPGRADE_CHILD=1")
		stdin, err := child.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := child.Start(); err != nil {
			_ = stdin.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = stdin.Close()
			_ = child.Wait()
		})
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "gasperai.exe")
	staged := filepath.Join(dir, "staged.exe")
	for _, path := range []string{target, staged} {
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	startGasperAI(target)
	if err := installStagedGasperAIBinary(staged, target); err != nil {
		t.Fatal(err)
	}

	// Keep both older generations running while installing the next one.
	startGasperAI(target)
	if err := os.WriteFile(staged, []byte("new binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installStagedGasperAIBinary(staged, target); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new binary" {
		t.Fatalf("installed binary = %q, err = %v", got, err)
	}
}

func TestTUIUpgradeViewActionsAndErrors(t *testing.T) {
	expectedBinName := "gasperai"
	if runtime.GOOS == "windows" {
		expectedBinName = "gasperai.exe"
	}

	t.Run("non-repo workspace surfaces error cleanly without quitting", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		t.Setenv("GASPERAI_REPO_DIR", "")

		m := newTUIModel(root)
		m, _ = sendRune(m, '4')
		if m.view != tuiViewUpgrade {
			t.Fatalf("view = %v, want upgrade", m.view)
		}
		if !strings.Contains(m.View(), errGasperAIRepoNotFound) {
			t.Fatalf("upgrade view missing repo not found error:\n%s", m.View())
		}

		m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("failed upgrade should remain in TUI without quitting")
		}
		if !m.statusErr || !strings.Contains(m.statusMsg, errGasperAIRepoNotFound) {
			t.Fatalf("unexpected status on missing repo: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
	})

	t.Run("rebuild and pull-upgrade invoke expected commands via GASPERAI_REPO_DIR", func(t *testing.T) {
		workspace := t.TempDir()
		repo := t.TempDir()
		fakeGoPath := t.TempDir()
		t.Setenv("PATH", t.TempDir())
		write(t, repo, "go.mod", "module gasperai\n")
		wantRepo, err := canonicalLocation(repo)
		if err != nil {
			t.Fatal(err)
		}
		wantTarget := filepath.Join(fakeGoPath, "bin", expectedBinName)

		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		t.Setenv("GASPERAI_REPO_DIR", repo)

		origRunner := runUpgradeCommand
		t.Cleanup(func() { runUpgradeCommand = origRunner })

		var calls []recordedUpgradeCall
		runUpgradeCommand = func(dir, name string, args ...string) (string, error) {
			calls = append(calls, recordedUpgradeCall{dir: dir, name: name, args: slices.Clone(args)})
			switch name {
			case "go":
				if slices.Equal(args, []string{"env", "-json", "GOBIN", "GOPATH", "GOOS", "GOARCH", "GOHOSTOS", "GOHOSTARCH"}) {
					data, err := json.Marshal(map[string]string{"GOPATH": fakeGoPath})
					return string(data), err
				}
				if len(args) != 5 || args[0] != "build" || args[2] != "-o" {
					return "", errors.New("unexpected build arguments")
				}
				return "built binary ok\n", os.WriteFile(args[3], []byte("built binary"), 0o755)
			case "git":
				return "Already up to date.\n", nil
			default:
				return "", nil
			}
		}

		m := newTUIModel(workspace)
		m, _ = sendRune(m, '4')
		if m.upgradeRepoDir != wantRepo || m.upgradeTarget != wantTarget {
			t.Fatalf("upgrade paths = (%q, %q), want (%q, %q)", m.upgradeRepoDir, m.upgradeTarget, wantRepo, wantTarget)
		}
		if view := m.View(); !strings.Contains(view, "Source repo:") || !strings.Contains(view, "Target binary:") || !strings.Contains(view, expectedBinName) {
			t.Fatalf("upgrade view missing repo or target labels:\n%s", view)
		}

		// Option 0: Rebuild & Install
		calls = nil
		m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("rebuild should stay in TUI without quitting")
		}
		if m.statusErr || !strings.Contains(m.statusMsg, "Rebuilt and installed") || !strings.Contains(m.statusMsg, wantTarget) {
			t.Fatalf("unexpected rebuild status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		foundBuild := false
		for _, c := range calls {
			if c.name == "git" {
				t.Fatalf("Rebuild & Install should not invoke git: %+v", calls)
			}
			if c.name == "go" && len(c.args) > 0 && c.args[0] == "build" {
				foundBuild = true
				stage := c.args[3]
				wantArgs := []string{"build", "-buildvcs=false", "-o", stage, "./cmd/gasperai"}
				if c.dir != wantRepo || !slices.Equal(c.args, wantArgs) || filepath.Dir(filepath.Dir(stage)) != filepath.Dir(wantTarget) || stage == wantTarget {
					t.Fatalf("unexpected staged build: dir=%q args=%v", c.dir, c.args)
				}
			}
		}
		if !foundBuild {
			t.Fatalf("expected go build call, got %+v", calls)
		}

		if got, err := os.ReadFile(wantTarget); err != nil || string(got) != "built binary" {
			t.Fatalf("installed binary = %q, err = %v", got, err)
		}

		// Option 1: Pull & Upgrade
		calls = nil
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown})
		m, cmd = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("pull & upgrade should stay in TUI without quitting")
		}
		if m.statusErr || !strings.Contains(m.statusMsg, "Pulled and upgraded") || !strings.Contains(m.statusMsg, wantTarget) {
			t.Fatalf("unexpected pull & upgrade status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		var execSeq []string
		for _, c := range calls {
			if c.name == "git" || (c.name == "go" && len(c.args) > 0 && c.args[0] == "build") {
				if c.dir != wantRepo {
					t.Fatalf("command %s ran in %q, want %q", c.name, c.dir, wantRepo)
				}
				execSeq = append(execSeq, c.name+" "+c.args[0])
			}
		}
		wantSeq := []string{
			"git pull",
			"go build",
		}
		if !slices.Equal(execSeq, wantSeq) {
			t.Fatalf("pull & upgrade sequence = %v, want %v", execSeq, wantSeq)
		}
		if view := m.View(); !strings.Contains(view, "Already up to date.") || !strings.Contains(view, "built binary ok") {
			t.Fatalf("upgrade view missing command output:\n%s", view)
		}
	})

	t.Run("command failures surface clearly without quitting", func(t *testing.T) {
		repo := t.TempDir()
		fakeGoPath := t.TempDir()
		t.Setenv("PATH", t.TempDir())
		write(t, repo, "go.mod", "module gasperai\n")

		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		t.Setenv("GASPERAI_REPO_DIR", "")

		origRunner := runUpgradeCommand
		t.Cleanup(func() { runUpgradeCommand = origRunner })

		// Pull failure aborts before go build.
		buildCalled := false
		runUpgradeCommand = func(dir, name string, args ...string) (string, error) {
			if name == "go" && slices.Equal(args, []string{"env", "-json", "GOBIN", "GOPATH", "GOOS", "GOARCH", "GOHOSTOS", "GOHOSTARCH"}) {
				data, err := json.Marshal(map[string]string{"GOPATH": fakeGoPath})
				return string(data), err
			}
			if name == "git" {
				return "fatal: Not possible to fast-forward\n", errors.New("exit status 128")
			}
			buildCalled = true
			return "", nil
		}

		m := newTUIModel(repo)
		m, _ = sendRune(m, '4')
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyDown}) // Pull & Upgrade
		m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("pull error should not quit TUI")
		}
		if buildCalled {
			t.Fatal("go build should not run after git pull failure")
		}
		if !m.statusErr || !strings.Contains(m.statusMsg, "git pull --ff-only failed") || !strings.Contains(m.statusMsg, "fast-forward") {
			t.Fatalf("unexpected pull failure status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}

		// Build failure surfaces compiler output and keeps the installed binary.
		target := filepath.Join(fakeGoPath, "bin", expectedBinName)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("previous binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		runUpgradeCommand = func(dir, name string, args ...string) (string, error) {
			if name == "go" && slices.Equal(args, []string{"env", "-json", "GOBIN", "GOPATH", "GOOS", "GOARCH", "GOHOSTOS", "GOHOSTARCH"}) {
				data, err := json.Marshal(map[string]string{"GOPATH": fakeGoPath})
				return string(data), err
			}
			if name == "go" && len(args) > 0 && args[0] == "build" {
				return "tui.go:1: syntax error\n", errors.New("exit status 1")
			}
			return "", nil
		}
		m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyUp}) // Rebuild & Install
		m, cmd = sendKey(m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatal("build error should not quit TUI")
		}
		if !m.statusErr || !strings.Contains(m.statusMsg, "go build -buildvcs=false failed") || !strings.Contains(m.statusMsg, "syntax error") {
			t.Fatalf("unexpected build failure status: err=%v msg=%q", m.statusErr, m.statusMsg)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "previous binary" {
			t.Fatalf("previous binary = %q, err = %v", got, err)
		}
	})
}

func TestParseBlockingUpgradeProcesses(t *testing.T) {
	csvOut := strings.Join([]string{
		`"gasperai.exe","1001","Console","1","12,000 K"`,
		`"gasperai.exe","2002","Console","1","12,000 K"`,
		`"gaspershell.exe","3003","Console","1","28,000 K"`,
		`"notepad.exe","4004","Console","1","4,000 K"`,
	}, "\r\n")

	got := parseBlockingUpgradeProcesses(csvOut, "gasperai.exe", 1001)
	want := []string{"gasperai.exe (PID 2002)", "gaspershell.exe (PID 3003)"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestInstallStagedGasperAIBinaryReportsBlockingProcessesOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only rename lock diagnostic")
	}
	origRename := upgradeRenameFile
	origFind := findBlockingUpgradeProcesses
	t.Cleanup(func() {
		upgradeRenameFile = origRename
		findBlockingUpgradeProcesses = origFind
	})

	upgradeRenameFile = func(_, _ string) error {
		return errors.New("Access is denied.")
	}
	findBlockingUpgradeProcesses = func(string) []string {
		return []string{"gaspershell.exe (PID 777)"}
	}

	err := installStagedGasperAIBinary(`C:\tmp\staged.exe`, `C:\bin\gasperai.exe`)
	if err == nil || !strings.Contains(err.Error(), "gaspershell.exe (PID 777)") {
		t.Fatalf("expected blocking process diagnostic, got %v", err)
	}
}
