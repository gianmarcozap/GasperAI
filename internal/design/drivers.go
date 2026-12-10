package design

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// DefaultDevServerPorts lists common local frontend dev server ports checked by auto-detection.
var DefaultDevServerPorts = []int{5173, 5174, 3000, 4321, 4173, 8080}

// DetectRunningDevServer probes common local frontend dev server ports in parallel
// and returns the first responding http://127.0.0.1:<port> URL (or "" if none is up).
func DetectRunningDevServer(ports []int) string {
	if len(ports) == 0 {
		ports = DefaultDevServerPorts
	}
	results := make([]bool, len(ports))
	var wg sync.WaitGroup
	for i, port := range ports {
		wg.Add(1)
		go func(idx, p int) {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), 120*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				results[idx] = true
			}
		}(i, port)
	}
	wg.Wait()
	for i, ok := range results {
		if ok {
			return fmt.Sprintf("http://127.0.0.1:%d", ports[i])
		}
	}
	return ""
}

const (
	DriverAuto      = "auto"
	DriverStaticWeb = "static-web"
	DriverProxyURL  = "proxy-url"
	DriverViteReact = "vite-react"

	ModeAuto    = "auto"
	ModeProject = "project"
	ModeSandbox = "sandbox"
)

type DriverConfig struct {
	Driver     string   `json:"driver"`
	Mode       string   `json:"mode,omitempty"`
	RootDir    string   `json:"root_dir"`
	PreviewDir string   `json:"preview_dir,omitempty"`
	TargetURL  string   `json:"target_url,omitempty"`
	Variants   []string `json:"variants"`
}

func hasViteProject(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return false
	}
	nmInfo, err := os.Stat(filepath.Join(dir, "node_modules"))
	if err != nil || !nmInfo.IsDir() {
		return false
	}
	return strings.Contains(strings.ToLower(string(raw)), `"vite"`)
}

// ResolveDriver selects and validates the preview driver configuration.
func ResolveDriver(driver, mode, rootDir, previewDir, targetURL string) (DriverConfig, error) {
	driver = strings.TrimSpace(strings.ToLower(driver))
	if driver == "" {
		driver = DriverAuto
	}
	mode = strings.TrimSpace(strings.ToLower(mode))
	if mode == "" {
		mode = ModeAuto
	}
	targetURL = strings.TrimSpace(targetURL)
	previewDir = strings.TrimSpace(previewDir)

	if driver == DriverAuto {
		switch {
		case targetURL != "":
			driver = DriverProxyURL
		case previewDir != "":
			candidate := previewDir
			if !filepath.IsAbs(candidate) {
				candidate = filepath.Join(rootDir, candidate)
			}
			if hasViteProject(candidate) {
				driver = DriverViteReact
			} else {
				driver = DriverStaticWeb
			}
		case hasViteProject(rootDir):
			driver = DriverViteReact
		default:
			driver = DriverStaticWeb
		}
	}

	switch driver {
	case DriverProxyURL:
		if targetURL == "" {
			return DriverConfig{}, errors.New("proxy-url driver requires --url http://localhost:<port>")
		}
		parsed, err := url.Parse(targetURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return DriverConfig{}, fmt.Errorf("invalid --url %q: expected http(s)://host:port", targetURL)
		}
		return DriverConfig{
			Driver:    DriverProxyURL,
			RootDir:   rootDir,
			TargetURL: strings.TrimRight(targetURL, "/"),
			Variants:  []string{"live"},
		}, nil

	case DriverViteReact:
		if mode != ModeAuto && mode != ModeProject && mode != ModeSandbox {
			return DriverConfig{}, fmt.Errorf("invalid --mode %q (expected auto, project, or sandbox)", mode)
		}
		targetDir := rootDir
		if previewDir != "" {
			if filepath.IsAbs(previewDir) {
				targetDir = previewDir
			} else {
				targetDir = filepath.Join(rootDir, previewDir)
			}
		}
		if mode == ModeProject || (mode == ModeAuto && hasViteProject(targetDir)) {
			if !hasViteProject(targetDir) {
				return DriverConfig{}, fmt.Errorf("vite-react project mode requires package.json (with vite) and node_modules in %s", targetDir)
			}
			absDir, err := filepath.Abs(targetDir)
			if err != nil {
				return DriverConfig{}, err
			}
			return DriverConfig{
				Driver:     DriverViteReact,
				Mode:       ModeProject,
				RootDir:    rootDir,
				PreviewDir: absDir,
				Variants:   []string{"live"},
			}, nil
		}
		sbDir, ready := SandboxReady()
		if !ready {
			return DriverConfig{}, fmt.Errorf("pre-warmed sandbox not initialized yet (run `gasperai design init-sandbox` first; path: %s)", sbDir)
		}
		return DriverConfig{
			Driver:     DriverViteReact,
			Mode:       ModeSandbox,
			RootDir:    rootDir,
			PreviewDir: sbDir,
			Variants:   []string{"live"},
		}, nil

	case DriverStaticWeb:
		dir := previewDir
		if dir == "" {
			dir = rootDir
		} else if !filepath.IsAbs(dir) {
			dir = filepath.Join(rootDir, dir)
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return DriverConfig{}, err
		}
		info, err := os.Stat(absDir)
		if err != nil || !info.IsDir() {
			return DriverConfig{}, fmt.Errorf("static-web preview directory not found: %s", absDir)
		}
		return DriverConfig{
			Driver:     DriverStaticWeb,
			RootDir:    rootDir,
			PreviewDir: absDir,
			Variants:   DiscoverVariants(absDir),
		}, nil

	default:
		return DriverConfig{}, fmt.Errorf("unsupported driver %q (supported: auto, static-web, proxy-url, vite-react)", driver)
	}
}

func DiscoverVariants(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{"default"}
	}
	var variants []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, name, "index.html")); err == nil {
			variants = append(variants, name)
		}
	}
	if len(variants) == 0 {
		return []string{"default"}
	}
	slices.Sort(variants)
	return variants
}

func StartVite(ctx context.Context, dir string) (string, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("allocate free port for vite: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	npx := "npx"
	if runtime.GOOS == "windows" {
		npx = "npx.cmd"
	}
	cmd := exec.CommandContext(ctx, npx, "vite", "--host", "127.0.0.1", "--port", fmt.Sprintf("%d", port), "--strictPort")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		return "", nil, fmt.Errorf("start vite dev server: %w", err)
	}
	stop := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}

	target := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(target)
		if err == nil {
			_ = resp.Body.Close()
			return target, stop, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	stop()
	return "", nil, fmt.Errorf("vite dev server at %s did not become ready within 15s", target)
}
