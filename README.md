<div align="center">

![GasperAI — Lightweight Go AI Coding Harness & Verification Orchestrator](assets/gasper-banner.svg)

<br/>

[![Version](https://img.shields.io/badge/Version-v1.0.0-10b981?style=for-the-badge)](#-key-cli-commands)
[![License: MIT](https://img.shields.io/badge/License-MIT-f59e0b?style=for-the-badge)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.25%2B-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev/)
[![Single Binary](https://img.shields.io/badge/Runtime-Single%20Binary-6366f1?style=for-the-badge&logo=gnubash&logoColor=white)](#-installation--quick-start)
[![Memorín SQLite FTS5](https://img.shields.io/badge/Memory-Memor%C3%ADn%20SQLite%20FTS5-8b5cf6?style=for-the-badge&logo=sqlite&logoColor=white)](#-core-features)
[![Bubble Tea TUI](https://img.shields.io/badge/TUI-Bubble%20Tea%20%2B%20Lip%20Gloss-ec4899?style=for-the-badge&logo=windowsterminal&logoColor=white)](#-core-features)
[![Hosts](https://img.shields.io/badge/Hosts-Antigravity%20%7C%20Codex%20%7C%20Claude%20Code-0ea5e9?style=for-the-badge)](#-host-requirements--development)

**A fast, single-binary Go AI coding harness, verification orchestrator, and embedded workspace memory engine — built to keep agent workflows fast, auditable, and lightweight.**

[Why GasperAI?](#-why-gasperai) · [How It Works](#-how-it-works) · [Core Features](#-core-features) · [Install](#-installation--quick-start) · [CLI Commands](#-key-cli-commands) · [Workflows](#-daily-orchestrator-workflows)

</div>

---

## ⚡ Why GasperAI?

AI coding agents start every session with amnesia, claim tests passed without proof, and add heavy Python/Node daemons or 20,000+ tokens of always-on rules when wrapped in typical harnesses. **GasperAI** wraps **Antigravity (`agy`)**, **Codex (`codex`)**, and **Claude Code (`claude`)** in a single Go binary with:

- **Persistent external memory (`Memorín`):** Pure-Go SQLite + FTS5 outside Git—no external server or MCP daemon.
- **Zero-token deterministic gates:** Catch SQL, OpenAPI, BOLA security, latency, TypeScript, and build failures before spending review tokens.
- **Cryptographic verification evidence:** Read-locked, SHA-256 hashed receipts (`verify --locked`) so you never trust an agent's self-reported test pass.
- **Minimal token overhead:** Workspace-scoped rules and `stdin` + `stream-json` subprocess transport (up to 256 KB prompts, 3m activity idle timeout).

---

## 🏗️ How It Works

GasperAI enforces a strict **Two-Lane Control Plane** so orchestration, execution, and verification never blur together:

1. **Interactive Orchestrator (Outer Loop):** Your interactive `agy`, `codex`, or `claude` session owns the big picture—planning (`gasper/changes/<id>.md`), routing (`route`), running zero-token quality gates (`backend check`, `frontend check`), executing independent verification (`verify --locked`), and saving durable memory (`memorin`).
2. **Subordinate Headless Roles (Inner Loop):** Headless `researcher`, `worker`, `reviewer`, `judge_a`, and `judge_b` runs operate strictly inside their `Assignment JSON` scope via `stdin` + `stream-json` across all three hosts (`--live`, `--use-antigravity`, `--use-codex`, `--use-claude`). They cannot mutate task state, fabricate test evidence, or spawn recursive sub-agents.

---

## 🧰 Core Features

### 1. Interactive TUI Control Center (`gasperai`)
Run `gasperai` (or `gasperai tui`) in any repository to launch the Bubble Tea + Lip Gloss control center:
- **Guided 4-Step Install:** Pick host (`Antigravity`, `Codex`, `Claude Code`), inspect or customize 6-role model presets, initialize Memorín & `GASPER_PROJECT.md`, and sync `AGENTS.md` / `CLAUDE.md` + workspace skills without touching custom user rules.
- **Profile, Policy & Upgrade Controls:** Switch workspace/global profiles, toggle policy (`p`) and controlled mode (`c`), sync workspace (`sync`), rebuild/upgrade the binary (`upgrade`), or run live host diagnostics (`doctor`).

### 2. Per-Host Global Profiles, Policy & Controlled Engineering & Less Braking
- **Host Auto-Detection & Global Catalog:** Auto-detects `agy`, `codex`, or `claude` and stores independent active profiles per host (`default_profiles_by_host`) in `%APPDATA%\GasperAI\profiles.json`.
- **Orchestrator Policy (`balanced` | `delegate_only`):** `balanced` handles small edits inline and delegates multi-file changes; `delegate_only` forces the orchestrator to plan and dispatch `gasperai worker` for all code/test edits.
- **Controlled Engineering & Less Braking:** Toggle via `gasperai profile controlled PROFILE on|off` or key `c` in the TUI (shown as `[controlled]`). When enabled, GasperAI injects minimal-change, pattern-matching, no-premature-stopping, and reply-language-preserving directives into `AGENTS.md`/`CLAUDE.md`, adds `"controlled_engineering": true` to worker `Assignment JSON` and prompts, and directs `reviewer`, `judge_a`, and `judge_b` to flag unjustified complexity or unrequested state/flags/schemas.

### 3. Memorín Embedded Workspace Memory & Compaction Survival
- **Zero-Daemon SQLite + FTS5:** Compiled into `gasperai` and stored outside Git (`%APPDATA%\GasperAI\memory\<hash>\memory.db`). Linked Git worktrees share the primary checkout's Memorín store transactionally.
- **Local vs. Shared Notes (`--shared`):** Keep session context in SQLite or mark durable architectural decisions with `--shared` to export/import `GASPER_MEMORY.md` idempotently.
- **Compaction Survival Checkpoints:** Save structured, revisioned snapshots bound to a task ID and Git branch/HEAD; `gasperai resume <id>` automatically surfaces the latest checkpoint across sessions and worktrees:
  ```powershell
  gasperai memorin save arch/auth "JWT policy" "15m access tokens; rotating refresh tokens." --shared
  gasperai memorin export   # writes GASPER_MEMORY.md (use `import` on another machine)
  gasperai memorin checkpoint my-task "Implemented token rotation" --next "Run verify --locked" --decisions "Rotate on use" --files "auth.go,auth_test.go"
  ```

### 4. Adaptive Git Worktrees, Opt-In Lenses & TDD Red/Green
- **Inline or Isolated Worktrees:** Small edits run `inline` with zero branch ceremony; add `--worktree` to `start` to isolate multi-file changes on `gasper/<id>` under `%APPDATA%\GasperAI\worktrees\<hash>\<id>` and finish with `finish --merge` or `--discard`.
- **Opt-In Lenses:** Run `gasperai lens <id> analyst|architect|planner|qa` (0-token preview or `--live`) for structured acceptance criteria, verified file architecture, DAG slices, and multi-runner test matrices.
- **TDD Red/Green:** For bugs, record an observed failing baseline with `gasperai tdd <id> red` before transitioning to green on newer passing verification.

### 5. Cryptographic Locked Verification & Parallel Blind Review
- **Locked Verification (`verify --locked`):** Preflights all input paths before acquiring OS read locks (`windows_read_lock` / `flock`) and computes SHA-256 hashes of input files, check scripts, and allowlisted env vars; any later edit invalidates stale receipts automatically.
- **Parallel Blind Dual Review (`gasperai review`):** `freeze standard|high` enforces a 512 KB single-file read cap and preflights a 160 KB fair-share excerpt budget before running `reviewer` (`standard`) or concurrent blind `judge_a` + `judge_b` (`high`), persisting per-judgment model metadata (with transient Windows file-lock retries) and supporting audited `review abandon`:
  ```powershell
  $cand = (gasperai review <id> freeze high main.go feature.go feature_test.go | ConvertFrom-Json).candidate
  gasperai review <id> run $cand --live
  gasperai review <id> abandon $cand --reason "Superseded by split candidate"
  ```

### 6. Zero-Token Backend & Frontend Quality Gates
- **Backend Gates (`gasperai backend init|check`):** Deterministic checks across any HTTP/SQL stack for SQL migration safety (`db`), OpenAPI/HTTP contracts (`api`), secrets + OWASP BOLA auth matrices (`sec`), and goroutine burst latency (`bench`) pinned to the candidate commit.
- **Frontend Gate (`gasperai frontend check --changed-only`):** Runs `tsc --noEmit`, production build (`npm run build`), over-mocking warnings, and `DESIGN.md` inline-style drift audits:
  ```powershell
  gasperai backend init && gasperai backend check <id> --url http://localhost:8080
  gasperai frontend check <id> --changed-only [--dir web/frontend] [--skip-build]
  ```

### 7. Gasper-Design Studio & Companion Cockpit
- **Gasper-Design Studio (`gasperai design`):** On-demand reverse proxy + Vite HMR WebSocket proxy with a Shadow-DOM floating dock for live CSS color, radius, and **motion preset (`snappy`/`smooth`/`editorial`/`reduced`)** tweaking, `DESIGN_FEEDBACK.md` visual pins, mobile `390px` preview, and structured token export (`DESIGN.md` with `## Motion`, `design-tokens.json`, CSS `--motion-*` + `prefers-reduced-motion`, Dart, and Python):
  ```powershell
  gasperai design start [--preset saas-dark|saas-light|bento|editorial|minimal]
  gasperai design approve [variant] --export auto
  ```
- **GasperShell (`gaspershell`):** Companion native Go ConPTY terminal cockpit for running parallel `agy`/`codex`/`claude` sessions over GasperAI.

### 8. Doctor & Deterministic Post-Mortem Task Diagnostics
- **Environment & Live Probes (`gasperai doctor [--probe] [--all-hosts]`):** Audits `PATH` shadowing, workspace sync, host SemVer/capabilities, and optional 1-turn live contract probes with structured error classification (`quota`, `auth`, `model_unavailable`, `timeout`, `permission`).
- **Task Post-Mortems (`gasperai doctor --task ID`):** Zero-token inspection of worker failures, check results, TDD state, review judgments, delivery readiness, worktree health, host mismatch, and Memorín checkpoints:
  ```powershell
  gasperai doctor --probe --all-hosts
  gasperai doctor --task <id>
  ```

---

## 📦 Installation & Quick Start

1. **Precompiled Binary (No Go Required):** Download `v1.0.0` from [**GitHub Releases (`v1.0.0`)**](https://github.com/gianmarcozap/GasperAI/releases/tag/v1.0.0) (or `gh release download v1.0.0 -R gianmarcozap/GasperAI`), place `gasperai` on your `PATH`, and run `gasperai --version` + `gasperai doctor`.
2. **Install via Go:**
   ```bash
   go install github.com/gianmarcozap/GasperAI/cmd/gasperai@v1.0.0
   ```
3. **Build from Source:**
   ```bash
   git clone https://github.com/gianmarcozap/GasperAI.git && cd GasperAI
   go install -buildvcs=false ./cmd/gasperai
   ```
4. **Initialize a Repository:** Run `gasperai` for the interactive setup wizard, or configure non-interactively:
   ```powershell
   gasperai setup --host antigravity --scope workspace   # or --host codex | --host claude
   gasperai sync
   ```

---

## ⌨️ Key CLI Commands

| Area | Command | Purpose |
|---|---|---|
| **Setup & Sync** | `gasperai` / `setup` / `sync` / `init` | Launch TUI, initialize config/project brief, sync `AGENTS.md`/`CLAUDE.md` & skills |
| **Profiles** | `gasperai profile list\|use\|policy\|controlled\|save` | Manage per-host profiles, `balanced`/`delegate_only`, controlled mode & global catalog |
| **Memorín** | `gasperai memorin save\|search\|recent\|checkpoint\|export\|import` | Store local/shared SQLite FTS5 notes & pre-compaction checkpoints |
| **Workflow** | `gasperai start\|prepare\|route\|lens\|worker\|resume\|finish` | Plan, route, isolate (`--worktree`), execute, resume, and merge/discard |
| **TDD & Verify** | `gasperai tdd <id> red\|status` · `verify <id> --locked` | Record failing bug baseline and generate SHA-256 locked check receipts |
| **Review** | `gasperai review <id> freeze\|run\|status\|abandon` | Freeze candidate snapshot, run standard/parallel blind judges, inspect/abandon |
| **Quality Gates** | `gasperai backend init\|check` · `frontend check --changed-only` | Run zero-token SQL/API/BOLA/bench and TypeScript/build/design-drift gates |
| **Design & PR** | `gasperai design start\|approve` · `pr <id> check-size\|create\|status` | Preview UI/export tokens, enforce diff budgets, open evidence-backed PRs |
| **Diagnostics** | `gasperai doctor [--probe] [--all-hosts] [--task ID]` | Audit host capabilities, probe live contracts, inspect task post-mortems |

---

## 🔁 Daily Orchestrator Workflows

Use `route` and `resume` as your daily guide: for small fixes, apply and commit the fix inline before verification; for open design questions, recall Memorín first; for high-risk work, stabilize and verify before freezing `high` (where `review run` executes only pending judges).

```powershell
# Path A — Small, well-understood fix (stay in current session)
gasperai start fix-typo - "Fix nil guard in parser" "Apply fix locally"
gasperai prepare fix-typo --accept "Nil input returns an error" --script go test --script go vet
gasperai route fix-typo --kind change
# Apply the small edit in the current session, commit it, then run local checks + standard review:
gasperai verify fix-typo --locked "go.mod#go.vet" go.mod parser.go parser_test.go
gasperai verify fix-typo --locked "go.mod#go.test" go.mod parser.go parser_test.go
$cand = (gasperai review fix-typo freeze standard parser.go parser_test.go | ConvertFrom-Json).candidate
gasperai review fix-typo run $cand --live
gasperai resume fix-typo

# Path B — Open design/architecture decision (recall Memorín + targeted lens)
gasperai memorin search "queue idempotency"
gasperai start add-feature - "Design and implement feature X" "Resolve open design question" --worktree
gasperai prepare add-feature --accept "Feature X meets spec" --preserve "Existing CLI unchanged" --script go test --script go vet
gasperai route add-feature --kind change --question "Which package owns dispatch?"
gasperai lens add-feature architect
gasperai worker add-feature --use-antigravity --check "go.mod#go.test" --memory-topic gasperai/status

# Path C — High-risk delivery (stabilize candidate & pass checks before freezing high)
gasperai backend check add-feature --only db,sec
gasperai verify add-feature --locked "go.mod#go.vet" go.mod cmd/gasperai/main.go feature.go feature_test.go
gasperai verify add-feature --locked "go.mod#go.test" go.mod cmd/gasperai/main.go feature.go feature_test.go
gasperai resume add-feature
$candidate = (gasperai review add-feature freeze high cmd/gasperai/main.go feature.go feature_test.go | ConvertFrom-Json).candidate
gasperai review add-feature run $candidate --use-antigravity
gasperai pr add-feature create        # or: gasperai finish add-feature --merge
```

---

## 🛡️ Host Requirements & Development

- **Host CLIs (Go `1.25+`, Git, plus subscription login or API key):**
  - **Antigravity (`agy`)** `>= 1.5.14` (`GEMINI_API_KEY` / `GOOGLE_API_KEY` or OAuth)
  - **Codex (`codex`)** `>= 0.170.0` (`OPENAI_API_KEY` / `CODEX_API_KEY` or ChatGPT login)
  - **Claude Code (`claude`)** `>= 1.0.0` (`ANTHROPIC_API_KEY` or OAuth/keychain)
- **Isolation & Safety:** Headless subordinate roles run with restricted toolsets (read-only for researcher/reviewer/judges/lenses; file edits only for workers), external state under `GASPERAI_STATE_DIR` with symlink/junction guards, and strict preservation of custom `AGENTS.md` / `CLAUDE.md` rules outside GasperAI markers.
- **Local Verification:**
  ```powershell
  go vet ./...
  go test ./...          # or: go test -short ./...
  ```
