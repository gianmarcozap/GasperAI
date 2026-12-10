package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCLIProfileListAndUse(t *testing.T) {
	root := t.TempDir()
	t.Setenv(stateDirEnv, t.TempDir())

	cfgJSON := `{
  "default_profile": "antigravity",
  "profiles": {
    "custom-agy": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-neon-high"},
        "worker": {"model": "gemini-4-hydrogen-high"}
      }
    },
    "antigravity-no-argon": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-neon-high"},
        "worker": {"model": "gemini-4-hydrogen-high"}
      }
    },
    "antigravity": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-argon-high"},
        "worker": {"model": "gemini-4-hydrogen-high"}
      }
    },
    "broken-profile": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-neon-high"}
      }
    }
  }
}`
	write(t, root, "gasperai.json", cfgJSON)

	out := invoke(t, root, 0, "profile", "list")
	var listResp struct {
		DefaultProfile string           `json:"default_profile"`
		Profiles       []profileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(out, &listResp); err != nil {
		t.Fatalf("unmarshal profile list: %v\n%s", err, out)
	}
	if listResp.DefaultProfile != "antigravity" {
		t.Fatalf("default_profile = %q, want antigravity", listResp.DefaultProfile)
	}
	if len(listResp.Profiles) != 3 {
		t.Fatalf("profiles len = %d, want 3 valid sorted profiles: %+v", len(listResp.Profiles), listResp.Profiles)
	}
	wantOrder := []string{"antigravity", "antigravity-no-argon", "custom-agy"}
	for i, wantName := range wantOrder {
		got := listResp.Profiles[i]
		if got.Name != wantName {
			t.Fatalf("profiles[%d].name = %q, want %q", i, got.Name, wantName)
		}
		if got.Default != (wantName == "antigravity") {
			t.Fatalf("profiles[%d].default = %v, want %v", i, got.Default, wantName == "antigravity")
		}
		if got.Host != hostAntigravity || got.Roles["worker"].Model != "gemini-4-hydrogen-high" {
			t.Fatalf("unexpected profile entry %+v", got)
		}
	}

	// Switch default_profile via `profile use`.
	useOut := invoke(t, root, 0, "profile", "use", "antigravity-no-argon")
	var useResp struct {
		DefaultProfile string          `json:"default_profile"`
		Host           string          `json:"host"`
		Roles          map[string]role `json:"roles"`
	}
	if err := json.Unmarshal(useOut, &useResp); err != nil {
		t.Fatalf("unmarshal profile use: %v\n%s", err, useOut)
	}
	if useResp.DefaultProfile != "antigravity-no-argon" || useResp.Host != hostAntigravity {
		t.Fatalf("unexpected profile use response: %+v", useResp)
	}
	if useResp.Roles["orchestrator"].Model != "gemini-4-neon-high" {
		t.Fatalf("unexpected orchestrator model after switch: %+v", useResp.Roles)
	}

	// Verify gasperai.json persisted default_profile and preserved all profiles.
	var persisted configuration
	if err := readJSON(filepath.Join(root, "gasperai.json"), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.DefaultProfile != "antigravity-no-argon" || len(persisted.Profiles) != 4 {
		t.Fatalf("persisted config mismatch: default=%q profiles=%d", persisted.DefaultProfile, len(persisted.Profiles))
	}

	// Reject "-", invalid/missing profiles, and bad subcommand arguments without mutating config.
	for _, badArgs := range [][]string{
		{"profile"},
		{"profile", "unknown"},
		{"profile", "list", "extra"},
		{"profile", "use"},
		{"profile", "use", "-"},
		{"profile", "use", "   "},
		{"profile", "use", "nonexistent"},
		{"profile", "use", "broken-profile"},
		{"profile", "use", "antigravity", "extra"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(root, badArgs, &stdout, &stderr); code != 1 {
			t.Fatalf("%v: exit = %d, want 1; stdout=%q stderr=%q", badArgs, code, stdout.String(), stderr.String())
		}
	}

	if err := readJSON(filepath.Join(root, "gasperai.json"), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.DefaultProfile != "antigravity-no-argon" {
		t.Fatalf("default_profile mutated after rejected calls: %q", persisted.DefaultProfile)
	}
}

func TestCLITasksCommand(t *testing.T) {
	root := fixture(t)

	// Empty workspace returns empty JSON slice (not null).
	emptyOut := invoke(t, root, 0, "tasks")
	if !bytes.Contains(emptyOut, []byte(`"tasks": []`)) {
		t.Fatalf("expected non-null empty tasks array, got:\n%s", emptyOut)
	}

	invoke(t, root, 0, "start", "older-task", "-", "Older objective", "Older next")
	oldTime := time.Now().Add(-2 * time.Hour)
	oldTaskFile := filepath.Join(fixtureTaskDir(t, root, "older-task"), "task.json")
	if err := os.Chtimes(oldTaskFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	invoke(t, root, 0, "start", "newer-task", "-", "Newer objective", "Newer next")

	out := invoke(t, root, 0, "tasks")
	var resp struct {
		Workspace string                 `json:"workspace"`
		Tasks     []workspaceTaskSummary `json:"tasks"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("unmarshal tasks: %v\n%s", err, out)
	}
	wantWorkspace, err := canonicalLocation(root)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Workspace != wantWorkspace {
		t.Fatalf("workspace = %q, want %q", resp.Workspace, wantWorkspace)
	}
	if len(resp.Tasks) != 2 || resp.Tasks[0].ID != "newer-task" || resp.Tasks[1].ID != "older-task" {
		t.Fatalf("unexpected task ordering: %+v", resp.Tasks)
	}
	if resp.Tasks[0].Objective != "Newer objective" || resp.Tasks[0].NextStep != "Newer next" || resp.Tasks[0].ProfileName != "balanced" {
		t.Fatalf("unexpected task fields: %+v", resp.Tasks[0])
	}

	// Extra arguments fail with exit code 2.
	var stdout, stderr bytes.Buffer
	if code := run(root, []string{"tasks", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("tasks extra: exit = %d, want 2; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "Usage: gasperai tasks") {
		t.Fatalf("unexpected stderr for tasks extra: %q", stderr.String())
	}

	// Reject GASPERAI_STATE_DIR inside workspace.
	t.Setenv(stateDirEnv, filepath.Join(root, "inside-state"))
	invoke(t, root, 1, "tasks")
}

func TestCLISyncCommand(t *testing.T) {
	t.Run("fresh workspace creates AGENTS.md and skill and re-sync is idempotent", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(stateDirEnv, t.TempDir())
		write(t, root, "gasperai.json", antigravitySetupConfig)

		out := invoke(t, root, 0, "sync")
		var res syncResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("unmarshal syncResult: %v\n%s", err, out)
		}
		if res.Host != hostAntigravity || res.DefaultProfile != "antigravity" {
			t.Fatalf("unexpected sync metadata: %+v", res)
		}
		wantFiles := []string{"AGENTS.md", ".agents/skills/gasperai-profile/SKILL.md"}
		if !slices.Equal(res.Updated, wantFiles) || len(res.Unchanged) != 0 {
			t.Fatalf("fresh sync result = %+v, want updated=%v unchanged=[]", res, wantFiles)
		}

		agentsRaw, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil {
			t.Fatal(err)
		}
		if string(agentsRaw) != antigravitySetupBlock {
			t.Fatalf("AGENTS.md mismatch:\ngot:\n%s\nwant:\n%s", agentsRaw, antigravitySetupBlock)
		}

		skillPath := filepath.Join(root, ".agents", "skills", "gasperai-profile", "SKILL.md")
		skillRaw, err := os.ReadFile(skillPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(skillRaw), "---\nname: gasperai-profile\n") || !strings.Contains(string(skillRaw), gasperaiProfileSkillMarker) {
			t.Fatalf("unexpected skill content:\n%s", skillRaw)
		}

		// Idempotent re-sync reports unchanged and preserves exact bytes.
		secondOut := invoke(t, root, 0, "sync")
		var secondRes syncResult
		if err := json.Unmarshal(secondOut, &secondRes); err != nil {
			t.Fatalf("unmarshal second syncResult: %v", err)
		}
		if len(secondRes.Updated) != 0 || !slices.Equal(secondRes.Unchanged, wantFiles) {
			t.Fatalf("idempotent sync result = %+v, want updated=[] unchanged=%v", secondRes, wantFiles)
		}
	})

	t.Run("updates outdated marked AGENTS.md block while preserving surrounding user text", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(stateDirEnv, t.TempDir())
		write(t, root, "gasperai.json", antigravitySetupConfig)

		prefix := "# Repository Rules\n\nCustom user header.\n\n"
		suffix := "\n# Local Notes\n\nKeep this section intact.\n"
		outdated := prefix + "<!-- gasperai:antigravity -->\n## GasperAI\nOutdated instructions.\n<!-- /gasperai:antigravity -->\n" + suffix
		write(t, root, "AGENTS.md", outdated)

		out := invoke(t, root, 0, "sync")
		var res syncResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(res.Updated, "AGENTS.md") {
			t.Fatalf("expected AGENTS.md in updated: %+v", res)
		}

		gotBytes, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil {
			t.Fatal(err)
		}
		want := prefix + antigravitySetupBlock + suffix
		if string(gotBytes) != want {
			t.Fatalf("updated AGENTS.md mismatch:\ngot:\n%q\nwant:\n%q", string(gotBytes), want)
		}
	})

	t.Run("appends marked block to existing unmarked AGENTS.md", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(stateDirEnv, t.TempDir())
		write(t, root, "gasperai.json", codexSetupConfig)
		write(t, root, "AGENTS.md", "# User Guidelines\n")

		out := invoke(t, root, 0, "sync")
		var res syncResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		if res.Host != hostCodex || !slices.Contains(res.Updated, "AGENTS.md") {
			t.Fatalf("unexpected codex sync result: %+v", res)
		}
		gotBytes, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		if err != nil {
			t.Fatal(err)
		}
		want := "# User Guidelines\n\n\n" + codexSetupBlock
		if string(gotBytes) != want {
			t.Fatalf("appended AGENTS.md mismatch:\ngot:\n%q\nwant:\n%q", string(gotBytes), want)
		}
	})

	t.Run("refuses Gentle AI markers, malformed or duplicate markers, unmarked custom skill, and forbidden Codex override", func(t *testing.T) {
		cases := []struct {
			name    string
			cfg     string
			setupFn func(t *testing.T, root string)
			checkFn func(t *testing.T, root string)
		}{
			{
				name: "gentle-ai marker in AGENTS.md",
				cfg:  antigravitySetupConfig,
				setupFn: func(t *testing.T, root string) {
					write(t, root, "AGENTS.md", "<!-- gentle-ai:custom -->\nUser rules\n")
				},
				checkFn: func(t *testing.T, root string) {
					got, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
					if err != nil || string(got) != "<!-- gentle-ai:custom -->\nUser rules\n" {
						t.Fatalf("AGENTS.md was modified: %q (%v)", string(got), err)
					}
					if _, err := os.Stat(filepath.Join(root, ".agents", "skills", "gasperai-profile", "SKILL.md")); !os.IsNotExist(err) {
						t.Fatalf("skill file should not be created on failure: %v", err)
					}
				},
			},
			{
				name: "malformed GasperAI marker without closing tag",
				cfg:  antigravitySetupConfig,
				setupFn: func(t *testing.T, root string) {
					write(t, root, "AGENTS.md", "<!-- gasperai:antigravity -->\nBroken block\n")
				},
				checkFn: func(t *testing.T, root string) {
					got, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
					if err != nil || string(got) != "<!-- gasperai:antigravity -->\nBroken block\n" {
						t.Fatalf("AGENTS.md was modified: %q (%v)", string(got), err)
					}
				},
			},
			{
				name: "duplicate GasperAI open markers",
				cfg:  antigravitySetupConfig,
				setupFn: func(t *testing.T, root string) {
					write(t, root, "AGENTS.md", "<!-- gasperai:antigravity -->\n<!-- gasperai:antigravity -->\n<!-- /gasperai:antigravity -->\n")
				},
			},
			{
				name: "unmarked custom SKILL.md",
				cfg:  antigravitySetupConfig,
				setupFn: func(t *testing.T, root string) {
					skillDir := filepath.Join(root, ".agents", "skills", "gasperai-profile")
					if err := os.MkdirAll(skillDir, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# Custom User Skill\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				},
				checkFn: func(t *testing.T, root string) {
					got, err := os.ReadFile(filepath.Join(root, ".agents", "skills", "gasperai-profile", "SKILL.md"))
					if err != nil || string(got) != "# Custom User Skill\n" {
						t.Fatalf("custom SKILL.md was overwritten: %q (%v)", string(got), err)
					}
					if _, err := os.Stat(filepath.Join(root, "AGENTS.md")); !os.IsNotExist(err) {
						t.Fatalf("AGENTS.md should not be created when skill validation fails: %v", err)
					}
				},
			},
			{
				name: "forbidden Codex override file",
				cfg:  codexSetupConfig,
				setupFn: func(t *testing.T, root string) {
					write(t, root, "AGENTS.override.md", "# Override\n")
				},
				checkFn: func(t *testing.T, root string) {
					if _, err := os.Stat(filepath.Join(root, "AGENTS.md")); !os.IsNotExist(err) {
						t.Fatalf("AGENTS.md should not be created when forbidden override exists: %v", err)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				t.Setenv(stateDirEnv, t.TempDir())
				write(t, root, "gasperai.json", tc.cfg)
				tc.setupFn(t, root)
				invoke(t, root, 1, "sync")
				if tc.checkFn != nil {
					tc.checkFn(t, root)
				}
			})
		}
	})

	t.Run("rejects extra arguments with exit code 2", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(stateDirEnv, t.TempDir())
		var stdout, stderr bytes.Buffer
		if code := run(root, []string{"sync", "extra"}, &stdout, &stderr); code != 2 {
			t.Fatalf("sync extra: exit = %d, want 2; stderr=%q", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "Usage: gasperai sync") {
			t.Fatalf("unexpected stderr for sync extra: %q", stderr.String())
		}
	})
}

func TestSyncGuidanceCoversDailyOrchestratorFlowsAcrossAllHosts(t *testing.T) {
	hosts := []struct {
		name         string
		cfg          string
		guidanceFile string
		skillFile    string
		marker       string
		hostFlag     string
	}{
		{
			name:         hostAntigravity,
			cfg:          antigravitySetupConfig,
			guidanceFile: "AGENTS.md",
			skillFile:    ".agents/skills/gasperai-profile/SKILL.md",
			marker:       "<!-- gasperai:antigravity -->",
			hostFlag:     "--use-antigravity",
		},
		{
			name:         hostCodex,
			cfg:          codexSetupConfig,
			guidanceFile: "AGENTS.md",
			skillFile:    ".agents/skills/gasperai-profile/SKILL.md",
			marker:       "<!-- gasperai:codex -->",
			hostFlag:     "--use-codex",
		},
		{
			name:         hostClaude,
			cfg:          claudeSetupConfig,
			guidanceFile: "CLAUDE.md",
			skillFile:    ".claude/skills/gasperai-profile/SKILL.md",
			marker:       "<!-- gasperai:claude -->",
			hostFlag:     "--use-claude",
		},
	}

	for _, h := range hosts {
		t.Run(h.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv(stateDirEnv, t.TempDir())
			write(t, root, "gasperai.json", h.cfg)

			out := invoke(t, root, 0, "sync")
			var res syncResult
			if err := json.Unmarshal(out, &res); err != nil {
				t.Fatalf("unmarshal syncResult: %v\n%s", err, out)
			}
			if res.Host != h.name || !slices.Contains(res.Updated, h.guidanceFile) || !slices.Contains(res.Updated, h.skillFile) {
				t.Fatalf("unexpected sync result for %s: %+v", h.name, res)
			}

			raw, err := os.ReadFile(filepath.Join(root, h.guidanceFile))
			if err != nil {
				t.Fatal(err)
			}
			text := string(raw)

			// 1. Subordinate inner-loop guardrails preserved.
			for _, want := range []string{
				h.marker,
				"Subordinate Worker or Role invocation (Inner Loop)",
				"Assignment JSON:",
				"Do NOT invoke `gasperai`",
				"do not commit",
				"Workspace Harness Precedence",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("%s guidance missing inner-loop/precedence rule %q", h.name, want)
				}
			}

			// 2. Small, well-understood fix: inline on clean checkout, start -> prepare -> route -> verify -> standard review.
			ordered := []string{
				"gasperai start <id>",
				"gasperai prepare <id>",
				"gasperai route <id> --kind docs|change|bug",
				"apply and commit the fix",
				"gasperai verify <id> --locked",
				"gasperai review <id> freeze standard",
				"gasperai review <id> run <candidate>",
			}
			prevIdx := -1
			for _, want := range ordered {
				idx := strings.Index(text, want)
				if idx < 0 {
					t.Errorf("%s guidance missing small-fix rule %q", h.name, want)
					continue
				}
				if idx < prevIdx {
					t.Errorf("%s small-fix step %q appears out of order", h.name, want)
				}
				prevIdx = idx
			}

			// 3. Open design decision: Memorin search first, specific opt-in lens, live roles only when necessary & authorized.
			for _, want := range []string{
				"Open decisions & design questions:",
				"gasperai memorin search <query>",
				"gasperai lens <id> analyst|architect|planner|qa",
				"only when live execution adds necessary work and is authorized",
				h.hostFlag,
			} {
				if !strings.Contains(text, want) {
					t.Errorf("%s guidance missing open-decision rule %q", h.name, want)
				}
			}

			// 4. High-risk delivery: stabilize & pass declared checks before freeze high, use resume, reuse evidence, run only pending judges.
			for _, want := range []string{
				"High-risk delivery (`review:high`) & evidence reuse:",
				"Stabilize and commit the candidate and pass all declared checks",
				"gasperai resume <id>",
				"reuse valid current evidence",
				"gasperai review <id> freeze high",
				"executes only pending judges",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("%s guidance missing high-risk delivery rule %q", h.name, want)
				}
			}
		})
	}

	readmeBytes, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read repository README.md: %v", err)
	}
	readme := string(readmeBytes)
	for _, want := range []string{
		"Daily Orchestrator Workflows",
		"apply and commit the fix",
		"Path A — Small, well-understood fix",
		"commit it, then run local checks",
		"gasperai review fix-typo freeze standard",
		"gasperai review fix-typo run $cand --live",
		"Path B — Open design/architecture decision",
		"gasperai memorin search",
		"gasperai lens add-feature architect",
		"Path C — High-risk delivery",
		"gasperai resume add-feature",
		"gasperai review add-feature freeze high",
		"executes only pending judges",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md missing daily orchestrator guidance %q", want)
		}
	}
}

func TestGlobalProfileCatalogAndCrossWorkspaceResolution(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(stateDirEnv, stateDir)

	repoA := t.TempDir()
	repoB := t.TempDir()

	write(t, repoA, "gasperai.json", `{
  "default_profile": "codex-deep",
  "profiles": {
    "codex-deep": {
      "host": "codex",
      "roles": {
        "orchestrator": {"model": "gpt-6.2-sol", "effort": "medium"},
        "worker": {"model": "gpt-6.2-sol", "effort": "high"}
      }
    },
    "codex-light": {
      "host": "codex",
      "roles": {
        "orchestrator": {"model": "gpt-6.2-sol", "effort": "low"},
        "worker": {"model": "gpt-6.2-sol", "effort": "medium"}
      }
    }
  }
}`)
	write(t, repoB, "gasperai.json", `{
  "default_profile": "codex-deep",
  "profiles": {
    "codex-deep": {
      "host": "codex",
      "roles": {
        "orchestrator": {"model": "gpt-6.2-sol", "effort": "medium"},
        "worker": {"model": "gpt-6.2-sol", "effort": "high"}
      }
    }
  }
}`)

	// 1. Save codex-light from repoA to the shared global catalog.
	saveOut := invoke(t, repoA, 0, "profile", "save", "codex-light")
	if !strings.Contains(string(saveOut), `"saved": "codex-light"`) {
		t.Fatalf("unexpected profile save output: %s", saveOut)
	}

	// 2. RepoB sees codex-light from global catalog without copying it into repoB's gasperai.json.
	listOut := invoke(t, repoB, 0, "profile", "list")
	var listResp struct {
		DefaultProfile string           `json:"default_profile"`
		CatalogPath    string           `json:"catalog_path"`
		Profiles       []profileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(listOut, &listResp); err != nil {
		t.Fatalf("unmarshal repoB profile list: %v\n%s", err, listOut)
	}
	if listResp.CatalogPath == "" || len(listResp.Profiles) != 2 {
		t.Fatalf("expected 2 merged profiles in repoB, got %+v", listResp)
	}
	byName := map[string]profileSummary{}
	for _, p := range listResp.Profiles {
		byName[p.Name] = p
	}
	if byName["codex-light"].Source != "global" || byName["codex-deep"].Source != "workspace" {
		t.Fatalf("unexpected sources in repoB: %+v", byName)
	}

	// 3. RepoB can activate codex-light via profile use, start a task, and switch-profile using the global profile.
	invoke(t, repoB, 0, "profile", "use", "codex-light")
	invoke(t, repoB, 0, "start", "cross-repo", "-", "Use global profile", "Verify resolution")
	invoke(t, repoB, 0, "switch-profile", "cross-repo", "codex-deep")
	invoke(t, repoB, 0, "switch-profile", "cross-repo", "codex-light")

	// 4. Import GasperHub array-format profiles JSON without overwriting existing unless --force.
	hubFile := filepath.Join(t.TempDir(), "hub-profiles.json")
	hubJSON := `{
  "profiles": [
    {
      "name": "codex-light",
      "host": "codex",
      "default": true,
      "roles": [
        {"role": "orchestrator", "model": "gpt-overwritten", "effort": "low"},
        {"role": "worker", "model": "gpt-overwritten", "effort": "medium"}
      ]
    },
    {
      "name": "antigravity-no-argon",
      "host": "antigravity",
      "default": false,
      "roles": [
        {"role": "orchestrator", "model": "gemini-4-neon-high"},
        {"role": "worker", "model": "gemini-4-hydrogen-high"}
      ]
    }
  ]
}`
	if err := os.WriteFile(hubFile, []byte(hubJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	impOut := invoke(t, repoB, 0, "profile", "import", hubFile)
	var impResp profileImportResult
	if err := json.Unmarshal(impOut, &impResp); err != nil {
		t.Fatalf("unmarshal import: %v\n%s", err, impOut)
	}
	if !slices.Equal(impResp.Imported, []string{"antigravity-no-argon"}) || !slices.Equal(impResp.Skipped, []string{"codex-light"}) {
		t.Fatalf("unexpected import result: %+v", impResp)
	}

	// 5. Switch global default and delete a global profile.
	useGlobal := invoke(t, repoB, 0, "profile", "use", "antigravity-no-argon", "--global")
	if !strings.Contains(string(useGlobal), `"scope": "global"`) {
		t.Fatalf("unexpected global use output: %s", useGlobal)
	}
	delOut := invoke(t, repoB, 0, "profile", "delete", "antigravity-no-argon")
	if !strings.Contains(string(delOut), `"deleted": "antigravity-no-argon"`) {
		t.Fatalf("unexpected delete output: %s", delOut)
	}
}

func TestHostAutoDetectionAndPerHostProfileDistribution(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(stateDirEnv, stateDir)
	// Clear ambient host env vars so the test controls host detection deterministically.
	for _, env := range []string{
		"GASPERAI_HOST", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_AGENTAPI_EXE",
		"GEMINI_CLI", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SHELL",
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID",
	} {
		t.Setenv(env, "")
	}

	root := t.TempDir()
	write(t, root, "gasperai.json", `{
  "default_profile": "codex-deep",
  "profiles": {
    "codex-deep": {
      "host": "codex",
      "roles": {
        "orchestrator": {"model": "gpt-6.2-sol", "effort": "medium"},
        "researcher": {"model": "gpt-6.1-terra", "effort": "medium"},
        "worker": {"model": "gpt-6.2-sol", "effort": "high"},
        "reviewer": {"model": "gpt-6.1-terra", "effort": "medium"}
      }
    },
    "codex-light": {
      "host": "codex",
      "roles": {
        "orchestrator": {"model": "gpt-6.2-sol", "effort": "low"},
        "worker": {"model": "gpt-6.2-sol", "effort": "medium"}
      }
    },
    "antigravity": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-argon-high"},
        "worker": {"model": "gemini-4-hydrogen-high"}
      }
    },
    "antigravity-no-argon": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-neon-high"},
        "researcher": {"model": "gemini-3.8-flash-high"},
        "worker": {"model": "gemini-4-hydrogen-high"},
        "reviewer": {"model": "gemini-4-neon-medium"},
        "judge_a": {"model": "gemini-4-neon-high"},
        "judge_b": {"model": "gemini-4-hydrogen-high"}
      }
    }
  }
}`)

	// 1. Inside Antigravity CLI, profile list detects antigravity and filters out codex profiles.
	t.Setenv("ANTIGRAVITY_AGENT", "1")
	listAgy := invoke(t, root, 0, "profile", "list")
	var agyResp struct {
		DetectedHost   string           `json:"detected_host"`
		ActiveHost     string           `json:"active_host"`
		DefaultProfile string           `json:"default_profile"`
		Profiles       []profileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(listAgy, &agyResp); err != nil {
		t.Fatalf("unmarshal agy list: %v\n%s", err, listAgy)
	}
	if agyResp.DetectedHost != hostAntigravity || agyResp.ActiveHost != hostAntigravity {
		t.Fatalf("expected detected/active antigravity, got %+v", agyResp)
	}
	if len(agyResp.Profiles) != 2 {
		t.Fatalf("expected only 2 antigravity profiles, got %+v", agyResp.Profiles)
	}
	for _, p := range agyResp.Profiles {
		if p.Host != hostAntigravity {
			t.Fatalf("unexpected non-antigravity profile %+v", p)
		}
	}

	// 2. Select antigravity-no-argon and verify start "-" distributes all 6 Antigravity roles.
	invoke(t, root, 0, "profile", "use", "antigravity-no-argon")
	invoke(t, root, 0, "start", "agy-roles", "-", "Verify Antigravity role distribution", "Inspect task")
	resumed := invoke(t, root, 0, "resume", "agy-roles")
	var resumeResp struct {
		Task taskRecord `json:"task"`
	}
	if err := json.Unmarshal(resumed, &resumeResp); err != nil {
		t.Fatalf("unmarshal resume: %v\n%s", err, resumed)
	}
	if resumeResp.Task.ProfileName != "antigravity-no-argon" || resumeResp.Task.Profile.Host != hostAntigravity {
		t.Fatalf("expected antigravity-no-argon task, got %+v", resumeResp.Task)
	}
	wantRoles := map[string]string{
		"orchestrator": "gemini-4-neon-high",
		"researcher":   "gemini-3.8-flash-high",
		"worker":       "gemini-4-hydrogen-high",
		"reviewer":     "gemini-4-neon-medium",
		"judge_a":      "gemini-4-neon-high",
		"judge_b":      "gemini-4-hydrogen-high",
	}
	for roleName, wantModel := range wantRoles {
		if got := resumeResp.Task.Profile.Roles[roleName].Model; got != wantModel {
			t.Fatalf("role %s model = %q, want %q", roleName, got, wantModel)
		}
	}

	// 3. Switching to Codex CLI detects codex independently without losing Antigravity selection.
	t.Setenv("ANTIGRAVITY_AGENT", "")
	t.Setenv("CODEX_THREAD_ID", "thread-123")
	invoke(t, root, 0, "profile", "use", "codex-light")
	listCodex := invoke(t, root, 0, "profile", "list")
	var codexResp struct {
		DetectedHost          string            `json:"detected_host"`
		DefaultProfile        string            `json:"default_profile"`
		DefaultProfilesByHost map[string]string `json:"default_profiles_by_host"`
		Profiles              []profileSummary  `json:"profiles"`
	}
	if err := json.Unmarshal(listCodex, &codexResp); err != nil {
		t.Fatalf("unmarshal codex list: %v\n%s", err, listCodex)
	}
	if codexResp.DetectedHost != hostCodex || codexResp.DefaultProfile != "codex-light" {
		t.Fatalf("expected codex-light in Codex, got %+v", codexResp)
	}
	if codexResp.DefaultProfilesByHost[hostAntigravity] != "antigravity-no-argon" || codexResp.DefaultProfilesByHost[hostCodex] != "codex-light" {
		t.Fatalf("expected independent per-host defaults, got %+v", codexResp.DefaultProfilesByHost)
	}

	// 4. --all lists profiles across all hosts.
	listAll := invoke(t, root, 0, "profile", "list", "--all")
	var allResp struct {
		Profiles []profileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(listAll, &allResp); err != nil {
		t.Fatalf("unmarshal --all: %v\n%s", err, listAll)
	}
	if len(allResp.Profiles) != 4 {
		t.Fatalf("expected 4 profiles with --all, got %d", len(allResp.Profiles))
	}
}

func TestOrchestratorPolicyDelegateOnlyAndSync(t *testing.T) {
	t.Setenv(stateDirEnv, t.TempDir())
	for _, env := range []string{
		"GASPERAI_HOST", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_AGENTAPI_EXE",
		"GEMINI_CLI", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SHELL",
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID",
	} {
		t.Setenv(env, "")
	}
	t.Setenv("ANTIGRAVITY_AGENT", "1")

	root := t.TempDir()
	write(t, root, "gasperai.json", antigravitySetupConfig)

	polOut := invoke(t, root, 0, "profile", "policy", "antigravity-no-argon", "delegate_only")
	if !strings.Contains(string(polOut), `"orchestrator_policy": "delegate_only"`) {
		t.Fatalf("unexpected policy output: %s", polOut)
	}
	invoke(t, root, 0, "profile", "use", "antigravity-no-argon")
	invoke(t, root, 0, "sync")

	agentsRaw, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentsRaw), "Orchestrator Policy (`delegate_only`)") ||
		!strings.Contains(string(agentsRaw), "MUST NOT edit source or test files directly") ||
		!strings.Contains(string(agentsRaw), "gasperai worker <id> --use-antigravity") {
		t.Fatalf("expected delegate_only rule in AGENTS.md, got:\n%s", agentsRaw)
	}

	// Switching back to balanced removes the delegate_only directive cleanly on next sync.
	invoke(t, root, 0, "profile", "policy", "antigravity-no-argon", "balanced")
	invoke(t, root, 0, "sync")
	agentsRaw2, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agentsRaw2), "delegate_only") {
		t.Fatalf("expected delegate_only removed after switching back to balanced:\n%s", agentsRaw2)
	}
}

func TestOrchestratorPolicyDefaultsAndValidation(t *testing.T) {
	t.Setenv(stateDirEnv, t.TempDir())
	for _, env := range []string{
		"GASPERAI_HOST", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_AGENTAPI_EXE",
		"GEMINI_CLI", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SHELL",
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID",
	} {
		t.Setenv(env, "")
	}
	t.Setenv("ANTIGRAVITY_AGENT", "1")

	validRoles := map[string]role{
		"orchestrator": {Model: "gemini-4-neon-high"},
		"worker":       {Model: "gemini-4-hydrogen-high"},
	}

	// 1. Omitted or empty orchestrator_policy defaults to balanced in normalizeOrchestratorPolicy and passes validateProfile.
	for _, rawPolicy := range []string{"", "   ", orchestratorPolicyBalanced, " BALANCED "} {
		got, err := normalizeOrchestratorPolicy(rawPolicy)
		if err != nil {
			t.Fatalf("normalizeOrchestratorPolicy(%q) unexpected error: %v", rawPolicy, err)
		}
		if got != orchestratorPolicyBalanced {
			t.Fatalf("normalizeOrchestratorPolicy(%q) = %q, want %q", rawPolicy, got, orchestratorPolicyBalanced)
		}

		p := profile{
			Host:               hostAntigravity,
			OrchestratorPolicy: rawPolicy,
			Roles:              validRoles,
		}
		if err := validateProfile("default-policy", p); err != nil {
			t.Fatalf("validateProfile with policy %q unexpected error: %v", rawPolicy, err)
		}
	}

	// 2. profile list reports orchestrator_policy = balanced when omitted or empty in gasperai.json.
	root := t.TempDir()
	cfgJSON := `{
  "default_profile": "omitted-policy",
  "profiles": {
    "omitted-policy": {
      "host": "antigravity",
      "roles": {
        "orchestrator": {"model": "gemini-4-neon-high"},
        "worker": {"model": "gemini-4-hydrogen-high"}
      }
    },
    "empty-policy": {
      "host": "antigravity",
      "orchestrator_policy": "",
      "roles": {
        "orchestrator": {"model": "gemini-4-neon-high"},
        "worker": {"model": "gemini-4-hydrogen-high"}
      }
    }
  }
}`
	write(t, root, "gasperai.json", cfgJSON)

	listOut := invoke(t, root, 0, "profile", "list")
	var listResp struct {
		Profiles []profileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(listOut, &listResp); err != nil {
		t.Fatalf("unmarshal profile list: %v\n%s", err, listOut)
	}
	if len(listResp.Profiles) != 2 {
		t.Fatalf("profiles len = %d, want 2: %+v", len(listResp.Profiles), listResp.Profiles)
	}
	for _, p := range listResp.Profiles {
		if p.OrchestratorPolicy != orchestratorPolicyBalanced {
			t.Fatalf("profile %q orchestrator_policy = %q, want %q", p.Name, p.OrchestratorPolicy, orchestratorPolicyBalanced)
		}
	}

	// 3. Invalid orchestrator_policy returns an error across normalizeOrchestratorPolicy, validateProfile,
	// updateProfileOrchestratorPolicy, and CLI `profile policy` without mutating gasperai.json.
	cfgPath := filepath.Join(root, "gasperai.json")
	beforeCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read gasperai.json before invalid policy checks: %v", err)
	}

	for _, badPolicy := range []string{"autonomous", "strict", "invalid_policy"} {
		if got, err := normalizeOrchestratorPolicy(badPolicy); err == nil || !strings.Contains(err.Error(), "unsupported orchestrator_policy") {
			t.Fatalf("normalizeOrchestratorPolicy(%q) = (%q, %v), want unsupported orchestrator_policy error", badPolicy, got, err)
		}

		badProfile := profile{
			Host:               hostAntigravity,
			OrchestratorPolicy: badPolicy,
			Roles:              validRoles,
		}
		if err := validateProfile("omitted-policy", badProfile); err == nil || !strings.Contains(err.Error(), "unsupported orchestrator_policy") {
			t.Fatalf("validateProfile(%q) err = %v, want unsupported orchestrator_policy error", badPolicy, err)
		}

		if policy, scope, err := updateProfileOrchestratorPolicy(root, "omitted-policy", badPolicy); err == nil || !strings.Contains(err.Error(), "unsupported orchestrator_policy") {
			t.Fatalf("updateProfileOrchestratorPolicy(%q) = (%q, %q, %v), want unsupported orchestrator_policy error", badPolicy, policy, scope, err)
		}

		var stdout, stderr bytes.Buffer
		if code := run(root, []string{"profile", "policy", "omitted-policy", badPolicy}, &stdout, &stderr); code != 1 {
			t.Fatalf("profile policy %q: exit = %d, want 1; stdout=%q stderr=%q", badPolicy, code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "unsupported orchestrator_policy") {
			t.Fatalf("profile policy %q: stderr = %q, want unsupported orchestrator_policy", badPolicy, stderr.String())
		}
	}

	afterCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read gasperai.json after invalid policy checks: %v", err)
	}
	if !bytes.Equal(afterCfg, beforeCfg) {
		t.Fatalf("gasperai.json mutated after invalid orchestrator_policy errors:\nbefore:\n%s\nafter:\n%s", beforeCfg, afterCfg)
	}
}

func TestReviewBudgetPreflightAndAbandonment(t *testing.T) {
	t.Setenv(stateDirEnv, t.TempDir())
	root := t.TempDir()
	write(t, root, "gasperai.json", antigravitySetupConfig)
	write(t, root, "small.go", "package demo\n")
	write(t, root, "huge.go", "package demo\n// "+strings.Repeat("x", reviewExcerptBudget+1024)+"\n")

	invoke(t, root, 0, "start", "rev-check", "antigravity-no-argon", "Verify review budget and abandon", "Freeze candidates")

	// 1. Small file freeze reports under-budget (will_truncate=false).
	smallRaw := invoke(t, root, 0, "review", "rev-check", "freeze", "standard", "small.go")
	var smallRec reviewReceipt
	if err := json.Unmarshal(smallRaw, &smallRec); err != nil {
		t.Fatalf("unmarshal small freeze: %v\n%s", err, smallRaw)
	}
	if smallRec.ExcerptBudget != reviewExcerptBudget || smallRec.ExcerptBytes == 0 || smallRec.WillTruncate {
		t.Fatalf("unexpected small budget preflight: %+v", smallRec)
	}

	// 2. Oversized file freeze warns will_truncate=true before any model call.
	hugeRaw := invoke(t, root, 0, "review", "rev-check", "freeze", "standard", "huge.go")
	var hugeRec reviewReceipt
	if err := json.Unmarshal(hugeRaw, &hugeRec); err != nil {
		t.Fatalf("unmarshal huge freeze: %v\n%s", err, hugeRaw)
	}
	if !hugeRec.WillTruncate || hugeRec.ExcerptBytes <= reviewExcerptBudget {
		t.Fatalf("expected will_truncate=true for oversized candidate, got %+v", hugeRec)
	}

	// 3. Reject huge candidate, then abandon it cleanly with an audited reason.
	invoke(t, root, 0, "review", "rev-check", "submit", hugeRec.Candidate, "reviewer", "reject", "Style nitpick")
	abRaw := invoke(t, root, 0, "review", "rev-check", "abandon", hugeRec.Candidate, "--reason", "Superseded by split candidate")
	var abRec reviewReceipt
	if err := json.Unmarshal(abRaw, &abRec); err != nil {
		t.Fatalf("unmarshal abandon: %v\n%s", err, abRaw)
	}
	if abRec.Outcome != "abandoned" || abRec.Abandonment == nil || abRec.Abandonment.Reason != "Superseded by split candidate" {
		t.Fatalf("unexpected abandon receipt: %+v", abRec)
	}

	// 4. Abandoned candidate refuses further review submissions.
	var stdout, stderr bytes.Buffer
	if code := run(root, []string{"review", "rev-check", "submit", hugeRec.Candidate, "reviewer", "approve", "Late approve"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected submit on abandoned candidate to fail, got code=%d stderr=%q", code, stderr.String())
	}

	// 5. Approving the small candidate succeeds and cannot be abandoned after approval.
	invoke(t, root, 0, "review", "rev-check", "submit", smallRec.Candidate, "reviewer", "approve", "All criteria verified")
	stdout.Reset()
	stderr.Reset()
	if code := run(root, []string{"review", "rev-check", "abandon", smallRec.Candidate, "--reason", "Too late"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected abandon on approved candidate to fail, got code=%d stderr=%q", code, stderr.String())
	}
}

func TestControlledEngineeringCLIAndSync(t *testing.T) {
	t.Setenv(stateDirEnv, t.TempDir())
	for _, env := range []string{
		"GASPERAI_HOST", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_AGENTAPI_EXE",
		"GEMINI_CLI", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SHELL",
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID",
	} {
		t.Setenv(env, "")
	}
	t.Setenv("ANTIGRAVITY_AGENT", "1")

	root := t.TempDir()
	write(t, root, "gasperai.json", antigravitySetupConfig)

	// Default profiles omit controlled_engineering (false) and leave AGENTS.md unchanged.
	invoke(t, root, 0, "sync")
	baselineAgents, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(baselineAgents), "Controlled Engineering") {
		t.Fatalf("default profile must not inject controlled engineering rule:\n%s", baselineAgents)
	}
	if _, _, needsUpdate := WorkspaceVersionStatus(root); needsUpdate {
		t.Fatal("expected WorkspaceVersionStatus needsUpdate=false immediately after sync")
	}

	// Accept on/true/1 and off/false/0, rejecting '-' and invalid values without mutating config.
	for _, tc := range []struct {
		arg  string
		want bool
	}{
		{"on", true},
		{"off", false},
		{"TRUE", true},
		{"FALSE", false},
		{"1", true},
		{"0", false},
	} {
		raw := invoke(t, root, 0, "profile", "controlled", "antigravity-no-argon", tc.arg)
		var resp struct {
			Profile               string `json:"profile"`
			ControlledEngineering bool   `json:"controlled_engineering"`
			Scope                 string `json:"scope"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("unmarshal profile controlled %q: %v\n%s", tc.arg, err, raw)
		}
		if resp.Profile != "antigravity-no-argon" || resp.ControlledEngineering != tc.want || resp.Scope != "workspace" {
			t.Fatalf("profile controlled %q = %+v, want controlled=%v scope=workspace", tc.arg, resp, tc.want)
		}
	}

	cfgPath := filepath.Join(root, "gasperai.json")
	beforeCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, badArgs := range [][]string{
		{"profile", "controlled", "-", "on"},
		{"profile", "controlled", "antigravity-no-argon", "maybe"},
		{"profile", "controlled", "missing-profile", "on"},
		{"profile", "controlled", "antigravity-no-argon"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(root, badArgs, &stdout, &stderr); code != 1 {
			t.Fatalf("%v: exit = %d, want 1; stdout=%q stderr=%q", badArgs, code, stdout.String(), stderr.String())
		}
	}
	afterCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeCfg, afterCfg) {
		t.Fatalf("invalid profile controlled calls mutated gasperai.json:\nbefore:\n%s\nafter:\n%s", beforeCfg, afterCfg)
	}

	// Enable controlled engineering on active profile and verify profile list + sync + WorkspaceVersionStatus.
	invoke(t, root, 0, "profile", "use", "antigravity-no-argon")
	invoke(t, root, 0, "profile", "controlled", "antigravity-no-argon", "on")

	listOut := invoke(t, root, 0, "profile", "list")
	var listResp struct {
		Profiles []profileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(listOut, &listResp); err != nil {
		t.Fatalf("unmarshal profile list: %v", err)
	}
	foundControlled := false
	for _, p := range listResp.Profiles {
		if p.Name == "antigravity-no-argon" {
			foundControlled = p.ControlledEngineering
		} else if p.ControlledEngineering {
			t.Fatalf("unexpected controlled_engineering=true on %q", p.Name)
		}
	}
	if !foundControlled {
		t.Fatalf("expected antigravity-no-argon controlled_engineering=true in profile list: %+v", listResp.Profiles)
	}

	if _, _, needsUpdate := WorkspaceVersionStatus(root); !needsUpdate {
		t.Fatal("expected WorkspaceVersionStatus needsUpdate=true after enabling controlled_engineering before sync")
	}

	invoke(t, root, 0, "sync")
	if _, _, needsUpdate := WorkspaceVersionStatus(root); needsUpdate {
		t.Fatal("expected WorkspaceVersionStatus needsUpdate=false after sync")
	}
	agentsWithControlled, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"4. **Controlled Engineering & Less Braking (`controlled_engineering`):**",
		"Match existing codebase patterns",
		"Justify any new state, flag, lock, abstraction, or schema",
		"smallest root-cause fix",
		"without stopping prematurely",
	} {
		if !strings.Contains(string(agentsWithControlled), want) {
			t.Fatalf("AGENTS.md missing %q:\n%s", want, agentsWithControlled)
		}
	}

	// Combine delegate_only + controlled_engineering and verify both directives render sequentially (4. and 5.).
	invoke(t, root, 0, "profile", "policy", "antigravity-no-argon", "delegate_only")
	invoke(t, root, 0, "sync")
	agentsCombined, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"4. **Orchestrator Policy (`delegate_only`):**",
		"5. **Controlled Engineering & Less Braking (`controlled_engineering`):**",
	} {
		if !strings.Contains(string(agentsCombined), want) {
			t.Fatalf("combined AGENTS.md missing %q:\n%s", want, agentsCombined)
		}
	}

	// Turning controlled_engineering off removes only the controlled directive on next sync.
	invoke(t, root, 0, "profile", "controlled", "antigravity-no-argon", "off")
	invoke(t, root, 0, "sync")
	agentsRemoved, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agentsRemoved), "controlled_engineering") || !strings.Contains(string(agentsRemoved), "delegate_only") {
		t.Fatalf("expected controlled_engineering removed and delegate_only preserved:\n%s", agentsRemoved)
	}

	// Global catalog + workspace+global scope update works identically to updateProfileOrchestratorPolicy.
	invoke(t, root, 0, "profile", "save", "antigravity-no-argon")
	bothRaw := invoke(t, root, 0, "profile", "controlled", "antigravity-no-argon", "true")
	if !strings.Contains(string(bothRaw), `"scope": "workspace+global"`) {
		t.Fatalf("expected workspace+global scope, got %s", bothRaw)
	}
	cat, _, err := readGlobalProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if !cat.Profiles["antigravity-no-argon"].ControlledEngineering {
		t.Fatal("expected global catalog profile to persist controlled_engineering=true")
	}

	// Global-only profile update works when workspace lacks that profile.
	cat.Profiles["global-only-agy"] = profile{
		Host: hostAntigravity,
		Roles: map[string]role{
			"orchestrator": {Model: "gemini-4-neon-high"},
			"worker":       {Model: "gemini-4-hydrogen-high"},
		},
	}
	if _, err := writeGlobalProfiles(root, cat); err != nil {
		t.Fatal(err)
	}
	enabled, scope, err := updateProfileControlledEngineering(root, "global-only-agy", "1")
	if err != nil || !enabled || scope != "global" {
		t.Fatalf("updateProfileControlledEngineering global-only = (%v, %q, %v), want (true, global, nil)", enabled, scope, err)
	}
}
