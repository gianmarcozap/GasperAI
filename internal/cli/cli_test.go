package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestCLIUsageDocumentsCoreCommands(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := Run(root, []string{"--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--help exited %d: %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"gasperai [tui]",
		"gasperai version",
		"gasperai doctor [--probe] [--all-hosts] [--task ID]",
		"gasperai profile list",
		"gasperai profile use PROFILE",
		"gasperai profile policy PROFILE",
		"gasperai profile controlled PROFILE on|off",
		"gasperai tasks",
		"gasperai sync",
		"gasperai memorin checkpoint TASK_ID SUMMARY",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("--help output missing %q:\n%s", want, out)
		}
	}
}

func TestCLIVersionFlagAndSubcommand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	for _, arg := range []string{"version", "--version", "-v"} {
		var stdout, stderr bytes.Buffer
		if code := Run(root, []string{arg}, &stdout, &stderr); code != 0 {
			t.Fatalf("%s exited %d: %s", arg, code, stderr.String())
		}
		if !strings.HasPrefix(stdout.String(), "gasperai ") {
			t.Fatalf("%s output = %q, want prefix %q", arg, stdout.String(), "gasperai ")
		}
	}
}

func TestCLIDispatchTUIAndHelp(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		hookErr        error
		wantCode       int
		wantHookCalled bool
		wantStdout     []string
		wantStderr     []string
	}{
		{
			name:           "help flag documents tui and preserves existing commands",
			args:           []string{"--help"},
			wantCode:       0,
			wantHookCalled: false,
			wantStdout:     []string{"gasperai [tui]", "gasperai setup", "gasperai init", "gasperai switch-profile", "gasperai memorin recent"},
		},
		{
			name:           "help subcommand documents tui",
			args:           []string{"help"},
			wantCode:       0,
			wantHookCalled: false,
			wantStdout:     []string{"gasperai [tui]", "gasperai start"},
		},
		{
			name:           "no arguments launches tui hook",
			args:           nil,
			wantCode:       0,
			wantHookCalled: true,
		},
		{
			name:           "tui subcommand launches tui hook",
			args:           []string{"tui"},
			wantCode:       0,
			wantHookCalled: true,
		},
		{
			name:           "tui hook error returns exit 1",
			args:           []string{"tui"},
			hookErr:        errors.New("terminal unavailable"),
			wantCode:       1,
			wantHookCalled: true,
			wantStderr:     []string{"terminal unavailable"},
		},
		{
			name:           "tui rejects extra arguments with exit 2",
			args:           []string{"tui", "extra"},
			wantCode:       2,
			wantHookCalled: false,
			wantStderr:     []string{"Usage: gasperai [tui]"},
		},
		{
			name:           "tui rejects extra flag with exit 2",
			args:           []string{"tui", "--help"},
			wantCode:       2,
			wantHookCalled: false,
			wantStderr:     []string{"Usage: gasperai [tui]"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
			orig := launchTUI
			t.Cleanup(func() { launchTUI = orig })

			called := false
			gotRoot := ""
			launchTUI = func(r string, _, _ io.Writer) error {
				called = true
				gotRoot = r
				return tt.hookErr
			}

			var stdout, stderr bytes.Buffer
			code := Run(root, tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, tt.wantCode, stdout.String(), stderr.String())
			}
			if called != tt.wantHookCalled {
				t.Fatalf("launchTUI called = %v, want %v", called, tt.wantHookCalled)
			}
			if tt.wantHookCalled && gotRoot != root {
				t.Fatalf("launchTUI root = %q, want %q", gotRoot, root)
			}
			for _, sub := range tt.wantStdout {
				if !strings.Contains(stdout.String(), sub) {
					t.Errorf("stdout missing %q: %s", sub, stdout.String())
				}
			}
			for _, sub := range tt.wantStderr {
				if !strings.Contains(stderr.String(), sub) {
					t.Errorf("stderr missing %q: %s", sub, stderr.String())
				}
			}
		})
	}
}

func TestCLIDispatchMemorinCheckpoint(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())

	var stdout, stderr bytes.Buffer
	if code := Run(root, []string{"memorin", "checkpoint", "cli-cp", "Saved state", "--next", "Resume"}, &stdout, &stderr); code != 0 {
		t.Fatalf("memorin checkpoint exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"task_id": "cli-cp"`) || !strings.Contains(stdout.String(), `"revision": 1`) {
		t.Fatalf("unexpected memorin checkpoint output: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(root, []string{"memory", "checkpoint", "cli-cp", "Updated via alias"}, &stdout, &stderr); code != 0 {
		t.Fatalf("memory checkpoint alias exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"revision": 2`) {
		t.Fatalf("unexpected memory checkpoint alias output: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(root, []string{"memorin", "checkpoint", "cli-cp", "Bad", "--unknown", "1"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 on invalid flag, got %d; stderr=%q", code, stderr.String())
	}
}

func TestCLIDispatchDoctorTask(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	emptyEnv := t.TempDir()
	t.Setenv("PATH", emptyEnv)
	t.Setenv("LOCALAPPDATA", emptyEnv)
	t.Setenv("USERPROFILE", emptyEnv)
	t.Setenv("HOME", emptyEnv)

	var stdout, stderr bytes.Buffer
	if code := Run(root, []string{"doctor", "--task"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "[--task ID]") {
		t.Fatalf("doctor --task without ID: code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(root, []string{"doctor", "--task", "missing-task"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "not found") {
		t.Fatalf("doctor --task missing-task: code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(root, []string{"setup", "--host", "antigravity", "--scope", "workspace"}, &stdout, &stderr); code != 0 {
		t.Fatalf("setup failed: code=%d stderr=%q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run(root, []string{"start", "cli-diag", "-", "Diagnose task", "Prepare"}, &stdout, &stderr); code != 0 {
		t.Fatalf("start failed: code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(root, []string{"doctor", "--task", "cli-diag"}, &stdout, &stderr); code != 0 {
		t.Fatalf("doctor --task cli-diag failed: code=%d stderr=%q", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, `"task_diagnosis"`) || !strings.Contains(out, `"task_id": "cli-diag"`) || !strings.Contains(out, `"status": "unprepared"`) {
		t.Fatalf("unexpected doctor --task output:\n%s", out)
	}
}
