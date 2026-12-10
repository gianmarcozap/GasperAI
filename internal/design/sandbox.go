package design

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const SandboxStateDirEnv = "GASPERDESIGN_STATE_DIR"

type CommandRunner func(dir, name string, args ...string) (string, error)

var RunCommand CommandRunner = defaultRunCommand

func defaultRunCommand(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// SandboxDir returns the external Gasper-Design sandbox path (isolated from GasperAI task/memory state).
func SandboxDir() (string, error) {
	base := strings.TrimSpace(os.Getenv(SandboxStateDirEnv))
	if base == "" {
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("locate user config dir: %w", err)
		}
		base = filepath.Join(cfgDir, "GasperDesign")
	}
	return filepath.Join(base, "design-sandbox"), nil
}

// SandboxReady reports whether the pre-warmed sandbox exists and has node_modules installed.
func SandboxReady() (string, bool) {
	dir, err := SandboxDir()
	if err != nil {
		return "", false
	}
	info, err := os.Stat(filepath.Join(dir, "node_modules"))
	return dir, err == nil && info.IsDir()
}

// EnsureSandboxTemplate writes the pre-warmed Vite + React + Tailwind + Lucide + GSAP + Framer Motion template.
func EnsureSandboxTemplate(dir string) error {
	files := map[string]string{
		"package.json": `{
  "name": "gasper-design-sandbox",
  "private": true,
  "version": "1.5.0",
  "type": "module",
  "scripts": {
    "dev": "vite"
  },
  "dependencies": {
    "clsx": "^2.1.1",
    "framer-motion": "^12.0.0",
    "gsap": "^3.12.7",
    "lucide-react": "^0.475.0",
    "react": "^19.0.0",
    "react-dom": "^19.0.0",
    "tailwind-merge": "^3.0.0"
  },
  "devDependencies": {
    "@tailwindcss/vite": "^4.0.0",
    "@vitejs/plugin-react": "^4.3.4",
    "tailwindcss": "^4.0.0",
    "vite": "^6.1.0"
  }
}
`,
		"vite.config.js": `import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  base: './',
  plugins: [react(), tailwindcss()],
});
`,
		"index.html": `<!DOCTYPE html>
<html lang="en" class="dark">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>Gasper-Design Sandbox</title>
  </head>
  <body class="bg-slate-950 text-slate-50 antialiased">
    <div id="root"></div>
    <script type="module" src="/src/main.jsx"></script>
  </body>
</html>
`,
		"src/index.css": `@import "tailwindcss";
`,
		"src/main.jsx": `import React from 'react';
import { createRoot } from 'react-dom/client';
import './index.css';
import App from './App.jsx';

createRoot(document.getElementById('root')).render(<App />);
`,
		"src/App.jsx": `import React, { useEffect, useRef } from 'react';
import gsap from 'gsap';
import { Sparkles, Layers } from 'lucide-react';

export default function App() {
  const cardRef = useRef(null);

  const playIntro = () => {
    if (!cardRef.current) return;
    gsap.fromTo(
      cardRef.current,
      { y: 18, opacity: 0, scale: 0.97 },
      { y: 0, opacity: 1, scale: 1, duration: 0.55, ease: 'power3.out' }
    );
  };

  useEffect(() => {
    window.__gasperReplay = playIntro;
    playIntro();
  }, []);

  return (
    <div className="min-h-screen flex items-center justify-center p-6 bg-gradient-to-br from-slate-950 via-slate-900 to-indigo-950 text-slate-50">
      <div ref={cardRef} className="max-w-md w-full rounded-2xl border border-slate-700/60 bg-slate-900/80 p-6 shadow-2xl">
        <div className="inline-flex items-center gap-2 rounded-full border border-violet-400/30 bg-violet-500/10 px-3 py-1 text-xs font-semibold text-violet-300 mb-4">
          <Sparkles className="w-3.5 h-3.5" /> Gasper-Design Sandbox Ready
        </div>
        <h1 className="text-2xl font-extrabold tracking-tight mb-2">React + Tailwind + GSAP</h1>
        <p className="text-sm text-slate-300 leading-relaxed mb-4">
          Pre-warmed external sandbox with real libraries (Tailwind v4, Lucide, GSAP, Framer Motion). Replace src/App.jsx to preview live variants.
        </p>
        <div className="flex items-center gap-2 text-xs text-sky-300 font-mono">
          <Layers className="w-4 h-4" /> Zero repo pollution · HMR active
        </div>
      </div>
    </div>
  );
}
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if _, err := os.Stat(full); err == nil {
			continue
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// InitSandbox creates the external sandbox template and installs npm dependencies once.
func InitSandbox(out io.Writer) (string, error) {
	dir, err := SandboxDir()
	if err != nil {
		return "", err
	}
	if err := EnsureSandboxTemplate(dir); err != nil {
		return "", fmt.Errorf("scaffold sandbox template: %w", err)
	}
	npmCmd := "npm"
	if runtime.GOOS == "windows" {
		npmCmd = "npm.cmd"
	}
	if out != nil {
		fmt.Fprintf(out, "Initializing pre-warmed Gasper-Design sandbox at %s...\n", dir)
	}
	if output, err := RunCommand(dir, npmCmd, "install"); err != nil {
		return dir, fmt.Errorf("npm install in sandbox failed: %w (%s)", err, output)
	}
	return dir, nil
}
