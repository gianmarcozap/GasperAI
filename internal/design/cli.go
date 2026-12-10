package design

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/version"
)

const designUsage = `Usage:
  gasperai design init-sandbox
  gasperai design start [--driver auto|static-web|proxy-url|vite-react] [--mode auto|project|sandbox] [--dir PATH] [--url URL] [--preset saas-dark|saas-light|bento|editorial|minimal] [--viewports WxH,...] [--no-open]
  gasperai design approve [VARIANT] [--export auto|react|css|flutter|python] [--preset saas-dark|saas-light|bento|editorial|minimal]
`

// RunCLI handles `gasperai design <subcommand> ...`.
func RunCLI(root string, args []string, stdout io.Writer) (int, error) {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		fmt.Fprint(stdout, designUsage)
		return 0, nil
	}
	switch args[0] {
	case "init-sandbox":
		dir, err := InitSandbox(stdout)
		if err != nil {
			return 1, err
		}
		fmt.Fprintf(stdout, "Pre-warmed sandbox ready at %s\n", dir)
		return 0, nil
	case "approve":
		if err := runApprove(root, args[1:], stdout); err != nil {
			return 1, err
		}
		return 0, nil
	case "start":
		if err := runStart(root, args[1:], stdout); err != nil {
			return 1, err
		}
		return 0, nil
	default:
		return 2, fmt.Errorf("unknown design subcommand %q\n%s", args[0], designUsage)
	}
}

func runApprove(root string, args []string, stdout io.Writer) error {
	variant := "default"
	exportStack := "auto"
	preset := ""
	for i := 0; i < len(args); {
		if args[i] == "--export" {
			if i+1 >= len(args) {
				return errors.New("--export requires auto|react|css|flutter|python")
			}
			exportStack = args[i+1]
			i += 2
			continue
		}
		if args[i] == "--preset" {
			if i+1 >= len(args) {
				return errors.New("--preset requires saas-dark|saas-light|bento|editorial|minimal")
			}
			preset = args[i+1]
			i += 2
			continue
		}
		if variant == "default" && args[i] != "" && args[i][0] != '-' {
			variant = args[i]
			i++
			continue
		}
		return fmt.Errorf("unknown approve argument %q", args[i])
	}
	var toks DesignTokens
	var err error
	if preset != "" {
		toks, err = PresetTokens(preset, "", variant)
	} else {
		toks, err = LoadTokensOrDefault(root, variant)
	}
	if err != nil {
		return err
	}
	res, err := ExportTokens(root, exportStack, toks)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}

func runStart(root string, args []string, stdout io.Writer) error {
	var driverName, mode, previewDir, targetURL, viewportSpec, preset string
	noOpen := false
	for i := 0; i < len(args); {
		switch args[i] {
		case "--driver":
			if i+1 >= len(args) {
				return errors.New("--driver requires a value")
			}
			driverName = args[i+1]
			i += 2
		case "--mode":
			if i+1 >= len(args) {
				return errors.New("--mode requires auto|project|sandbox")
			}
			mode = args[i+1]
			i += 2
		case "--dir":
			if i+1 >= len(args) {
				return errors.New("--dir requires a path")
			}
			previewDir = args[i+1]
			i += 2
		case "--url":
			if i+1 >= len(args) {
				return errors.New("--url requires a URL")
			}
			targetURL = args[i+1]
			i += 2
		case "--preset":
			if i+1 >= len(args) {
				return errors.New("--preset requires saas-dark|saas-light|bento|editorial|minimal")
			}
			preset = args[i+1]
			i += 2
		case "--viewports":
			if i+1 >= len(args) {
				return errors.New("--viewports requires WxH list")
			}
			viewportSpec = args[i+1]
			i += 2
		case "--no-open":
			noOpen = true
			i++
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
	}

	if preset != "" {
		toks, err := PresetTokens(preset, "", "live")
		if err != nil {
			return err
		}
		if _, err := SaveTokensFile(root, toks); err != nil {
			return err
		}
	}

	// Fast-track auto-attach: if no explicit driver/url/dir/mode was forced, hook into any
	// already-running local dev server in <120ms instead of cold-starting a second Vite.
	if driverName == "" && targetURL == "" && previewDir == "" && mode == "" {
		if detected := DetectRunningDevServer(nil); detected != "" {
			targetURL = detected
			fmt.Fprintf(stdout, "Auto-detected running dev server at %s\n", detected)
		}
	}

	cfg, err := ResolveDriver(driverName, mode, root, previewDir, targetURL)
	if err != nil {
		return err
	}
	if cfg.Driver == DriverViteReact {
		viteCtx, viteCancel := context.WithCancel(context.Background())
		defer viteCancel()
		viteURL, stopVite, err := StartVite(viteCtx, cfg.PreviewDir)
		if err != nil {
			return err
		}
		cfg.TargetURL = viteURL
		defer stopVite()
	}

	viewports, err := ParseViewports(viewportSpec)
	if err != nil {
		return err
	}
	srv, err := NewServer(cfg, viewports)
	if err != nil {
		return err
	}
	srv.Start()

	url := srv.URL()
	fmt.Fprintf(stdout, "Gasper-Design Studio v%s running at %s (driver: %s", version.Version, url, cfg.Driver)
	if cfg.Mode != "" {
		fmt.Fprintf(stdout, ", mode: %s", cfg.Mode)
	}
	fmt.Fprintln(stdout, ")")
	fmt.Fprintln(stdout, "Press Ctrl+C to stop and clean up.")
	if !noOpen {
		openBrowser(url)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return srv.Close(ctx)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
