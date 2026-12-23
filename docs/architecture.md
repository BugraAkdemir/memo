# Memo — Architecture & Technical Deep Dive

This document details the technical architecture, data flow, backend and frontend components, API design, and storage layers of **Memo (Local LLM Memory Shell)**.

---

## 🏛️ 1. High-Level Architecture

```mermaid
graph TB
    subgraph Frontend["Flutter Desktop Client (localhost)"]
        UI["AppShell / Screens"] -->|Riverpod| States["State Providers"]
        States -->|Dio HTTP| API["MemoApiClient (508 lines)"]
    end

    subgraph Backend["Headless Go Server (:8090)"]
        WS["Web Server<br/>(server.go + handlers_flutter.go)"]
        WS -->|AppBridge / FullBridge| APP["app.go (2409 lines)"]
        APP -->|SQLite + sqlite-vec| MEM["Memory Store<br/>(vec0 ANN index)"]
        APP -->|sync.RWMutex| SES["Session Manager<br/>(JSON files)"]
        APP -->|subprocess| LLAMA["Llama Server<br/>Manager"]
        APP -->|OAuth2 + AES-256| SYNC["Cloud Sync<br/>(Google Drive)"]
        APP -->|HF API| MODEL["Model Store<br/>(HF download/search)"]
        APP -->|Router + Fallback| PROV["Provider System<br/>(OpenAI, Gemini, Claude...)"]
        APP -->|Tool Registry + Pipeline| AGENT["Agent Engine<br/>(Tool Calling, Permissions)"]
        APP -->|Chief + Roles| ORCH["Orchestra Mode<br/>(Multi-Model)"]
    end

    API <-->|"REST / JSON / SSE"| WS
    LLAMA <-->|"stdin/stdout"| CP["llama-server Binary"]
    PROV -->|"HTTP"| EXT["External LLM APIs"]
```

### Communication Protocol
- **Protocol:** HTTP/REST (plain HTTP, no TLS on localhost)
- **Default Port:** `8090` (configurable via `--port`)
- **Data Format:** JSON (`application/json`), Multipart for file uploads
- **Streaming:** Server-Sent Events (SSE) for LLM token streaming

---

## 💾 2. Storage Layer

### Memory Store (`internal/memory/`)
- **Format:** SQLite database with `vec0` virtual table (vector ANN) and an `fts5` virtual table (keyword search) — both require `-tags "sqlite_fts5"` at build time or they silently disable, see [CGO_FLAGS.md](CGO_FLAGS.md)
- **Search:** Hybrid — vector ANN search (O(log N) via vec0) + FTS5 keyword search (bm25), merged via Reciprocal Rank Fusion (RRF)
- **Compound queries:** Multi-topic questions are split on conjunctions (`splitCompoundQuery`) so each topic gets its own vector search instead of one diluted embedding
- **Pinned facts:** `source='explicit'`/`importance=5` rows (`GetPinnedFacts`) are injected into every prompt unconditionally, bypassing the hybrid search above entirely — populated via `/remember` or automatic background fact-detection (`extractAndPinFacts`)
- **Embedding:** Local embedding model via OpenAI-compatible API (default port 8082)
- **Limitations:**
  - Index build time on first query after write
  - ANN recall vs. speed tradeoff configurable via vec0 parameters
  - Pinned facts capped at 75 (raised from 50); a dedicated consolidation pass now dedups the pinned-facts pool itself, closing a gap where `source='explicit'` rows were excluded from general consolidation with nothing else deduping them (fixed, see `BUG_REPORT.md`/handoff.md TD-2)
  - The 4096-token memory-prompt budget (down from an unbounded ~16K) caps worst-case prompt bloat as the pinned-facts set grows (v3.3.4)

### Session Manager (`internal/sessions/`)
- **Format:** JSON files in `data/sessions/`
- **Persistence:** Written on every message (synchronous)
- **Session ID:** UUID truncated to first 8 hex chars → collision risk
- **Auto-title:** Generated from first user message content

### Config (`config/config.yaml`)
- YAML-based, loaded at startup
- Contains: llama settings, API keys, sync config, GPU config
- **Note:** Written with `0644` permissions (world-readable)

---

## 🧠 3. Cognitive Engine (RAG Pipeline)

```mermaid
sequenceDiagram
    participant User
    participant Frontend
    participant Backend
    participant Embedder
    participant Memory
    participant LLM

    User->>Frontend: Send message
    Frontend->>Backend: POST /api/send/stream
    Backend->>Embedder: Embed query text
    Embedder-->>Backend: Query vector
    Backend->>Memory: Hybrid search (vector + FTS5, RRF-merged) + pinned facts
    Memory-->>Backend: Top-K relevant memories + all pinned facts
    Backend->>LLM: System prompt + memories + history + query
    LLM-->>Backend: Streaming tokens (SSE)
    Backend-->>Frontend: SSE stream chunks
    Frontend-->>User: Render tokens
    Backend->>Memory: Save interaction (async)
    Backend->>Memory: Background fact-extraction, pin if durable (async)
```

### RAG Flow:

1. **User sends message** → Flutter → `POST /api/send/stream`
2. **Embedding:** Query is vectorized via local embedding model; long/compound queries are also split into topic segments (`splitCompoundQuery`), each embedded separately
3. **Retrieval:** Vector ANN search (vec0) + FTS5 keyword search run per segment, merged via RRF
4. **Pinned facts:** `GetPinnedFacts` unconditionally adds every `source='explicit'` memory, independent of the retrieval above
5. **Context construction:** Retrieved memories + pinned facts injected into system prompt
6. **LLM routing (priority order):**
   - **Orchestra mode** (if enabled) → multi-model workflow (chief → experts → synthesis)
   - **External provider** (if `activeProvider` set) → `provider.Router` with fallback chain
   - **Local llama.cpp** → `api.Client` pointed at local `llama-server`
7. **Streaming:** Tokens delivered via SSE, rendered in real-time
8. **Persistence:** Interaction saved asynchronously; a separate background call (`extractAndPinFacts`) checks whether the turn contains a durable personal fact and pins it if so

> **Agent mode** overrides normal flow when enabled + active provider set: `SendMessageStream` routes to `callAgentStream` which runs the LLM tool-calling pipeline.

---

## 🖥️ 4. Backend Modules

> This section documents the foundational modules in depth (line counts and known-issue notes are from earlier in the project's life and not re-verified per release). For the full current package list including everything added since — task loop, Live Mode v2, Telegram, the OpenAI-compatible gateway, gemini-sub, the desktop mascot, Code Mode sub-modes — see [`docs/DOCS.md`](DOCS.md) §4 and the file-by-file [`docs/PROJECT_MAP.md`](PROJECT_MAP.md).

### `app.go` (2409 lines)
Central orchestrator. Manages:
- LLM client lifecycle (`a.client`, `a.embeddingClient`)
- Model start/stop/swap
- Memory store init & reinit
- Session management
- Cloud sync manager
- Incognito mode toggle
- Provider config manager + router (external LLM APIs)
- Agent executor (tool calling, permissions, pipeline)
- Orchestra conductor (multi-model orchestration)

**Known issues:**
- `a.syncManager` assigned without lock → data race
- `a.store` assigned without `storeMu` at startup
- Background errors reach UI via event ring buffer (64 events) but overflow drops oldest

### `internal/webserver/server.go` (583 lines)
- Dual-mode server: `StartHTTP` (localhost) and `Start` (remote/TLS)
- Router with ~40+ handler registrations
- SSE streaming endpoint handler
- **Known issue:** `Shutdown(context.Background())` can block indefinitely

### `internal/webserver/handlers_flutter.go` (960 lines)
All Flutter-facing REST handlers:
- Chat CRUD, message send/stream
- Model management (list, start, stop, download)
- Memory management (list, delete, clear)
- GPU detection, sync settings, config updates
- Provider CRUD + test connection + active provider
- Agent mode toggle, permission response, permission CRUD
- Orchestra config (get/put)

**Known issues:** SSE handler doesn't monitor `request.Context().Done()` → orphaned streams (mitigated via context propagation)

### `internal/llama/llama.go` (462 lines)
- `llama-server` subprocess lifecycle (start, stop, monitor, wait-ready)
- GPU layer detection & configuration
- Port conflicts (`port.go`): only an engine Memo recorded as its own is stopped; when another program uses the port, the engine moves to a free one
- **Known issue:** `monitor()` goroutine accesses `s.cmd` outside lock

### `internal/llama/installer.go` (646 lines)
- Automatic `llama.cpp` binary download from GitHub releases
- Git clone + build from source fallback
- tar.gz / zip extraction for all platforms
- **Known issue:** File descriptor leak in `extractTarGzToBin`

### `internal/llama/gpu.go` (232 lines)
- GPU detection for NVIDIA (nvidia-smi), AMD (rocm-smi), Apple Metal
- VRAM calculation and layer count recommendation
- **Known issue:** `nvidia-smi` errors silently ignored → 0 VRAM → CPU fallback

### `internal/memory/store.go` + `retriever.go` + `embedder.go`
- SQLite + sqlite-vec based vector storage
- ANN search via vec0 index
- Embedding via OpenAI-compatible API
- **Known issue:** Index build time on first query after write

### `internal/modelstore/modelstore.go` (458 lines)
- HuggingFace model search & download
- Local model file management (import, delete, list)
- Download progress tracking with cancel support
- **Known issue:** Temp file leak on non-cancellation download errors

### `internal/cloudsync/sync_manager.go` + `drive.go` + `crypto.go`
- Google Drive OAuth2 authentication (loopback server)
- AES-256-GCM encryption with passphrase-derived key
- Periodic/triggered pull/push/full-sync pipeline
- Zip-based archive format for cloud storage
- **Known issues:** Weak KDF (single SHA-256), hardcoded fallback key, no timeout on OAuth exchange

### `internal/sessions/sessions.go` (262 lines)
- Chat session CRUD with JSON persistence
- Auto-title generation from first message
- **Known issues:** UUID truncation to 8 hex chars, save errors silently discarded

### `internal/identity/identity.go` + `styles.go`
- User identity management (name, personality)
- System prompt construction with memory injection

### `internal/provider/` (10 files, ~1700 lines total)
External LLM provider system:
- **`provider.go`** — `Provider` interface (`ChatCompletion`, `ChatCompletionStream`, `ListModels`) + factory
- **`config.go`** — `ConfigManager`: AES-256-GCM encrypted API keys in `data/providers.json`, machine-derived key
- **`router.go`** — Multi-provider router with fallback chain, auto-disable after 3 failures, health check goroutine
- **`openai.go`** — Full OpenAI-compatible implementation (ChatCompletion, SSE parsing, ListModels)
- **`gemini.go`** — Custom Google Gemini implementation (`generateContent`, `streamGenerateContent`)
- **`claude.go`** — Custom Anthropic Claude implementation (`x-api-key` auth, SSE event parsing)
- **`grok.go`/`groq.go`/`openrouter.go`/`ollama.go`** — Thin OpenAI-compatible wrappers (different base URLs)
- **Known issues:** Provider `Priority` field exists but unused by router; no test files

### `internal/agent/` (8 files, ~1450 lines total)
Agent execution engine:
- **`tools.go`** — Tool definition system: `ToolDef`, `DangerLevel` (Safe/Medium/Dangerous), `ToolRegistry` with 8 built-in tools
- **`permissions.go`** — `PermissionManager`: 6 policies (PromptAlways, AllowOnce/Session/Forever, DenyOnce/Forever), SHA-256 arg hashing, persistent JSON storage
- **`sandbox.go`** — `Sandbox` with path traversal protection, rate limiting (30 calls/min, 5s cooldown), command blacklist (23 patterns)
- **`pipeline.go`** — `Pipeline`: LLM → tool call → permission check → execution → result loop (max 20 iterations), event streaming via channels
- **`executor.go`** — Top-level orchestrator: `RunStream()`, `HandlePermissionResponse()`, audit log (last 1000 entries)
- **`tools/file.go`/`command.go`/`search.go`/`calendar.go`/`provider.go`/`whatsapp.go`/`websearch.go`/`selfclone.go`** — 19 built-in tools total, with path validation, backup creation, environment variable masking
- Skill `command:` tools now execute through this same pipeline and permission UI (previously declaration-only)
- Test coverage exists across the package now (`permissions_test.go`, `backup_test.go`, `tools/*_test.go`); frontend agent UI is fully implemented (toggle in Chat's top bar)

### `internal/orchestra/` (3 files, ~1000 lines total)
Multi-model orchestration (Orchestra Mode):
- **`conductor.go`** — `Conductor`: plan (chief analyzes + decomposes), execute (parallel/sequential tasks), synthesize (chief merges results)
- **`types.go`** — `OrchestraConfig`, `OrchestraTask`, `OrchestraPlan`, `OrchestraResult`, `ProgressUpdate` with streaming
- **`roles.go`** — 8 built-in roles (planner, frontend, backend, bug_fixer, reviewer, security, devops, general) with Turkish system prompts
- Retry: `callWithRetry` (rate limit + exponential backoff + jitter), `retryTask` (2 retries, 3s base delay)
- Parallel execution via goroutines + WaitGroup; sequential via dependency resolution (DAG)
- **Known issues:** Orchestra bypasses `provider.Router` (creates providers directly); chief model must support JSON output

### `internal/api/types.go` + `client.go` + `streaming.go`
- OpenAI-compatible API client types
- HTTP client for llama-server communication
- SSE parsing with thinking/reasoning extraction
- **Known issue:** `[DONE]` chunk missing `finish_reason`

---

## 📱 5. Frontend (Flutter)

### Architecture
- **State Management:** Riverpod 2.x (Notifier + AsyncNotifier)
- **HTTP Client:** Dio with SSE interceptor
- **Platform:** Flutter 3.10+ (Linux, Windows, macOS)

### Module Map

```mermaid
graph LR
    subgraph Screens
        CS[ChatScreen]
        MS[ModelStoreScreen]
        AS[AppShell]
    end
    subgraph Providers
        CP[ChatProvider]
        MP[ModelsProvider]
        SP[SettingsProvider]
        PP[ProviderListProvider]
        OP[OrchestraConfigProvider]
    end
    subgraph Core
        AC[ApiClient]
        TH[Theme]
        L10n[L10n]
    end
    subgraph Widgets
        CML[ChatMessageList]
        CI[ChatInput]
        SD[SettingsDialog]
        SW[SetupWizard]
        MB[MessageBubble]
        PC[ProviderConfigDialog]
        OC[OrchestraConfigDialog]
    end

    AS --> CS & MS
    CS --> CML & CI
    CS --> CP
    MS --> MP
    AS --> SP
    CP --> AC
    MP --> AC
    SP --> AC
    PP --> AC
    OP --> AC
    CML --> MB
    AC -->|HTTP/SSE| Backend
```

### Key Components

| Component | File | Lines | Responsibility |
|---|---|---|---|---|
| `ApiClient` | `api_client.dart` | ~600 | All REST + SSE communication |
| `ChatProvider` | `chat_provider.dart` | 192 | Message state, stream handling |
| `ModelsProvider` | `models_provider.dart` | 106 | Model list, download progress |
| `SettingsProvider` | `settings_provider.dart` | 270 | App settings, llama config |
| `ProviderListNotifier` | `provider_provider.dart` | 88 | Provider config CRUD |
| `OrchestraConfigNotifier` | `orchestra_provider.dart` | 31 | Orchestra config state |
| `ChatMessageList` | `chat_message_list.dart` | 450 | Message rendering, markdown |
| `ChatInput` | `chat_input.dart` | 283 | Text input, file attach, STT, `/orchestra` command |
| `SettingsDialog` | `settings_dialog.dart` | 2129 | 8-tab settings (incl. API Providers + Orchestra) |
| `ProviderConfigDialog` | `provider_config_dialog.dart` | 264 | Add/edit external provider config |
| `OrchestraConfigDialog` | `orchestra_config_dialog.dart` | 330 | Configure chief model + role assignments |
| `ModelStoreScreen` | `model_store_screen.dart` | 1223 | HF model search + download |
| `SetupWizardView` | `setup_wizard_view.dart` | 296 | First-run setup flow |

### Known Issues
- `AnimationController` per message bubble → severe jank with 50+ messages (fixed in v3.0.0)
- Auto-scroll yanks to bottom when reading history (fixed in v3.0.0)
- Download polling loop never cancels (fixed in v3.0.0)
- Cloud Sync UI completed; Remote Access (Tailscale) graduated out of Beta in v3.3.4 — one-click login, Funnel on by default, auto-reconnect
- Agent frontend UI (permission dialog, tool call cards, mode toggle) is fully implemented and live — the toggle sits in Chat's top bar
- Current status: see [`docs/DOCS.md`](DOCS.md) §11 / `BUG_REPORT.md` for actively-maintained bug tracking (0 open as of 2026-08-05)

---

## 🔌 6. REST API Endpoints

> This table predates several feature lines (Routines, Proactive Learning, Live Mode/TTS, Memo Swarm, Usage Stats, CLI providers, Skills, the Anthropic-compatible Developer Gateway) and is not exhaustive — see [`docs/API_REFERENCE.md`](API_REFERENCE.md) for those, or `internal/webserver/server.go`'s `route(...)` calls for the full current list (~118 endpoints as of v3.3.4).

| Method | Endpoint | Description |
|---|---|---|
| `POST` | `/api/send` | Classic message (JSON body) |
| `POST` | `/api/send/stream` | Streaming message (SSE) |
| `POST` | `/api/send_file` | File/image message (Multipart) |
| `GET` | `/api/chats` | List all chat sessions |
| `POST` | `/api/chats/new` | Create new chat |
| `POST` | `/api/chats/switch` | Switch active session |
| `POST` | `/api/chats/delete` | Delete session |
| `GET` | `/api/messages` | Get active chat history |
| `GET` | `/api/status` | System status + memory count |
| `POST` | `/api/incognito` | Toggle incognito mode |
| `GET`/`PUT` | `/api/system-prompt` | Get/update system prompt |
| `GET`/`DEL` | `/api/memory/files` | List/delete memory files |
| `POST` | `/api/memory/clear` | Clear all memory |
| `GET`/`DEL` | `/api/models/local` | List/delete local models |
| `POST` | `/api/models/start` | Start a model |
| `POST` | `/api/models/stop` | Stop running model |
| `GET` | `/api/models/status` | Model runtime status |
| `GET` | `/api/gpu` | GPU detection info |
| `POST` | `/api/models/search` | Search HuggingFace for GGUF |
| `POST` | `/api/models/download` | Start model download |
| `GET` | `/api/models/download/progress` | Download progress |
| `GET` | `/api/models/llama/check` | Check llama.cpp installed |
| `GET`/`PUT` | `/api/sync/settings` | Cloud sync settings |
| `GET`/`PUT` | `/api/config/llama` | Llama configuration |
| `POST` | `/api/image` | Read image (⚠️ arbitrary file read) |
| `POST` | `/api/embed/start/stop` | Embedding server control |
| `GET`/`PUT`/`DELETE` | `/api/providers` | List/update/delete provider configs |
| `POST` | `/api/providers/test` | Test provider connection |
| `GET`/`PUT` | `/api/providers/active` | Get/set active provider |
| `GET`/`PUT` | `/api/agent/enabled` | Get/set agent mode |
| `POST` | `/api/agent/permission` | Respond to permission request |
| `GET` | `/api/agent/permissions` | List permanent permissions |
| `DELETE` | `/api/agent/permissions` | Revoke or clear permissions |
| `GET`/`PUT` | `/api/orchestra/config` | Get/update orchestra config |

---

## 🛠️ 7. Development & Build

### Prerequisites
- Go 1.26+
- Flutter 3.10+
- llama.cpp (auto-installed by the app, or manual)

### Development (two terminals)
```bash
# Terminal 1: Backend
go run . --port 8090

# Terminal 2: Frontend
cd frontend && flutter run -d linux
```

### Build for Linux
```bash
./scripts/package_linux.sh
# Output: build_output/memo-linux-x64/
```

---

## 📋 8. Current Status

**Current version:** v5.1.0 (2026-11-20).

**Bug tracking:** [`BUG_REPORT.md`](../BUG_REPORT.md) (repo root) is the actively-maintained log. [docs/KNOWN_ISSUES.md](./KNOWN_ISSUES.md) and [docs/RESOLVED_ISSUES.md](./RESOLVED_ISSUES.md) are frozen historical snapshots from the v3.x line, kept for reference only.

**Since v3.3.4, headline architectural additions** (see `versinNote/` for full per-version detail):
- **v4.0.0** — real time-awareness in the system prompt; WhatsApp third-party conversation takeover.
- **v4.3.0** — `internal/livemode/` — Live Mode v2: native audio-to-audio voice (Google Live / OpenAI Realtime sessions), delegate/standalone modes, reconnect + transcript handling; `internal/telegram/` — a second messaging bridge mirroring WhatsApp's shape.
- **v4.4.0** — `internal/taskloop/` (large expansion) — the Self-Driving task loop: `Task.md` schema, planner/executor engine, sub-agent orchestration, escalating retry, provider-lock hardening; `internal/openaiapi/` — OpenAI-compatible sibling of the Developer Gateway; real tool-calling added for the Claude and Gemini providers; `internal/geminisub/` — sign in with a personal Google account, reach Gemini via Code Assist (Beta); `internal/remoteauth/` split out of the webserver package (bruteforce lockout, per-device tokens, JWT session tokens); `internal/browserengine/` — optional headless-browser rendering for JS-heavy pages `internal/websearch` alone can't read.
- **v4.5.0** — the desktop mascot (`frontend/lib/mascot_main.dart` + `mascot_window.dart`/`memo_mascot.dart`/`mascot_provider.dart`, a second window in the same process, driven by an app-wide activity signal in `internal/app/activity.go`/`internal/models/activity.go`); Code Mode's Plan/Auto/Build sub-modes (`Session.CodeSubMode`, `Pipeline.codeSubMode`, the `save_code_plan` tool); both Developer Gateway endpoints now key-enforced for non-loopback callers; imported skills no longer auto-activate.
- **v4.6.0** — `internal/cliproxy/` — the Subscriptions sidecar: a bundled, SHA-256-pinned CLIProxyAPI child process on loopback that turns an Antigravity / Claude / Codex sign-in into one OpenAI-compatible endpoint (`internal/app/subs.go` registers it as the `Subscriptions` custom provider; `internal/geminisub/` and `internal/claudesub/` from the earlier Beta line are deleted); per-model quota (`internal/cliproxy/quota*.go`) feeding the model picker and the `quota_exhausted`/`quota_low` stream markers (`Server.withQuotaSignals`, `internal/app/quotasignal.go`); image generation/editing for `custom` and OpenRouter providers (`internal/provider/*_images.go`); `open_app` and the interactive browser `Session` (`internal/browserengine/session.go`, `browser_*` tools, `browser_frame` SSE chunks, `/api/browser/session/*`); plain-chat streams ended by silence not length (`internal/app/stream_watchdog.go`) with `heartbeat` chunks; prompt-cache accounting across providers (`provider.Usage`, `internal/stats/`); per-chat skill activation; the Cline provider; Android/iOS targets of the single Flutter client (the `mobile/` project is retired); `internal/upstream/` and the scheduled `upstream.yml` watch of everything outside this repo that Memo depends on. Security: destructive and credential-bearing routes are now explicitly gated (`adminOnly`/`adminWrites`/`redactSecrets`), `file://` is refused by the browser session, incognito is honoured on chat-addressed sends.
- **v4.7.0** — `internal/updater/`, `internal/components/`, `cmd/memo-updater/`, `cmd/memo-sign/` — in-app updates: ed25519-signed manifests, byte-exact resumable downloads, an in-place swap with rollback, and separate engine updates; `internal/webchat/` — ChatGPT / claude.ai through a real browser window (Beta).
- **v5.0.0** — the biggest addition since the task loop:
  - `internal/mail/`, `internal/twin/`, `internal/autonomy/` — the mail engine, the Digital Twin store and the safety/decision layer (see the data flow below and [`DIGITAL_TWIN_AND_MAIL.md`](DIGITAL_TWIN_AND_MAIL.md)). The **daily briefing** is built by `autonomy.Briefer`, kept in `twin.db`, and delivered by `App.deliverMorningBriefings` through a claim-before-send ledger (`briefing_deliveries`).
  - `internal/project/` (project folders with their own memory scope, `memories.project_id`), `internal/subagents/` (chat sub-agents), skills called by name, the streamed agent loop, one chat list with a Chat | Agent start screen.
  - `internal/telemetry/` — the anonymous daily summary (on by default in official builds).
  - Local models: the engine folder is chosen by the GPU the engine really sees (`internal/llama/device_probe.go`), a Vulkan backend plugin for prompt processing and n-gram speculative decoding (`internal/llama/spec.go`).
  - The setup wizard v2 (`frontend/lib/widgets/setup_wizard_view.dart`, `frontend/lib/widgets/setup/`), whose progress is a pure function of real app state.
- **v5.1.0 (2026-11-20)** — context-efficiency, desktop reliability, and engine refresh:
  - Hybrid on-demand tool loading (`internal/agent/compact_tools.go`, `internal/app/compact_mode.go`) pinning core tools while deferring extended groups behind `load_tools` (~90% smaller starting schema), plus a compact profile for `<10k` local models and `/props` context detection for custom `llama.cpp` providers.
  - Cross-platform desktop session supervision (`internal/procjob/session.go`, `--desktop-session`/`--owned`, Windows `BREAKAWAY_OK` Job Objects, Unix process groups), native Windows tray recovery, offline bundled fonts, lazy-mounted `AppShell` tabs, and a Linux GTK/GDK clipboard warning filter (`frontend/linux/runner/gtk_clipboard_log_filter.h`).
  - Automatic `mmproj` projector download for vision GGUFs, GPU-to-CPU fallback (`--device none`), tool-powered full-length Morning Briefing (`runBriefingToolLoop`), global skill installation (`~/MemoWorkspace` separation), subscription entitlement filtering (`internal/cliproxy/entitlement.go`), `osbridge` + `KorteksOobeScreen`, Go `1.26.11`, `llama.cpp b12359` (v1.0.0 stable), `CLIProxyAPI v8.0.79`, and `gosearch/browser v0.4.0` (`WithMarkdown`).
- Backend-wide panic recovery: `logx.Recover`/`logx.GoRecover` wrap essentially every background goroutine, so an unexpected error in one no longer takes the whole process down.
- Remote access (LAN/ngrok/Tailscale) requires the access token on every request; Tailscale itself is out of Beta.

Package count has grown to 65 (`ls internal/`) and registered routes to 262 (each also served under `/api/v1/`) (`internal/webserver/server.go`'s `route(...)` calls) — the endpoint table in §6 above predates most of this and is illustrative, not exhaustive; see [`docs/API_REFERENCE.md`](API_REFERENCE.md) for the maintained list.

### Data flow: one incoming mail (v5.0)

```mermaid
sequenceDiagram
    participant W as mail.Watcher (60 s poll)
    participant S as autonomy shield
    participant G as mail.Gatekeeper
    participant T as twin.Store
    participant E as autonomy engine
    participant A as approval bridge
    participant O as owner (app / WhatsApp / Telegram)
    W->>S: new message (after the high-water mark only)
    S-->>W: blocked? kept in inbox, counted by reason code, no model reads it
    W->>G: Evaluate (contacts + structure, headers, model)
    G-->>W: category (bulk and one-time-code mail is dropped from memory)
    W->>T: record message under the linked contact
    W->>E: prepare (read-only research → draft in your style)
    E->>E: outbound DLP, independent score
    E->>A: pending action (Drafts folder + review screen)
    A->>O: notification (ids and states only)
    O-->>A: approve / cancel / never (or the undo window runs out)
    A->>A: re-check every rule, claim the send once
    A-->>W: SMTP send, recorded in the twin
```

---

> **Last updated:** 2026-11-20
> **Version:** v5.1.0
