package design

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDesignDriversAndSandbox(t *testing.T) {
	root := t.TempDir()
	t.Setenv(SandboxStateDirEnv, t.TempDir())

	cfg, err := ResolveDriver("auto", "auto", root, "", "http://localhost:5173/")
	if err != nil || cfg.Driver != DriverProxyURL || cfg.TargetURL != "http://localhost:5173" {
		t.Fatalf("unexpected proxy driver: %+v (%v)", cfg, err)
	}

	for _, v := range []string{"b", "a"} {
		vDir := filepath.Join(root, v)
		_ = os.MkdirAll(vDir, 0o755)
		_ = os.WriteFile(filepath.Join(vDir, "index.html"), []byte("<h1>"+v+"</h1>"), 0o600)
	}
	cfg2, err := ResolveDriver("auto", "auto", root, "", "")
	if err != nil || cfg2.Driver != DriverStaticWeb || !slices.Equal(cfg2.Variants, []string{"a", "b"}) {
		t.Fatalf("unexpected static driver: %+v (%v)", cfg2, err)
	}

	origRun := RunCommand
	t.Cleanup(func() { RunCommand = origRun })
	RunCommand = func(dir, _ string, _ ...string) (string, error) {
		return "ok", os.MkdirAll(filepath.Join(dir, "node_modules"), 0o755)
	}
	var out bytes.Buffer
	sbDir, err := InitSandbox(&out)
	if err != nil {
		t.Fatalf("InitSandbox failed: %v", err)
	}
	cfg3, err := ResolveDriver("vite-react", "sandbox", root, "", "")
	if err != nil || cfg3.Mode != ModeSandbox || cfg3.PreviewDir != sbDir {
		t.Fatalf("unexpected sandbox config: %+v (%v)", cfg3, err)
	}
}

func TestDesignStudioAndExporters(t *testing.T) {
	origSync := SyncToMemorin
	t.Cleanup(func() { SyncToMemorin = origSync })
	SyncToMemorin = func(string, DesignTokens) bool { return false }

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxied:" + r.URL.Path))
	}))
	defer upstream.Close()

	root := t.TempDir()
	cfg, err := ResolveDriver("proxy-url", "auto", root, "", upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, DefaultViewports)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close(context.Background())

	for _, p := range []string{"/app", "/preview/live/app"} {
		resp, err := http.Get(srv.URL() + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("proxy %s failed: %v %v", p, resp, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "proxied:"+p {
			t.Fatalf("GET %s = %q, want proxied:%s", p, body, p)
		}
	}

	var out bytes.Buffer
	code, err := RunCLI(root, []string{"approve", "b", "--export", "flutter"}, &out)
	if err != nil || code != 0 {
		t.Fatalf("approve failed: code=%d err=%v", code, err)
	}
	var res ExportResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.Stack != "flutter" || len(res.Files) != 3 {
		t.Fatalf("unexpected export result: %s (%v)", out.String(), err)
	}
	rawDart, err := os.ReadFile(filepath.Join(root, "app_theme.dart"))
	if err != nil || !strings.Contains(string(rawDart), "Color(0xFFA78BFA)") {
		t.Fatalf("app_theme.dart invalid: %s (%v)", rawDart, err)
	}
}

func TestFastTrackPresetsAutoDetectAndPinResolve(t *testing.T) {
	// 1. Token presets
	for _, name := range []string{"saas-dark", "saas-light", "bento", "editorial", "minimal"} {
		toks, err := PresetTokens(name, "Demo", "live")
		if err != nil {
			t.Fatalf("PresetTokens(%q) failed: %v", name, err)
		}
		if toks.Colors["primary"] == "" || toks.Radius == "" {
			t.Fatalf("PresetTokens(%q) missing fields: %+v", name, toks)
		}
	}
	if _, err := PresetTokens("nope", "Demo", "live"); err == nil {
		t.Fatalf("expected error for unknown preset")
	}

	// 2. Auto-detect running local dev server
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if got := DetectRunningDevServer([]int{port}); got != fmt.Sprintf("http://127.0.0.1:%d", port) {
		t.Fatalf("DetectRunningDevServer = %q, want port %d", got, port)
	}

	// 3. Feedback line round-trip with element context and [x] resolved flag + PATCH + PUT tokens
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><body><h1>Demo</h1></body></html>"))
	}))
	defer upstream.Close()
	root := t.TempDir()
	cfg, err := ResolveDriver("proxy-url", "auto", root, "", upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, DefaultViewports)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close(context.Background())

	postBody := `{"selector":"button.cta","context":"button \"Start\" 140x42","x":100,"y":200,"text":"Increase contrast"}`
	resp, err := http.Post(srv.URL()+"/__gasper_design/annotations", "application/json", strings.NewReader(postBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST annotation failed: %v %v", resp, err)
	}
	resp.Body.Close()

	req, _ := http.NewRequest(http.MethodPatch, srv.URL()+"/__gasper_design/annotations", strings.NewReader(`{"id":1,"resolved":true}`))
	req.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(req)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH annotation failed: %v %v", patchResp, err)
	}
	patchResp.Body.Close()

	reloaded, err := loadFeedbackDocument(root)
	if err != nil {
		t.Fatalf("loadFeedbackDocument: %v", err)
	}
	if len(reloaded.annotations) != 1 || !reloaded.annotations[0].Resolved || reloaded.annotations[0].Context != `button "Start" 140x42` {
		t.Fatalf("unexpected reloaded annotation: %+v", reloaded.annotations)
	}

	putReq, _ := http.NewRequest(http.MethodPut, srv.URL()+"/__gasper_design/tokens", strings.NewReader(`{"colors":{"primary":"#ff00aa"},"radius":"1rem"}`))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT tokens failed: %v %v", putResp, err)
	}
	putResp.Body.Close()

	saved, err := LoadTokensOrDefault(root, "live")
	if err != nil || saved.Colors["primary"] != "#ff00aa" || saved.Radius != "1rem" {
		t.Fatalf("unexpected saved tokens: %+v (%v)", saved, err)
	}
}

func TestMotionTokensRoundTripLegacyCompatAndExport(t *testing.T) {
	origSync := SyncToMemorin
	t.Cleanup(func() { SyncToMemorin = origSync })
	SyncToMemorin = func(string, DesignTokens) bool { return false }

	// 1. Legacy design-tokens.json without motion_tokens still decodes and exports cleanly.
	legacyRoot := t.TempDir()
	legacyJSON := `{"name":"LegacyApp","variant":"live","colors":{"primary":"#4f46e5"},"fonts":{"display":"Inter","body":"Inter","mono":"JetBrains Mono"},"icon_pack":"lucide","radius":"0.5rem","motion":"gsap"}`
	if err := os.WriteFile(filepath.Join(legacyRoot, "design-tokens.json"), []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadTokensOrDefault(legacyRoot, "live")
	if err != nil {
		t.Fatalf("load legacy tokens: %v", err)
	}
	eff := EffectiveMotionTokens(loaded)
	if eff.Preset != "snappy" || eff.DurationFast != "120ms" || eff.ReducedMotion != "respect" {
		t.Fatalf("unexpected derived motion tokens: %+v", eff)
	}

	// 2. PresetTokens populates preset-matched MotionSpec and ExportTokens emits CSS/DESIGN.md/Python/Flutter.
	bento, err := PresetTokens("bento", "BentoApp", "live")
	if err != nil || bento.MotionTokens == nil || bento.MotionTokens.Preset != "smooth" {
		t.Fatalf("expected smooth motion preset for bento: %+v (%v)", bento, err)
	}
	if _, err := MotionPreset("unknown"); err == nil {
		t.Fatalf("expected error for unknown motion preset")
	}

	cssRoot := t.TempDir()
	if _, err := ExportTokens(cssRoot, "css", bento); err != nil {
		t.Fatalf("ExportTokens css: %v", err)
	}
	cssBytes, err := os.ReadFile(filepath.Join(cssRoot, "design-tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(cssBytes)
	for _, want := range []string{
		"--motion-duration-fast: 160ms;",
		"--motion-duration-base: 280ms;",
		"--motion-duration-slow: 460ms;",
		"--motion-ease: cubic-bezier(0.22, 1, 0.36, 1);",
		"@media (prefers-reduced-motion: reduce)",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("design-tokens.css missing %q:\n%s", want, css)
		}
	}
	mdBytes, err := os.ReadFile(filepath.Join(cssRoot, "DESIGN.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mdBytes), "## Motion") || !strings.Contains(string(mdBytes), "`smooth`") {
		t.Fatalf("DESIGN.md missing Motion section:\n%s", mdBytes)
	}

	// 3. PUT /__gasper_design/tokens persists motion_tokens preset and overrides.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><body><h1>Motion</h1></body></html>"))
	}))
	defer upstream.Close()
	studioRoot := t.TempDir()
	cfg, err := ResolveDriver("proxy-url", "auto", studioRoot, "", upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, DefaultViewports)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close(context.Background())

	putReq, _ := http.NewRequest(http.MethodPut, srv.URL()+"/__gasper_design/tokens",
		strings.NewReader(`{"motion_tokens":{"preset":"editorial","duration_fast":"180ms"}}`))
	putReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(putReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT motion_tokens failed: %v %v", resp, err)
	}
	resp.Body.Close()

	reloaded, err := LoadTokensOrDefault(studioRoot, "live")
	if err != nil || reloaded.MotionTokens == nil || reloaded.MotionTokens.Preset != "editorial" || reloaded.MotionTokens.DurationFast != "180ms" || reloaded.MotionTokens.DurationSlow != "620ms" {
		t.Fatalf("unexpected persisted motion tokens: %+v (%v)", reloaded.MotionTokens, err)
	}
}
