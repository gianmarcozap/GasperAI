package design

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func startProxyTestServer(t *testing.T, root, targetURL string) *Server {
	t.Helper()
	cfg, err := ResolveDriver("proxy-url", "auto", root, "", targetURL)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, DefaultViewports)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	return srv
}

func getAnnotationsJSON(t *testing.T, baseURL string) []Annotation {
	t.Helper()
	resp, err := http.Get(baseURL + "/__gasper_design/annotations")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET annotations: %v %v", resp, err)
	}
	defer resp.Body.Close()
	var list []Annotation
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	return list
}

func doReq(t *testing.T, method, reqURL, body string) (int, string) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, reqURL, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(raw)
}

func TestFloatingDockInjectionAndRouteIsolation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><h1>Hello Vite</h1></body></html>"))
		case "/src/main.jsx":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("console.log('ok')"))
		case "/assets/app.css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			_, _ = w.Write([]byte(":root{--brand:#38bdf8}"))
		case "/api/state", "/api/approve", "/api/events", "/preview/live/app":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"upstream":"` + r.URL.Path + `"}`))
		case "/api/html", "/preview/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><p>raw:" + r.URL.Path + "</p></body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	srv := startProxyTestServer(t, t.TempDir(), upstream.URL)
	if code, body := doReq(t, http.MethodGet, srv.URL()+"/", ""); code != 200 || !strings.Contains(body, "/__gasper_design/dock.js") || strings.Contains(body, "overflow-y") || strings.Contains(body, "gd-scroll-fix") {
		t.Fatalf("unexpected root HTML (%d): %s", code, body)
	}
	for _, p := range []string{"/src/main.jsx", "/assets/app.css", "/api/state", "/api/approve", "/api/events", "/preview/live/app"} {
		code, body := doReq(t, http.MethodGet, srv.URL()+p, "")
		if code != 200 || (p == "/assets/app.css" && body != ":root{--brand:#38bdf8}") || (p != "/src/main.jsx" && p != "/assets/app.css" && body != `{"upstream":"`+p+`"}`) {
			t.Fatalf("GET %s = %d %q", p, code, body)
		}
	}
	for _, p := range []string{"/api/html", "/preview/html"} {
		code, body := doReq(t, http.MethodGet, srv.URL()+p, "")
		want := "<html><body><p>raw:" + p + "</p></body></html>"
		if code != 200 || body != want {
			t.Fatalf("HTML route %s mutated: %d %q (want %q)", p, code, body, want)
		}
	}
	origSync := SyncToMemorin
	t.Cleanup(func() { SyncToMemorin = origSync })
	SyncToMemorin = func(string, DesignTokens) bool { return false }
	if code, body := doReq(t, http.MethodPost, srv.URL()+"/__gasper_design/approve", `{"variant":"live","export":"css"}`); code != 200 {
		t.Fatalf("POST /__gasper_design/approve = %d %s", code, body)
	}
}

func TestAnnotationPersistenceReloadDeleteAndWriteFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body><h1>Demo</h1></body></html>"))
	}))
	defer upstream.Close()

	root := t.TempDir()
	cfg, _ := ResolveDriver("proxy-url", "auto", root, "", upstream.URL)
	srv1, err := NewServer(cfg, DefaultViewports)
	if err != nil {
		t.Fatal(err)
	}
	srv1.Start()
	if c, b := doReq(t, http.MethodPost, srv1.URL()+"/__gasper_design/annotations", `{"selector":"h1.hero","text":"Increase heading size","x":140,"y":90}`); c != 200 {
		t.Fatalf("post 1: %d %s", c, b)
	}
	if c, b := doReq(t, http.MethodPost, srv1.URL()+"/__gasper_design/annotations", `{"selector":"#cta","text":"Boost button contrast","x":220,"y":310}`); c != 200 {
		t.Fatalf("post 2: %d %s", c, b)
	}
	_ = srv1.Close(context.Background())

	srv2 := startProxyTestServer(t, root, upstream.URL)
	reloaded := getAnnotationsJSON(t, srv2.URL())
	if len(reloaded) != 2 || reloaded[0].ID != 1 || reloaded[0].Selector != "h1.hero" || reloaded[1].ID != 2 || reloaded[1].Text != "Boost button contrast" {
		t.Fatalf("reloaded mismatch: %+v", reloaded)
	}
	if c, b := doReq(t, http.MethodDelete, srv2.URL()+"/__gasper_design/annotations?id=1", ""); c != 200 {
		t.Fatalf("delete id=1: %d %s", c, b)
	}
	if got := getAnnotationsJSON(t, srv2.URL()); len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("after single delete: %+v", got)
	}
	if fb, _ := os.ReadFile(filepath.Join(root, "DESIGN_FEEDBACK.md")); strings.Contains(string(fb), "Increase heading size") || !strings.Contains(string(fb), "Boost button contrast") {
		t.Fatalf("DESIGN_FEEDBACK.md out of sync: %s", fb)
	}
	if c, b := doReq(t, http.MethodDelete, srv2.URL()+"/__gasper_design/annotations", ""); c != 200 {
		t.Fatalf("clear: %d %s", c, b)
	}
	if _, err := os.Stat(filepath.Join(root, "DESIGN_FEEDBACK.md")); !os.IsNotExist(err) {
		t.Fatalf("expected DESIGN_FEEDBACK.md removed on empty clear, got %v", err)
	}
	// Real filesystem write failure (missing parent dir: load sees ErrNotExist, CreateTemp fails on write).
	srvMissing := startProxyTestServer(t, filepath.Join(root, "missing-dir"), upstream.URL)
	if c, b := doReq(t, http.MethodPost, srvMissing.URL()+"/__gasper_design/annotations", `{"selector":"footer","text":"Should fail","x":10,"y":20}`); c != 500 || !strings.Contains(b, "save DESIGN_FEEDBACK.md") {
		t.Fatalf("expected 500 write error on missing dir, got %d %s", c, b)
	}
	if got := getAnnotationsJSON(t, srvMissing.URL()); len(got) != 0 {
		t.Fatalf("write failure mutated state: %+v", got)
	}

	// Persistence write error with existing annotation on disk must leave both disk and in-memory state unchanged on POST and DELETE.
	if c, b := doReq(t, http.MethodPost, srv2.URL()+"/__gasper_design/annotations", `{"selector":"header","text":"Keep intact","x":12,"y":18}`); c != 200 {
		t.Fatalf("seed 1: %d %s", c, b)
	}
	if c, b := doReq(t, http.MethodPost, srv2.URL()+"/__gasper_design/annotations", `{"selector":"aside","text":"Keep too","x":22,"y":28}`); c != 200 {
		t.Fatalf("seed 2: %d %s", c, b)
	}
	// Verify temp-file replacement leaves no stray .tmp files behind.
	if matches, _ := filepath.Glob(filepath.Join(root, ".DESIGN_FEEDBACK.*.tmp")); len(matches) != 0 {
		t.Fatalf("stray temp files left behind: %v", matches)
	}
	beforeErr, err := os.ReadFile(filepath.Join(root, "DESIGN_FEEDBACK.md"))
	if err != nil {
		t.Fatalf("read seeded feedback: %v", err)
	}
	origWrite := writeFeedback
	writeFeedback = func(string, feedbackDocument) error { return fmt.Errorf("disk full") }
	t.Cleanup(func() { writeFeedback = origWrite })
	if c, b := doReq(t, http.MethodPost, srv2.URL()+"/__gasper_design/annotations", `{"selector":"footer","text":"Dropped","x":1,"y":2}`); c != 500 || !strings.Contains(b, "save DESIGN_FEEDBACK.md") {
		t.Fatalf("expected 500 on POST write error, got %d %s", c, b)
	}
	if c, b := doReq(t, http.MethodDelete, srv2.URL()+"/__gasper_design/annotations?id=1", ""); c != 500 || !strings.Contains(b, "update DESIGN_FEEDBACK.md") {
		t.Fatalf("expected 500 on DELETE write error, got %d %s", c, b)
	}
	writeFeedback = origWrite
	afterErr, err := os.ReadFile(filepath.Join(root, "DESIGN_FEEDBACK.md"))
	if err != nil || string(afterErr) != string(beforeErr) {
		t.Fatalf("disk feedback mutated on write error: got %q want %q (%v)", afterErr, beforeErr, err)
	}
	if got := getAnnotationsJSON(t, srv2.URL()); len(got) != 2 || got[0].Text != "Keep intact" || got[1].Text != "Keep too" {
		t.Fatalf("write errors mutated existing annotations: %+v", got)
	}
}

func TestFeedbackMarkdownPreservesExternalContentAndSyncsEdits(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body><h1>Sync</h1></body></html>"))
	}))
	defer upstream.Close()

	root := t.TempDir()
	fbPath := filepath.Join(root, "DESIGN_FEEDBACK.md")
	initialNotes := "# Gasper-Design Visual Feedback\r\n\r\n## Designer Notes\r\n\r\nKeep contrast >= 4.5:1.\r\n1. **`external`** (10, 20): Matching-format external note\r\n\r\n"
	_ = os.WriteFile(fbPath, []byte(initialNotes), 0o600)
	srv := startProxyTestServer(t, root, upstream.URL)
	if got := getAnnotationsJSON(t, srv.URL()); len(got) != 0 {
		t.Fatalf("external matching note must not parse as managed: %+v", got)
	}

	if c, b := doReq(t, http.MethodPost, srv.URL()+"/__gasper_design/annotations", `{"selector":"h1","text":"Increase weight","x":100,"y":240}`); c != 200 {
		t.Fatalf("POST failed: %d %s", c, b)
	}
	raw, _ := os.ReadFile(fbPath)
	afterNotes := "\r\n\r\n## Footer Notes\r\n\r\nKeep footer compact.\r\n"
	edited := strings.Replace(string(raw)+afterNotes, "Increase weight", "Increase weight (edited)\r\n2. **`footer`** (50, 920): Tighten footer", 1)
	_ = os.WriteFile(fbPath, []byte(edited), 0o600)

	if synced := getAnnotationsJSON(t, srv.URL()); len(synced) != 2 || synced[0].Text != "Increase weight (edited)" || synced[1].ID != 2 {
		t.Fatalf("GET did not sync external edits: %+v", synced)
	}
	if c, b := doReq(t, http.MethodPost, srv.URL()+"/__gasper_design/annotations", `{"selector":"nav","text":"Center nav <!-- gasper-design:annotations:end --> ok","x":300,"y":40}`); c != 200 {
		t.Fatalf("POST with marker substring failed: %d %s", c, b)
	}
	if got := getAnnotationsJSON(t, srv.URL()); len(got) != 3 || !strings.Contains(got[2].Text, "<!-- gasper-design:annotations:end -->") {
		t.Fatalf("marker substring corrupted annotations: %+v", got)
	}
	raw2, _ := os.ReadFile(fbPath)
	s2 := string(raw2)
	if !(strings.Index(s2, "## Designer Notes") < strings.Index(s2, "Center nav") && strings.Index(s2, "Center nav") < strings.Index(s2, "## Footer Notes")) {
		t.Fatalf("external sections reordered:\n%s", s2)
	}
	if c, b := doReq(t, http.MethodDelete, srv.URL()+"/__gasper_design/annotations", ""); c != 200 {
		t.Fatalf("clear: %d %s", c, b)
	}
	if got, err := os.ReadFile(fbPath); err != nil || string(got) != initialNotes+afterNotes {
		t.Fatalf("external CRLF/spacing not preserved verbatim: err=%v got=%q want=%q", err, got, initialNotes+afterNotes)
	}

	// External notes without a trailing newline must also round-trip byte-for-byte.
	noNL := "## No Trailing Newline"
	_ = os.WriteFile(fbPath, []byte(noNL), 0o600)
	if c, b := doReq(t, http.MethodPost, srv.URL()+"/__gasper_design/annotations", `{"selector":"main","text":"Temp","x":1,"y":2}`); c != 200 {
		t.Fatalf("POST no-NL: %d %s", c, b)
	}
	if c, b := doReq(t, http.MethodDelete, srv.URL()+"/__gasper_design/annotations", ""); c != 200 {
		t.Fatalf("clear no-NL: %d %s", c, b)
	}
	if got, err := os.ReadFile(fbPath); err != nil || string(got) != noNL {
		t.Fatalf("no-trailing-newline altered: err=%v got=%q want=%q", err, got, noNL)
	}
}

func TestViteHMRWebSocketProxy(t *testing.T) {
	wsAccept := func(k string) string {
		s := sha1.Sum([]byte(k + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		return base64.StdEncoding.EncodeToString(s[:])
	}
	writeWS := func(w io.Writer, p string, masked bool) error {
		b := []byte(p)
		if !masked {
			_, err := w.Write(append([]byte{0x81, byte(len(b))}, b...))
			return err
		}
		m := [4]byte{0x12, 0x34, 0x56, 0x78}
		f := append([]byte{0x81, 0x80 | byte(len(b))}, m[:]...)
		for i, c := range b {
			f = append(f, c^m[i%4])
		}
		_, err := w.Write(f)
		return err
	}
	readWS := func(r *bufio.Reader, expectMasked bool) (string, error) {
		var h [2]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return "", err
		}
		if h[0] != 0x81 || (h[1]&0x80 != 0) != expectMasked {
			return "", fmt.Errorf("bad header %x", h)
		}
		var m [4]byte
		if expectMasked {
			_, _ = io.ReadFull(r, m[:])
		}
		p := make([]byte, int(h[1]&0x7f))
		if _, err := io.ReadFull(r, p); err != nil {
			return "", err
		}
		if expectMasked {
			for i := range p {
				p[i] ^= m[i%4]
			}
		}
		return string(p), nil
	}

	upstreamErr := make(chan error, 2)
	var sawOriginRewrite bool
	var upgradeCount int
	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/@vite/client":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`export async function connectHMR(u){return await new Promise((res,rej)=>{const ws=new WebSocket(u.replace(/^http/,'ws')+'/?token=vite-hmr-token','vite-hmr');let c=false;ws.addEventListener('error',()=>rej(new Error('ws error')));ws.addEventListener('message',async ev=>{const m=JSON.parse(String(ev.data));if(m.type==='connected'){c=true;ws.send(JSON.stringify({type:'ping'}));}else if(m.type==='update'){const mr=await fetch(u+m.updates[0].path+'?t='+m.updates[0].timestamp);const mb=await mr.text();ws.close();res({c,proto:ws.protocol,status:mr.status,mb});}});});}`))
			return
		case "/src/App.jsx":
			w.Header().Set("Content-Type", "application/javascript")
			v := "v1"
			if r.URL.Query().Get("t") == "2" {
				v = "HMR v2"
			}
			_, _ = w.Write([]byte(`export const title="Hello Gasper Vite ` + v + `";`))
			return
		}
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><body><script type="module" src="/@vite/client"></script></body></html>`))
			return
		}
		upgradeCount++
		u, _ := url.Parse(upstream.URL)
		origin := r.Header.Get("Origin")
		if upgradeCount == 1 && origin != upstream.URL {
			upstreamErr <- fmt.Errorf("expected Origin rewrite to %q on browser upgrade, got %q", upstream.URL, origin)
			http.Error(w, "bad origin", 400)
			return
		}
		if origin == upstream.URL {
			sawOriginRewrite = true
		}
		if r.Host != u.Host || (origin != "" && origin != upstream.URL) ||
			r.Header.Get("Sec-WebSocket-Protocol") != "vite-hmr" || r.URL.Query().Get("token") != "vite-hmr-token" {
			upstreamErr <- fmt.Errorf("bad upgrade host=%q origin=%q proto=%q token=%q", r.Host, origin, r.Header.Get("Sec-WebSocket-Protocol"), r.URL.Query().Get("token"))
			http.Error(w, "bad upgrade", 400)
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			upstreamErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + wsAccept(strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))) + "\r\nSec-WebSocket-Protocol: vite-hmr\r\n\r\n")
		_ = writeWS(rw, `{"type":"connected"}`, false)
		_ = rw.Flush()
		if msg, err := readWS(rw.Reader, true); err != nil || msg != `{"type":"ping"}` {
			upstreamErr <- fmt.Errorf("ping failed: %q (%v)", msg, err)
			return
		}
		_ = writeWS(rw, `{"type":"update","updates":[{"type":"js-update","path":"/src/App.jsx","timestamp":2}]}`, false)
		_ = rw.Flush()
		upstreamErr <- nil
		_, _ = io.Copy(io.Discard, rw.Reader)
	}))
	defer upstream.Close()

	srv, err := NewServer(DriverConfig{Driver: DriverViteReact, Mode: ModeProject, RootDir: t.TempDir(), TargetURL: upstream.URL, Variants: []string{"live"}}, DefaultViewports)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close(context.Background())

	if c, b := doReq(t, http.MethodGet, srv.URL()+"/", ""); c != 200 || !strings.Contains(b, `/@vite/client`) || !strings.Contains(b, `/__gasper_design/dock.js`) {
		t.Fatalf("GET / = %d %s", c, b)
	}
	if c, b := doReq(t, http.MethodGet, srv.URL()+"/?gd_nodock=1", ""); c != 200 || strings.Contains(b, "/__gasper_design/dock.js") {
		t.Fatalf("GET /?gd_nodock=1 = %d %s", c, b)
	}

	proxyURL, _ := url.Parse(srv.URL())
	conn, err := net.DialTimeout("tcp", proxyURL.Host, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	const wsKey = "dGhlIHNhbXBsZSBub25jZQ=="
	_, _ = io.WriteString(conn, "GET /?token=vite-hmr-token HTTP/1.1\r\nHost: "+proxyURL.Host+"\r\nOrigin: "+srv.URL()+"\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: "+wsKey+"\r\nSec-WebSocket-Protocol: vite-hmr\r\n\r\n")
	br := bufio.NewReader(conn)
	if r, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet}); err != nil || r.StatusCode != 101 || r.Header.Get("Sec-WebSocket-Accept") != wsAccept(wsKey) || r.Header.Get("Sec-WebSocket-Protocol") != "vite-hmr" {
		t.Fatalf("bad 101: %+v (%v)", r, err)
	}
	if g, err := readWS(br, false); err != nil || g != `{"type":"connected"}` {
		t.Fatalf("connected: %q (%v)", g, err)
	}
	_ = writeWS(conn, `{"type":"ping"}`, true)
	if g, err := readWS(br, false); err != nil || !strings.Contains(g, `"type":"update"`) {
		t.Fatalf("update: %q (%v)", g, err)
	}
	if err := <-upstreamErr; err != nil {
		t.Fatalf("upstream: %v", err)
	}
	if !sawOriginRewrite {
		t.Fatal("expected upstream upgrade to observe rewritten Origin header")
	}

	if nodePath, err := exec.LookPath("node"); err == nil {
		js := `const u=process.argv[1];(async()=>{const c=await(await fetch(u+'/@vite/client')).text();const m=await import('data:text/javascript;base64,'+Buffer.from(c).toString('base64'));const r=await m.connectHMR(u);if(!r.c||r.proto!=='vite-hmr'||r.status!==200||!r.mb.includes('HMR v2'))throw new Error(JSON.stringify(r));})().catch(e=>{console.error(e);process.exit(1);});`
		if out, err := exec.Command(nodePath, "-e", js, srv.URL()).CombinedOutput(); err != nil {
			t.Fatalf("Node WS /@vite/client failed: %v\n%s", err, out)
		}
		if err := <-upstreamErr; err != nil {
			t.Fatalf("upstream Node WS: %v", err)
		}
	}
}

func TestDockPinCoordinatesTrackScrollAndLiveSync(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><h1 id="hero">Demo</h1></body></html>`))
	}))
	defer upstream.Close()
	root := t.TempDir()
	srv := startProxyTestServer(t, root, upstream.URL)

	harness := `const fs=require('node:fs'),u=process.argv[1],fp=process.argv[2],L={d:{},w:{}};
function mk(t){const e={tagName:t.toUpperCase(),nodeType:1,id:'',className:'',textContent:'',value:'',title:'',style:{cssText:'',overflow:'',left:'',top:''},dataset:{},children:[],parentNode:null,_h:'',
appendChild(c){c.parentNode=this;this.children.push(c);return c;},remove(){if(this.parentNode)this.parentNode.children=this.parentNode.children.filter(c=>c!==this);},focus(){},attachShadow(){return(this.shadowRoot=mk('sr'));},
querySelector(s){return this.querySelectorAll(s)[0]||null;},querySelectorAll(s){const o=[],m=n=>s[0]==='#'?n.id===s.slice(1):s==='.pin[data-pin-x]'?n.className.split(/\s+/).includes('pin')&&n.dataset.pinX!==undefined:s[0]==='.'?n.className.split(/\s+/).includes(s.slice(1)):n.tagName.toLowerCase()===s.toLowerCase();const w=n=>{for(const c of n.children){if(m(c))o.push(c);w(c);}};w(this);return o;}};
Object.defineProperty(e,'innerHTML',{get(){return e._h;},set(v){e._h=String(v);e.children=[];for(const m of e._h.matchAll(/<(button|textarea|span|div)([^>]*)>/gi)){const c=mk(m[1]),a=m[2]||'';const id=a.match(/\bid="([^"]+)"/),cl=a.match(/\bclass="([^"]+)"/);if(id)c.id=id[1];if(cl)c.className=cl[1];e.appendChild(c);}}});return e;}
const de=mk('html'),he=mk('head'),win={scrollX:40,scrollY:600,innerWidth:1280,innerHeight:800,location:{pathname:'/',search:''},addEventListener(t,f){(L.w[t]||=[]).push(f);}};
globalThis.window=win;globalThis.document={documentElement:de,head:he,styleSheets:[],createElement:mk,addEventListener(t,f){(L.d[t]||=[]).push(f);}};globalThis.getComputedStyle=()=>({getPropertyValue:()=>''});
const rf=globalThis.fetch;globalThis.fetch=(x,o)=>rf(x.startsWith('http')?x:u+x,o);
(async()=>{
  new Function(await(await rf(u+'/__gasper_design/dock.js')).text())();await new Promise(r=>setTimeout(r,80));
  const sr=de.children.find(c=>c.id==='gasper-design-dock-root').shadowRoot;
  if(he.children.length!==0)throw new Error('injected head style');
  de.style.overflow='clip';sr.querySelector('#btn-mobile').onclick();if(de.style.overflow!=='clip')throw new Error('mobile mutated overflow');sr.querySelector('#close-mob').onclick();de.style.overflow='';
  sr.querySelector('#btn-pin').onclick();const h1=mk('h1');h1.id='hero';
  for(const f of L.d.click||[])f({clientX:120,clientY:180,target:h1,composedPath:()=>[h1],preventDefault(){},stopPropagation(){}});
  sr.querySelector('textarea').value='Align hero after scroll';await sr.querySelector('#save-pin').onclick();await new Promise(r=>setTimeout(r,80));
  const p=sr.querySelector('.pin');if(p.dataset.pinX!=='160'||p.dataset.pinY!=='780'||p.style.left!=='120px'||p.style.top!=='180px')throw new Error('bad pin');
  win.scrollX=0;win.scrollY=200;for(const f of L.w.scroll||[])f();if(p.style.left!=='160px'||p.style.top!=='580px')throw new Error('scroll drift');
  const bt=String.fromCharCode(96),l2='2. **'+bt+'footer'+bt+'** (80, 900): Synced live\n';
  fs.writeFileSync(fp,fs.readFileSync(fp,'utf8').replace('<!-- gasper-design:annotations:end -->',l2+'<!-- gasper-design:annotations:end -->'),'utf8');
  await new Promise(r=>setTimeout(r,2300));if(sr.querySelectorAll('.pin').length!==2)throw new Error('no automatic poll live sync');
  for(const f of L.d.click||[])f({clientX:90,clientY:110,target:h1,composedPath:()=>[h1],preventDefault(){},stopPropagation(){}});
  sr.querySelector('textarea').value='Unsaved draft';
  await rf(u+'/__gasper_design/annotations',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({selector:'nav',text:'Client 2',x:240,y:300})});
  for(const f of L.w.focus||[])f();await new Promise(r=>setTimeout(r,100));
  if(sr.querySelectorAll('.pin').length!==3||sr.querySelector('textarea').value!=='Unsaved draft')throw new Error('composer live sync failed');
  if(!fs.readFileSync(fp,'utf8').includes('1. **'+bt+'#hero'+bt+'** (160, 780): Align hero after scroll'))throw new Error('missing initial pin coords in feedback file');
  await rf(u+'/__gasper_design/annotations?id=1',{method:'DELETE'});
  for(const f of L.w.focus||[])f();await new Promise(r=>setTimeout(r,100));
  const pinIds=sr.querySelectorAll('.pin').map(x=>x.textContent).join(',');
  sr.querySelector('#btn-notes').onclick();await new Promise(r=>setTimeout(r,80));
  const drawerHTML=sr.querySelector('.drawer').innerHTML;
  if(pinIds!=='2,3'||!drawerHTML.includes('#2 ·')||!drawerHTML.includes('#3 ·'))throw new Error('pin/note id mismatch after delete: '+pinIds);
  process.exit(0);
})().catch(e=>{console.error(e);process.exit(1);});`

	if out, err := exec.Command(nodePath, "-e", harness, srv.URL(), filepath.Join(root, "DESIGN_FEEDBACK.md")).CombinedOutput(); err != nil {
		t.Fatalf("dock harness failed: %v\n%s", err, out)
	}
	if fb, err := os.ReadFile(filepath.Join(root, "DESIGN_FEEDBACK.md")); err != nil || !strings.Contains(string(fb), "2. **`footer`** (80, 900): Synced live") || strings.Contains(string(fb), "Align hero after scroll") {
		t.Fatalf("DESIGN_FEEDBACK.md post-delete mismatch: %s (%v)", fb, err)
	}
}

func TestStaticHTMLHandlerBlocksPathTraversalAndSymlinks(t *testing.T) {
	parent := t.TempDir()
	previewDir := filepath.Join(parent, "preview")
	_ = os.MkdirAll(previewDir, 0o755)
	_ = os.MkdirAll(filepath.Join(previewDir, "v2"), 0o755)
	_ = os.WriteFile(filepath.Join(parent, "secret.html"), []byte("<h1>TOP_SECRET</h1>"), 0o600)
	_ = os.WriteFile(filepath.Join(previewDir, "index.html"), []byte("<html><body><h1>Safe</h1></body></html>"), 0o600)
	_ = os.WriteFile(filepath.Join(previewDir, "v2", "index.html"), []byte("<html><body><h1>Variant V2</h1></body></html>"), 0o600)

	cfg, _ := ResolveDriver("static-web", "auto", parent, previewDir, "")
	srv, err := NewServer(cfg, DefaultViewports)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close(context.Background())

	if c, b := doReq(t, http.MethodGet, srv.URL()+"/", ""); c != 200 || !strings.Contains(b, "Safe") || !strings.Contains(b, "/__gasper_design/dock.js") {
		t.Fatalf("GET /: %d %s", c, b)
	}
	if c, b := doReq(t, http.MethodGet, srv.URL()+"/?variant=v2", ""); c != 200 || !strings.Contains(b, "Variant V2") || !strings.Contains(b, "/__gasper_design/dock.js") {
		t.Fatalf("GET /?variant=v2: %d %s", c, b)
	}
	linkReq := "/escape.html"
	varLink := "escape_dir"
	if err := os.Symlink(filepath.Join(parent, "secret.html"), filepath.Join(previewDir, "escape.html")); err != nil {
		if runtime.GOOS == "windows" {
			if out, jErr := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(previewDir, "escape_dir"), parent).CombinedOutput(); jErr != nil {
				t.Fatalf("mklink /J: %v (%s)", jErr, out)
			}
			linkReq = "/escape_dir/secret.html"
		} else {
			t.Fatalf("symlink: %v", err)
		}
	} else {
		_ = os.Symlink(parent, filepath.Join(previewDir, "escape_dir"))
	}
	for _, bad := range []string{"/..%2fsecret.html", linkReq, "/secret.html?variant=..", "/secret.html?variant=" + varLink} {
		if c, b := doReq(t, http.MethodGet, srv.URL()+bad, ""); c == 200 || strings.Contains(b, "TOP_SECRET") {
			t.Fatalf("escape via %s leaked secret.html: %d %s", bad, c, b)
		}
	}
}
