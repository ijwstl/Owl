<div align="center">

<img src="frontend/public/owl-icon.png" alt="Owl Logo" width="84" height="84" />

# Owl

**A local-first, pure-Go AI Agent desktop workbench with LAN multi-device fleet control, pluggable ACP agent runtimes, LAN multi-Owl group collaboration, multi-channel IM gateway, progressive skills, MCP, unattended scheduling, and an isolated plugin runtime.**

[English](README.md) · [简体中文](README.zh-CN.md)

[![License](https://img.shields.io/badge/License-Apache_2.0-c2410c.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-1d4ed8.svg)](https://go.dev/)
[![Pure Go](https://img.shields.io/badge/Core-CGO__ENABLED%3D0-166534.svg)](#architecture)
[![Wails v3](https://img.shields.io/badge/Desktop-Wails_v3-334155.svg)](https://v3.wails.io/)

</div>

---

## Highlights & Capabilities

### 1. Pure-Go Local-First Microkernel
* **Single Binary, Zero CGO Core**: All core packages (`core/...`, `pkg/...`, `builtin/...`) strictly compile with `CGO_ENABLED=0` across **macOS**, **Windows**, and **Linux** (desktop Wails v3 and headless/web modes).
* **Embedded SQLite + Hybrid Retrieval**: Powered by `modernc.org/sqlite` (WAL mode, append-only event sourcing, FTS5/BM25). Configuring an Embedding model automatically upgrades search to **BM25 + Vector RRF** hybrid retrieval.
* **Keychain Secret Isolation**: Model API keys and IM channel credentials are stored exclusively in the OS Keychain (`SecretStore`) — never persisted in plaintext config files or API responses.

### 2. Multi-Protocol AI & Event-Sourced ReAct Workbench
* **4 Native Protocols & 20+ Presets**: OpenAI Compatible, Anthropic, Google Gemini, and Ollama with per-model custom context windows, thinking effort controls, and multimodal vision (paste screenshots or drag-and-drop images/files).
* **Full Session Control**: Dual **Direct Chat** and **Multi-Root Project Workspace** modes (with seamless upgrade), per-session & per-host isolated unsent composer drafts, built-in zero-config free `web_search` tool (AnySearch), session pinning, full-text title+body search (`Cmd/Ctrl+Shift+F`), in-chat search (`Cmd/Ctrl+F`), session Fork, transactional `/rewind`, and `/compact` context compression.
* **Ephemeral Quick Ask**: Right-click any chat content or selection to open a resizable, dockable, strictly zero-persistence side Q&A panel (`Tools: nil`, zero SQLite writes) backed by its own dedicated model role (`QuickAsk > Light > Primary`, decoupled from ACP runtimes) with read-only awareness of the current conversation.
* **Built-in Workspace IDE Tools**: Long-press drag-to-reorder project list, immersive Native/ACP session icons with brand-matched engine switcher pills, VS Code-style 4-pane collapsible & resizable Project sidebar (Settings / Files / Git & SVN Changes & Commit / Commit History with SVG Git Graph), unified framed code/diff/image/SVG/Range-streamed video previews with `Cmd/Ctrl+F` find-in-file, multi-tab embedded `@xterm/xterm` PTY terminal, macOS menu-bar status popover, and Owl **Amber-Obsidian** dark/light design with a live Theme Studio.

### 3. 4-Stage Tool Permission Gate & Unattended Scheduling
* **Granular Interactive Approvals**: Supports `default`, `smart` (auto-allows routine workspace edits & safe read-only shell commands), and `allow_all` per session, with crash-safe SQLite-persisted HITL approvals, desktop toast popups, and synchronized IM card approvals.
* **Long-Running Shell Promotion & Subagents**: Commands exceeding the sync threshold present an interactive 10s countdown before promoting to background jobs with async wakeup callbacks; orchestrates `research` (read-only) and `worker` (workspace) child subagents.
* **Built-in Scheduled Task Engine**: Pure-Go Cron, fixed-interval, and one-shot scheduler (manual or Agent-created via `schedule_*` tools) with **independent per-task tool approval policies** (`allow_all`, `smart_deny`, `ask`) decoupled from interactive chats — so overnight automation runs reliably without hanging on approval popups.

### 4. 5-Layer Dynamic Prompt Composer & Tiered Memory
* **Hot-Reloaded Prompt Pipeline (`P0–P4`)**: Re-assembles kernel guardrails + session context (`P0`), global `AGENTS.md` (`P1`), workspace `AGENTS.md`/`CLAUDE.md` & `.owl/rules/*.md` (`P2`), budgeted `MEMORY.md` (`P3`), and progressive skill summaries (`P4`) on every turn with a live Prompt Inspector.
* **Protected Memory Workbench**: Daily notes, Staging Inbox (`memory_propose`), and Core Memory (`MEMORY.md`) with hard-stop write guards (`ErrProtectedMemoryFile`) and per-session Incognito mode.

### 5. Pure `SKILL.md` Ecosystem, MCP & Built-in IM Channels
* **Scoped Skills & Importers**: Global and project-level pure `SKILL.md` runtime supporting drag-and-drop `.zip`/`.md` upload, GitHub URL proxy import (preserving `scripts/` and `references/`), and a built-in `make-skill` authoring workflow.
* **Pure-Go MCP Client & Pluggable Market**: Native `stdio`, Streamable HTTP, and SSE transports, standard MCP JSON bulk import, and pluggable marketplace sources with provenance tracking.
* **Zero-Dependency Built-in IM Channels**: Pure-Go **Feishu** (`pbbp2` WebSocket + CardKit streaming & interactive approval cards), **Telegram** (auto register \ shell、long-polling, expandable thinking blocks, inline keyboards), and **QQ Open Platform** WebSocket gateway — complete with DM/group `@` gating, slash commands, and real-time desktop sidebar sync.


<p align="center">
  <img src="docs/screenshots/tg-chat.jpg" alt="Owl Pure-Go Backend Agent Architecture" width="100%" />
</p>


### 6. Unified Plugin Architecture
* Supports `builtin`, `frontend`, and external `subprocess` plugins over **bidirectional stdio JSON-RPC 2.0** (4 MB/line, crash-isolated process groups).
* Enforces **11 least-privilege permissions** (including `tools:register`, `hooks:register`, `market:provide`, `channels:register`, `ui:slots`, `ui:themes`) and strict **LIFO `PluginScope`** cleanup so disabling, uninstalling, or crashing a plugin leaves zero residue.

### 7. Pluggable Agent Runtimes (Pure ACP Standard)
* **Runtime Abstraction (`sdk.AgentRuntime`)**: Decouples Owl's built-in ReAct engine (`OwlNativeRuntime`) from external coding agents (with optional `sdk.CachedCapabilitiesProvider` for live-discovered capabilities) so every runtime shares the same session scheduler, event store, approval tickets, schedules, IM gateway, and LAN rooms.

* **Pure ACP over Stdio JSON-RPC 2.0**: Built-in presets for **Claude Code** (`claude-agent-acp`), **Codex** (`codex-acp`), **Gemini CLI** (`gemini --acp`), and **DeepSeek Harness** (`dsh --profile acp`), plus custom ACP commands with one-click Settings probing (`initialize` + `session/new` capability, model, and slash command discovery).

* <p align="center">
    <img src="docs/screenshots/Agent-Runtime.png" alt="Owl Pure-Go Backend Agent Architecture" width="100%" />
  </p>

* **Full Protocol Parity & Resilience**: Supports ACP model switching (`configOptions` flat/grouped options + `session/set_config_option` & legacy `session/set_model`), native image `ContentBlock` attachments, streaming `tool_call_update` enrichment, native ACP `/` command passthrough alongside Owl `SKILL.md` expansion, per-transport MCP filtering with automatic fallback retry, multi-root `additionalDirectories` negotiation, `observed: true` tool cards, and read-only workspace root approval guards.

### 8. LAN Multi-Owl Group Collaboration (Host-Spoke)
* **Unified User Identity (`users` Table)**: Cleanly separates real users (`user_id`, `user_name`, `display_name`, `department`) from machine project nodes (`peer_id`, `@handle`, `project_name`), defaulting `@handle` to the OS login username with join-time handle uniqueness enforcement (`409 Conflict` + automatic rollback), and scaling seamlessly to enterprise SSO/LDAP via `sdk.IdentityTokenVerifier`.
* **Zero-Deployment Host-Spoke Rooms**: Any colleague's Owl hosts a pure-Go WebSocket RoomHub (`github.com/coder/websocket`) with Keychain-stored `join_token`, authoritative `seq` ordering, idempotent `client_msg_id` dedup, and `last_seq` reconnect catch-up. Each Owl binds **1 local Project** to a dedicated `lan_group` session; dissolved rooms become read-only archives with 100% history preserved.
* **Zero RCE & Three-Tier Collaboration Policy**: Strictly whitelisted room frames never expose remote tool execution. Features perspective projection, explicit `@handle` gating, automatic splitting of human status updates from peer `@mention` delegations, collapsible local-only ReAct/tool trace cards, `max_auto_hops` loop circuit breaker, independent per-node policies (`ask` / `smart_deny` / `allow_all`), and in-room live Runtime/Model switching.

### 9. LAN Multi-Device Fleet Control (Unified Sidebar)
* **One-Screen Fleet Control**: Displays **This Machine** alongside every paired LAN Owl host (macOS, Windows, and headless Linux) grouped inside one unified sidebar. Clicking any remote project or session switches the workbench context seamlessly — controlling remote workspaces, Git/SVN, embedded PTY terminals, approvals, and remote ACP engines (**Codex / Claude Code / Gemini CLI / DeepSeek Harness**) from a single desktop UI.

* **Keychain-Isolated One-Click Pairing**: Remote LAN control is off by default; enabling it (via Settings or `--remote-enable --remote-port 18422`) generates a Keychain-only Bearer token and a copyable `owl-host://` pairing URI with instant token rotation and revocation, plus a cross-platform remote directory browser (Unix paths & Windows drives).
* **Strict Execution-Host Boundary**: The local Owl kernel transparently proxies remote REST/SSE APIs and relays cross-host events/approval alerts over a single SSE connection. Unreachable (`unverifiable`) or revoked (`refused`) devices retain their last cached snapshot with clear reconnect actions, never silently fall back to local execution, and reject nested proxy loops.

---

## Architecture

<p align="center">
  <img src="docs/architecture/owl-backend-agent-architecture.png" alt="Owl Pure-Go Backend Agent Architecture" width="100%" />
</p>

> Editable Excalidraw source: [docs/architecture/owl-backend-agent-architecture.excalidraw](docs/architecture/owl-backend-agent-architecture.excalidraw)

The backend kernel is organized around five cooperating layers:
1. **Multi-Surface Ingress (`core/kernel`, `core/hosts`, `core/channel`, `core/schedule`, `core/subagent`)**: Desktop HTTP/SSE, LAN multi-host reverse proxy & SSE relay, IM bots, cron tasks, and subagents all normalize into `session.SendMessageInput` (including run-scoped `ApprovalPolicyOverride` and `UnattendedDenyOnAsk`).



1. **Event-Sourced ReAct Core (`core/session`, `core/agent`, `core/jobs`)**: Per-session FIFO serialization with cross-session concurrency and zero idle goroutines, streaming over four LLM protocols via `EventBus`.
2. **5-Layer Prompt Composer (`core/memory`, `core/skill`, `core/retrieval`)**: Live per-turn `P0–P4` composition with token budget caps, progressive skill disclosure, and Staging Inbox write protection.
3. **Tool Registry & 4-Stage Permission Gate (`core/tools`, `core/approval`)**: Scope/mode filtering followed by `tool.EvaluateRisk()` → global `shell_exec` hard guardrail → optional custom `sdk.ApprovalPolicy` → `Risk × Policy` decision (`Allow` / `Ask` / `Deny`).
4. **Unified Plugin Bus (`core/plugin`)**: Manifest validation, Zip-Slip safe installation, permission-gated `host.*` RPC callbacks, kernel bridges, and reverse-order LIFO `Scope.Dispose()`.

---

## Quick Start & Development

### Prerequisites

* **Go** `1.26+`
* **Node.js** `20+` and `npm`

### 1. Install Frontend Dependencies

```bash
npm --prefix frontend install
```

### 2. Run Locally

```bash
# Option A: Build and launch the native Wails v3 desktop app (macOS / Linux)
make build-desktop && ./bin/owl

# Option B: Launch pure-Go headless / local web mode on http://127.0.0.1:18420
make dev-web

# Option C: Launch a headless Linux node with LAN remote control enabled (prints owl-host:// pairing URI)
./bin/owl-linux-amd64 --web 127.0.0.1:18420 --remote-enable --remote-port 18422
```

### 3. Cross-Platform Builds

```bash
# macOS / Linux native desktop (auto-enables private_mac_apis on macOS for native DevTools & transparent tray)
make build-desktop

# Pure-Go headless / web binary (current OS)
make build-headless

# Pure-Go Linux amd64 headless binary
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags "headless nomsgpack" -ldflags="-s -w" -o bin/owl-linux-amd64 ./cmd/owl

# Pure-Go Windows amd64 native desktop (WebView2) & headless binaries
make build-windows-desktop
make build-windows-headless
```

### 4. Packaging Installers (macOS `.dmg` & Windows `Setup.exe`)

For daily development and debugging, compile and run `./bin/owl` directly via `make build-desktop` or `make dev-web`. When ready to distribute installable packages into `dist/`:

```bash
# macOS: builds dist/Owl.app + drag-to-Applications dist/Owl-<version>-macos-<arch>.dmg (uses native macOS sips/iconutil/hdiutil)
make package-macos VERSION=0.1.0

# Optional: sign with an Apple Developer ID instead of ad-hoc signing
APPLE_SIGN_IDENTITY="Developer ID Application: Your Name (TEAMID)" make package-macos VERSION=0.1.0

# Windows: builds dist/Owl-<version>-windows-amd64-setup.exe (NSIS, bilingual EN/zh-CN, WebView2 check) + portable .zip
# Cross-compiling Setup.exe on macOS only requires: brew install makensis
make package-windows VERSION=0.1.0
```

### 5. Testing & Verification

```bash
# Frontend TypeScript check + Vite production bundle
make frontend

# Static analysis across all pure-Go packages
make vet

# Full pure-Go unit test suite (strictly CGO_ENABLED=0)
make test

# Race detector across concurrency-critical packages
make test-race
```

---

## Project Structure

```text
Owl/
├── cmd/owl/                # Desktop (Wails v3) & headless/web (--web / --remote-enable) entrypoints
├── pkg/sdk/                # Zero-internal-dependency public extension interfaces & DTOs
├── core/
│   ├── kernel/             # Microkernel wiring, services, Gin REST/SSE API & Quick Ask
│   ├── hosts/              # LAN multi-device server, Keychain pairing, reverse proxy, SSE relay & dir browser
│   ├── runtime/            # Pluggable AgentRuntime registry, OwlNativeRuntime & pure-Go ACP driver
│   ├── lanroom/            # Host-Spoke WebSocket RoomHub, Peer client, invite discovery & orchestrator
│   ├── session/            # Append-only SQLite event store, Scheduler, Runtime runner, /compact
│   ├── agent/              # OpenAI / Anthropic / Gemini / Ollama streaming & multimodal adapters
│   ├── approval/           # 4-stage risk evaluation, persistent HITL tickets & smart shell filter
│   ├── memory/             # 5-layer PromptComposer (P0-P4), Staging Inbox & MEMORY.md manager
│   ├── retrieval/          # SQLite FTS5/BM25 + pure-Go Vector RRF hybrid search
│   ├── tools/              # Scoped Tool Registry, workspace fs_* tools, shell_exec & AnySearch web_search
│   ├── skill/              # Scoped SKILL.md runtime, ZIP/GitHub importer & built-in make-skill
│   ├── mcp/                # Pure-Go MCP client (stdio / Streamable HTTP / SSE) & JSON importer
│   ├── channel/            # Unified IM gateway, policy/dedup/streaming & command router
│   ├── schedule/           # Cron / Interval / Once scheduler with independent approval policy
│   ├── subagent/           # Research / Worker child session orchestrator
│   ├── plugin/             # Plugin Manager, LIFO PluginScope & bidirectional stdio JSON-RPC 2.0
│   ├── jobs/               # Long-running background jobs & callback wakeup
│   ├── terminal/           # Cross-platform embedded multi-tab PTY terminal
│   ├── vcs/                # Pure-Go Git & SVN version control (status, stage, commit, history & diff)
│   └── storage/            # Pure-Go SQLite WAL engine (001-010 migrations) & OS Keychain
├── builtin/                # Built-in Feishu, Telegram, QQ, LAN Room, Desktop adapters & default market
├── frontend/               # React + TypeScript + Tailwind CSS + shadcn/ui desktop SPA
└── docs/                   # Architecture diagrams & plugin development guide
```

---

## Documentation

* Product Requirements: [PRD.md](PRD.md)
* System Design: [DESIGN.md](DESIGN.md)
* Iteration Log: [PROGRESS.md](PROGRESS.md)
* Phase 5 Implementation Guide: [docs/PHASE5_IMPLEMENTATION_GUIDE.md](docs/PHASE5_IMPLEMENTATION_GUIDE.md)
* Plugin Development Guide: [docs/PLUGIN_DEVELOPMENT.md](docs/PLUGIN_DEVELOPMENT.md)

---

## License

Owl is open-sourced under the [Apache License 2.0](LICENSE).
