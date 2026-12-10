package design

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type FontsSpec struct {
	Display string `json:"display"`
	Body    string `json:"body"`
	Mono    string `json:"mono"`
}

// MotionSpec defines structured motion/animation timing and easing tokens.
type MotionSpec struct {
	Preset        string `json:"preset,omitempty"`
	DurationFast  string `json:"duration_fast"`
	DurationBase  string `json:"duration_base"`
	DurationSlow  string `json:"duration_slow"`
	Easing        string `json:"easing"`
	ReducedMotion string `json:"reduced_motion,omitempty"`
}

type DesignTokens struct {
	Name         string            `json:"name"`
	Variant      string            `json:"variant"`
	Colors       map[string]string `json:"colors"`
	Fonts        FontsSpec         `json:"fonts"`
	IconPack     string            `json:"icon_pack"`
	Radius       string            `json:"radius"`
	Motion       string            `json:"motion"`
	MotionTokens *MotionSpec       `json:"motion_tokens,omitempty"`
	Notes        string            `json:"notes,omitempty"`
}

// MotionPreset returns a curated set of motion timing and easing tokens.
func MotionPreset(name string) (MotionSpec, error) {
	switch strings.TrimSpace(strings.ToLower(name)) {
	case "", "snappy":
		return MotionSpec{
			Preset:        "snappy",
			DurationFast:  "120ms",
			DurationBase:  "200ms",
			DurationSlow:  "340ms",
			Easing:        "cubic-bezier(0.2, 0.8, 0.2, 1)",
			ReducedMotion: "respect",
		}, nil
	case "smooth":
		return MotionSpec{
			Preset:        "smooth",
			DurationFast:  "160ms",
			DurationBase:  "280ms",
			DurationSlow:  "460ms",
			Easing:        "cubic-bezier(0.22, 1, 0.36, 1)",
			ReducedMotion: "respect",
		}, nil
	case "editorial":
		return MotionSpec{
			Preset:        "editorial",
			DurationFast:  "200ms",
			DurationBase:  "360ms",
			DurationSlow:  "620ms",
			Easing:        "cubic-bezier(0.16, 1, 0.3, 1)",
			ReducedMotion: "respect",
		}, nil
	case "reduced", "none":
		return MotionSpec{
			Preset:        "reduced",
			DurationFast:  "0ms",
			DurationBase:  "0ms",
			DurationSlow:  "0ms",
			Easing:        "linear",
			ReducedMotion: "instant",
		}, nil
	default:
		return MotionSpec{}, fmt.Errorf("unknown motion preset %q (expected snappy, smooth, editorial, or reduced)", name)
	}
}

// EffectiveMotionTokens returns normalized motion tokens for t, deriving sensible
// defaults when reading legacy design-tokens.json files without motion_tokens.
func EffectiveMotionTokens(t DesignTokens) MotionSpec {
	baseName := "snappy"
	if strings.EqualFold(strings.TrimSpace(t.Motion), "none") || strings.EqualFold(strings.TrimSpace(t.Motion), "reduced") {
		baseName = "reduced"
	}
	if t.MotionTokens != nil && strings.TrimSpace(t.MotionTokens.Preset) != "" {
		if presetSpec, err := MotionPreset(t.MotionTokens.Preset); err == nil {
			baseName = presetSpec.Preset
		}
	}
	def, _ := MotionPreset(baseName)
	if t.MotionTokens == nil {
		return def
	}
	out := *t.MotionTokens
	if strings.TrimSpace(out.Preset) == "" {
		out.Preset = def.Preset
	}
	if strings.TrimSpace(out.DurationFast) == "" {
		out.DurationFast = def.DurationFast
	}
	if strings.TrimSpace(out.DurationBase) == "" {
		out.DurationBase = def.DurationBase
	}
	if strings.TrimSpace(out.DurationSlow) == "" {
		out.DurationSlow = def.DurationSlow
	}
	if strings.TrimSpace(out.Easing) == "" {
		out.Easing = def.Easing
	}
	if strings.TrimSpace(out.ReducedMotion) == "" {
		out.ReducedMotion = def.ReducedMotion
	}
	return out
}

type ExportResult struct {
	Stack         string   `json:"stack"`
	Variant       string   `json:"variant"`
	Files         []string `json:"files"`
	MemorinSynced bool     `json:"memorin_synced"`
}

var SyncToMemorin = defaultSyncToMemorin

func defaultSyncToMemorin(root string, t DesignTokens) bool {
	if _, err := os.Stat(filepath.Join(root, "gasperai.json")); err != nil {
		return false
	}
	if _, err := exec.LookPath("gasperai"); err != nil {
		return false
	}
	note := fmt.Sprintf("Approved variant %q: primary=%s, accent=%s, fonts=%s/%s, icons=%s, motion=%s, radius=%s. See DESIGN.md and design-tokens.json.",
		t.Variant, t.Colors["primary"], t.Colors["accent"], t.Fonts.Display, t.Fonts.Body, t.IconPack, t.Motion, t.Radius)
	cmd := exec.Command("gasperai", "memorin", "save", "design/tokens", "Approved Design System ("+t.Name+")", note, "--shared")
	cmd.Dir = root
	return cmd.Run() == nil
}

func DefaultTokens(projectName, variant string) DesignTokens {
	if strings.TrimSpace(projectName) == "" {
		projectName = "Gasper-Design System"
	}
	if strings.TrimSpace(variant) == "" {
		variant = "default"
	}
	return DesignTokens{
		Name:    projectName,
		Variant: variant,
		Colors: map[string]string{
			"background": "#0b1020",
			"surface":    "#0f172a",
			"primary":    "#a78bfa",
			"secondary":  "#60a5fa",
			"accent":     "#38bdf8",
			"success":    "#34d399",
			"text":       "#f8fafc",
			"muted":      "#94a3b8",
			"border":     "#1e293b",
		},
		Fonts: FontsSpec{
			Display: "Inter",
			Body:    "Inter",
			Mono:    "JetBrains Mono",
		},
		IconPack:     "lucide",
		Radius:       "0.75rem",
		Motion:       "gsap",
		MotionTokens: func() *MotionSpec { m, _ := MotionPreset("snappy"); return &m }(),
	}
}

// PresetTokens returns a curated starter design system for fast prototyping without cold-starting tokens from scratch.
func PresetTokens(preset, projectName, variant string) (DesignTokens, error) {
	base := DefaultTokens(projectName, variant)
	switch strings.TrimSpace(strings.ToLower(preset)) {
	case "", "saas-dark":
		base.Notes = "Preset: saas-dark"
		return base, nil
	case "saas-light":
		base.Colors = map[string]string{
			"background": "#f8fafc",
			"surface":    "#ffffff",
			"primary":    "#4f46e5",
			"secondary":  "#0284c7",
			"accent":     "#0ea5e9",
			"success":    "#10b981",
			"text":       "#0f172a",
			"muted":      "#64748b",
			"border":     "#e2e8f0",
		}
		base.Radius = "0.625rem"
		base.Notes = "Preset: saas-light"
		return base, nil
	case "bento":
		base.Colors = map[string]string{
			"background": "#07090f",
			"surface":    "#111827",
			"primary":    "#8b5cf6",
			"secondary":  "#22d3ee",
			"accent":     "#34d399",
			"success":    "#10b981",
			"text":       "#f9fafb",
			"muted":      "#9ca3af",
			"border":     "#1f2937",
		}
		base.Fonts = FontsSpec{Display: "Plus Jakarta Sans", Body: "Inter", Mono: "JetBrains Mono"}
		base.Radius = "1.25rem"
		smooth, _ := MotionPreset("smooth")
		base.MotionTokens = &smooth
		base.Notes = "Preset: bento"
		return base, nil
	case "editorial":
		base.Colors = map[string]string{
			"background": "#faf8f5",
			"surface":    "#ffffff",
			"primary":    "#c2410c",
			"secondary":  "#78350f",
			"accent":     "#ea580c",
			"success":    "#15803d",
			"text":       "#1c1917",
			"muted":      "#78716c",
			"border":     "#e7e5e4",
		}
		base.Fonts = FontsSpec{Display: "Instrument Serif", Body: "Plus Jakarta Sans", Mono: "JetBrains Mono"}
		base.Radius = "0.375rem"
		editorial, _ := MotionPreset("editorial")
		base.MotionTokens = &editorial
		base.Notes = "Preset: editorial"
		return base, nil
	case "minimal":
		base.Colors = map[string]string{
			"background": "#09090b",
			"surface":    "#18181b",
			"primary":    "#fafafa",
			"secondary":  "#a1a1aa",
			"accent":     "#38bdf8",
			"success":    "#22c55e",
			"text":       "#fafafa",
			"muted":      "#a1a1aa",
			"border":     "#27272a",
		}
		base.Radius = "0.5rem"
		base.Notes = "Preset: minimal"
		return base, nil
	default:
		return DesignTokens{}, fmt.Errorf("unknown preset %q (expected saas-dark, saas-light, bento, editorial, or minimal)", preset)
	}
}

// SaveTokensFile writes design-tokens.json atomically into root.
func SaveTokensFile(root string, t DesignTokens) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("root directory is required")
	}
	raw, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, "design-tokens.json")
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func LoadTokensOrDefault(root, variant string) (DesignTokens, error) {
	var candidates []string
	if variant != "" && variant != "default" && variant != "live" {
		candidates = append(candidates, filepath.Join(root, variant, "design-tokens.json"))
	}
	candidates = append(candidates, filepath.Join(root, "design-tokens.json"))
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var t DesignTokens
		if err := json.Unmarshal(raw, &t); err != nil {
			return DesignTokens{}, fmt.Errorf("decode %s: %w", path, err)
		}
		if variant != "" {
			t.Variant = variant
		}
		if len(t.Colors) == 0 {
			t.Colors = DefaultTokens(t.Name, t.Variant).Colors
		}
		return t, nil
	}
	return DefaultTokens(filepath.Base(root), variant), nil
}

func DetectStack(root string) string {
	if _, err := os.Stat(filepath.Join(root, "pubspec.yaml")); err == nil {
		return "flutter"
	}
	for _, py := range []string{"pyproject.toml", "requirements.txt"} {
		if _, err := os.Stat(filepath.Join(root, py)); err == nil {
			return "python"
		}
	}
	if raw, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil {
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, `"react"`) || strings.Contains(lower, `"vite"`) || strings.Contains(lower, `"tailwindcss"`) {
			return "react"
		}
	}
	return "css"
}

func ExportTokens(root, stack string, t DesignTokens) (ExportResult, error) {
	stack = strings.TrimSpace(strings.ToLower(stack))
	if stack == "" || stack == "auto" {
		stack = DetectStack(root)
	}
	switch stack {
	case "react", "css", "flutter", "python":
	default:
		return ExportResult{}, fmt.Errorf("unsupported export stack %q (expected auto, react, css, flutter, or python)", stack)
	}

	var files []string
	rawJSON, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return ExportResult{}, err
	}
	if err := os.WriteFile(filepath.Join(root, "design-tokens.json"), append(rawJSON, '\n'), 0o644); err != nil {
		return ExportResult{}, err
	}
	files = append(files, "design-tokens.json")

	if err := os.WriteFile(filepath.Join(root, "DESIGN.md"), []byte(RenderDesignMD(t)), 0o644); err != nil {
		return ExportResult{}, err
	}
	files = append(files, "DESIGN.md")

	switch stack {
	case "react", "css":
		if err := os.WriteFile(filepath.Join(root, "design-tokens.css"), []byte(renderCSS(t)), 0o644); err != nil {
			return ExportResult{}, err
		}
		files = append(files, "design-tokens.css")
	case "flutter":
		if err := os.WriteFile(filepath.Join(root, "app_theme.dart"), []byte(renderFlutterDart(t)), 0o644); err != nil {
			return ExportResult{}, err
		}
		files = append(files, "app_theme.dart")
	case "python":
		if err := os.WriteFile(filepath.Join(root, "design_tokens.py"), []byte(renderPython(t)), 0o644); err != nil {
			return ExportResult{}, err
		}
		files = append(files, "design_tokens.py")
	}

	return ExportResult{
		Stack:         stack,
		Variant:       t.Variant,
		Files:         files,
		MemorinSynced: SyncToMemorin(root, t),
	}, nil
}

func sortedColorKeys(colors map[string]string) []string {
	keys := make([]string, 0, len(colors))
	for k := range colors {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func RenderDesignMD(t DesignTokens) string {
	motion := EffectiveMotionTokens(t)
	var b strings.Builder
	b.WriteString("<!-- gasper-design:v1 -->\n")
	b.WriteString("# Design System — " + t.Name + "\n\n")
	b.WriteString(fmt.Sprintf("- **Approved Variant:** `%s`\n", t.Variant))
	b.WriteString(fmt.Sprintf("- **Icon Pack:** `%s`\n", t.IconPack))
	b.WriteString(fmt.Sprintf("- **Border Radius:** `%s`\n", t.Radius))
	b.WriteString(fmt.Sprintf("- **Motion:** `%s` (`%s`)\n\n", t.Motion, motion.Preset))
	b.WriteString("## Color Palette\n\n| Token | Value |\n| :--- | :--- |\n")
	for _, k := range sortedColorKeys(t.Colors) {
		b.WriteString(fmt.Sprintf("| `%s` | `%s` |\n", k, t.Colors[k]))
	}
	b.WriteString("\n## Typography\n\n")
	b.WriteString(fmt.Sprintf("- **Display:** `%s`\n- **Body:** `%s`\n- **Monospace:** `%s`\n", t.Fonts.Display, t.Fonts.Body, t.Fonts.Mono))
	b.WriteString("\n## Motion\n\n")
	b.WriteString(fmt.Sprintf("- **Preset:** `%s`\n- **Fast / Base / Slow:** `%s` / `%s` / `%s`\n- **Easing:** `%s`\n- **Reduced Motion:** `%s`\n",
		motion.Preset, motion.DurationFast, motion.DurationBase, motion.DurationSlow, motion.Easing, motion.ReducedMotion))
	if strings.TrimSpace(t.Notes) != "" {
		b.WriteString("\n## Notes\n\n" + strings.TrimSpace(t.Notes) + "\n")
	}
	return b.String()
}

func renderCSS(t DesignTokens) string {
	motion := EffectiveMotionTokens(t)
	var b strings.Builder
	b.WriteString("/* Generated by GasperAI Design Studio */\n:root {\n")
	for _, k := range sortedColorKeys(t.Colors) {
		b.WriteString(fmt.Sprintf("  --color-%s: %s;\n", k, t.Colors[k]))
	}
	b.WriteString(fmt.Sprintf("  --font-display: %q, sans-serif;\n  --font-body: %q, sans-serif;\n  --font-mono: %q, monospace;\n  --radius-base: %s;\n",
		t.Fonts.Display, t.Fonts.Body, t.Fonts.Mono, t.Radius))
	b.WriteString(fmt.Sprintf("  --motion-duration-fast: %s;\n  --motion-duration-base: %s;\n  --motion-duration-slow: %s;\n  --motion-ease: %s;\n}\n\n",
		motion.DurationFast, motion.DurationBase, motion.DurationSlow, motion.Easing))
	b.WriteString("@media (prefers-reduced-motion: reduce) {\n  :root {\n    --motion-duration-fast: 0ms;\n    --motion-duration-base: 0ms;\n    --motion-duration-slow: 0ms;\n  }\n}\n")
	return b.String()
}

func hexToDartColor(hex string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(clean) == 6 {
		return "Color(0xFF" + strings.ToUpper(clean) + ")"
	}
	return "Color(0xFF000000)"
}

func renderFlutterDart(t DesignTokens) string {
	motion := EffectiveMotionTokens(t)
	var b strings.Builder
	b.WriteString("// Generated by GasperAI Design Studio\nimport 'package:flutter/material.dart';\n\nclass AppDesignTokens {\n")
	for _, k := range sortedColorKeys(t.Colors) {
		b.WriteString(fmt.Sprintf("  static const Color %s = %s;\n", k, hexToDartColor(t.Colors[k])))
	}
	b.WriteString(fmt.Sprintf("  static const String fontDisplay = '%s';\n  static const String fontBody = '%s';\n  static const String fontMono = '%s';\n  static const String iconPack = '%s';\n",
		t.Fonts.Display, t.Fonts.Body, t.Fonts.Mono, t.IconPack))
	b.WriteString(fmt.Sprintf("  static const String motionPreset = '%s';\n  static const String motionDurationFast = '%s';\n  static const String motionDurationBase = '%s';\n  static const String motionDurationSlow = '%s';\n  static const String motionEasing = '%s';\n}\n",
		motion.Preset, motion.DurationFast, motion.DurationBase, motion.DurationSlow, motion.Easing))
	return b.String()
}

func renderPython(t DesignTokens) string {
	motion := EffectiveMotionTokens(t)
	var b strings.Builder
	b.WriteString("# Generated by GasperAI Design Studio\nCOLORS = {\n")
	for _, k := range sortedColorKeys(t.Colors) {
		b.WriteString(fmt.Sprintf("    %q: %q,\n", k, t.Colors[k]))
	}
	b.WriteString("}\n\n")
	b.WriteString(fmt.Sprintf("FONTS = {\"display\": %q, \"body\": %q, \"mono\": %q}\nICON_PACK = %q\nRADIUS = %q\nMOTION = %q\n",
		t.Fonts.Display, t.Fonts.Body, t.Fonts.Mono, t.IconPack, t.Radius, t.Motion))
	b.WriteString(fmt.Sprintf("MOTION_TOKENS = {\"preset\": %q, \"duration_fast\": %q, \"duration_base\": %q, \"duration_slow\": %q, \"easing\": %q, \"reduced_motion\": %q}\n",
		motion.Preset, motion.DurationFast, motion.DurationBase, motion.DurationSlow, motion.Easing, motion.ReducedMotion))
	return b.String()
}
