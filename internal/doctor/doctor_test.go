package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gianmarcozap/GasperAI/internal/workflow"
)

func invoke(t *testing.T, root string, want int, args ...string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if got := workflow.Run(root, args, &stdout, &stderr); got != want {
		t.Fatalf("%v: exit = %d, want %d; stderr: %s", args, got, want, &stderr)
	}
	return stdout.Bytes()
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runDoctorTest(root string, args []string, stdout, stderr *bytes.Buffer) int {
	code, err := RunCLI(root, args, stdout)
	if err != nil {
		if code == 2 {
			fmt.Fprintln(stderr, err)
			return 2
		}
		fmt.Fprintln(stderr, "gasperai:", err)
		return 1
	}
	return code
}

const (
	testAgyHelp   = "Usage: agy [options]\n  --model <id>\n  --effort <level>\n  --mode <mode>\n  --sandbox\n  --disable-slash-commands\n  --input-format <fmt>\n  --output-format <fmt>\n  --print-timeout <dur>\n"
	testCodexHelp = "Usage: codex exec [options]\n  --model <id>\n  --sandbox <mode>\n  --json\n  --ignore-user-config\n  --ignore-rules\n  --ephemeral\n"
	testAgyModels = "ID\tNAME\tTIER\r\ngemini-4-argon-high\tGemini 4 Argon\thigh\r\ngemini-4-neon-high\tGemini 4 Neon\thigh\r\ngemini-4-neon-medium\tGemini 4 Neon\tmedium\r\ngemini-4-hydrogen-high\tGemini 4 Hydrogen\thigh\r\ngemini-4-hydrogen-medium\tGemini 4 Hydrogen\tmedium\r\ngemini-3.8-flash-high\tGemini 3.8 Flash\thigh\r\ngemini-4.5-pro-high\tGemini 4.5 Pro\thigh\r\n"
)

func mockDoctorEnv(
	t *testing.T,
	locator doctorHostLocator,
	cmdRunner doctorCommandRunner,
	probeRunner doctorLiveProbeRunner,
) {
	t.Helper()
	origLocator := locateHostBinary
	origCmd := runDoctorCommand
	origProbe := runDoctorLiveProbe
	t.Cleanup(func() {
		locateHostBinary = origLocator
		runDoctorCommand = origCmd
		runDoctorLiveProbe = origProbe
	})
	if locator != nil {
		locateHostBinary = locator
	}
	if cmdRunner != nil {
		runDoctorCommand = cmdRunner
	}
	if probeRunner != nil {
		runDoctorLiveProbe = probeRunner
	}
}

func TestDoctorReportsRunningAndResolvedExecutables(t *testing.T) {
	dir := t.TempDir()
	bin := "gasperai"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	resolved := filepath.Join(dir, bin)
	if err := os.WriteFile(resolved, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	running, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mockDoctorEnv(t, func(_, _ string) (string, error) { return "", os.ErrNotExist }, nil, nil)
	code, report, stderr := runDoctorJSON(t, dir)
	if code != 0 {
		t.Fatalf("doctor exit = %d; stderr: %s", code, stderr)
	}
	got := report.Binary
	if got.Executable != running || got.Resolved != resolved || got.Warning == "" {
		t.Fatalf("binary status = %+v; want running %q, resolved %q, and a warning", got, running, resolved)
	}
}

func TestSemverParsingAndComparison(t *testing.T) {
	parseCases := []struct {
		input string
		want  semver
		ok    bool
	}{
		{"1.5.14", semver{Major: 1, Minor: 5, Patch: 14}, true},
		{"v0.170.0", semver{Major: 0, Minor: 170, Patch: 0}, true},
		{" V2.10.3 ", semver{Major: 2, Minor: 10, Patch: 3}, true},
		{"codex-cli 0.170.0", semver{}, false},
		{"1.5", semver{}, false},
		{"abc", semver{}, false},
		{"", semver{}, false},
	}
	for _, tc := range parseCases {
		got, ok := parseSemver(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseSemver(%q) = (%+v, %v), want (%+v, %v)", tc.input, got, ok, tc.want, tc.ok)
		}
	}

	extractCases := []struct {
		input string
		want  semver
		ok    bool
	}{
		{"codex-cli 0.170.0", semver{Major: 0, Minor: 170, Patch: 0}, true},
		{"agy 1.5.14 (build 102)", semver{Major: 1, Minor: 5, Patch: 14}, true},
		{"v1.6.0-rc.1", semver{Major: 1, Minor: 6, Patch: 0}, true},
		{"0.170.2-x86_64-pc-windows-msvc", semver{Major: 0, Minor: 170, Patch: 2}, true},
		{"no version here", semver{}, false},
	}
	for _, tc := range extractCases {
		got, ok := extractSemver(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("extractSemver(%q) = (%+v, %v), want (%+v, %v)", tc.input, got, ok, tc.want, tc.ok)
		}
	}

	atLeastCases := []struct {
		ver string
		min string
		ok  bool
	}{
		{"1.5.14", "1.5.14", true},
		{"1.5.15", "1.5.14", true},
		{"1.6.0", "1.5.14", true},
		{"2.0.0", "1.5.14", true},
		{"1.5.13", "1.5.14", false},
		{"1.4.99", "1.5.14", false},
		{"codex-cli 0.170.0", "0.170.0", true},
		{"codex-cli 0.171.0", "0.170.0", true},
		{"codex-cli 0.169.9", "0.170.0", false},
		{"unknown", "0.170.0", false},
	}
	for _, tc := range atLeastCases {
		if _, ok := semverAtLeast(tc.ver, tc.min); ok != tc.ok {
			t.Errorf("semverAtLeast(%q, %q) = %v, want %v", tc.ver, tc.min, ok, tc.ok)
		}
	}
}

func TestMissingCapabilityFlags(t *testing.T) {
	if missing := missingCapabilityFlags(testAgyHelp, antigravityRequiredFlags); len(missing) != 0 {
		t.Fatalf("expected no missing agy flags, got %v", missing)
	}
	if missing := missingCapabilityFlags(testCodexHelp, codexRequiredExecFlags); len(missing) != 0 {
		t.Fatalf("expected no missing codex flags, got %v", missing)
	}

	// Prefix collisions such as --model-provider or --jsonl must not satisfy --model or --json.
	partialCodexHelp := "Options:\n  --model-provider <p>\n  --sandbox=workspace-write\n  --jsonl\n  --ignore-user-config\n  --ignore-rules\n"
	got := missingCapabilityFlags(partialCodexHelp, codexRequiredExecFlags)
	want := []string{"--model", "--json", "--ephemeral"}
	if !slices.Equal(got, want) {
		t.Fatalf("missingCapabilityFlags = %v, want %v", got, want)
	}
}

func TestParseAndDiscoverAntigravityModels(t *testing.T) {
	raw := strings.Join([]string{
		"",
		"ID\tNAME\tDESCRIPTION\r",
		"MODEL\tTIER\r",
		"---\t---\r",
		"Error: warning line ignored",
		"No models available",
		"gemini-4-neon-high\tGemini 4 Neon\tHigh\r",
		"gemini-4.5-pro-high\tGemini 4.5 Pro\tHigh\r",
		"gemini-4-neon-high\tDuplicate\tIgnored\r",
		"claude-opus-5-5-medium",
	}, "\n")
	parsed := parseAntigravityModels(raw)
	wantParsed := []string{"gemini-4-neon-high", "gemini-4.5-pro-high", "claude-opus-5-5-medium"}
	if !slices.Equal(parsed, wantParsed) {
		t.Fatalf("parseAntigravityModels = %v, want %v", parsed, wantParsed)
	}

	fallback := []string{"gemini-4-argon-high", "gemini-4-neon-high"}
	root := t.TempDir()

	t.Run("offline or missing binary falls back cleanly", func(t *testing.T) {
		mockDoctorEnv(t,
			func(string, string) (string, error) { return "", errors.New("not found") },
			func(context.Context, string, string, ...string) (string, error) {
				t.Fatal("command runner should not run when binary is missing")
				return "", nil
			},
			nil,
		)
		got := discoverAntigravityModels(root, fallback)
		if !slices.Equal(got, fallback) {
			t.Fatalf("got %v, want fallback %v", got, fallback)
		}
	})

	t.Run("command failure falls back cleanly", func(t *testing.T) {
		mockDoctorEnv(t,
			func(string, string) (string, error) { return `C:\agy\bin\agy.exe`, nil },
			func(context.Context, string, string, ...string) (string, error) {
				return "", errors.New("network unreachable")
			},
			nil,
		)
		got := discoverAntigravityModels(root, fallback)
		if !slices.Equal(got, fallback) {
			t.Fatalf("got %v, want fallback %v", got, fallback)
		}
	})

	t.Run("live models merge with curated fallback without duplicates", func(t *testing.T) {
		mockDoctorEnv(t,
			func(string, string) (string, error) { return `C:\agy\bin\agy.exe`, nil },
			func(_ context.Context, _, _ string, args ...string) (string, error) {
				if slices.Equal(args, []string{"models"}) {
					return "ID\tName\ngemini-4-neon-high\tNeon\ngemini-5-ultra\tUltra\n", nil
				}
				return "", errors.New("unexpected command")
			},
			nil,
		)
		got := discoverAntigravityModels(root, fallback)
		want := []string{"gemini-4-argon-high", "gemini-4-neon-high", "gemini-5-ultra"}
		if !slices.Equal(got, want) {
			t.Fatalf("merged models = %v, want %v", got, want)
		}
	})
}

func runDoctorJSON(t *testing.T, root string, args ...string) (int, doctorReport, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runDoctorTest(root, args, &stdout, &stderr)
	var report doctorReport
	if stdout.Len() > 0 && strings.HasPrefix(strings.TrimSpace(stdout.String()), "{") {
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("invalid doctor JSON: %v\nraw:\n%s", err, stdout.String())
		}
	}
	return code, report, stderr.String()
}

func hostStatusByName(t *testing.T, report doctorReport, host string) doctorHostStatus {
	t.Helper()
	for _, h := range report.Hosts {
		if h.Host == host {
			return h
		}
	}
	t.Fatalf("missing host %q in doctorReport: %+v", host, report.Hosts)
	return doctorHostStatus{}
}

func TestDoctorCLI(t *testing.T) {
	t.Run("help and invalid arguments", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())

		var stdout, stderr bytes.Buffer
		if code := runDoctorTest(root, []string{"--help"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "Usage: gasperai doctor [--probe] [--all-hosts] [--task ID]") {
			t.Fatalf("doctor --help failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}

		for _, badArgs := range [][]string{
			{"--bogus"},
			{"extra"},
			{"--probe", "extra"},
			{"--task"},
			{"--task", "a", "--task", "b"},
			{"--task", "../bad"},
			{"--task", "InvalidID"},
			{"--task", "--probe"},
		} {
			stdout.Reset()
			stderr.Reset()
			if code := runDoctorTest(root, badArgs, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "Usage: gasperai doctor [--probe] [--all-hosts] [--task ID]") {
				t.Fatalf("args %v: code=%d stdout=%q stderr=%q (want code 2)", badArgs, code, stdout.String(), stderr.String())
			}
		}

		stdout.Reset()
		stderr.Reset()
		if code := runDoctorTest(root, []string{"--task", "nonexistent-task"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "not found") {
			t.Fatalf("nonexistent task: code=%d stdout=%q stderr=%q (want code 1)", code, stdout.String(), stderr.String())
		}
	})

	t.Run("healthy antigravity workspace with all host statuses", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		invoke(t, root, 0, "setup", "--host", "antigravity", "--scope", "workspace")
		invoke(t, root, 0, "sync")

		mockDoctorEnv(t,
			func(host, _ string) (string, error) {
				switch host {
				case hostAntigravity:
					return `C:\Users\dev\AppData\Local\agy\bin\agy.exe`, nil
				case hostCodex:
					return `C:\Users\dev\AppData\Local\Programs\OpenAI\Codex\bin\codex.exe`, nil
				default:
					return "", errors.New("not installed")
				}
			},
			func(_ context.Context, _, exe string, args ...string) (string, error) {
				if strings.Contains(exe, "agy.exe") {
					switch {
					case slices.Equal(args, []string{"--version"}):
						return "1.5.14\n", nil
					case slices.Equal(args, []string{"--help"}):
						return testAgyHelp, nil
					case slices.Equal(args, []string{"models"}):
						return testAgyModels, nil
					}
				}
				if strings.Contains(exe, "codex.exe") {
					switch {
					case slices.Equal(args, []string{"--version"}):
						return "codex-cli 0.170.0\n", nil
					case slices.Equal(args, []string{"exec", "--help"}):
						return testCodexHelp, nil
					}
				}
				return "", errors.New("unexpected command")
			},
			func(context.Context, string, string, string, string, string) (roleResult, error) {
				t.Fatal("zero-token doctor must not invoke live probe")
				return roleResult{}, nil
			},
		)

		code, report, stderr := runDoctorJSON(t, root)
		if code != 0 || stderr != "" {
			t.Fatalf("doctor exited %d stderr=%q", code, stderr)
		}
		if !report.Healthy || !report.Config.Valid || report.Config.Host != hostAntigravity || report.Config.DefaultProfile != "antigravity" {
			t.Fatalf("unexpected healthy config/report: %+v", report)
		}
		if len(report.Config.ModelWarnings) != 0 {
			t.Fatalf("unexpected model warnings: %v", report.Config.ModelWarnings)
		}
		if report.Sync.Status != "in_sync" || len(report.Sync.PendingUpdates) != 0 {
			t.Fatalf("unexpected sync status: %+v", report.Sync)
		}
		if report.Probe != nil {
			t.Fatalf("expected nil probe without --probe, got %+v", report.Probe)
		}
		agy := hostStatusByName(t, report, hostAntigravity)
		if agy.Status != "ready" || !agy.VersionOK || agy.Version != "1.5.14" || agy.DiscoveredModelsCount != 7 {
			t.Fatalf("unexpected antigravity status: %+v", agy)
		}
		codex := hostStatusByName(t, report, hostCodex)
		if codex.Status != "ready" || !codex.VersionOK || codex.Version != "0.170.0" {
			t.Fatalf("unexpected codex status: %+v", codex)
		}
		claude := hostStatusByName(t, report, hostClaude)
		if claude.Status != "not_installed" {
			t.Fatalf("unexpected claude status: %+v", claude)
		}
	})

	t.Run("outdated CLI and missing capability flags", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		invoke(t, root, 0, "setup", "--host", "antigravity", "--scope", "workspace")
		invoke(t, root, 0, "sync")

		mockDoctorEnv(t,
			func(host, _ string) (string, error) {
				switch host {
				case hostAntigravity:
					return `C:\agy\bin\agy.exe`, nil
				case hostCodex:
					return `C:\codex\bin\codex.exe`, nil
				default:
					return "", errors.New("not installed")
				}
			},
			func(_ context.Context, _, exe string, args ...string) (string, error) {
				if strings.Contains(exe, "agy.exe") {
					switch {
					case slices.Equal(args, []string{"--version"}):
						return "1.5.13\n", nil
					case slices.Equal(args, []string{"--help"}):
						return testAgyHelp, nil
					}
				}
				if strings.Contains(exe, "codex.exe") {
					switch {
					case slices.Equal(args, []string{"--version"}):
						return "codex-cli 0.171.0\n", nil
					case slices.Equal(args, []string{"exec", "--help"}):
						return "Usage: codex exec\n  --model <id>\n  --sandbox <m>\n  --json\n", nil
					}
				}
				return "", nil
			},
			nil,
		)

		code, report, _ := runDoctorJSON(t, root)
		if code != 0 || report.Healthy {
			t.Fatalf("expected unhealthy code 0 report, got code=%d report=%+v", code, report)
		}
		agy := hostStatusByName(t, report, hostAntigravity)
		if agy.Status != "outdated" || agy.VersionOK || agy.Version != "1.5.13" {
			t.Fatalf("expected outdated antigravity status, got %+v", agy)
		}
		codex := hostStatusByName(t, report, hostCodex)
		if codex.Status != "incompatible" || !codex.VersionOK || !slices.Equal(codex.MissingFlags, []string{"--ignore-user-config", "--ignore-rules", "--ephemeral"}) {
			t.Fatalf("expected incompatible codex with missing flags, got %+v", codex)
		}
	})

	t.Run("sync drift, gentle-ai conflict, and unknown model warning", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		write(t, root, "gasperai.json", `{
			"default_profile": "custom",
			"profiles": {
				"custom": {
					"host": "antigravity",
					"roles": {
						"orchestrator": {"model": "gemini-retired-model"},
						"worker": {"model": "gemini-4-hydrogen-high"}
					}
				}
			}
		}`)

		mockDoctorEnv(t,
			func(host, _ string) (string, error) {
				if host == hostAntigravity {
					return `C:\agy\bin\agy.exe`, nil
				}
				return "", errors.New("not installed")
			},
			func(_ context.Context, _, _ string, args ...string) (string, error) {
				switch {
				case slices.Equal(args, []string{"--version"}):
					return "1.6.0\n", nil
				case slices.Equal(args, []string{"--help"}):
					return testAgyHelp, nil
				case slices.Equal(args, []string{"models"}):
					return testAgyModels, nil
				}
				return "", nil
			},
			nil,
		)

		code, report, _ := runDoctorJSON(t, root)
		if code != 0 {
			t.Fatalf("unexpected code %d", code)
		}
		if report.Sync.Status != "needs_sync" || !slices.Equal(report.Sync.PendingUpdates, []string{"AGENTS.md", ".agents/skills/gasperai-profile/SKILL.md"}) {
			t.Fatalf("expected sync drift, got %+v", report.Sync)
		}
		if len(report.Config.ModelWarnings) != 1 || !strings.Contains(report.Config.ModelWarnings[0], "gemini-retired-model") {
			t.Fatalf("expected warning for gemini-retired-model, got %v", report.Config.ModelWarnings)
		}

		// Gentle AI marker causes sync error and marks workspace unhealthy.
		write(t, root, "AGENTS.md", "<!-- gentle-ai:orchestrator -->\nOwned by Gentle AI\n")
		_, conflictReport, _ := runDoctorJSON(t, root)
		if conflictReport.Sync.Status != "error" || conflictReport.Healthy {
			t.Fatalf("expected sync error and unhealthy report, got sync=%+v healthy=%v", conflictReport.Sync, conflictReport.Healthy)
		}
	})
}

func TestDoctorProbe(t *testing.T) {
	t.Run("probe success and failure against active antigravity host", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		invoke(t, root, 0, "setup", "--host", "antigravity", "--scope", "workspace")
		invoke(t, root, 0, "sync")

		var gotModel string
		var probeErr error
		mockDoctorEnv(t,
			func(host, _ string) (string, error) {
				if host == hostAntigravity {
					return `C:\agy\bin\agy.exe`, nil
				}
				return "", errors.New("not installed")
			},
			func(_ context.Context, _, _ string, args ...string) (string, error) {
				switch {
				case slices.Equal(args, []string{"--version"}):
					return "1.5.14\n", nil
				case slices.Equal(args, []string{"--help"}):
					return testAgyHelp, nil
				case slices.Equal(args, []string{"models"}):
					return testAgyModels, nil
				}
				return "", nil
			},
			func(_ context.Context, _, _, _, model, _ string) (roleResult, error) {
				gotModel = model
				if probeErr != nil {
					return roleResult{}, probeErr
				}
				return roleResult{Message: "OK"}, nil
			},
		)

		code, report, _ := runDoctorJSON(t, root, "--probe")
		if code != 0 || !report.Healthy || report.Probe == nil || !report.Probe.Ok {
			t.Fatalf("expected healthy probe report, got code=%d report=%+v", code, report)
		}
		if report.Probe.Host != hostAntigravity || report.Probe.Model != "gemini-3.8-flash-high" || gotModel != "gemini-3.8-flash-high" || report.Probe.Message != "OK" {
			t.Fatalf("unexpected probe details: %+v", report.Probe)
		}

		probeErr = errors.New("stream-json handshake failed")
		code, failReport, _ := runDoctorJSON(t, root, "--probe")
		if code != 0 || failReport.Healthy || failReport.Probe == nil || failReport.Probe.Ok || !strings.Contains(failReport.Probe.Error, "stream-json handshake failed") {
			t.Fatalf("expected failed probe report, got code=%d report=%+v", code, failReport)
		}
	})

	t.Run("probe supports active codex and claude workspaces", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		invoke(t, root, 0, "setup", "--host", "codex", "--scope", "workspace")
		invoke(t, root, 0, "sync")

		var gotHost, gotModel string
		mockDoctorEnv(t,
			func(host, _ string) (string, error) {
				if host == hostCodex {
					return `C:\codex\bin\codex.exe`, nil
				}
				return "", errors.New("not installed")
			},
			func(_ context.Context, _, _ string, args ...string) (string, error) {
				if slices.Equal(args, []string{"--version"}) {
					return "codex-cli 0.170.0\n", nil
				}
				return testCodexHelp, nil
			},
			func(_ context.Context, _, host, _, model, _ string) (roleResult, error) {
				gotHost, gotModel = host, model
				return roleResult{Message: "OK"}, nil
			},
		)

		code, report, _ := runDoctorJSON(t, root, "--probe")
		if code != 0 || !report.Healthy || report.Probe == nil || !report.Probe.Ok || report.Probe.Host != hostCodex || gotHost != hostCodex || gotModel != "gpt-6.1-terra" {
			t.Fatalf("expected healthy codex probe, got code=%d host=%q model=%q report=%+v", code, gotHost, gotModel, report)
		}

		claudeRoot := t.TempDir()
		t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
		invoke(t, claudeRoot, 0, "setup", "--host", "claude", "--scope", "workspace")
		invoke(t, claudeRoot, 0, "sync")

		mockDoctorEnv(t,
			func(host, _ string) (string, error) {
				if host == hostClaude {
					return `C:\Users\dev\.local\bin\claude.exe`, nil
				}
				return "", errors.New("not installed")
			},
			func(_ context.Context, _, _ string, args ...string) (string, error) {
				if slices.Equal(args, []string{"--version"}) {
					return "2.1.330 (Claude Code)\n", nil
				}
				return "Usage: claude\n  --print\n  --output-format\n  --model\n  --permission-mode\n  --tools\n  --no-session-persistence\n  --disable-slash-commands\n", nil
			},
			func(_ context.Context, _, host, _, model, _ string) (roleResult, error) {
				gotHost, gotModel = host, model
				return roleResult{Message: "OK"}, nil
			},
		)

		code, claudeReport, _ := runDoctorJSON(t, claudeRoot, "--probe")
		if code != 0 || !claudeReport.Healthy || claudeReport.Probe == nil || !claudeReport.Probe.Ok || claudeReport.Probe.Host != hostClaude || gotHost != hostClaude || gotModel != "haiku" {
			t.Fatalf("expected healthy claude probe, got code=%d host=%q model=%q report=%+v", code, gotHost, gotModel, claudeReport)
		}
	})
}

func TestDoctorProviderDiagnosticsClassificationAndAllHosts(t *testing.T) {
	t.Run("classifies probe errors with category and remediation", func(t *testing.T) {
		cases := []struct {
			host     string
			errMsg   string
			wantCat  string
			wantHint string
		}{
			{hostAntigravity, "HTTP 429 quota exhausted", "quota", "antigravity-no-argon"},
			{hostCodex, "401 unauthorized: not logged in", "auth", "Re-authenticate"},
			{hostClaude, "unknown model foo-99", "model_unavailable", "gasperai profile list"},
			{hostAntigravity, "context deadline exceeded", "timeout", "timed out"},
			{hostAntigravity, "tool permission auto-denied", "permission", "permission"},
		}
		for _, tc := range cases {
			cat, hint := classifyProbeError(tc.host, tc.errMsg)
			if cat != tc.wantCat || !strings.Contains(hint, tc.wantHint) {
				t.Errorf("classifyProbeError(%q, %q) = (%q, %q), want (%q, contains %q)", tc.host, tc.errMsg, cat, hint, tc.wantCat, tc.wantHint)
			}
		}
	})

	t.Run("probe --all-hosts probes ready hosts and reports unavailable ones", func(t *testing.T) {
		root := t.TempDir()
		invoke(t, root, 0, "setup", "--host", "antigravity", "--scope", "workspace")

		mockDoctorEnv(t,
			func(host, _ string) (string, error) {
				if host == hostClaude {
					return "", os.ErrNotExist
				}
				return "/mock/" + host, nil
			},
			func(_ context.Context, _, exe string, args ...string) (string, error) {
				if len(args) > 0 && args[0] == "--version" {
					if strings.Contains(exe, "agy") || strings.Contains(exe, hostAntigravity) {
						return "agy 1.6.0", nil
					}
					return "codex-cli 0.175.0", nil
				}
				if len(args) > 0 && args[0] == "models" {
					return testAgyModels, nil
				}
				if strings.Contains(exe, hostCodex) {
					return testCodexHelp, nil
				}
				return testAgyHelp, nil
			},
			func(_ context.Context, _, host, _, model, _ string) (roleResult, error) {
				if host == hostCodex {
					return roleResult{}, errors.New("429 rate limit exceeded")
				}
				return roleResult{Message: "ok:" + model}, nil
			},
		)

		code, report, stderr := runDoctorJSON(t, root, "--probe", "--all-hosts")
		if code != 0 {
			t.Fatalf("doctor --probe --all-hosts exit=%d stderr=%s", code, stderr)
		}
		if !report.Healthy || report.Probe == nil || !report.Probe.Ok {
			t.Fatalf("expected healthy active host probe, got %+v", report)
		}
		if len(report.Probes) != 3 {
			t.Fatalf("expected 3 host probes, got %d: %+v", len(report.Probes), report.Probes)
		}
		byHost := map[string]doctorProbeResult{}
		for _, p := range report.Probes {
			byHost[p.Host] = p
		}
		if !byHost[hostAntigravity].Ok {
			t.Fatalf("expected antigravity probe ok, got %+v", byHost[hostAntigravity])
		}
		if byHost[hostCodex].Ok || byHost[hostCodex].Category != "quota" || byHost[hostCodex].Remediation == "" {
			t.Fatalf("expected codex quota classification, got %+v", byHost[hostCodex])
		}
		if byHost[hostClaude].Ok || byHost[hostClaude].Category != "host_unavailable" || byHost[hostClaude].Remediation == "" {
			t.Fatalf("expected claude host_unavailable classification, got %+v", byHost[hostClaude])
		}
	})
}

func TestDoctorSyncMatchesProfileDirectives(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	for _, env := range []string{
		"GASPERAI_HOST", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_AGENTAPI_EXE",
		"GEMINI_CLI", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SHELL",
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID",
	} {
		t.Setenv(env, "")
	}
	t.Setenv("ANTIGRAVITY_AGENT", "1")

	invoke(t, root, 0, "setup", "--host", "antigravity", "--scope", "workspace")
	invoke(t, root, 0, "sync")

	mockDoctorEnv(t,
		func(host, _ string) (string, error) {
			if host == hostAntigravity {
				return `C:\agy\bin\agy.exe`, nil
			}
			return "", errors.New("not installed")
		},
		func(_ context.Context, _, _ string, args ...string) (string, error) {
			switch {
			case slices.Equal(args, []string{"--version"}):
				return "1.6.0\n", nil
			case slices.Equal(args, []string{"--help"}):
				return testAgyHelp, nil
			case slices.Equal(args, []string{"models"}):
				return testAgyModels, nil
			}
			return "", nil
		},
		nil,
	)

	// Enable controlled_engineering and delegate_only -> doctor must detect AGENTS.md needs_sync.
	invoke(t, root, 0, "profile", "controlled", "antigravity", "on")
	invoke(t, root, 0, "profile", "policy", "antigravity", "delegate_only")

	code, reportBefore, _ := runDoctorJSON(t, root)
	if code != 0 || reportBefore.Sync.Status != "needs_sync" || !slices.Contains(reportBefore.Sync.PendingUpdates, "AGENTS.md") {
		t.Fatalf("expected doctor sync drift for AGENTS.md, got code=%d sync=%+v", code, reportBefore.Sync)
	}

	// After sync, doctor must agree that workspace is in_sync.
	invoke(t, root, 0, "sync")
	code, reportAfter, _ := runDoctorJSON(t, root)
	if code != 0 || reportAfter.Sync.Status != "in_sync" || len(reportAfter.Sync.PendingUpdates) != 0 {
		t.Fatalf("expected doctor in_sync after sync with controlled+delegate_only, got code=%d sync=%+v", code, reportAfter.Sync)
	}

	// Disabling controlled_engineering triggers needs_sync until sync runs again.
	invoke(t, root, 0, "profile", "controlled", "antigravity", "off")
	_, reportAfterOff, _ := runDoctorJSON(t, root)
	if reportAfterOff.Sync.Status != "needs_sync" {
		t.Fatalf("expected needs_sync after disabling controlled_engineering, got %+v", reportAfterOff.Sync)
	}
	invoke(t, root, 0, "sync")
	_, reportSyncedOff, _ := runDoctorJSON(t, root)
	if reportSyncedOff.Sync.Status != "in_sync" {
		t.Fatalf("expected in_sync after resync, got %+v", reportSyncedOff.Sync)
	}
}

func runDoctorGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func TestDoctorTaskDiagnostics(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GASPERAI_STATE_DIR", t.TempDir())
	t.Setenv("GASPERAI_HOST", hostAntigravity)

	runDoctorGit(t, root, "init", "-b", "main")
	runDoctorGit(t, root, "config", "user.email", "test@gasperai.local")
	runDoctorGit(t, root, "config", "user.name", "GasperAI Test")

	invoke(t, root, 0, "setup", "--host", "antigravity", "--scope", "workspace")
	invoke(t, root, 0, "sync")
	write(t, root, "go.mod", "module example.com/doctordemo\n\ngo 1.25.0\n")
	write(t, root, "demo_test.go", "package doctordemo\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n")
	runDoctorGit(t, root, "add", ".")
	runDoctorGit(t, root, "commit", "-m", "initial")

	mockDoctorEnv(t,
		func(host, _ string) (string, error) {
			if host == hostAntigravity {
				return `C:\agy\bin\agy.exe`, nil
			}
			return "", errors.New("not installed")
		},
		func(_ context.Context, _, _ string, args ...string) (string, error) {
			switch {
			case slices.Equal(args, []string{"--version"}):
				return "1.6.0\n", nil
			case slices.Equal(args, []string{"--help"}):
				return testAgyHelp, nil
			case slices.Equal(args, []string{"models"}):
				return testAgyModels, nil
			}
			return "", nil
		},
		nil,
	)

	// Without --task, task_diagnosis is omitted and existing report shape is preserved.
	var plainOut, plainErr bytes.Buffer
	if code := runDoctorTest(root, nil, &plainOut, &plainErr); code != 0 || plainErr.Len() != 0 {
		t.Fatalf("plain doctor failed: code=%d stderr=%q", code, plainErr.String())
	}
	if strings.Contains(plainOut.String(), "task_diagnosis") {
		t.Fatalf("expected task_diagnosis omitted without --task, got:\n%s", plainOut.String())
	}

	// Unprepared task flips overall report.Healthy to false.
	invoke(t, root, 0, "start", "unprep-task", "-", "Inspect task", "Prepare")
	code, unprepReport, stderr := runDoctorJSON(t, root, "--task", "unprep-task")
	if code != 0 || stderr != "" {
		t.Fatalf("doctor --task unprep-task failed: code=%d stderr=%q", code, stderr)
	}
	if unprepReport.Healthy || unprepReport.TaskDiagnosis == nil {
		t.Fatalf("expected unhealthy report with TaskDiagnosis, got %+v", unprepReport)
	}
	if unprepReport.TaskDiagnosis.Status != "unprepared" || unprepReport.TaskDiagnosis.Healthy {
		t.Fatalf("unexpected unprepared TaskDiagnosis: %+v", unprepReport.TaskDiagnosis)
	}

	if testing.Short() {
		return
	}

	// Ready task keeps overall report.Healthy true and surfaces task_diagnosis.
	invoke(t, root, 0, "start", "ready-task", "-", "Verify task", "Ship")
	invoke(t, root, 0, "prepare", "ready-task", "--accept", "Go tests pass", "--script", "go", "test", "--script", "go", "vet")
	runDoctorGit(t, root, "add", ".")
	runDoctorGit(t, root, "commit", "-m", "prepare")
	invoke(t, root, 0, "verify", "ready-task", "--locked", "go.mod#go.test", "go.mod", "demo_test.go")
	invoke(t, root, 0, "verify", "ready-task", "--locked", "go.mod#go.vet", "go.mod", "demo_test.go")
	var freezeResp map[string]any
	if err := json.Unmarshal(invoke(t, root, 0, "review", "ready-task", "freeze", "standard", "demo_test.go"), &freezeResp); err != nil {
		t.Fatal(err)
	}
	invoke(t, root, 0, "review", "ready-task", "submit", freezeResp["candidate"].(string), "reviewer", "approve", "Verified.")

	code, readyReport, stderr := runDoctorJSON(t, root, "--task", "ready-task")
	if code != 0 || stderr != "" {
		t.Fatalf("doctor --task ready-task failed: code=%d stderr=%q", code, stderr)
	}
	if !readyReport.Healthy || readyReport.TaskDiagnosis == nil {
		t.Fatalf("expected healthy report with TaskDiagnosis, got %+v", readyReport)
	}
	if readyReport.TaskDiagnosis.Status != "ready" || !readyReport.TaskDiagnosis.Healthy {
		t.Fatalf("unexpected ready TaskDiagnosis: %+v", readyReport.TaskDiagnosis)
	}
}
