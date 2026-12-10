package design

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/version"
)

//go:embed web/dock.js
var studioDockJS string

// Annotation represents a visual pin comment dropped on the live design preview.
type Annotation struct {
	ID       int    `json:"id"`
	Selector string `json:"selector"`
	Context  string `json:"context,omitempty"`
	Text     string `json:"text"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Resolved bool   `json:"resolved,omitempty"`
}

type Viewport struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

var DefaultViewports = []Viewport{
	{Name: "Mobile", Width: 390, Height: 844},
	{Name: "Tablet", Width: 768, Height: 1024},
	{Name: "Laptop", Width: 1280, Height: 800},
	{Name: "Desktop", Width: 1440, Height: 900},
}

type StatePayload struct {
	Version   string     `json:"version"`
	Driver    string     `json:"driver"`
	Mode      string     `json:"mode,omitempty"`
	Variants  []string   `json:"variants"`
	Viewports []Viewport `json:"viewports"`
	TargetURL string     `json:"target_url,omitempty"`
}

type Server struct {
	cfg       DriverConfig
	viewports []Viewport
	listener  net.Listener
	httpSrv   *http.Server

	mu          sync.Mutex
	clients     map[chan struct{}]struct{}
	annotations []Annotation
	stopCh      chan struct{}
}

func NewServer(cfg DriverConfig, viewports []Viewport) (*Server, error) {
	if len(viewports) == 0 {
		viewports = DefaultViewports
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind free loopback port: %w", err)
	}
	initialDoc, err := loadFeedbackDocument(cfg.RootDir)
	if err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("load design feedback: %w", err)
	}
	s := &Server{
		cfg:         cfg,
		viewports:   viewports,
		listener:    ln,
		clients:     make(map[chan struct{}]struct{}),
		annotations: initialDoc.annotations,
		stopCh:      make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/__gasper_design/dock.js", s.handleDockJS)
	mux.HandleFunc("/__gasper_design/state", s.handleState)
	mux.HandleFunc("/__gasper_design/tokens", s.handleTokens)
	mux.HandleFunc("/__gasper_design/annotations", s.handleAnnotations)
	mux.HandleFunc("/__gasper_design/approve", s.handleApprove)
	mux.HandleFunc("/__gasper_design/events", s.handleEvents)
	mux.HandleFunc("/", s.handleRoot)
	s.httpSrv = &http.Server{Handler: mux}
	return s, nil
}

func (s *Server) URL() string {
	return "http://" + s.listener.Addr().String()
}

func (s *Server) Start() {
	go func() { _ = s.httpSrv.Serve(s.listener) }()
	if s.cfg.Driver == DriverStaticWeb && s.cfg.PreviewDir != "" {
		go s.watchStaticDir()
	}
}

func (s *Server) Close(ctx context.Context) error {
	close(s.stopCh)
	return s.httpSrv.Shutdown(ctx)
}

func (s *Server) handleDockJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(studioDockJS))
}

func (s *Server) handleTokens(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		var incoming DesignTokens
		if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid tokens JSON")
			return
		}
		current, err := LoadTokensOrDefault(s.cfg.RootDir, "live")
		if err != nil {
			current = DefaultTokens(filepath.Base(s.cfg.RootDir), "live")
		}
		if incoming.Name != "" {
			current.Name = incoming.Name
		}
		if incoming.Radius != "" {
			current.Radius = strings.TrimSpace(incoming.Radius)
		}
		if incoming.Motion != "" {
			current.Motion = strings.TrimSpace(incoming.Motion)
		}
		if incoming.MotionTokens != nil {
			base := EffectiveMotionTokens(current)
			if presetName := strings.TrimSpace(incoming.MotionTokens.Preset); presetName != "" {
				if presetSpec, pErr := MotionPreset(presetName); pErr == nil {
					base = presetSpec
				} else {
					base.Preset = presetName
				}
			}
			if v := strings.TrimSpace(incoming.MotionTokens.DurationFast); v != "" {
				base.DurationFast = v
			}
			if v := strings.TrimSpace(incoming.MotionTokens.DurationBase); v != "" {
				base.DurationBase = v
			}
			if v := strings.TrimSpace(incoming.MotionTokens.DurationSlow); v != "" {
				base.DurationSlow = v
			}
			if v := strings.TrimSpace(incoming.MotionTokens.Easing); v != "" {
				base.Easing = v
			}
			if v := strings.TrimSpace(incoming.MotionTokens.ReducedMotion); v != "" {
				base.ReducedMotion = v
			}
			current.MotionTokens = &base
		}
		if len(incoming.Colors) > 0 {
			if current.Colors == nil {
				current.Colors = map[string]string{}
			}
			for k, v := range incoming.Colors {
				k = strings.TrimSpace(k)
				v = strings.TrimSpace(v)
				if k != "" && v != "" {
					current.Colors[k] = v
				}
			}
		}
		if _, err := SaveTokensFile(s.cfg.RootDir, current); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("save design-tokens.json: %v", err))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(current)
		return
	}
	toks, err := LoadTokensOrDefault(s.cfg.RootDir, "live")
	if err != nil {
		// Never fail the dock UI if a custom design-tokens.json has a nested schema
		toks = DefaultTokens(filepath.Base(s.cfg.RootDir), "live")
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(toks)
}

func (s *Server) handleAnnotations(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch r.Method {
	case http.MethodGet:
		if s.cfg.RootDir != "" {
			if doc, err := loadFeedbackDocument(s.cfg.RootDir); err == nil {
				s.annotations = doc.annotations
			}
		}
	case http.MethodPost:
		var a Annotation
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid annotation JSON")
			return
		}
		a.Text = normalizeAnnotationText(a.Text)
		if a.Text == "" {
			writeJSONError(w, http.StatusBadRequest, "annotation text is required")
			return
		}
		a.Selector = normalizeAnnotationSelector(a.Selector)
		a.Context = normalizeAnnotationText(a.Context)
		doc := feedbackDocument{annotations: s.annotations}
		if s.cfg.RootDir != "" {
			loaded, err := loadFeedbackDocument(s.cfg.RootDir)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("load DESIGN_FEEDBACK.md: %v", err))
				return
			}
			doc = loaded
		}
		a.ID = nextAnnotationID(doc.annotations)
		next := make([]Annotation, len(doc.annotations)+1)
		copy(next, doc.annotations)
		next[len(doc.annotations)] = a
		doc.annotations = next
		if err := syncFeedbackDocument(s.cfg.RootDir, doc); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("save DESIGN_FEEDBACK.md: %v", err))
			return
		}
		s.annotations = next
	case http.MethodPatch:
		var patch struct {
			ID       int     `json:"id"`
			Resolved *bool   `json:"resolved,omitempty"`
			Text     *string `json:"text,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil || patch.ID <= 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid patch payload")
			return
		}
		doc := feedbackDocument{annotations: s.annotations}
		if s.cfg.RootDir != "" {
			loaded, err := loadFeedbackDocument(s.cfg.RootDir)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("load DESIGN_FEEDBACK.md: %v", err))
				return
			}
			doc = loaded
		}
		found := false
		for i := range doc.annotations {
			if doc.annotations[i].ID == patch.ID {
				found = true
				if patch.Resolved != nil {
					doc.annotations[i].Resolved = *patch.Resolved
				}
				if patch.Text != nil {
					if norm := normalizeAnnotationText(*patch.Text); norm != "" {
						doc.annotations[i].Text = norm
					}
				}
				break
			}
		}
		if !found {
			writeJSONError(w, http.StatusNotFound, "annotation not found")
			return
		}
		if err := syncFeedbackDocument(s.cfg.RootDir, doc); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("update DESIGN_FEEDBACK.md: %v", err))
			return
		}
		s.annotations = doc.annotations
	case http.MethodDelete:
		doc := feedbackDocument{annotations: s.annotations}
		if s.cfg.RootDir != "" {
			loaded, err := loadFeedbackDocument(s.cfg.RootDir)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("load DESIGN_FEEDBACK.md: %v", err))
				return
			}
			doc = loaded
		}
		var next []Annotation
		if rawID := strings.TrimSpace(r.URL.Query().Get("id")); rawID != "" {
			id, err := strconv.Atoi(rawID)
			if err != nil || id <= 0 {
				writeJSONError(w, http.StatusBadRequest, "invalid annotation id")
				return
			}
			for _, existing := range doc.annotations {
				if existing.ID != id {
					next = append(next, existing)
				}
			}
		}
		doc.annotations = next
		if err := syncFeedbackDocument(s.cfg.RootDir, doc); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("update DESIGN_FEEDBACK.md: %v", err))
			return
		}
		s.annotations = next
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if len(s.annotations) == 0 {
		_, _ = w.Write([]byte("[]"))
		return
	}
	_ = json.NewEncoder(w).Encode(s.annotations)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func nextAnnotationID(list []Annotation) int {
	maxID := 0
	for _, a := range list {
		if a.ID > maxID {
			maxID = a.ID
		}
	}
	return maxID + 1
}

func normalizeAnnotationText(text string) string {
	fields := strings.Fields(strings.ReplaceAll(text, "\r\n", "\n"))
	return strings.Join(fields, " ")
}

func normalizeAnnotationSelector(sel string) string {
	sel = strings.TrimSpace(strings.ReplaceAll(sel, "`", "'"))
	sel = strings.Join(strings.Fields(sel), " ")
	if sel == "" {
		return "body"
	}
	return sel
}

const (
	feedbackFilename       = "DESIGN_FEEDBACK.md"
	feedbackHeading        = "# Gasper-Design Visual Feedback"
	feedbackStartMarker    = "<!-- gasper-design:annotations:start -->"
	feedbackStartMarkerSep = "<!-- gasper-design:annotations:start sep -->"
	feedbackEndMarker      = "<!-- gasper-design:annotations:end -->"
)

var reFeedbackLine = regexp.MustCompile(`^(\d+)\.\s+(?:(\[[ xX]\])\s+)?\*\*` + "`([^`]+)`" + `\*\*\s+\((-?\d+),\s*(-?\d+)\):\s+(.+)$`)

type feedbackDocument struct {
	annotations     []Annotation
	before          string // exact external Markdown preceding the managed block
	after           string // exact external Markdown following the managed block
	newline         string // "\r\n" or "\n" matching original file
	hasManaged      bool   // whether the file contained a managed block/section
	addedLeadingSep bool   // true when Gasper-Design inserted a newline before the start marker
}

func parseFeedbackLine(line string) (Annotation, bool) {
	m := reFeedbackLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return Annotation{}, false
	}
	id, err1 := strconv.Atoi(m[1])
	x, err2 := strconv.Atoi(m[4])
	y, err3 := strconv.Atoi(m[5])
	if err1 != nil || err2 != nil || err3 != nil || id <= 0 {
		return Annotation{}, false
	}
	resolved := strings.EqualFold(strings.TrimSpace(m[2]), "[x]")
	text := strings.TrimSpace(m[6])
	ctxStr := ""
	if idx := strings.LastIndex(text, " [ctx: "); idx >= 0 && strings.HasSuffix(text, "]") {
		ctxStr = strings.TrimSpace(text[idx+7 : len(text)-1])
		text = strings.TrimSpace(text[:idx])
	}
	return Annotation{
		ID:       id,
		Selector: m[3],
		Context:  ctxStr,
		X:        x,
		Y:        y,
		Text:     text,
		Resolved: resolved,
	}, true
}

func detectNewline(content string) string {
	if strings.Contains(content, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func loadFeedbackDocument(rootDir string) (feedbackDocument, error) {
	if rootDir == "" {
		return feedbackDocument{newline: "\n"}, nil
	}
	raw, err := os.ReadFile(filepath.Join(rootDir, feedbackFilename))
	if errors.Is(err, os.ErrNotExist) {
		return feedbackDocument{newline: "\n"}, nil
	}
	if err != nil {
		return feedbackDocument{}, err
	}
	content := string(raw)
	nl := detectNewline(content)
	rawLines := strings.SplitAfter(content, "\n")

	// Prefer standalone managed marker lines so annotation text containing marker substrings can never break block boundaries,
	// while keeping external Markdown before and after byte-for-byte intact (including CRLF).
	startIdx, endIdx := -1, -1
	addedSep := false
	for i, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if (trimmed == feedbackStartMarker || trimmed == feedbackStartMarkerSep) && startIdx < 0 {
			startIdx = i
			addedSep = trimmed == feedbackStartMarkerSep
		} else if trimmed == feedbackEndMarker && startIdx >= 0 {
			endIdx = i
			break
		}
	}
	if startIdx >= 0 && endIdx > startIdx {
		var doc feedbackDocument
		doc.before = strings.Join(rawLines[:startIdx], "")
		if addedSep {
			if strings.HasSuffix(doc.before, "\r\n") {
				doc.before = strings.TrimSuffix(doc.before, "\r\n")
			} else {
				doc.before = strings.TrimSuffix(doc.before, "\n")
			}
		}
		doc.after = strings.Join(rawLines[endIdx+1:], "")
		doc.newline = nl
		doc.hasManaged = true
		doc.addedLeadingSep = addedSep
		for _, line := range rawLines[startIdx+1 : endIdx] {
			if a, ok := parseFeedbackLine(line); ok {
				doc.annotations = append(doc.annotations, a)
			}
		}
		return doc, nil
	}

	// Only files containing standalone managed markers are parsed as managed annotations;
	// any unmarked external Markdown (even with matching headings or list items) is preserved verbatim.
	return feedbackDocument{before: content, newline: nl}, nil
}

var writeFeedback = writeFeedbackDocument

func syncFeedbackDocument(rootDir string, doc feedbackDocument) error {
	if rootDir == "" {
		return nil
	}
	target := filepath.Join(rootDir, feedbackFilename)
	if len(doc.annotations) == 0 && doc.before == "" && doc.after == "" {
		err := os.Remove(target)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return writeFeedback(rootDir, doc)
}

func renderFeedbackDocument(doc feedbackDocument) string {
	nl := doc.newline
	if nl == "" {
		nl = "\n"
	}
	if len(doc.annotations) == 0 {
		return doc.before + doc.after
	}

	needsSep := doc.before != "" && !strings.HasSuffix(doc.before, "\n")
	startMarker := feedbackStartMarker
	if needsSep || doc.addedLeadingSep {
		startMarker = feedbackStartMarkerSep
	}
	var managed strings.Builder
	managed.WriteString(startMarker + nl)
	managed.WriteString(feedbackHeading + nl + nl)
	for _, a := range doc.annotations {
		statusPrefix := ""
		if a.Resolved {
			statusPrefix = "[x] "
		}
		ctxSuffix := ""
		if ctx := normalizeAnnotationText(a.Context); ctx != "" {
			ctxSuffix = " [ctx: " + ctx + "]"
		}
		managed.WriteString(fmt.Sprintf("%d. %s**`%s`** (%d, %d): %s%s%s", a.ID, statusPrefix, normalizeAnnotationSelector(a.Selector), a.X, a.Y, normalizeAnnotationText(a.Text), ctxSuffix, nl))
	}
	managed.WriteString(feedbackEndMarker + nl)

	var sb strings.Builder
	if doc.before != "" {
		sb.WriteString(doc.before)
		if needsSep {
			sb.WriteString(nl)
		}
	}
	sb.WriteString(managed.String())
	if doc.after != "" {
		sb.WriteString(doc.after)
	}
	return sb.String()
}

func writeFeedbackDocument(rootDir string, doc feedbackDocument) error {
	if rootDir == "" {
		return nil
	}
	rendered := renderFeedbackDocument(doc)
	target := filepath.Join(rootDir, feedbackFilename)
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a directory", feedbackFilename)
	}
	tmp, err := os.CreateTemp(rootDir, ".DESIGN_FEEDBACK.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(rendered); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

const dockInjectTag = `<script src="/__gasper_design/dock.js" defer></script>`

func injectDockIntoHTML(body []byte, includeDock bool) []byte {
	if !includeDock || bytes.Contains(body, []byte("/__gasper_design/dock.js")) {
		return body
	}
	if idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>")); idx >= 0 {
		out := make([]byte, 0, len(body)+len(dockInjectTag)+1)
		out = append(out, body[:idx]...)
		out = append(out, dockInjectTag...)
		out = append(out, body[idx:]...)
		return out
	}
	return append(body, []byte("\n"+dockInjectTag)...)
}

// handleRoot serves the live app natively at `/` (100% full-viewport, zero iframe proxy hacks)
// and injects the Shadow-DOM Floating Overlay Dock into HTML documents.
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	isIsolatedRoute := r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") ||
		r.URL.Path == "/preview" || strings.HasPrefix(r.URL.Path, "/preview/")
	includeDock := r.URL.Query().Get("gd_nodock") != "1" && !isIsolatedRoute

	if s.cfg.Driver == DriverProxyURL || s.cfg.Driver == DriverViteReact {
		target, err := url.Parse(s.cfg.TargetURL)
		if err != nil {
			http.Error(w, "invalid target URL", http.StatusBadGateway)
			return
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		origDirector := proxy.Director
		proxy.Director = func(req *http.Request) {
			origDirector(req)
			req.Host = target.Host
			if req.Header.Get("Origin") != "" {
				req.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
			// Request uncompressed HTML only when dock injection applies.
			if includeDock {
				req.Header.Del("Accept-Encoding")
			}
		}
		proxy.ModifyResponse = func(resp *http.Response) error {
			if !includeDock {
				return nil
			}
			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if !strings.Contains(ct, "text/html") {
				return nil
			}
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			_ = resp.Body.Close()
			modified := injectDockIntoHTML(raw, includeDock)
			resp.Body = io.NopCloser(bytes.NewReader(modified))
			resp.ContentLength = int64(len(modified))
			resp.Header.Set("Content-Length", strconv.Itoa(len(modified)))
			return nil
		}
		proxy.ServeHTTP(w, r)
		return
	}

	// Static-web driver served natively from root using symlink-safe os.OpenRoot containment.
	baseRoot, err := os.OpenRoot(s.cfg.PreviewDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer baseRoot.Close()

	rootFS := baseRoot
	if variant := r.URL.Query().Get("variant"); variant != "" && variant != "default" {
		cleanedVar := filepath.Clean(variant)
		if filepath.IsLocal(cleanedVar) {
			if varRoot, err := baseRoot.OpenRoot(filepath.ToSlash(cleanedVar)); err == nil {
				defer varRoot.Close()
				rootFS = varRoot
			}
		}
	}

	reqPath := r.URL.Path
	if reqPath == "/" || reqPath == "" {
		reqPath = "/index.html"
	}
	if strings.HasSuffix(strings.ToLower(reqPath), ".html") {
		cleaned := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(reqPath, "/")))
		if !filepath.IsLocal(cleaned) {
			http.NotFound(w, r)
			return
		}
		f, err := rootFS.Open(filepath.ToSlash(cleaned))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		raw, readErr := io.ReadAll(f)
		_ = f.Close()
		if readErr != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(injectDockIntoHTML(raw, includeDock))
		return
	}
	http.FileServerFS(rootFS.FS()).ServeHTTP(w, r)
}

func ParseViewports(raw string) ([]Viewport, error) {
	if strings.TrimSpace(raw) == "" {
		return DefaultViewports, nil
	}
	var out []Viewport
	for i, token := range strings.Split(raw, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		parts := strings.Split(strings.ToLower(token), "x")
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid viewport %q (expected WIDTHxHEIGHT)", token)
		}
		w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 != nil || err2 != nil || w < 200 || h < 200 || w > 4096 || h > 4096 {
			return nil, fmt.Errorf("invalid viewport dimensions %q (must be 200..4096)", token)
		}
		out = append(out, Viewport{Name: fmt.Sprintf("Custom %d", i+1), Width: w, Height: h})
	}
	if len(out) == 0 {
		return DefaultViewports, nil
	}
	return out, nil
}

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(StatePayload{
		Version:   version.Version,
		Driver:    s.cfg.Driver,
		Mode:      s.cfg.Mode,
		Variants:  s.cfg.Variants,
		Viewports: s.viewports,
		TargetURL: s.cfg.TargetURL,
	})
}

func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Variant string `json:"variant"`
		Export  string `json:"export"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if strings.TrimSpace(req.Variant) == "" && len(s.cfg.Variants) > 0 {
		req.Variant = s.cfg.Variants[0]
	}
	toks, err := LoadTokensOrDefault(s.cfg.RootDir, req.Variant)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res, err := ExportTokens(s.cfg.RootDir, req.Export, toks)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, ch)
		s.mu.Unlock()
	}()

	_, _ = fmt.Fprint(w, "event: connected\ndata: ok\n\n")
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopCh:
			return
		case <-ch:
			_, _ = fmt.Fprint(w, "event: reload\ndata: changed\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) watchStaticDir() {
	last := dirSignature(s.cfg.PreviewDir)
	ticker := time.NewTicker(800 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			cur := dirSignature(s.cfg.PreviewDir)
			if cur != last {
				last = cur
				s.mu.Lock()
				for ch := range s.clients {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
				s.mu.Unlock()
			}
		}
	}
}

func dirSignature(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.ModTime().UnixNano() ^ info.Size()
			}
		}
		return nil
	})
	return total
}
