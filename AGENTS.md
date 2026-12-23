# AGENTS.md — Memo

Memo is a local-first, privacy-focused LLM chat application with RAG memory, external provider support, and E2E-encrypted cloud sync. Designed for offline desktop use with optional API fallback.

---

## Agent Working Rules (READ FIRST, EVERY SESSION)

1. **Start of session:** read this file, then `handoff.md` (top entry = last session's state and pending work).
2. **End of session:** prepend a new handoff entry to `handoff.md` (what was done, commit status, verification results, what's next). This is how context survives between sessions and models. `handoff.md` is loaded into every session, so keep it under ~10 KB: the "Açık işler" block, the permanent warnings, and a SHORT summary of only the latest session. At the end of a session move the previous latest entry (in full) to the **top** of `handoff-archive.md` (never loaded by default — `grep -n` it only when you need an old decision or root cause), write the new short summary, and fold anything still open into "Açık işler". Never re-read the archive start to finish.
3. **Never claim "done" without running verification** (below) and pasting the actual results.
4. Plan files (`plan.md`, `PLAN_*.md`) contain step-by-step implementation plans — follow them in order, tick checkboxes as you complete items, don't improvise a different architecture mid-plan.
5. Work in small units: max 1–2 plan items per session, each with tests, verified green before moving on.
6. **Commit automatically, without asking for confirmation, once a fix/feature is verified green.** Don't ask "commit edeyim mi?" — just commit. Conventional Commits format (`fix(frontend): ...`, `feat(backend): ...`), a detailed English body explaining the *why* (root cause, what changed, what it fixes), and **never** any AI attribution / Co-Authored-By / "Generated with Claude" line, under any circumstance. **Commit frequently, not just once per finished task** — break a multi-step request into checkpoints and commit after each one once it's verified, especially right before a risky/bug-prone step (a refactor touching a hot or shared code path, a change you're not fully certain about). Finer-grained history means a bad step can be bisected/reverted without losing unrelated good work from the same session. Don't fragment so much that a single atomic change gets split into a broken intermediate commit — this is about natural checkpoints, not every file save.
7. **Code exploration:** this repo is indexed in `codebase-memory-mcp` as project `home-bugra-Documents-memo` (10k+ nodes, Go + Dart). Before grepping around for "who calls X" / "what does X call" / impact-of-change questions, use `trace_path`/`search_graph`/`get_architecture` — cheaper and more precise than reading files blind. Re-run `index_repository` if the graph looks stale against a recent diff. A live 3D view is available at `http://localhost:9749` (start with `codebase-memory-mcp --ui=true --port=9749`, stdin must stay open — see `~/.local/bin/codebase-memory-mcp.no-ui.bak2` for the pre-UI binary if the swap ever needs reverting).
8. **Zero hardcoded user-facing strings in Flutter — no exceptions, no "I'll wire it later."** Every string a user can actually see — labels, buttons, dialogs, snackbars, tooltips, menu items, on-screen error/status messages — MUST go through `L10n.t('key')`, with BOTH a Turkish and an English entry added to `frontend/lib/core/l10n.dart` in the same change, not a stub and not one language only. A key existing in `l10n.dart` is not proof the call site is actually wired to it — see the L10n Gotcha below for the exact, previously-shipped bug class this causes (keys sitting unused for a long time while widgets still called `Text('hardcoded literal')` directly, and separately, keys holding plain English text inside the Turkish map). Before claiming any Flutter change done, grep the exact files you touched for quoted literals inside `Text(`/`Tooltip(`/`SnackBar(`/`AlertDialog(` and similar — an empty result is part of "verified," not optional polish. Raw non-UI strings (log lines, exceptions that never reach a widget) are exempt; this rule is about anything a user actually reads on screen. This is a hard rule because it has been violated repeatedly despite being asked for directly — treat it with the same weight as the commit-message rule above, not as a style preference.
9. No fabrication — ever. When in doubt, say so and ask.
Never invent, guess, or assert anything you cannot ground in evidence — code, facts, file paths, function/API names, versions, error messages, or anything a user might act on.
- Don't understand the request → say "I don't understand X, can you clarify?" and stop. Never silently proceed on a guessed interpretation.
- Can't find the answer (after graph tools / grep / docs) → say "I couldn't find X" — never manufacture a plausible-looking answer.
- Low confidence / about to guess → state "I'm not certain, but…" and ask for confirmation before acting; never present a guess as fact.
- Proof obligation: every concrete claim (file path, function name, line number, API, version, behavior) you make MUST be traceable to a source you actually read or a command you actually ran. If you cannot point to the file/line or the output that proves it, you are fabricating — stop and ask. Inventing snippets, errors, paths, or "facts" is precisely the failure this rule forbids.

### Verification Commands (mandatory before any "done" claim)

```bash
# Backend (CGO is required — sqlite; -tags "sqlite_fts5" is required too, see
# "Memory / Vector Store" below — without it FTS5 silently never activates)
CGO_ENABLED=1 go build -tags "sqlite_fts5" ./...
CGO_ENABLED=1 go vet -tags "sqlite_fts5" ./...
CGO_ENABLED=1 go test -tags "sqlite_fts5" ./... -race

# Frontend (Flutter SDK is NOT in PATH on this machine)
export PATH="$PATH:/home/bugra/Documents/flutter/bin"
cd frontend && flutter analyze lib/ && flutter test

# L10n check (Agent Working Rules #8) — any new hardcoded UI string literal
# in the Flutter files this change touched? Heuristic, not exhaustive (a
# literal built via string concatenation/interpolation can still slip past
# it), but an empty result on files you actually edited is required before
# claiming a Flutter change done; anything it does flag needs a real look.
git diff --name-only -- '*.dart' | xargs -r grep -nE "(Text|Tooltip|SnackBar|AlertDialog)\(\s*['\"][A-Za-zÇĞİÖŞÜçğıöşü]"
```

Acceptable pre-existing noise: a few `use_build_context_synchronously` **info**-level findings in `flutter analyze`. Anything else new must be fixed.

---

## Tech Stack

| Layer | Technology | Version |
|-------|-----------|---------|
| Backend | Go | 1.26 |
| Frontend | Flutter | 3.10+ |
| State | Riverpod | 2.4 |
| HTTP | Dio | 5.4 |
| Markdown | flutter_markdown | 0.6 |
| Vector DB | SQLite + sqlite-vec | — |
| SQLite driver | mattn/go-sqlite3 | — |

---

## Architecture

**Two-process decoupled:** Go backend (headless REST API, port `:8090`) + Flutter desktop UI. Communication is plain HTTP/JSON + SSE streaming — no TLS.

**Bridge pattern:** `AppBridge` interface in `internal/webserver/bridge.go` decouples HTTP handlers from the `App` orchestrator. `FullBridge` extends it for Flutter-specific endpoints.

### Module Map

| Directory | Responsibility | Key Files |
|-----------|---------------|-----------|
| `internal/app/` | Central orchestrator (129 files) | `app.go`, `llm.go`, `chat.go`, `learning.go`, `whatsapp.go` |
| `internal/replcli/` | Terminal REPL client — talks to the REST API the same way Flutter does | `client.go`, `repl.go`, `sse.go`, `agent_event.go`, `clients_client.go`, `commands.go`, `editor.go`, `keys.go`, `models_client.go`, `remote_client.go`, `sessions_client.go`, `tasklist_client.go`, `color.go` (welcome panel), `l10n.go` (CLI's own TR/EN string table, separate from Flutter's `l10n.dart` — synced to the same language via backend `Identity.UILanguage`), `filematch.go` (`@` file-mention) |
| `internal/webserver/` | REST API (~50 endpoints; task loop: `/api/tasklists/*` CRUD + `/api/tasks/running` + `/api/tasks/{id}/{pause,resume,cancel,skip,inject}` in `handlers_tasks.go`) | `server.go`, `handlers_flutter.go`, `handlers_tasks.go`, `bridge.go` |
| `internal/llama/` | llama.cpp subprocess lifecycle | `llama.go`, `installer.go`, `gpu.go`, `device_probe.go` (which engine folder / GPU, `--device none`), `spec.go` (n-gram speculative decoding), `flag_probe.go` |
| `internal/memory/` | Vector store (SQLite + sqlite-vec) | `store.go`, `embedder.go` |
| `internal/project/` | Project folders: `.memo/project.json`, stable project id, root guard, per-device registry | `guard.go`, `manager.go`, `project.go` |
| `internal/database/` | SQLite connection management | `sqlite.go`, `vec_register.go` |
| `internal/provider/` | External LLM providers (9 types) | `provider.go`, `router.go`, `openai.go`, `gemini.go`, `claude.go`, `grok.go`, `groq.go`, `openrouter.go`, `ollama.go`, `llamacpp.go`, `opencode_zen.go`, `opencode_go.go` |
| `internal/cliproxy/` | The **Subscriptions** sidecar: runs CLIProxyAPI (`router-for-me/CLIProxyAPI`, MIT) as a loopback-only child process so one sign-in per vendor (Antigravity, Claude, Codex — the same accounts/quota the vendors' own CLIs use) exposes ALL of that account's models as one OpenAI-compatible endpoint. Memo carries no OAuth client of its own. From the rest of the app it is an ordinary `custom` provider named `Subscriptions` (`internal/app/subs.go`). The binary is **bundled, never downloaded at run time** (see the Subscriptions gotchas); `Binary()` refuses anything that fails the SHA-256 shipped beside it. Connect surface: `/api/subscriptions`; model switching: `/api/providers/model`. | `cliproxy.go`, `locate.go`, `run.go`, `login.go`, `accounts.go`, `models.go`, `PINNED.txt`, `testdata/fakecpa/` |
| `internal/orchestra/` | Multi-model orchestration | `conductor.go`, `roles.go`, `types.go` |
| `internal/agent/` | Agent / tool execution sandbox | `executor.go`, `pipeline.go`, `sandbox.go`, `permissions.go`, `tools.go`, `tools/` |
| `internal/cloudsync/` | Google Drive E2E encrypted backup | `drive.go`, `crypto.go`, `sync_manager.go` |
| `internal/sessions/` | Chat session persistence | `sessions.go` |
| `internal/modelstore/` | HuggingFace model search, download jobs, import | `modelstore.go`, `job.go`, `projector.go`, `import.go` |
| `internal/download/` | One large file, the careful way: resume (Range, also after a restart), idle timeout, free-space check, SHA-256 | `download.go` |
| `internal/identity/` | System prompt & persona | `identity.go`, `styles.go` |
| `internal/config/` | Configuration management | `config.go` |
| `internal/api/` | llama.cpp / OpenAI-compatible API client | `client.go`, `streaming.go`, `types.go` |
| `internal/calendar/` | Calendar event store + reminder loop | `store.go`, `reminder.go`, `event.go`, `bridge.go` |
| `internal/intent/` | Intent extraction pipeline | `extractor.go`, `filter.go`, `result.go`, `decider_factory.go` |
| `internal/proactive/` | Proactive suggestion engine | `engine.go`, `decision.go`, `matcher.go`, `pending.go`, `prompt.go`, `feedback.go` |
| `internal/observer/` | Usage pattern analyzer | `analyzer.go`, `recorder.go`, `store.go`, `pattern.go` |
| `internal/whatsapp/` | WhatsApp bridge (whatsmeow) | `client.go`, `store.go` |
| `internal/telegram/` | Telegram bridge (Bot API polling) — mirrors `internal/whatsapp/`'s shape | `client.go`, `store.go` |
| `internal/imgvault/` | Encrypts every stored picture at rest (XChaCha20-Poly1305, per-file HKDF key, master key OUTSIDE the data dir) — see the "Pictures at rest" gotchas | `vault.go` |
| `internal/whisper/` | Speech-to-text (whisper.cpp) | `whisper.go`, platform-specific files |
| `internal/skill/` | Skill system (plugin-like) | `manager.go`, `loader.go`, `types.go`, `executor.go` |
| `internal/ngrok/` | ngrok tunnel integration | `installer.go`, `manager.go` |
| `internal/tunnel/` | Tailscale embedded tunnel (tsnet) | `tailscale.go` |
| `internal/truncate/` | Token-aware context truncation | `tokens.go` |
| `internal/models/` | Shared data types | `memory.go` |
| `internal/stats/` | Persistent LLM usage-event store (tokens, speed, model) for the Settings stats tab | `store.go` |
| `internal/telemetry/` | **Anonymous daily summary, on by default in official builds (`docs/TELEMETRY.md`, `PLAN_telemetry.md`)**: report schema (allow-list), catalog normalisation, buckets, crash sanitizer, consent state, daily sender, one-time install count (`install.go`) | `schema.go`, `collect.go`, `manager.go`, `state.go`, `send.go`, `install.go`, `sanitize.go`, `notes.go` |
| `internal/taskloop/` | Self-Driving task loop (v4.4.0): Task.md parser, state machine, planning phase, 10-min rate-limit retry, sub-agent orchestrator, NotifyBus | `store.go`, `engine.go`, `taskmd.go`, `retry.go`, `subagent.go`, `notify.go`, `runtime.go`, `provider_err.go` |
| `internal/webchat/` | **Web chats (Beta):** ChatGPT / claude.ai driven through a real, visible Chromium window with a Memo-owned profile (`data/webchat/<site>`) — provider types `web-chatgpt` / `web-claude`, text only. See "Web chats" in Gotchas and `docs/WEB_CHAT.md` | `site.go` (selector tables), `page.js` (injected script), `browser.go`, `driver.go`, `provider.go`, `consent.go`, `errors.go`, `webchattest/` |
| `internal/updater/` | **In-app update (v4.7.0, `docs/plans/PLAN_auto_update.md`, `docs/AUTO_UPDATE.md`)**: ed25519-signed manifests, byte-exact resumable download, path-safe unpack, the in-place swap with rollback (`PlaceNew`/`Apply`), engine-component install (`InstallComponent`) | `sign.go`, `manifest.go`, `fetch.go`, `download.go`, `extract.go`, `swap.go`, `apply.go`, `components.go`, `pubkey.go` |
| `internal/components/` | Which version of llama.cpp / whisper.cpp / the sidecar is installed in an engine folder (marker files `LLAMA_VERSION`, `WHISPER_VERSION`, `VERSION`; downloaded copies under `<data>/components`). `ENGINES.txt` declares what each folder holds | `components.go`, `ENGINES.txt` |
| `cmd/memo-updater/`, `cmd/memo-sign/` | The swap program that ships INSIDE each Linux/macOS release; the maintainer/CI tool that makes and checks signed manifests | `main.go` |
| `internal/skills/` | `go:embed`ded built-in skills materialized to `data/skills/` at startup | `embed.go`, `memo-system/SKILL.md` |

### Flutter Entrypoint

`frontend/lib/main.dart` → `AppShell` (NavRail + ChatScreen / ModelStoreScreen / WhatsAppScreen). State management via Riverpod `AsyncNotifierProvider`. API client is a singleton via `Provider<MemoApiClient>`.

---

## LLM Routing (Priority Order)

Defined in `internal/app/llm.go` `callLLMStream()`:

1. **Orchestra mode** — multi-model workflow (if `orchestraConductor.Config().Enabled`)
2. **External provider** — `provider.Router` with fallback chain (if `activeProvider` is set)
3. **Local llama.cpp** — `api.Client` pointed at local `llama-server`

---

## Config & Data Layout

| Path | Purpose |
|------|---------|
| `config/config.yaml` | All settings (llama, sync, identity, memory, API, learning, calendar) |
| `data/memory/` | SQLite + vec0 vector store |
| `data/projects.json` | Per-device registry: project folder path → project id (+ "never set up here" flag). Never synced. |
| `data/backups/memory-pre-project-id-*.db` | One-time full copy of `memory.db` taken before the `project_id` migration |
| `data/sessions/` | JSON chat history |
| `data/models/` | Downloaded GGUF files |
| `data/providers.json` | External provider config + encrypted API keys |
| `data/orchestra.json` | Orchestra mode config |
| `data/whatsapp/` | WhatsApp SQLite message store + whatsmeow session |
| `data/calendar/` | Calendar events SQLite DB |
| `data/permissions.json` | Agent tool permission policies |
| `data/cliproxy/` | Subscriptions sidecar: `auth/` (vendor OAuth credentials CLIProxyAPI wrote — never leave this machine, git-ignored), `state.json` + `config.yaml` (loopback client key and port, 0600) |
| `~/.config/Memo/image.key` (`%AppData%\Memo`, `~/Library/Application Support/Memo`) | Master key for the sealed pictures in `data/images` and `data/generated-images`. **Deliberately not under `data/`**; `MEMO_IMAGE_KEY` (passphrase) or `MEMO_IMAGE_KEY_FILE` replace it, and a run with `MEMO_DATA_DIR` set keeps it in that dir. Never in a backup. |
| `.env` | Optional environment overrides (OAuth creds, API keys) |
| `binaries/` | Platform-specific binaries (llama-server, vec0 extension) |

---

## Development

### Quick Start

```bash
# Interactive terminal chat (starts the backend if needed, opens a REPL)
go run -tags "sqlite_fts5" .

# Headless backend only, to pair with the Flutter frontend
go run -tags "sqlite_fts5" . --headless --port 8090
cd frontend && flutter run -d linux
```

`-tags "sqlite_fts5"` is required, not optional — see "Memory / Vector Store"
below and `docs/CGO_FLAGS.md`. Without it, `mattn/go-sqlite3` silently skips
FTS5 support and memory retrieval permanently degrades to vector-only search,
with no visible error.

`memo` auto-detects whether stdin is an interactive terminal: interactive →
opens the terminal REPL (agent mode on by default, see `internal/replcli/`);
non-interactive or `--headless` → today's headless server, unchanged. If a
backend is already listening on the port, a second `memo` invocation attaches
to it instead of trying to bind again.

### Build

```bash
go build -tags "sqlite_fts5" -o memo .                # backend binary
cd frontend && flutter build linux --release         # frontend binary
./build_releases.sh                          # dist packages (tar.gz, AppImage, deb) — already tagged
```

### Testing

```bash
go test ./...                          # all backend tests
cd frontend && flutter test            # all frontend tests
cd frontend && flutter analyze         # lint
```

Ad-hoc API smoke tests: `dart run test_api_all.dart` (requires running backend).

**Real E2E tests:** `go test ./internal/e2e/...` — boots an actual `app.App`
behind an actual HTTP server on a real port (the same `NewApp -> Startup ->
StartWebServerHTTP` sequence `main.go` uses), wired to `FakeProvider` (a
scripted OpenAI-compatible fake, not a mock at the unit level) instead of a
real LLM, and drives it with a real `net/http.Client` over the real REST
API — real SSE streaming, real agent permission-request round trips, real
Self-Driving task-loop state transitions. This is what closes the "unit
tests use fakes everywhere, nothing proves the real wiring works" gap — see
`internal/e2e/harness.go`'s package doc for the design (and why it doesn't
assert on real LLM wording — script behavior, not text). Fast (whole suite
well under 2s) since nothing here waits on a real model; add new scenarios
here rather than reaching for a live backend + real API key to "just check
it works."

CI: GitHub Actions runs Go vet/test/build + Flutter analyze/test on every push/PR.

**Test flakes: reproduce under load, then measure — never "re-run until green".** A test that passes alone and fails in CI is a
race. Build the binary (`go test -race -c -o x.test ./internal/app/`), start ~12–24 busy loops (`sh -c 'while :; do :; done'`, with a
`timeout`), run it with `-test.count=150` and `TMPDIR=<dir>` (a failed temp-dir cleanup leaves its files behind), and compare a
build of the old code against the new one on the same load. Two classes already found this way: (1) a test asserting on the
*last* request a fake provider saw — the background chat-title call can arrive after it; look for ANY matching request;
(2) `TempDir RemoveAll cleanup: ... directory not empty` — post-turn follow-up work (the chat-title generation) still writing to
the session store when the test's temp dir is removed.

**Follow-up work after a turn uses `a.goBackground(...)`, and a test that runs a turn calls `drainBackground(t, a)` AFTER its last
`t.TempDir()`** (`internal/app/background.go`, `background_test.go`). Cleanups run in reverse order, so only a drain registered
after the temp dirs runs before they are removed. `Shutdown` waits for the same work (2 s) after cancelling the lifecycle context.
Never use `goBackground` for the long-lived servers/loops started in `Startup` — a wait on those would never return.

**Upstream watch** (`.github/workflows/upstream.yml`, every 6 hours + manual): credential-free probes of everything outside this
repo that Memo depends on — the vendors' API/OAuth endpoints (expected answer is a *refusal*, which still proves address, error
shape and no block), the Antigravity update manifest CLIProxyAPI reads, the pinned CLIProxyAPI release (assets and digests still
match `PINNED.txt`; R2 copies match the pin; the real linux binary, run through `cliproxy.Manager`, still honours our config, key
gate and login flags), and Memo's own `data.memocpp.com` scripts/archives. Probe table: `internal/upstream/upstream_test.go` and
`internal/cliproxy/upstream_test.go`, both behind `-tags upstream` so normal CI never touches the network. **DRIFT** (a
conclusive answer that is not the one Memo was built against) opens/updates one `upstream-drift` issue and closes it when a run
is clean; **inconclusive** (429/5xx/Cloudflare challenge/network) never alarms alone; a newer CLIProxyAPI opens an
`upstream-notice` issue. Issue logic lives in `scripts/upstream_report.sh` (try it with `DRY_RUN=1`). When a probe moves
legitimately, change it in the same commit that adapts Memo. `vendor-cliproxy.yml` (manual) re-verifies the pinned release and
can publish it to R2.

### Release

Never release from memory — use the **memo-release skill**
(`.claude/skills/memo-release/SKILL.md`). It carries the full checklist:
seven version locations, EN+TR release notes, per-platform build commands,
the versioned→generic artifact rename for `data.memocpp.com`, and the
`version.json` update beacon that must be bumped LAST.

### Checkpoint / pre-release tags (lightweight, NOT the same as a release)

Separate from the full release process above — this is for snapshotting a
point in history (e.g. to hand a build to friends/testers) without going
through version bumps, changelog files, or the data.memocpp.com/
version.json publish targets. Added 2026-07-21 (`b50f481`, tag `v3.2.1`).

**How it works:** `build-linux.yml`/`build-windows.yml`/`build-macos.yml`
each trigger on `push: tags: ["v*"]` (in addition to their existing
main/PR/`workflow_dispatch` triggers) and, only when the ref is actually a
tag (`if: startsWith(github.ref, 'refs/tags/')`), run a final step that
publishes that platform's built zip to a GitHub **pre-release** via
`softprops/action-gh-release`, found-or-created by the tag name — all
three platforms' independently-running jobs converge on the same release
instead of each creating their own. Ordinary pushes to `main` and PR builds
are completely unaffected (that step never runs for them).

**To cut one:**
```bash
git tag -a v<X.Y.Z> -m "short description of this checkpoint"
git push origin v<X.Y.Z>
```
That push is what triggers the three builds — nothing else is needed. The
GitHub release itself is created empty (no notes) by whichever platform's
job finishes first; set notes afterward once at least one job has
completed its publish step:
```bash
gh release edit v<X.Y.Z> --notes "..."
```

**The tag name is independent of the app's embedded version** (the
`version` file / `/api/version`) — a checkpoint tag does not need to match
whatever `version` currently says, and nothing enforces that it does. This
is deliberately looser than the numbered-release process, which is exactly
why it must never be treated as a substitute for one.

**Hard rule: never push a tag matching `v*` without the user explicitly
asking for it in that specific moment.** Pushing one is a real, visible,
somewhat irreversible action — it immediately triggers CI on three
platforms and publishes a public GitHub pre-release with downloadable
binaries. This must never happen proactively, as a side effect of some
other task, or because a past request seemed like a standing instruction —
confirm every single time before tagging or pushing a tag.

---

## Gotchas (project-specific traps — violating these causes real, shipped bugs)

**Paths & data**
- All data paths go through `config.DataPath()`. Never hardcode `data/` — on Windows data lives in `%ProgramData%\Memo\data`.
- The installed CLI lives at `~/.memo/bin/memo` (one level deep): lookups for bundled files must also check the **parent** of the executable's directory. REPL debug log: `~/.memo/data/repl.log`.
- Windows path bugs in Flutter: always `package:path` (`p.join`, `p.basename`) — never `split('/')` or `'$a/$b'` string concat.

**Concurrency & architecture**
- SQLite writes go through `database.DB.Write()` (serialized write loop) — never call `ExecContext`/`Exec` directly on the DB; it corrupts the single-writer design.
- The app has **one global active chat** and a global agent-mode flag. `App.SendMessageStream` writes to whatever chat is currently active. Automated callers target a chat **by ID** instead: `App.SendMessageStreamTo(ctx, chatID, msg)` / `SendMessageStreamToAsAgent` (no `SwitchChat`, no global-flag flip). The Self-Driving task loop's worker goes through `SendMessageStreamTo` under `a.taskloopRunMu`, which now only **serializes task-list worker turns against each other** (two lists interleave item-by-item rather than racing the global `a.streamMu` single-flight). In Flutter, don't trust `activeChatIdProvider` blindly — pass explicit chat IDs.
- `a.client` and `providerRouter` are swapped at runtime (model/provider changes during active streams) — always take `clientMu`/`providerMu` before touching them. **Exception — the Self-Driving loop (v4.4.0):** a running task list carries its **own** `agent.Executor` + provider `Router` snapshot (`taskRunConfig` on `ctx`, see `internal/app/tasklist_run.go`); `callAgentStream` uses it when `taskRunConfigFromCtx(ctx) != nil` and is otherwise byte-for-byte unchanged. Self-heal (`healTaskProvider`) and planning-time self-config mutate **that** snapshot only — never `a.activeProviderName`.

**Streaming / SSE**
- Timeout contract (revised 2026-09-29): a plain-chat stream is ended by **silence, not length** — `internal/app/stream_watchdog.go`: `streamIdleTimeout` 300s with no chunk (this also covers the wait for the first token), plus a 30-min `streamTotalCap` backstop; a watchdog end is reported as a ⏱️ timeout (partial text kept), never as the user-stop marker. The old single `context.WithTimeout(ctx, 300s)` was a TOTAL deadline and cut still-arriving long replies at 300.0s, saved as "⏹️ Cevap durduruldu." (reproduced live). Agent turns keep `AgentMode.TurnBudgetSecs` (1200s, three times that in Code Mode; `internal/app/turn_budget.go` — the ctx carries the reason, so a turn that runs out of time says so instead of "stopped"). `streamSSE` writes a `finish_reason:"heartbeat"` chunk (empty content) after 10s of silence, so every frontend SSE consumer's 300s `Stream.timeout` is an **idle** timeout that heartbeats keep resetting — a per-call option on the streaming request, NOT Dio's global `receiveTimeout` (that stays 120s; commit `2abf8dd`). New SSE consumers must skip `heartbeat` chunks (content is empty, so an unknown-marker default branch is harmless) and should call the notifier's `_timingTouch()` so the progress line's "no word from the server" warning stays accurate.
- **Stopping a turn must keep what the user saw.** An agent step writes next to its tool calls, so the reply text is usually still empty at stop time: `drainAgentStream` falls back to `agentEventLog.liveText()` (the step being written; narration deltas are live-only otherwise) and `persistInterruptedTurn` → `recordStoppedTurn` keeps tool events + thinking on the saved message instead of the bare "⏹️ Cevap durduruldu." (`TestAgent_StoppingATurnKeepsWhatItAlreadyDid` drops a real connection). Flutter: `stopStreaming` snapshots the overlay into `_stoppedSnapshot` BEFORE clearing it and `_settleStoppedTurn` shows it at once, swapping in the server's copy when it exists (the server records a stopped turn a moment AFTER the connection closes).
- **A turn belongs to its chat, not to the connection that started it** (`internal/app/chat_turns.go`). The chat handlers run every turn on `BeginChatTurn`'s context (off the request, on the app's lifecycle) and read its stream to the end after the client left (`streamChatTurn`), so opening another chat or losing the connection stops nothing. Stopping is ONE explicit call, `POST /api/chats/stop {chat_id}` → `StopChatTurn`: ordinary, agent, attachment, queued, Telegram/WhatsApp, sub-agent review and Claude Code/Codex turns. A new kind of turn registers itself there (`stoppableStream`); a new client that wants "stop" must call it — closing the stream is not enough (`replcli.Client.SendStreamWith` does it when its ctx is cancelled). `GET /api/chats/turn?chat_id=` says whether a chat is working and which permission question is open; streamed turns wait 10 minutes for that answer (`agent.WithPermissionWait`), every other surface 60 s. Exception: Incognito turns end with their connection, because nothing of them is saved. In Flutter `stopStreaming()` is the stop button and `detachStream()` is a chat switch.
- **Whether a turn is private is decided once** (`withPrivacyDecided`, `internal/app/incognito_turn.go`) and read from the ctx (`isPrivateTurn`). Never read `a.isIncognito` in code that runs during or after a turn: the switch may have moved, and a background turn (Telegram, task loop) is never private.
- SSE `finishReason == 'agent_event'` chunks carry JSON tool events — render as badges, never as raw text; parse defensively (payload may be malformed).
- **Any "is this stream still in-progress" flag (`isSendingProvider` etc.) must be touched by *every* code path that can end that stream** — every `return`/error/timeout branch in `callAgentStream`/`callLLMStream`'s provider and local-model loops (`internal/app/llm.go`), not just the happy path. A branch that just logs/records an error and `return`s without sending a terminal SSE chunk leaves the frontend waiting forever with no explanation. Grep for every branch of a stream-producing function before declaring a streaming bug fixed — a fix in one branch doesn't mean the sibling branches got the same treatment (this is exactly how the 2026-07-14 "durdur" button saga went three rounds: the first fix covered a `select`-race, a second covered a `ctxDone` branch, and neither was the actual live bug — see below).

**Token accounting / prompt cache (2026-09-27)**
- **`provider.Usage.PromptTokens` is always the FULL input — cached tokens included — and the providers do NOT agree on that.** OpenAI-compatible APIs report `usage.prompt_tokens_details.cached_tokens` as a *subset* of `prompt_tokens`; Anthropic reports `cache_read_input_tokens`/`cache_creation_input_tokens` *alongside* `input_tokens`, so its `input_tokens` **shrinks as the cache performs better**. `claude.go`'s `toUsage()` adds both back in. Copying `input_tokens` straight through (what the code did until this date) meant a turn whose 8k system+tool prefix came entirely from cache was recorded as a few hundred prompt tokens — caching made the input look *smaller* instead of cheaper, and the stats under-reported exactly the turns where it worked. Every new provider parser must normalize to the OpenAI reading.
- **The two dev gateways need OPPOSITE treatment at their boundaries, and getting it wrong misprices a client's own cost math.** `internal/anthropicapi` claims to *be* the Anthropic API, so `anthropicUsage()` un-normalizes: `input_tokens` back down to `FreshPromptTokens()`, with both cache keys emitted separately (omitted when zero). `internal/openaiapi` needs no arithmetic at all — OpenAI's subset semantics already match `provider.Usage`. A normalization change in the provider layer silently changes the gateways' outward contract; check both when touching `Usage`.
- **A zero cache figure means "the provider reported nothing", NOT "nothing was cached" — never present it as a measured 0% hit rate.** The local llama-server reuses its KV cache on every turn (`--cache-reuse 256`, plus the deliberately cache-friendly prompt layout in `buildMessagesForSession`: the time block and working-set digest ride on the *current user message*, not the system prompt, so everything before it stays byte-identical turn to turn) and reports nothing at all. An OpenAI-compatible backend that caches automatically but omits `prompt_tokens_details` is indistinguishable over the wire from a genuine miss. Rows recorded before this feature contribute zero by construction. `UsageStatsSummary.hasCacheReporting` is what the UI branches on; the stats tab says "not reported" instead of drawing an empty bar.
- **Retrieved memories ride on the CURRENT USER MESSAGE, never in the system prompt (2026-10-14).** The block depends on the message, so as part of the system prompt it changed every turn and invalidated the provider's prefix cache and the local KV cache for the whole conversation after it. `buildMessagesForSession` passes `nil` memories to `BuildSystemPrompt` and appends `identity.BuildMemoryBlock(...)` to the user message (with the time block and working-set digest); the gauge counts it apart (`noteContextSnap`'s `memoryTokens`). `TestIntegration_SystemPromptIsByteStableAcrossTurns` guards it. Other `BuildSystemPrompt(memories, ...)` callers (live mode, dev gateway) are unchanged. Claude tool turns also put a rolling `cache_control` breakpoint on the newest message block (`markRollingCacheBreakpoint`), so each agent iteration re-reads the turn so far at the cached price.
- **Prompt caching is only requested on tool-carrying (agent) turns, and that is deliberate (BUG-SCAN15).** A plain chat turn rebuilds its system prompt with a freshly retrieved memory block appended *last*, so a breakpoint there scores ~0% hits while still paying the 1.25x cache-write premium on a multi-KB prompt. If you ever want plain-chat caching, the fix is to split the system prompt into a stable prefix block and a volatile memory block — not to move the gate.
- **An unknown request field gets a retry-and-latch valve, not a hostname allowlist.** `stream_options.include_usage` (openai.go) and `cache_control` (claude.go) are both attempted everywhere and withdrawn on refusal, latched per provider instance for the process. Trigger is **400/422 only** — a 401 is the key, 404 the route, 429 the quota, 5xx the server, and retrying on those both doubles every failed request and disables the feature for the session because of an expired key. If the retry also fails, report the **original** error and don't latch. This replaced claude.go's old `strings.Contains(baseURL, "anthropic.com")` gate, which silently gave custom-anthropic proxies no caching at all.
- **The OpenAI `include_usage` chunk arrives AFTER the `finish_reason` chunk and carries an EMPTY `choices` array.** `processSSE` used to `return` on `finish_reason` and `continue` on zero choices — between them, the usage chunk could never be seen. The terminal `Done` is now held back until the usage chunk / `[DONE]` / end of stream, under a 2s watchdog that closes the body (net/http supports `Close` concurrent with a blocked `Read`); a scanner error while a finish is pending is deliberately **not** surfaced, or the watchdog would turn a complete answer into a visible failure. Every consumer of a `StreamChunk` channel stops reading at the first `Done`, so usage must ride **on** that chunk — a later chunk is discarded.
- **A plain chat turn only reaches the provider's SSE path when agent mode AND web search are both off.** `routeStream` sends a web-search-enabled turn through `callWebSearchAgentStream`, which is the same native tool-calling machinery agent mode uses — i.e. non-streaming `ChatCompletion`. Cost a debugging round in the e2e suite; `Harness.SetWebSearchEnabled` exists for it.

**Agent loop: live streaming, narration and the context budget (2026-10-18 — `docs/plans/PLAN_agent_streaming.md`)**
- **The loop streams.** `Pipeline.callModel` (`internal/agent/pipeline_stream.go`) uses `ChatCompletionStream` when the provider has it (optional `AgentStreamProvider`; `Router`, OpenAI-compatible, Claude, Gemini all do) and rebuilds the same `ChatResponse` a blocking call returns. Streamed providers hand over complete `ToolCalls` + `Native` on the TERMINAL chunk (`provider.StreamChunk`), so no consumer sees a half-built call. OpenAI-style tool-call fragments are glued by `toolCallAssembler` (a new non-empty id under a reused index starts a new call — some gateways number every call 0; arguments stay a JSON *string literal*, the shape a blocking response decodes to, which `fixJSONArgs` and the replay both expect). Claude blocks are rebuilt from `content_block_*` events and the signed thinking blocks come back as `Native` exactly when the blocking path would set it. A fake server that answers `stream:true` with plain JSON is not a server that exists: the e2e `FakeProvider` and the long-session fake now stream.
- **Fallback is narrow on purpose:** a stream that cannot start because of a 400/422 that is NOT a context overflow, or a stream that carries nothing at all, is retried once as a blocking call and the turn stays blocking (`noStream`). 401/429/5xx are never retried (it would double every failed request). `looksLikeContextOverflow` keeps "prompt too long" from being mistaken for "streaming unsupported".
- **Narration is events, not Content.** What the model says next to its tool calls is `EventNarration` (whole text, emitted BEFORE the tools of that step so the saved order is text → tools); pieces of it while it streams are `EventNarrationDelta`, live-only and emitted only when the turn asked via `agent.WithLiveNarration(ctx)` (set for interactive `callAgentStream` turns only — WhatsApp, routines, sub-agents and the task loop store/forward every event and must not get one per token). A step with no tool calls is the final answer and still travels as ONE ordinary Content chunk, so every consumer and the saved message are unchanged. The audit log (`Executor.logEvent`), `agentEventLog` and the working set skip narration. Flutter: `narration_delta` → `streamingNarrationProvider`, `narration` moves it into `streamingAgentEventsProvider`, final content replaces it; `buildTimeline`/`foldAgentEvent` (`lib/models/agent_timeline.dart`) render live and saved turns identically. The terminal REPL does not show narration yet.
- **The in-turn context guard never touches the seed and counts real tokens** (`internal/agent/context_compact.go`). The old guard dropped the OLDEST messages (= the user's request and earlier chat in a long turn) and ignored tool-call arguments, so a 55-step turn forgot its task and then hit the provider's hard limit (400, `~/.memo/backend.log`). Now: size = the provider's prompt-token count from the last call + an estimate of what was added since (full estimate when no usage is reported); over `maxTokens` → old tool OUTPUTS become one-line stubs, oldest first, down to 60% of the budget (one compaction buys many steps; the provider's prompt cache is rebuilt once, not every step), then huge string ARGUMENTS of old calls (valid JSON either argument shape), and only last resort whole old exchanges, never the newest. Every call keeps its result. The drop note rides on the first remaining tool result — NEVER a new user-role message (read as the latest instruction; found by a live run) and never assistant-role. A "prompt too long" 400 is recovered by compacting to half and retrying (twice at most).
- **The ceiling is `agent_mode.context_budget_tokens` (default 200000), not 75% of the window.** A 1M window used to mean ~786k tokens carried and re-billed on every step. `maybeCompactHistory` (between turns) measures against the same ceiling. Changing the number: `Executor.SetContextBudget` is wired from config at startup only.
- **`AGENT-CONTEXT` is the measuring stick:** `iters`, `first_prompt_tok`, `last_prompt_tok`, `total_prompt_tok`, `cached_tok`, `compactions`, `streamed`. `cmd/fakeprovider` has `[[narrate TEXT]]` (text before a tool call) for exercising narration against a real `memo --headless`.

**Permission questions, commands that leave the project, undo (5.3)**
- **`tools.AssessCommand` (`tools/commandscope.go`) decides whether a shell line is asked about although commands normally run** (Build, session-wide yes, prefix rules). It reads the line like bash (quotes, braces, globs, heredocs, groups, every folder a `cd` may lead to) and answers "ask" when unsure. Change it only with a case in `commandscope_test.go`, the harmless twin included; a missed bypass is worse than one question too many. It is a guard, not a sandbox.
- **An answer has a scope.** `RememberScope` decides what "always" may cover and the event says it (`remember`); `grantedPolicy` cuts anything wider down to once. `run_command` rules hold the command, all new rules the project. A stored deny beats auto-permission and bypass. Only a person's yes (or that exact stored command) sets `tools.WithCommandApproved`.
- **No answer is not a refusal and not an error:** `ErrPermissionTimeout` tells the model and the loop goes on. The wait is 60 s until a client calls `/api/agent/permission/seen`; the client counts down from that answer, never from its own constant. `agent.WithPermissionPause` keeps the wait out of the turn budget (`internal/app/turn_budget.go`).
- **A failing `PreviewFn` means the call would fail too**, so nobody is asked and the model gets the error. A new preview must keep that true.
- **File tools back up through `BackupScope`** (`Begin` / `Create` / `Finish`), which records the chat and the state left behind; undo compares that state and never overwrites a file that changed since. `internal/agent/changes.go` reads one turn out of the same record (`file_changes` event → the Changes card, `/api/agent/changes`); an event replaces the earlier one of its `turn_id`, in the saved message too.
- **A blocked command is about the program, not a word** (`tools/commandblock.go`): rules look at the start of each simple command; only a line that hands text to something that runs it (`runsText`) is searched for words. Loosening or adding a rule needs both sides in `commandblock_test.go`: what must run and what must not.

**The terminal REPL is a second CLIENT of a shared backend (2026-10-18 — `docs/plans/PLAN_cli_coding.md`)**
- **The backend's flags are global and belong to whoever else is using it.** Agent mode, auto-permission, the web-search toggle and the ACTIVE CHAT are backend-wide; the desktop app and the REPL share one backend. A REPL that wrote any of them moved the desktop app (Shift+Tab flipped its auto-permission, `/web` its web toggle, opening a chat replaced its open chat). Rule: **a client that wants its own setting sends it with the request; it never writes a global.** `POST /api/send/stream` takes `options:{auto_permission, web_tools}` → `agent.WithClientOptions` → the pipeline (`autoPermissionOverride` decides in BOTH directions — an explicit `false` still prompts while the global flag is on; `web_tools:false` hides `web_search`/`fetch_page` and refuses them if named). No options = exactly the old behaviour (the desktop app sends none). A new per-client setting goes through `ClientOptions`, not a new global.
- **Chat creation also touches a global:** `sessions.Manager.NewAgentChat` makes the new chat the active one, which moved the desktop app. `POST /api/agent/chat {"activate": false}` (optional bridge interface `agentChatNoActivate`) creates it without; the REPL sends it. Found only by running the real REPL next to a simulated desktop app — unit tests had passed.
- **A CLI command must not edit `config.yaml` while a backend runs.** The backend keeps its own copy and writes the whole file at every save (a paired phone alone causes one a minute), so the edit is gone. `memo config set` goes through `PUT /api/config/key` (`App.SetConfigKey`, `config.SetKey`) and touches the file only when nothing answers. For a mere read use `os.ReadFile`: `config.Load` creates and repairs the file.
- **The terminal's language is `replcli.ResolveLanguage`:** `--lang`, `Identity.UILanguage`, the system locale, English. Turkish is only ever exactly `"tr"`; an empty `UILanguage` means nobody chose, not Turkish. The app passes on an explicit choice once (`LocaleNotifier.shareChoiceWithBackend`), never its default.
- **What the permission question shows is a security boundary** (`describeToolCall`, `tool_preview.go`): a command and a path are never shortened, everything left out is counted, control characters are printed as codes.
- **REPL session state is local** (`session.autoPermission` default off, `session.webTools` default on) and sent every turn (`Client.SendStreamWith`). `activateChat` does not call `/api/chats/switch`; history is read by `chat_id` (`Client.MessagesFor`); `-p`, `-chat -list` and `-memory` follow the same rule. The explicit `memo agent on|off|auto` subcommands DO drive the global flags — that is their job.
- **The REPL is for coding.** Every chat it makes is an agent chat in Code Mode (`resolveCodeMode`: a chat with a project path), web tools start on, `/session` lists project chats only (the desktop's Code Mode chats too), plain conversations stay in the desktop app.
- **Skills are per chat and are switched on by CALLING them (desktop app).** There is no toggle: `skillsForTurn` (`internal/app/skill_invoke.go`, called at the top of `sendMessageStreamCore`, BEFORE `buildMessagesForSession`) finds the call in the message — `/slug` ("Pair Programming" → `/pair-programming`, the slug the Flutter `/` menu inserts; `skillSlug` exists in Go AND Dart, keep them identical), the name next to the word skill/beceri/yetenek, or an unnamed ask ("gerekli skilleri kullanarak" → word-match pick, no model call) — and adds it to `Session.ActiveSkills`, so the turn that called it already carries its instructions. It streams/saves a `skill_used` agent event (ctx → `withSkillEvents` in `finishStream`/`recordStoppedTurn`). Agent turns also have the `use_skill` tool (no name = list). A bare skill name is NOT a call: it must sit right next to the word skill/beceri/yetenek (`plan` is a name and a word), `/plan/x.go` is a path, and a question about skills is not an ask. Detection never runs for turns nobody typed (`withoutSkillCalls`: routines, live-delegate; task-loop turns via `taskRunConfigFromCtx`), and `use_skill` loads GLOBAL skills only — a project skill came with a cloned repo and only the person's own `/name` may switch it on. A call that cannot take effect (Minimal Mode sends no skill text; the chat's list could not be saved) is streamed/saved as `skill_skipped`, never as `skill_used`. Match text goes through `normSkillText` (Turkish İ → i) and the slug rule is mirrored in Dart `skillSlug` with shared test vectors; `handleSkillCommand` only owns `/skill`, `/skill:…`, `/skill <word>` — `/skill-builder` is a skill call. Not wired: messages sent together with an attached picture/file. Code Mode puts the active ones into the prompt and the tools (`/api/skills/active?chat_id` reads/writes the list). In the terminal REPL, `/skill` and the skill rows of its `/` menu still change only the REPL session's own chat. **Live rendering:** thinking is dim under `✻`, `narration_delta` prints the step's text live, the final answer is the last step's text (printed once — `session.textStreamed`), every finished tool call leaves one `✓/✗ tool summary` line. Test a REPL change in a pty against a running backend (python `pty`), and wait ~3 s after a reply before sending keys: the REPL polls memory for ~2.4 s and drops keystrokes meanwhile.

**One chat list: Chat | Agent on the new-chat screen (2026-10-19)**
- **The Agent tab is gone; an agent chat is a chat with a `ProjectPath`.** `app_shell.dart` keeps an empty `SizedBox` at IndexedStack index 1 only so the other tab indices (Models 2, Calendar 3, Dev 5, Swarm 6, `activeTabProvider` consumers) do not move; `_handleTabChange(1)` lands on Chats; the tour targets keys 0/2/3. `agent_screen.dart` was deleted — what only it had (Code Mode toggle, Tasks button) is in `ChatTopBar` for agent chats (`widgets/agent/code_mode_toggle.dart`), the project chip no longer depends on the app-wide agent switch, and chats are marked with a robot icon in the list and next to the title (`agent_chat_marker`).
- **The kind of a chat is decided before its first message and never changes.** Every new chat starts plain; the new-chat screen (`widgets/new_chat_landing.dart`, shown when the chat is empty, not CLI/task/streaming/live) has a Chat | Agent pill. Agent only marks the chat pending (`pendingAgentChatsProvider`); picking a folder calls `POST /api/chats/project {chat_id, project_path}` (`Manager.SetChatProjectIfEmpty`: empty chat only, `ErrChatNotEmpty` → 409; `""` turns it back into a plain chat; the default titles follow), after which the backend treats it as an agent chat (forced agent + Code Mode, per call). Sending in Agent mode without a folder opens the folder dialog first (`ChatInput.beforeSend`).
- **The page has ONE `ChatInput`, held by a `GlobalKey`, so the draft/focus survive the move from the middle of the screen to the bottom — and the text field inside it is keyed too** (`_fieldKey`): it sits at a different place in the tree in the stacked and single-row layouts, so it was re-created (draft and keyboard connection lost) whenever the layout changed shape, a resize across the narrow breakpoint included. Same bug class as the `@` popup: a conditionally inserted/moved unkeyed sibling re-creates what follows it. A test for this must compare the `EditableTextState` instance, not `hasFocus`.
- **A deleted chat reaches the server only when "Undo" is over** (`chatDeletionProvider`, about 7 s). Every list of chats must leave out the ids in it; `switchTo` and sending a message take a chat out of it again. `/api/chats` stays in order of last use although chats can be pinned (the REPL and the app's start take its first entry for the latest chat): the sidebar puts pinned ones on top itself.
- **Auto-approve and Orchestra are switched through `switchAutoApprove` (`widgets/agent/auto_approve.dart`) and `switchOrchestra` (`widgets/orchestra_switch.dart`), never through the provider directly**: those two say what it means before it is turned on. Shift+Tab belongs to the composer only; app-wide keys go through a `HardwareKeyboard` handler (`AppShell._handleKey`, Ctrl/Cmd+K), because a `Shortcuts` widget hears nothing while no child has the focus.
- **Agent chats are titled from the person's first words, with no model call** (`App.nameCodeChat`): Code Mode skips the LLM title call on purpose (no Memo-initiated side calls), so every agent chat used to stay "Agent Chat". Leading `@file` mentions are dropped; only the placeholder is replaced (a name the person gave stays).

**Project folders: `.memo/`, project ids and project-scoped memory (2026-10-19 — `docs/plans/PLAN_project_folders.md`, in progress: P0+P1 done)**
- **`~/.memo` is Memo's own install dir**, and a project's `.memo/` has the same name. `internal/project.Guard` refuses the home folder and every parent of it, anything inside Memo's install/data/config dirs, system folders, and any folder whose `.memo` has `bin|binaries|data|config` (an install look-alike). A `.memo` without a valid `project.json` (`kind:"project"` + `p_…` id) is *foreign* and is never written to. Never bypass `Guard.Check` to "just create the folder"; an update or uninstall of the install would delete project files (and the reverse).
- **The project id lives in `<root>/.memo/project.json` and travels with the folder**; `data/projects.json` (per device, never synced) maps path → id, hands out a *pending* id before the folder is set up (`Init` writes that same id), detects a move (old path gone → same id) and a copy (same id in a second live folder → the copy gets a new id). `Manager.Open` never creates `.memo`.
- **Memory is partitioned by `memories.project_id`; `''` is the general pool** (everything from plain chats and everything saved before this feature). `memory.Scope` is a *required* argument of every chat-path Store method, so a forgotten scope is a compile error: `AllProjects` (plain chats, memory screens: read every pool, write the general one), `ProjectScope(id)` (project chats: only that pool), and the **zero value `Scope{}` = general pool only** (fail-closed — it can only see less, never more).
- **A project chat never sees the person's general memory, pinned facts, name, learned style notes or custom persona text** (`Identity.BuildProjectSystemPrompt` / `BuildProjectMemoryBlock`), mood is neither injected nor fed, no fact extraction, no decision-model call. `App.memoryScopeForChat(chatID)` is the single place that decides; a project chat whose project can't be identified gets **no memory (ok=false), never the general pool**. The Live Mode background chat has `ProjectPath = home` on purpose and is treated as a plain chat. Re-resolved every turn so `change_directory` switches pools; `Session.ProjectID` is recorded (and cleared whenever `ProjectPath` changes).
- **sqlite-vec's KNN query shape is fragile — never add a WHERE to it.** The project is selected and checked in the Go loop (`vecSearch`), and a *project* scope skips vec0 entirely: `goSearch` scores that project's own rows exactly in SQL-filtered Go (bounded by `goSearchMaxCandidateRows`), because a global top-K would crowd a small project out. Save-time duplicate checks and merge/dream are per pool (`generalOnlySQL()` keeps consolidation in the general pool); a duplicate in another pool must never suppress a save.
- **The `project_id` migration is additive and snapshot-first** (`migrateProjectColumn`): `ADD COLUMN … DEFAULT ''`, idempotent, preceded by a full copy of `memory.db` into `data/backups/memory-pre-project-id-<ts>.db` (needs `StoreConfig.SnapshotDir`; both `NewStore` call sites in `app` pass it). If that copy can't be written the migration is *skipped* and `ProjectScopeAvailable()` is false: ordinary chats behave exactly as before, project chats get no memory. INSERT statements are unchanged — a project write is the same INSERT plus `attachProject` (`UPDATE … SET project_id`) in the same tx, so an older binary reading/writing the migrated file still works (its rows land in the general pool).
- **Project memory does not depend on Code Mode, and nothing in project folders is behind Beta (changed 2026-10-19).** Code Mode used to have no memory at all; it only strips what is *personal* (persona, mood, time block, background LLM calls), and a project's own pool is not personal, so `memoryAllowedFor(sc, code)` is `sc.InProject() || !code`. The Memory switch (`GetMemoryEnabled`), `taskMemoryDisabled` (Self-Driving "task memory" off: no read AND no write, `finishStream` checks it) and Minimal Mode still apply. A project turn makes no extra LLM call (no title, mood, decision or fact extraction) and stores only a 1500-char excerpt of the reply (`projectReplyStoreChars`). A plain chat pinned to Code Mode still has no memory.
- **Memo never destroys a memory a person cannot see and bring back.** Every delete but `ClearAll` is `Store.retireRows` (`internal/memory/lifecycle.go`): the row keeps its text, loses its index rows, gets `deleted_at` / `deleted_reason` / `replaced_by` / `change_id` and is purged 30 days after the *deletion*. Never set `pending_deletion` by hand and never `DELETE FROM memories` anywhere else. Background code may merge or replace only what `machineMade` allows (tags written by Memo, `user_edited = 0`); Dream (`dream.go`) acts only on line numbers the model names and discards the whole answer when the closing `END` is missing.
- **A memory without a vector is normal, not an error.** Saves never fail because of the embedding model; `BackfillEmbeddings` fills `embedding IS NULL` later. `_metadata.embedding_model` says which model file the vectors came from: another one drops and rebuilds them, and a store opened without a model name (the placeholder on the chat client) neither compares nor writes vectors. `MinSimilarity` is a plain cosine on both search paths.
- **All pinned facts are ranked for a prompt, never "the newest N"** (`rankPinned`: cosine plus shared words, words alone without a model). `mergePinnedFirst` drops every other pinned row, so a LIMIT in front of the ranking makes old facts unreachable. Turkish endings: `memcmd.SameWord` in Go, `ftsStem` prefixes in FTS.
- **`memories.session_id` is the chat a memory came from** (`Scope.InChat` at the write; never part of what a read may see). `ForgetChat` and `UndoLearned` only touch `machineMade` rows. What a person deleted is not learned again (`RejectedFacts`).
- **Learning facts never delays a message** (`internal/app/memory_learn.go`): on a compact local window the texts wait, bounded and in memory only, until the model has been idle for three minutes; `noteChatTurn` cancels a running extraction and the texts go back into the queue. An item is never sent to another provider than the one it was said to.
- **"Remember …" / "forget …" in plain words is done by Memo, not by the model** (`memcmd.ParsePlain` → `memoryRequestForTurn`, first thing in `sendMessageStreamCore`). The model gets a `[Memo]` line saying what really happened. No path lets a model delete: `forget_memory` only returns the list, and the person's next message counts as the answer only if the last reply showed that list. `tools.MemoryAllowed(ctx)` carries the account's memory permission into chat turns and tools.
- **Per-project permissions (`.memo/permissions.json`, P4) — a command prefix is NOT a safe rule.** `run_command` runs the line through `bash -c`, so "starts with `go test`" also matches `go test ./... ; rm -rf ~`. `Permissions.MatchesCommand` therefore requires `shellSafe` (letters, digits, blanks, `_ . / : = , @ + -` and quotes only — no `; & | < > $ \` ( ) * ? ~ { } # \ ` or newline) AND an allowed prefix at a word boundary; `ValidateRules` refuses rules starting with a shell, interpreter, wrapper (`env`, `xargs`, `sudo`, `time`, `find`…), network/container/destructive tool, a bare `git`/`go`/`npm`/`cargo`, or containing `-exec`/`-toolexec`/`-ldflags`; only `PreapprovableTools` (file read/edit tools) may be pre-approved by name. A file that arrives with a cloned repo, or that the model writes, is ignored until the person approves it (hash pinned in `data/projects.json`), and a file with one bad rule is ignored as a whole. Never loosen `shellSafe` to make a pattern like `-run 'A|B'` pass; it just asks. Memo itself (Gemini 3.8 Flash) wrote the first version without the character check — review security-sensitive code from an attacker's side, tests of the happy path do not catch this.

**Live-scan lessons (2026-09-29 — see BUG_REPORT.md "Canlı Bug Taraması")**
- **Every new route needs an explicit gate decision — a bare `route(...)` is how the destructive endpoints ended up open to every account.** Export/import/wipe/uninstall/shutdown-class actions: `s.adminOnly(...)`. State-changing admin settings whose GET is read ambiently by an always-built screen: `s.adminWrites(...)` plus a redacted GET. A GET that carries a credential (`api_key`, `token`, `client_secret`, …): `redactSecrets(...)` for callers without the permission. `callerIsAdmin`/`callerHasPermission` fail open for no credential, so the desktop app is never affected. `TestEveryUngatedRouteIsListed` fails for a bare route that is not in its list with a reason. A chat turn carries the account's rights in its context (`tools.CommunicationAllowed`, `tools.AgentAllowed`): anything a message can start must ask them, not only the HTTP route.
- **A tunnel's requests arrive from 127.0.0.1, so "loopback" is never proof of "this computer".** Turning remote access off used to stop ngrok only and rebind to loopback, while Tailscale Funnel kept forwarding into a listener that asked nobody for a token. Now: `SetRemoteAccess(false)` stops every tunnel before the rebind, `remoteAuthOK` checks relayed requests (`isForwardedRequest`) on every listener, our own proxy labels its traffic with `remoteauth.TunnelHeader` (through `Rewrite`, so a client cannot strip it), and `authModeFor`/`refuseSetupViaTunnel` ignore mode `none` and the credential-less setup endpoints for tunnel visitors. A new "is this local?" check must use `fromThisComputer(r)` (`isLoopbackIP(requestIP(r)) && !isForwardedRequest(r)`). The credential-less setup endpoints ask every other device for the setup code (`App.SetupCode`: in memory only, printed by the backend, `memo remote status` and Settings > Remote Access).
- **A restore replaces files whose old content still lives in memory.** `config.Save` (called about once a minute by a paired phone's "last seen") used to write the old settings straight over the restored `config.yaml`. `holdRestored` → `fileutil.HoldWrites` now makes every later write to a restored file a logged no-op until the restart; only sessions, `providers.json` and `orchestra.json` stay writable because they are reloaded right after. A new store that writes one of the files in `backupdata` without `fileutil.AtomicWrite` must ask `fileutil.Held(path)` first. The daily copy (`internal/app/auto_backup.go`) shares `backupMu` with restore and wipe and is skipped while `config.yaml` is held.
- **Message endpoints take `chat_id`; the client must send it.** `GET /api/messages`, `/api/messages/update`, `/api/messages/delete` act on the *global active chat* without it, which another client can switch at any moment. Incognito is honoured in `handleSendStream` (not inside `SendMessageStreamTo`, which task-list workers and the WhatsApp/Telegram bridges share).
- **Chat images: never `Image.file(message.imagePath)` in Flutter** — that path is on the backend's disk. Use `ChatImage` (fetches `/api/image`). Backend side, `persistChatImage` keeps a **sealed** copy under `DataPath("images")`; `GetImageBase64` only serves `chatImageDirs()` and decrypts. Read a stored picture with `readImageFile`, never `os.ReadFile` (see "Pictures at rest").
- **Never call `dart:io` `exit()` directly in Flutter** — it throws on web. Use `restartApp()` (`core/app_restart.dart`).
- **`internal/app` tests share one throwaway data dir (`main_test.go`).** A test that sets `MEMO_DATA_DIR` must also call `config.ResetForTests()` (and again on cleanup) — `DataDir()` is cached per process.
- **Live testing without spending money:** `go build -o /tmp/x/fakeprovider ./cmd/fakeprovider && /tmp/x/fakeprovider -addr 127.0.0.1:4959 -log /tmp/x/fake.jsonl`, then run a real backend in isolation — `MEMO_DATA_DIR=/tmp/x/data memo --headless --port 18090` — and add a `custom` (or `custom-anthropic`) provider with base URL `http://127.0.0.1:4959/v1`. Replies are steered by directives in the message (`[[tool NAME {json}]]`, `[[error 429]]`, `[[cut]]`, `[[slow N]]`, `[[empty]]`, `[[think]]`; see the file's doc comment); malformed requests Memo builds come back as the real API's 400 and are logged with their violations. Model names `claude-opus-5` / `fake-reasoner` enforce the Opus-4.7+/reasoning-model parameter rules.

**Context gauge, auto-compact and readable errors (2026-10-08)**
- **The gauge is the provider's number when there is one.** `GET /api/context` (`App.ContextReport`, `internal/app/context_report.go`) sums the provider's own prompt + reply tokens from the last finished turn (`usageMeta.PromptReal`, noted in `finishStream`) and scales the per-part estimates (`contextSnap`, recorded by `buildMessagesForSession`) to it; otherwise it shows a `~` len/3 estimate. A real count from another provider/model is ignored (`realContextUsed`, `ContextReport`'s `sameModel`) — different tokenizer, different window. Both maps are in memory per chat and cleared with the chat (`clearWorkingSet` → `forgetContext`). The ring must stay ambient: `contextReportProvider` returns null on any failure and before the auth gate opens.
- **Auto-compact is a share of the WINDOW over the WHOLE prompt.** `maybeCompactHistory(ctx, chat, history, window, fixedTokens)`: `fixedTokens` = system prompt + tool schema + new message; fires at `CompactThresholdPct` (default 90; the old default 60 is migrated on load, `legacyCompactThresholdPct`) or when the provider's own previous count + reply is already there. Before this it compared the history alone with a reduced budget. Do not pass `tokenBudget` back in as the denominator — local turns shave a margin and the tool schema off it.
- **The agent tool schema is real context on API turns too.** `agentToolTokens` is subtracted from the history budget on the API path (the local path always did). A test with a tiny `MaxContextTokens` and agent mode on must size the window as conversation + schema (`TestIntegration_LongHistoryGetsCompacted`), or the history gets nothing.
- **Friendly errors are applied at the boundary, never where the error is born.** `App.FriendlyError` runs on the SSE chunk (`withQuotaSignals`/`withFriendlyErrors`) and in `recordStreamError`/`recordFailedTurn`. The quota card (`QuotaSignalForError`), the task loop (`IsRateLimitErr`, `chunk.Error == busyNotice`) and the retry logic read the RAW `chunk.Error`; rewriting it at its source would break them. It must stay idempotent (a second pass leaves a friendly sentence alone — the `(HTTP n)` tag guard and `TestFriendlyError_KnownFailures` enforce it) and must not swallow text it does not recognise. Order matters in `classifyProviderError`: strong quota wording → rate limit → weak quota wording; a 403 before the "authentication" wording (the OpenAI-compatible provider words 403 as an "authentication error" — found live).
- **A restart can see a partial model list.** The sidecar lists vendor by vendor while warming; replacing the user's pick from a list that lacks a signed-in vendor swapped a Claude for an image model and saved it. `syncSubscriptions` waits while `subsListComplete` is false and the previous pick is unlisted; `pickDefaultSubscriptionModel` never falls back to an image-only model.
- **Testing against an isolated backend:** `pkill -f` / `ps | grep` patterns that match the shell's own command line kill the tool shell (exit 144). Find the pid with `ss -ltnp | grep :PORT` and kill that. The global window override for a live test is `llama.max_context_tokens` in the isolated `config/config.yaml` (not exposed by REST).

**Pictures at rest, automatic image routing and the chat bridges (2026-10-08)**
- **Every stored picture is ciphertext; there is exactly one door each way.** `writeImageFile` / `readImageFile` (`internal/app/image_store.go`) go through `internal/imgvault`: XChaCha20-Poly1305, a fresh key per file (HKDF-SHA256 over the master secret + a random 16-byte salt), random 192-bit nonce, AAD = the `MEMOIMG1` header, atomic temp+rename, mode 0600. Any new code that reads a path out of `chatImageDirs()` with `os.ReadFile`/`os.Open`/`http.ServeFile` serves ciphertext — use `readImageFile`. Any new code that saves a picture uses `writeImageFile`. Writing **never falls back to plaintext**: no key = the picture is not stored (the turn still goes ahead). Files from before sealing stay readable (pass-through) and `sealStoredImages` seals them once at startup (`MigrateDir` is idempotent, keyed on the header).
- **Where the master key lives is the whole security claim.** Default: the user's config dir, NOT the data dir, so a copied/backed-up/synced data folder does not carry it. With `MEMO_DATA_DIR` set it lives beside the data (a container volume must not lose every picture with a discarded `~/.config`); that is a weaker setting and the docs say so. A key file that exists but does not parse is an error, never replaced (replacing it would lock every stored picture). `imgvault.Default()` caches the key per process, so tests that switch `MEMO_DATA_DIR` keep the first key — fine, the key is not under test; `imgvault.ResetForTests()` exists for the key-location tests. Backups (`ExportData`) never included the picture folders and still do not (nor the key), so a restore brings back chats whose pictures are gone — as before; do not add the folders without a plan for the key.
- **An uploaded picture never touches the OS temp dir.** `handleSendFileStream`/`handleSendFile` read the upload into memory and hand everything to `SendAttachmentStream` (`internal/app/attachments.go`, found through an optional interface, so a bridge without it still gets the old temp file). The one open copy is the file a CLI chat is given under `data/attachments/<chat>/`; a picture's is removed when the job ends. `TestChat_UploadedPictureNeverTouchesTheTempDirInTheClear` points `TMPDIR` at an empty dir and looks inside it mid-turn. The multipart parser itself spills to disk only above its 50 MB limit.
- **An attached document travels beside the message, never inside it.** `internal/doctext` reads text, .docx and PDF; `withDocument(ctx)` carries the text to the prompt builders, so memory search, the calendar check, image routing and what is remembered see only the person's own words. The text is kept in `data/sessions/files/<chat>/` (backups and sync include it) and `withFileTexts` (`internal/sessions/files.go`) puts it back into every history build, at most half of the budget. Pictures, documents and plain messages all run through `sendTurn`.
- **Positions on the screen are not positions in the chat.** `ChatMessage.localOnly` (Flutter) marks bubbles the server does not have: Incognito turns and /remember, /forget, /insight. Every write of the server's copy into `messagesProvider` goes through `_withLocal`, every index sent to the server through `_savedIndex`. `sendMessage`/`sendFile` return false when the message did not reach the chat; the composer puts it back then (`chatDraftsProvider` keeps the drafts of the other chats).
- **Which memories went into an answer is kept with the answer, and never sent with it.** `ChatMessage.Memories` (id, kind, the beginning of the text) is stripped by `withoutMemories` before messages go to a client, because reading a chat needs no memory permission; `GET /api/messages/memories` (strict) resolves the ids to what the memories say now. Deleting by id and "clear all" also remove the kept texts (`DropMemoryTexts`); a new way to delete memories for good has to do the same.
- **"Try again" is truncate, then an ordinary send.** `TruncateChat` removes the question with its answer and hands its attachment back; it takes the chat's stream lock, so it can never cut a chat that is being written to.
- **A damaged data file is moved aside, never overwritten.** `config.Load` keeps an unreadable config.yaml as `config.yaml.broken-<time>` (`Recovery`), `sessions.loadAll` a chat as `<id>.json.broken`; `App.Notices` (`GET /api/notices`) tells the person, also when chats cannot be saved.
- **What sealing cannot cover:** the picture in memory, and the copy a provider/Telegram/WhatsApp receives. Do not claim more in docs or UI.
- **Automatic image routing lives in `routeStream` (`image_route.go`), not in the surfaces.** One hook (`autoRouteImageTurn`) runs before the agent prompt is appended, after the existing "active model is itself image-only" check, so Flutter, the REPL, Telegram, WhatsApp and routines all get it. It never switches the active model — only that one turn goes to the image generator, through the same `streamImageGeneration` the image-only-model case uses. It is skipped for Code Mode and task-loop worker turns (`taskRunConfigFromCtx`). Intent is `classifyImageIntent` (`image_intent.go`, TR+EN, ASCII-folded): **conservative on purpose** — a wrong "yes" spends an image generation and replaces an answer with a picture; a miss costs "/image …". Code/table/chart/how-to/pasted-document wording is excluded; a photo with a question is described, a photo with an edit verb is edited. Add negatives to `image_intent_test.go` whenever a false positive is reported. `/image` (`parseImageCommand`) forces the turn via `withForcedImage` and ignores both the heuristic and the on/off switch.
- **Which model draws (`resolveImageTarget`):** on the Subscriptions provider, the image model of the SAME vendor as the model in use (`OwnedBy`), else any signed-in vendor's — never the default image model; every other provider (or no provider) uses `config.Image.DefaultProvider/DefaultModel`; neither = no auto-route (the chat model answers as it always did), and for a forced `/image` a message says why. Image models are found by asking the endpoint (`IsImageOnlyModel`, cached), exactly as in the Subscriptions notes. `config.Image` defaults `AutoRoute: true`.
- **Telegram and WhatsApp share `selfchat_turn.go`, `model_switch.go`, `selfchat_l10n.go`.** `drainSelfChatTurn` collects text AND the `generated_image` marker paths and passes error text through `FriendlyError` (the `drainSelfChatReply` wrapper keeps the old text-only contract); `deliverSelfChatReply` sends pictures first. A picture goes in through `SendMessageWithImageStreamTo` (by chat ID — never `SendMessageWithImageStream`, which targets the globally active chat). The owner check runs BEFORE any download, so a stranger's photo is never fetched. Telegram: `photo` (largest size) and image `document`s, `caption` is the text; photos are refused by `sendPhoto` for some sizes/ratios, so `telegramSendImage` falls back to `sendDocument`. WhatsApp: a caption-less picture reaches `msg.Image` but is not written to the text store; `isSelfChatMessage` accepts text OR a picture. `/model` numbers always index the FULL list (`ModelChoices`), also in a search result.
- **Test seams for the bridges:** `MEMO_TELEGRAM_API_BASE` points the client at another Bot API (a self-hosted one, or `e2e.FakeTelegram`); the e2e `FakeProvider` serves `/images/generations|edits` (`SetImageModels`, `ImageStatus`); the fake sidecar serves image models with `FAKECPA_IMAGE_MODELS=1` and logs each real image request to `<data>/cliproxy/image_requests.log`. WhatsApp has no fake transport — its handler is covered by unit tests only. **Neither bridge has been run against the real Telegram/WhatsApp apps.**
- **Flutter:** `Matrix4.getMaxScaleOnAxis()` includes z, which is never scaled, so every zoomed-OUT picture read 100% — read the x column's length (`image_viewer.dart`). A widget test of a provider guarded by `authGateBlocked` must keep the auto-dispose `authGateProvider` alive (watch it) or every read says "blocked". `DropdownButtonFormField.initialValue` is read once — key it by the value when the value arrives late.

**In-app update (2026-10-17 — `docs/AUTO_UPDATE.md`)**
- **Trust comes from the signature, never from the beacon.** `version-zeta.vercel.app/version.json` is unsigned and only says which version to ASK for; URL, size and SHA-256 come from a manifest signed with the key in `internal/updater/pubkey.go` (private key: the `MEMO_UPDATE_SIGNING_KEY` Actions secret + `~/.config/memo-release/update-signing.key`, never in the repo). A manifest must also be for the version/platform asked (a genuine old manifest served at a new address is refused). A build with no key fails closed. `MEMO_UPDATE_PUBKEY` is honoured only together with a loopback `MEMO_UPDATE_BASE_URL`.
- **Unpack by real paths.** `updater.Extract` resolves symlinks of the existing ancestors before every write; a lexical `..` check alone is beaten by `x/a -> ..` then `x/a/l -> ../../y` (test checked to fail with the guard off). Hard links and devices are refused, so component archives are packed with `tar -h --hard-dereference`.
- **The new release's `memo-updater` does the swap**, not the running one, so the swap always matches the layout it installs. It waits for the backend's pid before touching a file, renames (never copies) old files into `.update/backup`, and rolls back if the relaunched backend does not report the expected version or its launcher dies. `SwapItems` mirrors `scripts/get-memo.sh` and never lists `config/`, `.env` or `data/`. A leftover `.update/backup` means even the rollback failed: `runArchiveUpdate` refuses to start another update rather than delete what may be the only good copy.
- **Engines are never written into the install** (Windows: Program Files needs an administrator). Downloads go to `<data>/components/binaries/<os>/<flavor>` and are searched first; llama's auto mode still picks the FLAVOR from the bundled tree and only then swaps in the downloaded copy of that flavor (a downloaded cpu engine must not move an amd machine to cpu — tested). A folder is replaced whole and holds several components (linux/cpu: llama + whisper + `memo-lora-train`), so publish it complete with its markers. `PruneOverrides` deletes a downloaded folder only when the bundle is at least as new for EVERY component in it.
- **Version markers are declarations that must be true.** `internal/components/ENGINES.txt` lists only what was proven (since 2026-10-25: Linux llama b11669 in cpu/amd/cpu-arm64, b9441 in nvidia; linux/cpu whisper 1.9.5); Windows/macOS are unlisted on purpose and read as "unknown", never "outdated". CI stamps and checks from it.
- **`classifyInstall` decides auto / installer / manual** from observable facts (AppImage, Docker, no launcher script, read-only dir, platform without a published build → manual). Windows is "installer" only when `unins000.exe` sits beside the program. Windows (ShellExecute of Setup.exe) and macOS are NOT verified on a real machine.
- **Every new update route got a gate decision:** check/status ambient, apply `adminOnly` (in `TestDestructiveEndpoints_AdminOnly`). Flutter: `updateInfoProvider` watches only the blocked/open FLAG of the auth gate (so it refetches by itself when the gate opens), is silent on failure, and "skip" is a device preference (`memo_update_skipped_version`, not in `serverCoupledPrefsKeys`).
- **Telemetry counts what MEMO did, never what the person wrote (`internal/telemetry`, `docs/TELEMETRY.md`) - and since 2026-10-27 an official build SHARES BY DEFAULT.** `telemetry.New` turns "no answer" into `yes` on the first start of an official build (`telemetry.BuildChannel`, stamped `official` by `-ldflags -X` only for a `v*` tag in `BugraAkdemir/memo` and in `upload-r2`), for a fresh install and for an update from a version without telemetry alike, WITHOUT a question or a notice (the owner's decision; there is no `needs_ask` and no first-run dialog any more). The person turns it off with the switch in the setup wizard (`SetupTelemetryToggle`) or in Settings › Privacy, and a `no` is never overwritten by the default. A source build stays unanswered and off unless turned on (`build=source`); `MEMO_TELEMETRY=off` beats everything and also stops counters and the install count. **Install count:** an official build sends ONE id-less `POST /v1/install` (`schema`, `app_version`, `os`, `arch`; `InstallPing`, install.go) per data folder, whatever the answer is (`State.InstallSent`); only `MEMO_TELEMETRY=off` and a source build stop it; a 404/5xx keeps it for the next cycle, only a 400 drops it. Never add an id, a country or any other field to it without editing the docs, the server's `tel/functions/v1/install.js` and its tests. Any change that makes Memo send more than this, or sends it to people who were told otherwise, needs the docs sentences (README, FEATURES, DOCS, both TELEMETRY pages, the Flutter strings) changed in the same commit. A report is ONE completed UTC day, never a day on/before the day of the answer (for the default: the day it took effect), at most 8 days back; Incognito and Minimal Mode are never counted (`stats.Event.Private`, `App.noteFeature`, `noteFirstMessage`). The report type is an allow-list: `Report` in `schema.go` is checked by reflection against `testdata/report.v1.schema.json` AND against the field list in `docs/TELEMETRY.md` + `docs/tr/TELEMETRY.md` (`doc_test.go`), so **adding a field means editing the schema JSON, the Go struct, both docs, and the server's `api/report.v1.schema.json`** (separate repo `admin.memocpp.com`, validator is regenerated there). Free text has no slot: names go through catalogs (`other` / `other_<vendor>`), errors through code sets (`providerErrorCode`, `llama.ClassifyStartError/ClassifyExit`, `updateOutcome`), crashes through `SanitizePanic` (type name + <=5 `memo` frames, never the message). Hooks are package-level no-ops until `App.initTelemetry` installs the Manager (`telemetry.NoteFeature/NoteProviderErr/NoteStartFail/NoteExit/NoteUpdate/NoteMilestone/NotePanic`); `logx.SetPanicHook` feeds every recovered panic. `State.AddFeature/SetMilestone` save only on change (they sit on per-turn paths). Not wired yet: whisper start/exit, Dart-side and engine-process crashes, `offered`/`downloaded` update events. API: `/api/telemetry/{status,preview}` ambient, `{consent,reset-id,delete}` admin-only (`TestDestructiveEndpoints_AdminOnly`); the bridge is optional (`telemetryBridge`, 501 without). Flutter: `telemetryStatusProvider` is ambient (silent on failure); the wizard's `SetupTelemetryToggle` is hidden while the status is unknown; Settings tab 28 = Privacy. State file `telemetry_state.json` (0600) is NOT in backups.
- **Releasing:** CI publishes `update/app/<X.Y.Z>/<platform>.json(.sig)` after each artifact upload (tags that don't match `version` publish nothing); run `scripts/verify_update_manifest.sh` and only THEN bump the beacon. Engine-only releases: `scripts/publish_component.sh` then a `components` line in `version.json`.

**Web chats — ChatGPT / claude.ai through a browser window (Beta, 2026-10-13; `docs/WEB_CHAT.md`, `docs/plans/PLAN_web_chat.md`)**
- **Never send a background call to a web chat.** Every message is a real conversation in the person's real account. `callLLM` skips every category except `categoryChat` when the active provider is opt-in-only (`providerNameIsOptInOnly`), `ConfigManager.TestConnection` sends nothing to one, titles come from `firstWordsTitle`, and `router.getActiveEntries` / Auto Route exclude `provider.IsOptInOnly` types unless pinned by name. A new helper call that bypasses `callLLM` must make the same check.
- **Signed-out must be detected by visible button text, not only by attributes.** Seen on the real chatgpt.com signed out: the "Log in" button has no `data-testid`, its `/auth/login` links are hidden, and the composer works for anonymous visitors — attribute selectors alone read it as signed in and would type into an anonymous chat. `Site.LoginText` + "login beats a visible composer" is the rule; `login_text` in `webchattest` reproduces the real shape.
- **Selectors are data in `site.go`; the DOM is touched only by `page.js`** (one injected function, JSON in/out, never throws). `Site.Verified` is false for both sites: only the SIGNED-OUT pages were read. Do not claim the composer/send/stop/assistant hooks work on a signed-in account until someone has seen it; when they do, set `Verified` and fix what differs.
- **Failures are `*webchat.Err` with a `Kind` and a plain sentence** (`errors.go`); the raw chromedp/CDP text is logged, never shown (tested). Keep the quota sentence containing "usage limit" — the quota card keys on that wording.
- **The browser is never headless and never stealthy.** `startTab` does not use `chromedp.DefaultExecAllocatorOptions` (no `--enable-automation`). Sign-in and human checks are the person's. Do not add stealth flags, PoW/captcha solving or private-API imitation; that is outside what this feature promises (and the notice says).
- **Browser choice (`browserpath.go`), not `browserengine.ResolveExecutable`.** That resolver is for headless fetching: it can return `chrome-headless-shell`, and Settings' one-click engine downloads exactly that — no window, nothing to sign in to. Web chats need a windowed Chromium-family browser (Chrome, Chromium, Edge, Brave, Vivaldi, Opera); the OS default is preferred when it is one (`xdg-settings` on Linux), `MEMO_WEBCHAT_BROWSER` forces one, a headless-only build is never returned. Firefox/Safari cannot be driven (no CDP). Always Memo's own profile dir, never the person's. Windows/macOS candidate paths are unverified.
- **Connect must survive the window being closed.** A closed window used to leave Connect polling a dead page for minutes and `StartConnect` ignoring further presses. Now `waitForHuman` checks `t.alive()` (`KindClosed`), and `StartConnect` cancels and replaces a waiting attempt (`connectCancel`/`connectDone`); `Disconnect` cancels it first so a deliberate stop shows no complaint.
- **`tab.close` uses `chromedp.Cancel`, which waits for the process to exit** — the profile must be quiet before a restart or removal (tests were failing on `TempDir RemoveAll` without it).
- Tests: `internal/webchat` (real headless Chromium against `webchattest.FakeChat`, skips when none), `internal/e2e/webchat_e2e_test.go` (real App + HTTP + browser), `internal/app/webchat_helper_calls_test.go`. `webchat.SetStartURLForTest` points a site at the fake and runs headless.

**Subscriptions (Antigravity / Claude / Codex via the bundled CLIProxyAPI sidecar)**
- **This replaced `internal/claudesub` and `internal/geminisub` (both deleted).** Those carried Memo's own OAuth clients,
  identity blocks and beta headers, which vendors change constantly (and Google closed gemini-cli's client for personal
  accounts: `UNSUPPORTED_CLIENT`). CLIProxyAPI owns that moving target; Memo owns only the lifecycle. If you are tempted to
  re-add a vendor's OAuth client or request shape to Memo, don't — bump the pinned sidecar instead.
- **The binary is bundled, never downloaded at run time** (Memo's zero-external-dependency promise). Source of truth:
  `internal/cliproxy/PINNED.txt` (release + archive digest + extracted-binary digest per platform). `scripts/vendor_cliproxy.sh`
  downloads, verifies both digests and lays out `binaries/<os>/cliproxy[-arm64]/`; the same files go to R2 (via
  `r2-memo-push`) and the build workflows pull them like llama.cpp and run `scripts/verify_cliproxy.sh` — a build fails if the
  bytes are not the pinned release. `cliproxy.Binary()` re-verifies against the `SHA256` file beside the executable and only
  then chmods it (R2/zip drop the exec bit) and clears macOS quarantine. **To upgrade:** edit `PINNED.txt`, run the vendor
  script, upload to R2, push. Windows/macOS/arm64 paths are not exercised by this repo's tests.
- **Search roots matter** (`Binary()`): exe dir, ITS PARENT (`~/.memo/bin/memo`), `.` and `DataDir()`. Paths are made
  absolute — `Start` runs the child with `cmd.Dir` = the data dir, so a relative path from the `"."` root failed to exec
  (found by the first real run).
- **One provider, many models.** The `Subscriptions` provider is a plain `custom` config (BaseURL = the sidecar's loopback
  port, APIKey = a random client key). Switching model = rewriting `ProviderConfig.Model` via `App.SetProviderModel`
  (`PUT /api/providers/model`) — never PUT a whole partial config (the REPL's mirror would zero temperature/top_p). It is told
  apart from the user's own `custom` providers **by name** (`subsProviderName`, `isSubsMarker`): it is excluded from the
  generic `custom/<model>` gateway spelling and appears as `subs/<model>` in the dev gateway. It is **sticky like any custom
  provider** — the model picked in the selector is still active after a restart. It was briefly classed with the CLI agents as a
  "session provider" and dropped to the local model on every start; `isSessionProviderName` must keep naming only the CLI agents.
- **`syncSubscriptions` is the single place that starts the sidecar and writes the provider.** The real sidecar lists NO models
  for ~30s after a start; so the previous session's model is registered immediately with the sidecar's CURRENT port/key, the
  list is awaited up to 120s (empty answers are never cached), and `startSubscriptions` retries. Don't "simplify" the early
  registration away.
- **Never use `-no-browser` for logins**: that mode looks up the machine's public IP on an external service to print an SSH
  hint. The sidecar opens the browser itself; the URL is returned for a copyable fallback and stripped of query strings in
  anything reported (state/PKCE).
- **Tokens never leave `internal/cliproxy`.** `Accounts()` returns identity only. `data/cliproxy/` is git-ignored. Logout
  deletes the credential file and does NOT revoke the vendor grant (the same login may be shared with the user's own CLI).
- **Migration:** `provider.ConfigManager.Load` drops `gemini-sub`/`claude-sub` entries and rewrites providers.json;
  `reinitProviderAndOrchestra` clears an active provider that names nothing configured; startup removes `data/geminisub`,
  `data/claudesub`.
- **Model selectors:** the chat top bar and `/model` expand the Subscriptions provider into its live model list (grouped by
  `owned_by`); the context window is never derived from a model's name (see the next bullet).
- **Context window = a published fact, never a guess (`internal/provider/context_window.go`).** `provider.CachedContextWindow(cfg, model)`
  answers from memory (never waits on the network; a background refresh fills it, 6 h TTL, 1 min retry, last good figure kept
  offline). Order: the provider's `ContextTokens` → Subscriptions' CLIProxyAPI registry → the provider's own API (`ContextWindower`:
  Anthropic `max_input_tokens`, Gemini `inputTokenLimit`, OpenRouter/Groq/vLLM/… `/models` fields `context_length`/`context_window`/
  `max_model_len`, Ollama `/api/ps` running window → Modelfile `num_ctx` → `model_info.*.context_length`, llama-server `/props`) →
  models.dev (`routecatalog`; native vendors by their catalogue key, gateways by endpoint or an unambiguous id) → **0 = unknown**.
  The gauge shows unknown for 0; prompt budgeting then uses `unknownContextBudget` (128K) which is a safety margin, not capacity. Only the
  selected provider is ever asked (a test pins that). `llama.max_context_tokens` (global override, not in any UI) beats everything: a
  stale value left in `config/config.yaml` showed 16.4K for every cloud model on 5 Nov — check it first when the gauge looks wrong.
  `MEMO_CATALOG_PRELOAD=off` skips the startup models.dev load (the e2e harness sets it; its tests write their own snapshot).
- **Quota (`remaining`, `reset_at`, `quota_window` on each model)** has two sources, both read with the token from the
  credential file (it goes only to the vendor, never to the API, logs or UI): Antigravity's catalogue call
  (`fetchAvailableModels` → `quotaInfo.remainingFraction`, per model) and the account meters of Codex
  (`chatgpt.com/backend-api/wham/usage` → `rate_limit.primary_window/secondary_window`) and Claude
  (`api.anthropic.com/api/oauth/usage` → `five_hour`/`seven_day`). Codex and Claude meter the ACCOUNT in windows, so the most
  limiting window's figure is applied to every model of that vendor (`owned_by` openai / anthropic) via `QuotaSet.For`.
  Codex was verified live; the Claude parser is written from the endpoint's known shape and is NOT verified (no Claude login
  was available) — a wrong shape just means no badge. The sidecar itself only knows "exceeded", never a percentage.
- **Quota never blocks a request.** `Manager.QuotaSnapshot(ctx, maxWait)` answers from the cache and refreshes in the
  background (one at a time, 30s TTL, failures retried after 30s); each source keeps its own last good figure and age, so one
  vendor failing does not erase another's. Plain model-list calls pass maxWait 0; the picker's background refresh sends
  `?fresh=1` (≤3s wait) and the Settings tab's GET waits ≤2s. Do not add a synchronous vendor call to `ListProviderModels`:
  that is what made opening the picker freeze Memo (~1s, up to several on a slow link). The picker refreshes itself 2.5s after
  opening and then every 50s; the Settings tab every 50s.
- **Quota card and automatic continue.** When a chat turn fails because the allowance ran out, the stream carries a
  `quota_exhausted` marker chunk (JSON `models.QuotaSignal`) just before the error chunk; after a clean turn with ≤10% left, a
  `quota_low` marker once per allowance window. Both are inserted by `Server.withQuotaSignals` — the one place every
  `/api/send/stream` and `/api/send/file/stream` chunk passes — not in the nine branches that turn a provider error into a chunk.
  CLI-agent streams, WhatsApp streams and the Self-Driving loop are NOT wrapped (the loop already parks a task and retries on its
  own timer). "Allowance ran out" needs allowance wording (quota / usage limit / resource_exhausted …) or a quota figure near zero
  for the model — a plain 429 or an overloaded server is NOT, because waiting for a refill that never comes is the wrong offer.
  The refill time comes from the error text (`provider.ExtractErrorMessage` keeps Codex's `resets_in_seconds` / `resets_at` as
  "(resets in 1h0m0s)" / "(resets at …)"; Antigravity's "reset after 2h12m3s" is parsed too) and else from the quota snapshot;
  those textual shapes are from the vendors' published behaviour and NOT verified against a live exhaustion. In Flutter
  `quotaNoticeProvider` keeps one `QuotaNotice` per chat and a one-second ticker types `kQuotaContinueMessage` ("continue", English
  on purpose — it is chat content, not UI text) into the chat on screen once `resumeAt` has passed and nothing is streaming; with
  no known refill time it backs off 5 min, then 10. The checkbox (`memo_quota_auto_continue`, default ON) is a device preference.
  `resumeAt` is fixed when the notice is made — recomputing it against a moving clock never fires. The card is in memory only: it
  does not survive closing the app. A send must not read `activeChatIdProvider` for the card's sake (`dismissActive()` reads nothing
  while no card exists) — doing so at the start of `sendMessage` hung an existing notifier test.
- **Right after a sign-in the model list is empty for ~30s.** The Settings tab keeps re-reading until models arrive, and the
  chat model menu re-fetches the provider list on every open — both used to cache the empty answer until a restart.
- **The sidecar's own browser probe hangs under KDE** (`xdg-open about:blank` never returns, so it never prints the sign-in
  URL). The login process gets a no-op `xdg-open` first on PATH and Memo opens the printed URL itself (`browser.go`).
- **The top-bar model picker is `frontend/lib/widgets/model_picker.dart`, not a `PopupMenu`.** A popup menu grew with the model
  list and ran off the bottom of the window; the panel caps its height to what is below the button, scrolls inside, and
  searches once there are >7 rows. Display names come from `prettyModelName` (`gemini-3.7-flash-high` → "Gemini 3.7 Flash" +
  tag "High"), logos from `modelFamilyLogo` (Google/Claude/OpenAI by model family) — display only, the raw id is what is stored
  and sent. `chat_input.dart`'s own switcher still lists raw ids.
- **Image models are detected by asking the endpoint, never by id** (`internal/provider/openai_images.go`). A `custom`
  provider is probed with a prompt-less `POST /images/generations`: the sidecar answers locally in ~1ms — "prompt is required"
  for a model it serves (Codex `gpt-image-*`), "is not supported" for the rest — so it costs nothing and never reaches a vendor
  (probing `/chat/completions` does, and a Google 500 put that model into cooldown, even dropping it from the catalogue). A
  model it rejects is then checked against the Gemini-style catalogue (`GET /v1beta/models`, `x-goog-api-key` ONLY — with a
  Bearer header too the sidecar answers in OpenAI shape, without modalities): `supportedOutputModalities` containing "image"
  means a chat model that draws with `modalities=[image,text]` (Antigravity's Gemini image model). Pictures attached to the
  turn become `images[]` of `/images/edits` (image-to-image). Results are cached (30/10 min, a failed probe 30s) and the
  wording the probe relies on is watched by `TestUpstream_RealBinaryHonoursOurContract`. Test fakes of a chat server must
  404 everything but `/chat/completions`, or the probe eats a scripted reply.
- **`GET /api/providers/model` spends a STORED key**, so it is `requirePermissionStrict` (GET too) — unlike
  `/api/providers/models`, which only uses a key the caller supplies.
- **Testing without an account:** `internal/cliproxy/testdata/fakecpa` stands in for the binary (key-gated `/v1/models`,
  `/v1/chat/completions`, `-<provider>-login`, a delayed model list, a one-shot crash). The e2e suite
  (`internal/e2e/subscriptions_e2e_test.go`) drives login → models → chat → switch → gateway → logout through a real `App`.
  A real sign-in needs a browser and your own account.
- **Upstream drift** is watched by the scheduled `upstream` workflow (see below), not by hand.

**open_app and the interactive browser pane are Beta features (gate added 2026-10-11).** `open_app` and the seven `browser_*` tools are `ToolDef{Beta: true}`: with Settings › Beta Features off, `ToolRegistry.Get` says not-found and `ToOpenAITools` skips them (the pipeline then answers "Unknown tool"), so they are absent, not disabled. The one place that asks is `internal/beta` (`beta.Enabled()`, fails closed; `App.Startup` installs `App.GetBeta` as the gate). Also gated: the panel's direct actions (`App.requireBrowserBeta` — Navigate/Click/Scroll/Type), the "Agent mode is off" hint in `identity.buildCapabilitiesBlock` and the pipeline's empty-turn fallback (both stop mentioning the browser/opening apps), and on the Flutter side the globe button, chat-menu row and pane via `betaEnabledProvider` (backend answer wins over the local mirror). `SetBeta(false)` closes a live browser session. Do not gate `fetch_page`'s headless-browser fallback or the Chromium install section in Settings › General: they serve non-beta `fetch_page`. A new beta-only tool = set `Beta: true` on its ToolDef; a test that needs it must switch Beta on (`Harness.SetBeta(true)` in e2e, `beta.SetGate` in unit tests).

**open_app and the interactive browser pane (2026-10-05 — all four found broken live, then fixed)**
- **On Linux, never exec the app name the model gives you.** It is a display name ("Spotify", "VS Code"); binaries
  are lowercase and Flatpak/Snap apps are not on PATH. `open_app` resolves it through the Desktop Entry registry
  (`internal/agent/tools/applaunch.go`) and starts it with `startDetached` (Setsid, always reaped, an immediate
  non-zero exit is an error). `xdg-open about:blank` is NOT "open the browser" — about: has no handler on a normal
  desktop; the default browser's own entry is started instead. Anything Started must be Waited on, or it is a zombie.
- **Every screenshot is exactly `browserengine.ViewportWidth x ViewportHeight` because of `EmulateViewport`, not
  `WindowSize`.** Headless Chromium turned WindowSize(420, 900) into 500x757 screenshots and every pane click missed.
  The pane maps taps through the PNG's real size (`pngPixelSize`), with the constant only as a fallback — keep both.
- **Every page-changing browser tool pushes a frame itself** (`tools.pushFrame` + `framePushingTools` in
  `internal/app/browser_frame.go`). The pane used to depend on the model calling `browser_screenshot`, which it rarely
  did. A new page-changing tool must be added to both.
- **A session whose Chromium died must be dropped, not reused.** `Session.dead()` (its contexts are cancelled);
  `GetSession`/`StartSession` replace it. Before this, a dead session failed every action forever and kept its idle
  timer alive by being touched.

**Upgrading the bundled llama.cpp (traps found 2026-10-07; APPLIED 2026-10-25 for linux/cpu, amd, cpu-arm64 as b11669 = stable v0.7.0, nvidia stays b9441; Windows/macOS untouched)**
- **How it was resolved (2026-10-25):** `memo-lora-train` was deleted (nothing ever ran it); `whisper-server` is now whisper.cpp v1.9.5 built **statically** (own ggml, no `libwhisper.so`, glibc >= 2.38), so it no longer breaks when llama's ggml changes. It still `load_backend`s the folder's `libggml-*.so` at start (verified working with llama's ggml 0.27), so test whisper again after every llama bump. The whole procedure is in the `memo-release` skill ("Engine release"). The `vendor_llama.sh` exit-1-after-first-line bug (`is_llama_file && rm` ending a `set -e` loop) is fixed.
- **llama.cpp now has stable `v0.N.0` releases** whose only asset is `nightly-tag.txt` (names the `bNNNN` build); Memo's scripts, `ENGINES.txt` and `publish_component.sh` speak `bNNNN`. `llama-server --version` prints `version: 0.7.0-dev (build 11669, …)` — `llamaReportsBuild` (`internal/app/update.go`) accepts both that and the old `version: 9441 (…)`; apps without it (<= 4.7.0) roll a b11669 update back, hence `--requires-app 4.7.1` on the llama/whisper components. The server's default port became 9931; Memo always passes `--port`.
- **The engine folders are not pure llama.cpp.** `linux/cpu` also holds `whisper-server` + `libwhisper.so.1` (speech-to-text) and
  `memo-lora-train`; `linux/amd` and `linux/nvidia` hold `memo-lora-train`. These are Memo's own builds, LINKED to the folder's
  own `libggml*.so.0`/`libllama*.so.0`. Verified: dropping b11456's libs next to them kills both at load
  (`libggml-cpu.so.0: cannot open shared object file`; the new build has no `libggml-cpu.so.0`, only per-CPU `libggml-cpu-*.so`).
  `scripts/vendor_llama.sh` stages an upgrade WITHOUT touching `binaries/` and REFUSES a folder where a helper would lose a
  library. Before applying to Linux: rebuild the helpers against the new ggml, or give them a folder of their own (then
  `internal/whisper` and the lora trainer must look there). Windows/macOS/arm64 folders have no such helpers and stage cleanly, but
  nothing on this machine can run them — do not ship them untested.
- **`--flash-attn` now needs a value** (`on|off|auto`); the bare form is rejected ("expected value for argument"), the old builds
  reject `--flash-attn on`. Memo probes the spelling per binary (`flashAttnArgs`) and no longer ties it to
  `--no-context-shift`/`--cache-reuse` (a shared probe silently disabled all three). Verified against a real b11456 llama-server
  with Phi-3 + nomic-embed through the real backend.
- **`rpc-server` is now `ggml-rpc-server`**; `ResolveRPCServerBinary` accepts both.
- Release tarballs wrap everything in `llama-<tag>/`, and libs are symlinks — the bundle is plain files (R2/zip drop links), so
  extract with `cp -L`. NVIDIA stays on b9441: CUDA 12.2 is no longer published (12.8 needs driver >= 570); ROCm moved 7.2 -> 10.0,
  Windows `win-avx2` -> `win-cpu`, `win-cuda-cu12.2.0` -> `win-cuda-12.4` (+ separate `cudart` archive). R2 `copy` OVERWRITES
  same-named files and never deletes: back up `binaries/` inside the bucket first.

**Local-model speed (measured 2026-10-26 on a Ryzen 5 5600H APU, Phi-3-mini Q4, bundled b11669; `internal/llama/device_probe.go`, `spec.go`)**
- **Auto mode used to pick the first bundled folder (amd, nvidia, cpu), not the one that can use the GPU.** On a machine ROCm does not support the `amd` folder loads no GPU backend (`llama-server --list-devices` prints `(none)`), so everything ran on the CPU. `resolveBinary` now asks each build (`--list-devices`, Linux only, cached, 5 s cap, never run for a binary with no `libggml-{vulkan,cuda,hip,sycl,opencl,metal}*` beside it) via `gpuSelector`: a native (non-Vulkan) device wins at once; "none" and "Vulkan only" are skipped for now; then `cpu` if it lists a device, else the Vulkan-only flavor, else `cpu`. No verdict (old build, timeout, Windows/macOS) = the old answer. A found GPU is cached until the engine folder changes; "none"/no-verdict expire after 60 s (a driver that was not ready at autostart must not pin the process to the CPU engine).
- **The `nvidia` folder (b9441) also carries a Vulkan backend** and lists the integrated GPU of a machine without CUDA. Check a change to engine selection against the real three-folder layout, not a two-folder scratch bundle (the first version of this was only caught because b9441 showed `Vulkan0`).
- **`linux/cpu` gets `libggml-vulkan.so`** (official `ubuntu-vulkan-x64` asset of the SAME tag; ggml loads backend libraries from the binary's own folder). `scripts/vendor_llama.sh` adds it, because `is_llama_file` treats every `libggml*` as llama's own and would delete it on a restage. Not for `linux/amd` (its own HIP backend: the same card would be listed twice). Needs `libvulkan.so.1` on the system; if it cannot load, the server starts on the CPU (tested with a broken `libvulkan`). **The plugin lives in `binaries/` (gitignored, R2): it reaches users only after the cpu folder is published, which was NOT done in this change.**
- **Result, 1641-token prompt through the real `Server.Start`:** prompt eval 65.7 -> 146 t/s (~2.2x, first token ~25 s -> ~11 s), decode unchanged (~13-15 t/s; memory-bandwidth bound). A 4-token "selam" costs ~0.2 s more.
- **Vulkan-only GPU rules** (`usesVulkanOnlyGPU`): automatic layer count is 0 (Memo's sysfs figure for an APU is the 512 MB carve-out and picked 8 layers: decode 10.5 t/s vs 13.0 with 0 or all layers); `--device none` for the embedding sidecar (on Vulkan it was ~10x slower for short inputs AND its vectors differ from the CPU ones, cosine 0.991-0.994, which would mix two vector spaces in the RAG store; with the flag they are identical) and for `engine_mode: cpu`. Explicit `gpuLayers > 0` is respected. `whisper-server` shares the folder and would silently move to the GPU, so `internal/whisper/gpu.go` passes `--no-gpu` (its accuracy on real speech was not checked: no speech sample on the machine).
- **`--spec-type ngram-simple --spec-ngram-simple-size-n 16 --spec-ngram-simple-min-hits 2`** for the chat model: copying/rewriting code 14.6 -> ~50 t/s, quoting from the prompt +15%, prose unchanged. The DEFAULTS (12 / 1 hit) drafted 96 tokens on prose with none accepted: -8..-11%. `ngram-mod` changed a repeated request's output (70 -> 78 tokens), `ngram-map-k` slowed free text to 11 t/s: both rejected. Probed per binary like the other tuning flags; not used for the embedding sidecar, a model with `--mmproj`, or the swarm coordinator. `MEMO_LLAMA_SPECULATIVE=off` disables it. Multi-turn (cache reuse on) and `tools` requests gave byte-identical answers; a model that really emits tool calls was NOT tried.
- **Measured and rejected, do not retry blindly:** 12 threads (pp 73 -> 62, tg 14.3 -> 8.6; the 6 physical cores are right, 5 ties on decode and loses on pp), `--threads-batch`, ubatch 128-1024 (no effect), `q8_0` KV cache on CPU (pp 49 -> 22-31), flash attention on CPU (depth 0: +6%/+9%; at 2k context pp +21% but tg -9%, so it stays GPU-offload-only). Benchmarks swing ~10-15% between runs on this machine (load average ~6 from other processes): compare interleaved, repeated runs, never two single numbers.
- **The local chat model starts itself (`internal/app/local_model.go`).** `StartLocalModel` replaces the running model (and brings it back when the new one fails), remembers it (`llama.last_model_path`, `model_settings[path]`) and marks it active; `StopLocalModel` clears the mark, `pauseLocalModel` (engine update) does not. `prepareAutoRoute` calls `ensureLocalModel` before the prompt is built, `runSlowSetup` streams `status` = `model_starting:<name>` meanwhile, `autoStartLocalModel` runs at launch. A loading engine's process is alive but not ready: ask `GetLocalModelStatus` (`running`/`starting`), not `llamaServer.IsRunning()`. Whether a turn IS local is `localTurn()`: a local model that runs beside a selected provider must not shrink the provider's window. A failure the person should read is a `WordedError` (sentence in the UI language + code); `writeWordedError` sends the code as `X-Memo-Error-Code` and Flutter shows such text unchanged (`WordedException`).
- **One context size, per model.** 0 = automatic (`llama/ctxsize.go`: largest step that fits the free memory and the model's limit). `localContextWindow` uses the running server's real window; `llama.ctx_size` only counts when a person changed it from 8192 before 5.3.
- **Never stop a process Memo did not start (`internal/llama/port.go`).** Clearing a leftover engine by port used to kill whatever listened on 8081/8082/9877, a developer server included. Each engine start writes `data/engine-<port>.pid`; `ClaimPort` stops only a recorded process that still runs an engine binary, and otherwise returns a free port. So the running port can differ from the configured one: always read `GetBaseURL()` / `RPCWorker.Port()`, never the config value.
- **Every large download goes through `internal/download`** (engine updates: `updater.Download`). The partial file is `<dest>.downloading` with a `.json` beside it (hash, size, ETag, tag); a partial without that file cannot be continued and `modelstore.New` deletes it. A model store download is a job (`modelstore/job.go`): projector first, then every part (`gguf.Parts`), one row. A model in several files stands for its FIRST file everywhere; measure it with `gguf.FileSize`, never `os.Stat`. Cancelled means the row and the partial are gone; failed means they stay. The memory model is such a job too (`app/memory_model.go`): it waits for the setup, and a cancelled one sets `embedding_auto_start: false`.
- **Voice input is on only when it can work (`app/voice_input.go`).** `SetWhisperEnabled(true)` can return nil while still off: the speech model (488 MB, Hugging Face, fixed SHA-256) is being downloaded and the switch turns itself on afterwards. Clients follow `GET /api/whisper/status`.
- **Installing the engine** (`app/engine_install.go`) tries Memo's signed component first and stores no path; only llama.cpp's own package (`llama/installer.go`) sets `llama.binary_path`, with `binary_path_by` = the Memo version, and `dropFallbackEngine` clears it after the next update. llama.cpp's `latest` release holds only `nightly-tag.txt`; the programs are in the `bNNNN` release it names, and a Windows/Linux CUDA build needs the matching `cudart-*` package.
- **Engine files lose their execute bit; Memo repairs it itself (`llama.EnsureExecutable`, 2026-10-26).** R2 keeps no POSIX mode (an object has only an mtime), so every `rclone copy` out of it writes 0644; archives and hand copies do the same. The launcher scripts' `chmod +x llama-server*` patches (52abd6f1, 84e59f2d, 44b01e98) each missed a path, and an installed 4.7.0 copy still has `whisper-server` and `rpc-server` at 0644. Symptom: `fork/exec binaries/linux/<flavor>/llama-server: permission denied` (the UI once blamed RAM for it). Now `resolveBinary` (each auto candidate, before the device probe), `startInternal`, `ResolveRPCServerBinary` and `whisper.Server` call it for files inside `binaries/<os>/<flavor>/` only; a custom `binary_path` or a PATH binary is never touched. After any manual `rclone copy`/`cp` into the dev tree nothing needs a chmod any more; the CI and installer `chmod` lists are still there (redundant, not removed). The dev tree itself was 0644 for amd/cpu/cpu-arm64 after the 2026-10-25 engine update (`nvidia`, untouched, 0755).
- **Not done:** `--n-cpu-moe` / `--cpu-moe` for MoE models on small VRAM (no MoE model and no discrete GPU here); full offload on a discrete Vulkan GPU (only an APU was available); shrinking the system prompt (first turn only: the layout is already cache-friendly, see the cache-figure gotcha above, and at ~130 t/s the first turn is no longer the bottleneck); `~/.memo` (the installed copy) was not touched.

**Riverpod / async notifiers**
- Riverpod can rebuild the **same `Notifier`/`AsyncNotifier` class instance** (not a fresh one) when a provider is invalidated while something is still watching it — confirmed empirically in this codebase (`build()` → `onDispose` → `build()` again, same object), not just a theoretical edge case. **Never use a plain `bool` "am I disposed" flag that's only initialized once in a field declaration or reset unconditionally in `build()`** — both are wrong: never resetting it means it stays permanently `true` after the *first* such cycle (poisoning every future call for the rest of the session — this was the real, final root cause of the 2026-07-14 "durdur" button bug, three fix-attempts deep); resetting it unconditionally in `build()` "un-disposes" an *old*, still-running, abandoned call from the previous generation, letting it clobber shared state meant for the new one (this is what BUG-H2 already guards against — see `messages_notifier_dispose_test.dart`). **Use a monotonically-incrementing `int _generation` counter instead**: bump it once per `build()`; every async method captures `final myGeneration = _generation;` at its own entry and only touches shared state while `_generation == myGeneration` still holds. See `MessagesNotifier` in `frontend/lib/providers/chat_provider.dart` for the reference implementation, and `messages_notifier_stale_disposed_flag_test.dart` for the regression test that forces this exact instance-reuse cycle.

**Client-side state vs. server identity (2026-08-13)**
- **A client's saved auth state can outlive the backend it was recorded against, and the browser will never tell you.** localStorage is keyed by *origin*, so wiping a self-hosted Memo and reinstalling it hands the same `http://<lan-ip>:8090` to a completely new backend while every stored key survives. Reported live from a Raspberry Pi: `memo_auth_setup_done` alone suppressed the setup screen permanently (`authGateProvider`'s `needs_setup && declined -> ok` branch read it as a deliberate choice) while every API call 401'd — and **neither Ctrl+Shift+R nor Ctrl+F5 helps, because a hard reload only bypasses the HTTP cache**; the only fix was clearing site data by hand in DevTools. Two layers guard this now and both must be kept working: (1) `/api/setup/status` returns `install_id` (`internal/app/install_id.go`, random per install, dies with the data dir), and the gate wipes server-coupled state on a mismatch; (2) the gate re-probes and drops the declined flag when a non-loopback source gets a 401, which is the only layer that works against backends too old to report an id. **If you add a SharedPreferences key that means anything about a specific backend (a credential, a session identity, a first-run milestone), add it to `serverCoupledPrefsKeys` in `frontend/lib/core/local_session_state.dart` in the same change** — that list is the whole mechanism, and a key missing from it silently reopens a narrower version of this bug. Device preferences (`memo_locale`, `memo_theme_mode`, `memo_streaming`, `memo_beta_features`) and `memo_api_base_url` must stay out of it: clearing the base URL strands the client. `install_id` is deliberately excluded from `ExportData` — a restored backup must read as a new install.
- First sight of an `install_id` records it **without** resetting. Every existing client upgrades into that state holding a valid sign-in; resetting on first sight would sign out every working user to catch the few who are broken.

**Auth-gate startup race — audit by SHAPE, not by class name (BUG-ONB4/5/6/11)**
- `AppShell`'s `IndexedStack` builds **every** screen at app start, before the auth gate opens. Any one-shot fetch reachable from that build hits a gated backend, 401s, and — unless something retries it — stays broken for the whole session while the rest of the app works fine. This has now been fixed **four separate times**, each time because the previous audit searched for the wrong *shape*: BUG-ONB4 covered polling providers, BUG-ONB6 audited `AsyncNotifier.build()` + `apiClientProvider` (17 providers), and both left survivors — `gpuInfoProvider` (BUG-ONB5) and then `gatewayModelsProvider` + `RoutinesScreen`/`CalendarScreen` (BUG-ONB11). **Before declaring this class of bug swept, check all four shapes, not just the one that matches the last fix:** (1) `AsyncNotifier`/`StateNotifier` `build()`/constructor fetches, (2) plain `FutureProvider`s (no retry loop — a 401 is permanent), (3) `StatefulWidget` `initState`/`addPostFrameCallback` fetches that set widget state, (4) polling loops. Shape (3) is invisible to any provider-oriented graph query.
- The fix is uniform: `if (authGateBlocked(ref.read(authGateProvider).valueOrNull))` → mount a safe default (never an error), and recover on the gate transition — providers via `app_shell.dart`'s single centralized `ref.listen` on `authGateProvider`, screens via their own `ref.listen` in `build()` (see `routines_screen.dart`). **Prefer the centralized listener over per-call-site invalidation:** `gpuInfoProvider` is still invalidated from `auth_gate_overlay.dart`'s five login paths, and that list only knows about logins — it misses every other way the gate can open.
- **A local pref that mirrors backend config is not a device preference.** `memo_beta_features` mirrors `cfg.Beta` and is meant to be consulted only until the server answers — but `_showSwarmNav` fell through to it whenever the answer wasn't `beta:true`, so a stale local `true` beat a perfectly good `beta:false` forever. When a provider swallows its failure into a plausible-looking map (`remoteAccessProvider` returns `{'enabled': false}` on error), callers cannot tell "server said no" from "server hasn't answered" by null-checking — test for the **key** the real response always carries. Such mirrors belong in `serverCoupledPrefsKeys`, not in the preserved set.
- Reproducing this needs a genuinely gated backend reached from a **non-loopback** address. A local desktop run never shows it: `remoteAuthOK` trusts loopback, so the gate is never up in the first place.
- **A gate check in `build()` is not enough by itself — the `catch` block matters too (BUG-ONB12).** `orchestraConfigProvider` had the `authGateBlocked()` guard from BUG-ONB6, but its `catch` still pushed any *other* fetch failure into `errorMessageProvider`. Harmless for a provider only a screen the user opened reads — but this one is also watched **ambiently** by always-mounted widgets (`engine_strip.dart`, `chat_input.dart`'s Orchestra icon), so a transient failure while Orchestra was off surfaced an unrelated toast with no connection to anything the user was doing. `activeProviderTypeProvider`/`remoteAccessProvider` already learned this: an ambiently-watched provider's `build()` must degrade **silently** on any failure (`debugPrint` only), not just on a blocked gate — a dialog/tab the user explicitly opened to look at that data can still show the error via its own `.when(error: ...)` branch. Before adding `errorMessageProvider.notifier).state = ...` inside any provider's `build()`/constructor, check whether it's read from an always-visible widget, not just a screen the user navigated to.

**Flutter**
- **The look is chosen at run time (2026-12-23, `frontend/DESIGN.md`).** `MemoTheme.accent`, `.red`, `.radiusMd`, `.shadowLg` … are getters that return the active design and palette, so an expression that uses one cannot be `const`. `MemoLook` (`widgets/memo_look.dart`) calls `MemoTheme.activate` and marks the whole tree for rebuild; never give MaterialApp a new key instead, that throws away drafts and open dialogs. Caches built from tokens are keyed by `MemoTheme.revision` and take colours from `MemoTheme.colors` (during the theme animation `MemoTheme.of(context)` returns in-between colours that would stay in the cache). Colours live in `core/palettes.dart` and must pass `palettes_contrast_test.dart`. Look at a change with the **UI Gallery** workflow.
- Localized labels vary in width far more than they look — Turkish generally runs longer than English. A `Row` of buttons that fits in one language can overflow in another: the auth gate footer threw `RenderFlex overflowed by 54 pixels` under Turkish the moment a second action button was added, while passing under English. Use `Wrap` for rows of localized actions, and remember that a widget test only exercises whatever locale happens to be the default.
- `IndexedStack` keeps every screen mounted forever: any polling loop must stop itself via `VisibilityDetector` / `AppLifecycleListener` / `ref.onDispose`, or it leaks and polls in background.
- **A file already having `import '../../../core/l10n.dart'` and calling `L10n.t(...)` in some places doesn't mean it's fully localized** — `settings/tabs/backup_restore_tab.dart` and `learning_tab.dart` had complete, correct TR+EN keys sitting unused in `l10n.dart` for a long time while the widgets still called `Text('hardcoded Turkish literal')` directly (a half-finished migration). Before assuming a string is covered, grep the actual widget for the literal, not just check whether the key exists — see the Agent Working Rules #8 grep, it exists specifically to catch this. Also: an existing key can itself be wrong — several (`add_provider`, `no_providers`, etc.) had plain English text sitting in the **Turkish** map, so even a correctly-wired `L10n.t()` call silently showed English under the Turkish locale. Fixed 2026-07-14 across all 11 `settings/tabs/*.dart` files (`fe872eb`) and, in a later pass, `chat_message_list.dart`/`chat_input.dart`/`skill_config_dialog.dart`/`permission_dialog.dart`/`permission_history.dart` (BUG-M3, `79bda62`/`fac700f`/`f53c2ec`). ~~Re-audited 2026-07-20 with the Rule #8 grep: `orchestra_config_dialog.dart` and `provider_config_dialog.dart` still have real hardcoded Turkish literals right now (`provider_config_dialog.dart`: "İptal", "Kaydet", "Model bulunamadı" among others) despite `f53c2ec`'s commit message claiming "provider and skill config dialogs" were both covered — skill's dialog is actually clean, provider's is not; don't trust a commit message's file list over grepping the file itself. `agent_screen.dart` has one leftover ("Agent" label, `:316`, likely low priority but unaudited either way). These three are still open, not yet fixed.~~ → stale, re-verified 2026-07-29: all three are clean now (fixed by intervening commits `af33c59`/`377d5be`/`36c8a38`/`1530a4d`, none of which called this bullet out explicitly — exactly the "don't trust the commit message" lesson this bullet already taught, now cutting the other way). Repo-wide Rule #8 grep across `frontend/lib/**/*.dart` for `Text(`/`Tooltip(`/`SnackBar(`/`AlertDialog(` with a quoted literal not wrapped in `L10n.t(...)` found zero real violations — the only matches were `'WhatsApp'` (brand name, routines_screen.dart), a dropdown's own data value (`chat['display_name']`), and a `fontFamily: 'JetBrains Mono'` (not user-facing text). Cross-checked common hardcoded UI words directly (İptal/Kaydet/Tamam/Sil/Ekle/Kapat/Devam/Vazgeç/Onayla/Ayarlar/"Model bulunamadı") — every hit lives only inside `l10n.dart`'s own maps.
- Backend JSON must be checked with `is` before casting — `as List`/`as Map` on unexpected payloads has crashed the UI in 5+ places before.
- New user-facing strings go through `frontend/lib/core/l10n.dart`.
- **The Flutter UI now defaults to English** (2026-08-13) — an unset `memo_locale` falls through to `MemoLocale.en`; only an explicit `'tr'` selects Turkish, so anyone who already chose a language keeps it. Rationale: first contact is now a browser pointed at a self-hosted box, not a Turkish desktop user. **Rule #8 is unchanged — every new string still needs BOTH a TR and an EN entry.** Widget tests must not hardcode a literal in either language; read the same `L10n.t('key')` the widget does (see `settings_dialog_test.dart` / `permission_dialog_test.dart`), or the next default change breaks them. **Known open seam:** the backend still emits some user-facing strings in Turkish regardless of this setting (see Code Style below) — they don't go through `L10n`, so an English UI still shows Turkish system messages. Closing that means routing them through `Identity.UILanguage`; not done, deliberately scoped out.
- Unexplained plugin build failure? Check `~/.pub-cache` for 0-byte/partial package downloads **before** adding `dependency_overrides` (see 2026-07-04 note above).
- **2026-08-11: jni 1.0.1+ is uncompilable with clang ≥ 16** (`dartjni.h`'s `attach_thread()` dropped the `(void**)` cast; `-Wincompatible-pointer-types` is a hard error in C since clang 16 / GCC 14). It entered the lockfile **collaterally** — commit `ad6f9aa` (an unrelated CI fix) ran `flutter pub get` and silently bumped jni 1.0.0 → 1.0.3, breaking every desktop build (Linux/macOS/Windows; jni is compiled because it declares `linux`/`windows` `ffiPlugin` and is forced into the graph by `path_provider_android 2.3.1`, the current latest). Fixed by pinning `jni: 1.0.0` in `dependency_overrides` (comment in `pubspec.yaml` explains why). No upstream fix exists yet (1.0.1 retracted, 1.0.2/1.0.3 share the regression). **Lesson: when an unrelated commit touches only `pubspec.lock`, diff it for collateral dependency bumps and spot-check the jni version — this class of failure re-enters the repo via plain `pub get`.**

**Types & misc**
- `skill.DangerLevel` and `agent.DangerLevel` are separate named types — they do not cross-assign.
- Turkish + English mixed user-facing text was intentional (target users were Turkish). As of 2026-08-13 the Flutter UI defaults to English — see the l10n bullet under "Flutter" above; the backend's own Turkish strings are now a known seam, not a design goal.
- sqlite-vec extension (`vec0.so`/`vec0.dll`) is bundled under `binaries/` — never add a runtime download for it.

---

## Known Open Work (pointers)

| Item | Where |
|------|-------|

Open bugs and technical debt are tracked in **`BUG_REPORT.md`** — don't duplicate the list here. As of 2026-07-12 (Session 24) it has 0 open items. ~~Onboarding / launchpad UX~~ is done and archived in `docs/plans/plan.md`.

---

## Code Style

- Go backend uses `http.ServeMux` — no external router dependency (gorilla/mux removed).
- Turkish error messages mixed with English across the Go backend. This was intentional when the target users were Turkish; since the Flutter UI defaults to English (2026-08-13) it is a **known open seam** instead — an English UI still surfaces Turkish backend strings (`"⚠️ Yerel model yüklenmemiş..."`, `"⏹️ Cevap durduruldu."`, `"hafıza kaydedildi"`, …). They bypass `L10n` entirely; fixing it means routing them through `Identity.UILanguage`. Not scheduled — don't add new Turkish-only backend strings in the meantime.
- CGO required: `CGO_ENABLED=1 go build/test/run`. `-tags "sqlite_fts5"` required too — see `docs/CGO_FLAGS.md`.
- sqlite-vec extension binary (`vec0.so`/`.vec0.dll`) is bundled under `binaries/` — no runtime download.

---

## Version

**v3.1.2** (open beta, 2026-07-06) (Go 1.26, Flutter 3.10+, flutter_riverpod 2.4, dio 5.4, flutter_markdown 0.6, mattn/go-sqlite3, sqlite-vec)
