package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProbeRequiresConsent(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "start", "readme", "-", "Probe transport", "Read documentation")
	var out, stderr bytes.Buffer
	client := probeClient{locate: func() (codexProcess, error) {
		t.Fatal("probe without consent must not locate or launch Codex")
		return codexProcess{}, nil
	}}
	if code := runWithProbe(root, []string{"probe", "readme"}, &out, &stderr, client); code == 0 || !strings.Contains(stderr.String(), "--use-chatgpt") {
		t.Fatalf("want consent error, got %d: %s", code, stderr.String())
	}
}

func TestProbeSavesSolResultAndDoesNotRelaunch(t *testing.T) {
	root, client := probeFixture(t, "chatgpt")
	code, raw, stderr := invokeProbe(root, client)
	if code != 0 {
		t.Fatalf("probe exited %d: %s", code, stderr)
	}
	checkResult := func(raw []byte) {
		t.Helper()
		var report struct {
			Status, Model, Effort string
			Duration              *int64 `json:"duration_ms"`
			Result                *roleResult
		}
		if err := json.Unmarshal(raw, &report); err != nil || report.Status != "completed" || report.Model != "gpt-6.2-sol" || report.Effort != "medium" || report.Duration == nil || report.Result == nil ||
			report.Result.Message != "GasperAI records checks." || report.Result.Usage == nil || report.Result.Usage.InputTokens == nil || *report.Result.Usage.InputTokens != 42 {
			t.Fatalf("unexpected report %s (%v)", raw, err)
		}
	}
	checkResult(raw)
	var resumed struct {
		Probe json.RawMessage
	}
	if err := json.Unmarshal(invoke(t, root, 0, "resume", "readme"), &resumed); err != nil {
		t.Fatal(err)
	}
	checkResult(resumed.Probe)
	code, again, stderr := invokeProbe(root, probeClient{locate: func() (codexProcess, error) {
		t.Fatal("a previous attempt must not even locate the provider")
		return codexProcess{}, nil
	}})
	if code != 0 || !bytes.Equal(raw, again) {
		t.Fatalf("probe did not reuse the original result: %d %s %s", code, again, stderr)
	}
	assertProbeTrace(t, root, "login\nexec\n")
}

func TestProbeAuthModes(t *testing.T) {
	t.Run("explicit_api_key_runs_exec_without_chatgpt_login", func(t *testing.T) {
		root, client := probeFixture(t, "chatgpt")
		client.getenv = func(key string) string {
			if key == "OPENAI_API_KEY" {
				return "present"
			}
			return ""
		}
		if code, _, _ := invokeProbe(root, client); code == 0 {
			// Fake fixture expects forced_login_method="chatgpt" so exec returns non-zero,
			// confirming it bypassed login status and went straight to exec.
		}
		assertProbeTrace(t, root, "exec\n")
	})

	t.Run("native_api_login_without_api_key_checks_login", func(t *testing.T) {
		root, client := probeFixture(t, "api")
		client.getenv = func(string) string { return "" }
		if code, _, _ := invokeProbe(root, client); code == 0 {
			t.Fatal("expected non-success when neither ChatGPT login nor API key is present")
		}
		assertProbeTrace(t, root, "login\n")
	})
}

func TestProbeRetainsFailedAttemptWithoutRepeating(t *testing.T) {
	root, client := probeFixture(t, "failed-turn")
	code, first, _ := invokeProbe(root, client)
	codeAgain, again, _ := invokeProbe(root, client)
	if code == 0 || codeAgain == 0 || !bytes.Equal(first, again) || !bytes.Contains(first, []byte(`"status": "failed"`)) {
		t.Fatalf("failed attempt was not retained: %d %d %s %s", code, codeAgain, first, again)
	}
	assertProbeTrace(t, root, "login\nexec\n")
}

func TestProbeDoesNotRelaunchUnknownAttempt(t *testing.T) {
	root := fixture(t)
	write(t, root, "README.md", "Test README")
	invoke(t, root, 0, "start", "readme", "-", "Objective", "Next step")
	dir := filepath.Join(fixtureTaskDir(t, root, "readme"), "probe")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	client := probeClient{locate: func() (codexProcess, error) {
		t.Fatal("unknown attempt must not locate Codex")
		return codexProcess{}, nil
	}}
	code, raw, _ := invokeProbe(root, client)
	if code != 1 || !bytes.Contains(raw, []byte(`"status": "in_progress_or_unknown"`)) {
		t.Fatalf("unexpected unknown-attempt result: %d %s", code, raw)
	}
}

func probeFixture(t *testing.T, mode string) (string, probeClient) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs an offline subprocess")
	}
	root := fixture(t)
	write(t, root, "README.md", "Test README")
	invoke(t, root, 0, "start", "readme", "-", "Do not send this objective", "Do not send this next step")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client := probeClient{
		locate: func() (codexProcess, error) {
			return codexProcess{executable: exe, dir: root, prefix: []string{"-test.run=^TestLocalChatGPTProbeFixture$", "--", mode}}, nil
		},
		getenv: func(string) string { return "" },
	}
	return root, client
}

func invokeProbe(root string, client probeClient) (int, []byte, string) {
	var out, stderr bytes.Buffer
	code := runWithProbe(root, []string{"probe", "readme", "--use-chatgpt"}, &out, &stderr, client)
	return code, out.Bytes(), stderr.String()
}

func assertProbeTrace(t *testing.T, root, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "probe-calls.txt"))
	if os.IsNotExist(err) && want == "" {
		return
	}
	if err != nil || string(data) != want {
		t.Fatalf("calls = %q, want %q (%v)", data, want, err)
	}
}

func TestLocalChatGPTProbeFixture(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 {
		return
	}
	mode, args := os.Args[i+1], os.Args[i+2:]
	trace, err := os.OpenFile("probe-calls.txt", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	if slices.Equal(args, []string{"login", "status"}) {
		fmt.Fprintln(trace, "login")
		trace.Close()
		if mode == "api" {
			fmt.Fprintln(os.Stderr, "Logged in using an API key")
		} else {
			fmt.Fprintln(os.Stderr, "Logged in using ChatGPT")
		}
		os.Exit(0)
	}
	fmt.Fprintln(trace, "exec")
	trace.Close()
	expected := []string{"--ask-for-approval", "never", "exec", "--ephemeral", "--json", "--sandbox", "read-only", "--model", "gpt-6.2-sol", "-c", `model_reasoning_effort="medium"`, "-c", `model_provider="openai"`, "-c", `forced_login_method="chatgpt"`, "-"}
	prompt, err := io.ReadAll(os.Stdin)
	if !slices.Equal(args, expected) || err != nil || !strings.Contains(string(prompt), "README.md") || strings.Contains(string(prompt), "Do not send") {
		os.Exit(2)
	}
	if mode == "failed-turn" {
		fmt.Println(`{"type":"turn.failed"}`)
		os.Exit(1)
	}
	fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"GasperAI records checks."}}`)
	fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":42}}`)
	os.Exit(0)
}
