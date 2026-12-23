# API Reference

Memo Backend runs a REST API on `localhost:8090` (default). Every `/api/*` route is also aliased under `/api/v1/*` (see `route()` in `internal/webserver/server.go`).

## Authentication
Local (`localhost`) connections are open, no token required. **Remote access (LAN, ngrok, or Tailscale) requires the access token** shown in Settings on every request — this was previously optional and is now enforced (v3.3.3 security fix). The mobile app already sends it; a custom tool talking to the remote API directly needs to add it too. A request relayed by a tunnel or reverse proxy (it carries `X-Forwarded-For` or a similar header) counts as remote even when Memo only listens on `localhost`.

For a self-hosted server, this token model sits alongside a full **account system**: `token`, `password`, `token+password`, or (opt-in, loudly warned about) `none` auth mode, selectable per-server. A server can host more than one account — an admin plus any number of user accounts — each with its own password and its own set of seven granular permissions (Models, Memory, Agent, Calendar, WhatsApp, Telegram, Routines). Permission checks are enforced per-request: `requirePermission` (GET/HEAD-exempt) or `requirePermissionStrict` (no exemption, used for Memory) wrap the relevant handlers below. See the **Accounts & Permissions** section and [Self-Hosting](SELF_HOSTED.md).

## Developer API Gateway (Anthropic-compatible)
`POST /v1/messages` implements the server side of Anthropic's Messages API wire format (`internal/anthropicapi/`), so tools that only know how to talk to Anthropic — most notably **Claude Code** via `ANTHROPIC_BASE_URL` — can point at Memo instead. Model selection uses a `type/model-id` format (`local/qwen2.5`, `openai/gpt-4o`, ...). See Sidebar → Developer for the base URL/token/live request log.

`POST /v1/models` and `POST /v1/chat/completions` (`internal/openaiapi/`) are the OpenAI-compatible sibling of the same gateway, for tools that only speak OpenAI's wire format. Both this and the Anthropic-compatible endpoint above now **enforce the configured API key for any non-loopback caller** (v4.5.0 security fix) — previously, with "Require API Key" left off and remote access on, either could be reached by anything else able to reach the port, no credential at all.

This list below is not exhaustive — there are 180+ registered endpoints as of v4.6.0. It groups the major ones by area; see `internal/webserver/server.go`'s `route(...)` calls for the full, current list.

## Endpoints

### 💬 Chat
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `POST` | `/api/send` | Send a standard JSON message (non-streaming). Optional `chat_id` |
| `POST` | `/api/send/stream` | SSE streaming response. Body: `message`, optional `chat_id`, optional `options` `{auto_permission, web_tools}` — this client's own settings for this one request (they never change a backend-wide flag; absent = follow the backend) |
| `POST` | `/api/send_file` | File/image message (Multipart: `file`, `message`, optional `chat_id`), max. 50 MB. Pictures go to the model as pictures; PDF, .docx and text files are read for their text, anything else is refused with a message. In a Claude Code/Codex chat the file is handed to that CLI |
| `POST` | `/api/send_file/stream` | The same as an SSE stream (what the app uses) |
| `GET` | `/api/chats` | List all sessions |
| `POST` | `/api/chats/new` | Create new session |
| `POST` | `/api/chats/switch` | Switch active session |
| `POST` | `/api/chats/delete` | `{id, forget_memories}` — delete a session; `forget_memories: true` also deletes what Memo learned in it (restorable for 30 days) |
| `POST` | `/api/chats/pin` | `{id, pinned}` — keep a chat at the top of the app's chat list. `/api/chats` marks it with `pinned`; its order stays by last use |
| `GET` | `/api/chats/search?q=` | `[{chat_id, title, updated_at, message_index, snippet}]` — chats with a message that contains the text, newest first, at most 50, from two letters on. Capitals and Turkish letters do not matter |
| `GET` | `/api/messages` | Get a chat's history. Pass `chat_id` — without it the call acts on the global active chat, which another client can switch at any moment. `/api/messages/update` and `/api/messages/delete` take `chat_id` too |
| `POST` | `/api/messages/truncate` | `{chat_id, index}` → `{removed, attachment}` — remove the person's message at `index` and everything after it, to ask it again. `attachment` is `{name, data}` (base64) when it came with a picture or document (of a document: its text), else `null`. 409 while the chat is answering, refused for Claude Code/Codex chats |
| `GET` | `/api/messages/memories?chat_id=&index=` | `[{id, kind, text, date, state}]` — the memories that went into an answer, as they are now. `kind`: `fact`, `conversation`, `mail`; `state`: empty, `changed`, `gone` (deleted or merged) or `unknown` (the memory cannot be read). Needs the memory permission. Empty for answers from before 5.3, which only have `memory_used` |
| `GET` | `/api/chats/streaming` | `{"chat_ids": [...]}` — every chat that is generating a reply right now (the sidebar's "still working" spinner; covers background tasks, WhatsApp/Telegram replies and other browser tabs) |
| `POST` | `/api/chats/stop` | `{chat_id}` → `{stopped}` — ends whatever is running in that chat (an answer, an agent, a queued message, a Claude Code/Codex job). Closing the stream does not: a turn goes on when its client leaves and its answer is saved. Incognito turns are the exception, they end with their connection |
| `GET` | `/api/chats/turn?chat_id=` | `{running, permission?}` — is this chat still working on an answer, and the permission question it is waiting on (an `agent_event` with `wait_secs` left) |
| `GET` | `/api/notices` | Trouble with your own data that is still unsolved or unread: `[{id, kind, path?, count?, detail?, names?}]`. `kind` is `config_reset` (config.yaml could not be read; it was kept at `path` and every setting is back to its default), `config_partial` (only the unreadable values are), `chats_damaged` (`count` chat files could not be read and were kept), `chats_not_saved` (the last save of a chat failed) or, for admins only, `mcp_general_memory` (the connected agents in `names` reach the general memory since 5.3) |
| `POST` | `/api/notices/dismiss` | `{id}` — do not show this notice again. Admin only |
| `GET` | `/api/status` | System status + memory count |
| `POST` | `/api/incognito` | Toggle incognito mode |
| `GET`/`PUT` | `/api/system-prompt` | Get/update system prompt. Admin only |
| `PUT` | `/api/config/key` | Admin only. `{key, value}` — change one `config.yaml` setting by its dotted name (`memo config set`); answers with the value that was stored. `remote_access.*` is refused |
| `GET` | `/api/context?chat_id=` | The context gauge (v4.6.0): `{provider, model, window, used, used_real, percent, categories:[{key,tokens}], auto_compact_enabled, auto_compact_pct, summarized_messages, limits:[{label,remaining_percent,reset_at}], limits_vendor}`. `used` is the provider's own prompt + reply token count when it reported one (`used_real`), a len/3 estimate otherwise; `categories` (`messages`, `summary`, `system`, `memory`, `skills`, `tools`, `current`) come from the last prompt Memo assembled and are scaled to the real count. `limits` lists the account's allowance windows for a Subscriptions model (`5h`, `7d`, or one unlabeled per-model figure) and is `[]` otherwise. Read-only; answers from memory and the quota cache, never a model call |

**Provider errors.** An `error` chunk (and the saved message) is a plain sentence in the UI language with the HTTP status as a trailing `(HTTP n)` tag, not the vendor's raw text — `App.FriendlyError`, applied at the SSE boundary and when the message is saved. The raw text is classified first (the quota card parses its reset time) and logged.

#### Marker chunks on a chat SSE stream (`/api/send/stream`, `/api/send/file/stream`)
A streamed chunk is ordinary reply text unless its `finish_reason` names one of these markers. Clients must treat an unknown marker as "ignore", never print it.

| `finish_reason` | `content` | Meaning |
| :--- | :--- | :--- |
| `heartbeat` | empty | Sent after 10 s of silence so a long, quiet thinking phase is not mistaken for a dropped connection. A client's own timeout should be an *idle* timeout that these reset |
| `agent_event` | JSON | A tool event (call, result, permission request) — render as a badge, never as text. Parse defensively |
| `browser_frame` | JSON `{screenshot, timestamp}` | A fresh screenshot of the interactive browser after a page-changing tool. Streams to the live panel only and is never saved into the chat history |
| `quota_exhausted` | JSON `QuotaSignal` | The turn failed because the allowance behind the model ran out; arrives just before the error chunk |
| `quota_low` | JSON `QuotaSignal` | The turn worked but 10% or less is left; sent once per allowance window |

`QuotaSignal` (`internal/models/quota_signal.go`): `kind` (`exhausted` \| `low`), `provider`, `model`, `vendor`, `remaining_percent` (0–100, `-1` unknown), `reset_at` (RFC 3339, empty when unknown), `window` (`5h`, `7d` …). The quota markers are added in one place, `Server.withQuotaSignals`; CLI-agent streams, WhatsApp streams and the Self-Driving loop are not wrapped. A plain chat turn is ended by *silence* (300 s with no chunk, first word included) plus a 30-minute cap, not by a fixed total length.

### 🧠 Memory
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/memory/files` | List memory files |
| `DELETE` | `/api/memory/files` | Delete a memory file |
| `POST` | `/api/memory/clear` | Clear all memory for good, recently deleted included (the only delete that cannot be undone). `{"only": "history"}` deletes just the kept conversations and can be restored |
| `GET` | `/api/memory/export` | All memories as one JSON file |
| `POST` | `/api/memory/import` | Add the memories of such a file: `{imported, skipped, failed}` (`skipped` = already there). Works without an embedding model; vectors follow in the background |
| `PUT` | `/api/memory/settings` | `{top_k, min_similarity}`, or `{auto_fact_extraction}` alone to switch learning facts from conversations |
| `GET` | `/api/memory/known-facts` | Every currently pinned fact ("what Memo knows about you") — same shape as the debug-search results, no query needed |
| `GET` | `/api/memory/conversation?limit=&offset=` | A page of ordinary (non-pinned) conversation memories: `{results, total}` |
| `POST` | `/api/memory/delete-by-ids` | `{ids: [...]}` — delete exactly those records (never a pattern); returns `{deleted: n}`. They stay restorable for 30 days |
| `GET` | `/api/memory/deleted?limit=&offset=` | Recently deleted: `{results: [{id, content, user_msg, deleted_at, reason, replaced_by}], total, keep_days}`; `reason` is `user`, `notes`, `replaced`, `dream`, `merged` or `stale` |
| `POST` | `/api/memory/deleted/restore`, `/api/memory/deleted/purge` | `{ids: [...]}` — bring deleted records back (`{restored: n}`) or remove them for good now (`{purged: n}`) |
| `GET` | `/api/memory/dream/runs` | What Dream and the daily duplicate pass merged in the last 30 days: `[{id, at, reason, changes: [{from: [...], into}]}]` |
| `POST` | `/api/memory/dream/undo` | `{id}` — undo one run as a whole; returns `{restored: n}` |
| `POST` | `/api/memory/pinned/update` | `{id, content, tags}` — rewrite one pinned fact |
| `GET` | `/api/memory/from-chat?chat_id=` | What Memo keeps of one chat: `{facts, messages}` (facts it learned there, messages it kept; not what a person saved or edited, and nothing from before the chat was recorded) |
| `GET` | `/api/memory/learned?limit=` | The facts Memo learned by itself, newest first — same shape as the debug-search results |
| `POST` | `/api/memory/learned/undo` | `{id}` — take back a fact Memo learned by itself; the fact it had replaced comes back. Returns `{undone}` |
| `GET` | `/api/memory/forget/search?q=&chat_id=&chats=&limit=` | What `/forget` would delete: saved facts containing every word of `q` (whole words, no wildcards), or old chat messages with `chats=1`: `{results, total}`. Deletes nothing |
| `POST` | `/api/memory/explicit/save` | `{content, tags, chat_id}` — save an explicit "remember this" memory (works with no embedding model configured). With `chat_id` it goes into the memory that chat reads: `{ok, project}`, or `{ok: false, reason}` (`memory_off`, `no_project`) |
| `POST` | `/api/memory/explicit/delete` | `{pattern}` — older one-step forget: saved facts containing the whole word(s), at least 3 letters. Prefer the search above plus `delete-by-ids` |

### 🏭 Models
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/models/local` | List downloaded .gguf files |
| `DELETE` | `/api/models/local` | Delete a local model, with all its parts |
| `POST` | `/api/models/import` | `{path}`: add a GGUF file of the server's disk, with its other parts and its vision add-on. Returns at once; a copy that takes time is listed under `download/progress` with `kind: "import"` |
| `POST` | `/api/models/start` | Start a model in place of the running one. `ctx_size`: `0` keeps the size chosen for this model (or picks one from the free memory), `-1` goes back to automatic. A failure has the reason as text and its code in `X-Memo-Error-Code` |
| `POST` | `/api/models/stop` | Stop the running model; it is not started again at the next launch |
| `GET` | `/api/models/status` | Model runtime status; `starting` names a model being loaded, `next_model` the one the next message starts |
| `GET` | `/api/gpu` | GPU detection info (NVIDIA/AMD/Metal) |
| `POST` | `/api/models/search` | Search HuggingFace for GGUF files |
| `GET` | `/api/models/files?repo=` | Model files of a repository. A model in several files is one entry (`parts`). `502` with the reason when Hugging Face cannot be reached |
| `POST` | `/api/models/download` | Start a download, or continue one that failed or was interrupted |
| `GET` | `/api/models/download/progress` | Running and failed downloads; `error` is the reason in the interface language |
| `POST` | `/api/models/download/cancel` | Stop a download, or dismiss a failed one; what had arrived is deleted |
| `GET` | `/api/models/llama/check` | Check if llama.cpp binary exists |
| `POST` | `/api/models/llama/install` | Install or repair the engine in the background: Memo's own signed package first, llama.cpp's otherwise |
| `GET` | `/api/models/llama/install/status` | `running`, `step` (`download`, `install`, `build`), `percent`, and `error` when the last installation failed |

### 🔌 External Providers
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/providers` | List all provider configs. `connected` is true only after a message or test with exactly that key and model went through; `error` says in words why the last one failed; `on_this_computer` is true when nothing sent to it leaves the computer |
| `PUT` | `/api/providers` | Add/update a provider config. `models` (`[{"id"}]`) replaces the saved list, `context_tokens` the context window; leave either out to keep it. `original_name` renames the provider of that name: whatever uses it (active provider, Orchestra, decisions, pictures, mail replies) moves along; a taken name answers 409 |
| `DELETE` | `/api/providers` | Delete a provider config |
| `POST` | `/api/providers/test` | Test provider connection with one short message. A failure carries `error` (a sentence in the UI language), `code` (`key`, `credit`, `access`, `model`, `network`, `blocked` when "Only on this computer" is on, `other`) and `detail` (the provider's own words) |
| `GET` | `/api/providers/active` | Get active provider type |
| `PUT` | `/api/providers/active` | Set active provider (`""` = local model, which is started; its name comes back as `starting_model`) |
| `GET` | `/api/providers/effort-levels` | Reasoning-effort levels for the active model, if supported |
| `POST` | `/api/openrouter/connect` | OAuth connect flow for OpenRouter |
| `GET` | `/api/kilo/models` | Live model list from Kilo Code (app.kilo.ai), free models flagged |
| `GET` | `/api/opencode-zen/models` | Live model list from OpenCode Zen, without the `-free` models (they only answer inside the OpenCode app) |

### 👤 Accounts & Permissions (self-hosted)
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/setup/status` | Whether a self-hosted server has an admin account yet; `setup_code_required` says that this caller has to send the setup code |
| `POST` | `/api/setup/create-admin` | First-run: create the admin account. From another device the body needs `setup_code` (403 `setup_code_required` / `setup_code_wrong`); the code is in the backend's log, in `memo remote status` and in `setup_code` of `GET /api/remote-access`. Passwords: at least 10 characters (`password_too_short`) |
| `POST` | `/api/setup/create-device` | First-run without an account: switch to device tokens and get the first one. Same `setup_code` rule |
| `GET`/`POST` | `/api/accounts` | List accounts / create a new account |
| `GET`/`PUT`/`DELETE` | `/api/accounts/{id}` | Get/update/delete one account |
| `POST` | `/api/accounts/{id}/password` | Change an account's password. Your own needs `current_password`; an admin session changes any other account; on the computer Memo runs on no session is needed |
| `GET`/`PUT` | `/api/accounts/{id}/permissions` | Get/update an account's 7 granular permissions. With none of them the account can only chat: its turns get no agent tools, and every route that starts tasks, answers a tool approval or changes a setting for everybody answers 403. So does reading the memory, the calendar, messages, task lists, routines and Memo's event log; what Memo adds to a chat turn by itself (memories, calendar, mood) is left out in the same way |

### 🤖 Agent Mode
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/agent/enabled` | Get agent mode status |
| `PUT` | `/api/agent/enabled` | Enable/disable agent mode |
| `GET`/`PUT` | `/api/agent/turn-limit` | `{minutes}` — how long one agent answer may take (0 = no limit; Code Mode gets three times as long) |
| `POST` | `/api/agent/permission` | Respond to a permission request: `{request_id, policy, reason?}`. `policy` is `allow_once`, `allow_session`, `allow_forever` or `deny_once`/`deny_forever`, anything else is a 400, an answer that comes too late a 409; `reason` reaches the agent with a refusal. The request's `agent_event` carries `preview`, `cwd`, `risk` (`outside`, `destructive`, `opaque`), `risk_detail`, `remember` (what "always" covers: `command`, `tool` or nothing) and `wait_secs` |
| `POST` | `/api/agent/permission/seen` | `{request_id, visible}` → `{wait_secs}`. Says that the question is on a person's screen, so it waits longer (15 min visible, 5 min hidden, otherwise 60 s). An unanswered question lets the agent go on without the step |
| `GET` | `/api/agent/permissions` | List permanent permissions (`command` and `project` say what a rule covers) |
| `DELETE` | `/api/agent/permissions` | Revoke (with `?id=`) or clear all permissions |
| `GET` | `/api/agent/undo?chat_id=` | The chat's last file change by the agent: `{id, path, name, action, time, changed_since}`; 404 when there is none. Needs the agent permission |
| `POST` | `/api/agent/undo` | `{chat_id?, id?, keep_both?}` takes that change back. 409 when the file was changed since (or `id` is no longer the last change); `keep_both` then leaves the file and writes the earlier version next to it (`kept_as`) |
| `GET` | `/api/agent/changes?chat_id=&turn_id=` | What one agent turn changed: `[{name, action, added, removed, folder?, no_text?, diff, changed_since?}]`. `turn_id` comes from the turn's `file_changes` event; 404 when nothing is recorded any more. Files changed by shell commands are not in it. Needs the agent permission |
| `POST` | `/api/agent/changes` | `{chat_id, turn_id, name?}` puts these files (or the one named) back to how they were before the turn: `{restored, kept}`. Files changed after the turn are left alone and listed in `kept` |

### 💚 WhatsApp
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/whatsapp/status` | Pairing/connection status |
| `POST` | `/api/whatsapp/start` | Start the client, generate a QR pairing code |
| `POST` | `/api/whatsapp/stop` | Pause: disconnect and stay disconnected, also after a restart; the session is kept. `start` resumes |
| `POST` | `/api/whatsapp/logout` | Log out and clear the paired session |
| `POST` | `/api/whatsapp/send` | Send a message |
| `GET` | `/api/whatsapp/search` | Search WhatsApp message history |
| `GET` | `/api/whatsapp/chats` | List recent chats |
| `GET` | `/api/whatsapp/messages` | Get messages for a chat |
| `GET` | `/api/whatsapp/avatar` | Fetch a contact's avatar |
| `GET` | `/api/whatsapp/stats` | Message/contact counters |
| `PUT` | `/api/whatsapp/chat-mode` | Configure the dedicated WhatsApp-only chat executor |
| `POST` | `/api/whatsapp/chat-stream` | SSE stream for the WhatsApp-only chat mode |
| `POST` | `/api/whatsapp/self-chat-assistant` | Enable/configure the self-chat assistant (message your own number, get a full Memo assistant back) |

### ✈️ Telegram
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/telegram/status` | Bot connection/owner-link status |
| `POST` | `/api/telegram/connect` | Connect with a bot token, start long-polling |
| `POST` | `/api/telegram/pair` | `{"code","expires_in_seconds"}` — the code that makes the account sending it to the bot its owner. Needs the Telegram permission |
| `POST` | `/api/telegram/unlink` | Forget the owner, keep the bot token |
| `POST` | `/api/telegram/stop` | Stop the client without clearing the token; a paused bot sends nothing either |
| `POST` | `/api/telegram/disconnect` | Disconnect and clear the stored token/owner link |

### 🎨 Image generation
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/image/config` | `{"auto_route": bool, "default_provider": "", "default_model": ""}` — whether a picture asked for in chat goes to an image model on its own, and the default image model API-key providers use (a Subscriptions account always uses its own account's image model) |
| `PUT`/`POST` | `/api/image/config` | Change any of those; omitted fields keep their value. A default image model needs both a provider and a model (or neither) and the provider must be configured — otherwise `400` with the reason. Admin-only write. |

### 🚗 Self-Driving Task Loop
Needs the agent permission, also for reading.

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`POST` | `/api/tasklists` | List task lists / create one from a `Task.md` |
| `GET`/`DELETE` | `/api/tasklists/{id}` | Get/delete a task list. `note` says why it stopped; each item has `status`, `note` (why it is stuck) and `result` (what was done) |
| `GET`/`PUT` | `/api/tasklists/{id}/plan` | Read/save the text of `Plan.md`; text without a readable plan is refused |
| `POST` | `/api/tasklists/{id}/approve-plan` | Approve a pending `Plan.md` |
| `GET` | `/api/tasks/running` | Live view of the currently-running task list |
| `GET` | `/api/tasks/events` | SSE stream of task-loop activity |
| `POST` | `/api/tasks/{id}/pause`, `/resume`, `/cancel`, `/skip`, `/inject` | Control a running task list from outside the model (pause/resume/cancel current item, skip it, or inject a message). Errors are `{"error": "…"}` in the interface language; a finished list cannot be cancelled |
| `POST` | `/api/tasks/{id}/retry` | Run the stuck items of a stopped list again and leave finished ones alone; `409` with the reason when it runs already, was cancelled or has nothing to retry |
| `GET`/`PUT` | `/api/taskloop/settings` | Persistent task-loop configuration |

### 🛠️ Code Mode
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`POST` | `/api/code-mode/prompt` | Get/set the system prompt for a Code Mode sub-mode (`plan`/`auto`/`build`). Admin only |
| `POST` | `/api/code-mode/prompt/reset` | Reset a sub-mode's prompt to its default |

### 🐾 Desktop Mascot
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/mascot/activity` | App-wide "what is Memo doing right now" activity signal the mascot window polls (also consumed by the terminal REPL's spinner) |

### 🎙️ Live Mode v2 (native audio-to-audio)
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`PUT` | `/api/whisper/enabled` | Voice input on this computer. Switching it on for the first time starts the download of its speech model and returns; it is on once that is done |
| `GET` | `/api/whisper/status` | `state` (`off`, `engine_missing`, `downloading`, `starting`, `ready`, `error`), progress, and `to_download`: bytes that switching on would fetch |
| `GET`/`PUT` | `/api/livemode/engines` | List/select the configured voice engine (Google Live, OpenAI Realtime, local fallback) |
| `GET` | `/api/livemode/engines/models` | Live model list for the selected engine |
| `POST` | `/api/livemode/session` | Start/manage a Live Mode v2 session |
| `GET`/`PUT` | `/api/livemode/active` | Get/set whether Live Mode is the active surface for a chat |

### 🎵 Orchestra Mode
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/orchestra/config` | Get orchestra configuration |
| `PUT` | `/api/orchestra/config` | Update orchestra configuration |

### ☁️ Cloud Sync
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`PUT` | `/api/sync/settings` | Get/update Google Drive sync settings |

### ⚙️ Config
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`PUT` | `/api/config/llama` | Get/update llama configuration |
| `GET` | `/api/image?path=` | `{data: <base64>}` for an image a chat message stored. Only files under the backend's own image directories are served (`..` and everything else is refused). Clients must load chat images through this, never from a local path — the file is on the backend's disk |
| `POST` | `/api/models/embedding/start` | Start embedding server |
| `POST` | `/api/models/embedding/stop` | Stop embedding server |

### 📅 Calendar
Needs the calendar permission, also for reading.

| Method | Endpoint | Description |
|---|---|---|
| `GET`/`POST` | `/api/calendar/events` | List events in `from`..`to` / add one |
| `DELETE` | `/api/calendar/events/{id}` | Take an event off the calendar (kept for 30 days, see notices) |
| `GET`/`PUT` | `/api/calendar/settings` | Reminder lead time, time guessing |
| `GET` | `/api/calendar/notices` | What messages did to the calendar and what Memo asks first: `kind` is `added`, `removed`, `suggest_add` or `suggest_remove`, with `who` wrote it, `conflict` and the `events` (calendar permission also for reading) |
| `POST` | `/api/calendar/notices/{id}` | `{action, event_id}` with `accept`, `undo` or `dismiss`; `event_id` picks one of several events |

### ⏰ Routines
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`POST` | `/api/routines` | List / create routines. Each carries `next_run`, `running`, the last result (`last_generated_content`, `last_generated_at`) and `last_error`, `next_attempt_at`, `missed_at` (routines permission also for reading). Creating, changing (`PUT`), `parse` and `run` also need the agent permission, the WhatsApp permission if the routine reads or writes a WhatsApp chat, the memory permission if it reads the memory (`insight`) and the calendar permission if it reads the calendar. When creating, `draft.whatsapp_source_jid` is the chat that is read, `whatsapp_target_jid` the one the result is sent to |
| `POST` | `/api/routines/parse` | Turn a plain-language description into a routine draft; `not_connected` names channels that were asked for but are not connected |
| `GET` | `/api/routines/channels` | Where a result can go besides the app: `{whatsapp, whatsapp_self_jid, telegram}` |
| `GET` | `/api/routines/notices` | The routines with news the person has not seen: `notice` is `ready` or `failed` |
| `PUT`/`DELETE` | `/api/routines/{id}` | Change the fields that are sent / delete a routine |
| `POST` | `/api/routines/{id}/run` | Run it now (202; 409 while it is running) |
| `POST` | `/api/routines/{id}/seen` | Take it off the notices |
| `POST` | `/api/routines/sync-offset` | Resync a device's timezone offset for its routines |

### ⏲️ Calendar
Needs the calendar permission, also for reading.

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/calendar/events?from=&to=` | The events that start in that time. A repeating one is listed once per date, each with an id of its own (`<series_id>@<unix start>`) and the `repeat` of the series |
| `POST` | `/api/calendar/events` | `{title, start_time, end_time, all_day, description, repeat}`; write `start_time` with the person's UTC offset. `repeat`: `{freq: daily\|weekly\|monthly\|yearly, interval, days: [0=Sunday..6], until: "2027-06-30"}` |
| `PUT` | `/api/calendar/events/{id}` | The same body. With the id of one date only that one changes; `?scope=all` changes the whole series |
| `DELETE` | `/api/calendar/events/{id}` | One date, or the whole series with `series_id` |
| `POST` | `/api/calendar/draft` | `{text, now}`: what a sentence means as an event (`title`, `start_time`, `time_guessed`, `repeat`). Nothing is saved |
| `GET` | `/api/calendar/export.ics` | The whole calendar as an iCalendar file (calendar permission also for reading) |
| `POST` | `/api/calendar/import` | `{ics}`: adds what is not there yet and returns `{added, known, simplified}`; `simplified` events repeat in a way Memo cannot and were added with their first date only |
| `GET` | `/api/calendar/reminders` | The events to remind of now: every event field plus `minutes_left` (negative once it began). One stays listed until it is dismissed or 12 hours have passed since the event began (calendar permission also for reading) |
| `POST` | `/api/calendar/reminders/{event id}` | `{action, start_time, minutes}`: `dismiss`, or `snooze` for `minutes` (default 10); `start_time` as the list gave it |

### 🔔 Proactive Learning & Self-Insight
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`PUT` | `/api/proactive/settings` | Get/update proactive learning level |
| `GET` | `/api/proactive/pending` | Poll for a pending suggestion. Admin only |
| `POST` | `/api/proactive/respond` | Accept/dismiss/suppress a suggestion; answers `accepted`, and starts nothing by itself |
| `GET` | `/api/proactive/patterns` | List learned patterns. Admin only |
| `POST` | `/api/proactive/patterns/forget` | Forget one pattern |
| `POST` | `/api/proactive/clear` | Clear all patterns |
| `GET` | `/api/memory/insight` | `/insight` — summarize recent mood/memory patterns |

### 🎙️ Live Mode / Text-to-Speech
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `POST` | `/api/tts/synthesize` | Synthesize speech for a chat reply |
| `POST` | `/api/tts/filler` | Short "thinking" filler sound |
| `GET`/`PUT` | `/api/tts/providers` | List/select TTS provider (local Piper or external) |
| `POST` | `/api/tts/providers/test` | Test an external TTS provider. Needs the models permission |
| `GET` | `/api/tts/voices` | List downloadable/local Piper voices |
| `POST` | `/api/tts/voices/download` | Download a voice |
| `POST` | `/api/tts/voices/select` | Select active voice |

### 🖧 Memo Swarm (beta)
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/swarm/status` | Current room/worker status |
| `POST` | `/api/swarm/host/create` | Create a Swarm room (become Host) |
| `POST` | `/api/swarm/host/workers/add`/`remove`/`reorder`/`share` | Manage joined workers and their compute share |
| `POST` | `/api/swarm/host/start`/`stop`/`close` | Control the Swarm session |
| `POST` | `/api/swarm/join`/`leave` | Join/leave a room with a room code |

### 📊 Usage Stats
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/stats/usage` | Requests, tokens, avg tok/s, per-model breakdown, 30-day history, and the prompt-cache split: `total_cached_prompt_tokens`, `total_cache_write_tokens` plus `cached_prompt_tokens` / `cache_write_tokens` on each per-model and per-category row. A zero means "the provider reported nothing", not a measured 0% |

### 🖥️ Claude Code / Codex CLI Providers (beta)
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/cli/status` | Whether `claude`/`codex` are installed, with version |
| `GET` | `/api/cli/running` | CLI jobs currently running in the background |
| `POST` | `/api/chats/project` | `{chat_id, project_path}` — turns an EMPTY chat into a project (agent) chat, or back into a plain one with `""`. 409 once the chat has messages, 404 for an unknown chat. Same permission as `/api/agent/chat` |
| `GET` | `/api/cli/commands` | The CLI's own `/` commands (project/personal/skill/built-in) |
| `GET`/`PUT` | `/api/chats/cli-provider`, `/api/chats/cli-workdir`, `/api/chats/cli-model` | Per-chat CLI provider/working-dir/model |
| `POST` | `/api/send/cli-stream` | Send a message to a CLI-provider chat (SSE) |

### 📁 Project folders (`.memo/`) — see [`PROJECT_FOLDER.md`](PROJECT_FOLDER.md)
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `POST` | `/api/projects/status` | `{path}` → `{root, id, name, set_up, declined, allowed, reason, enabled, should_ask}`. Writes nothing. Same permission as `/api/agent/chat` |
| `POST` | `/api/projects/setup` | `{path}` → creates `.memo/` and the starter files (never overwrites). 403 for the home folder, Memo's own folders, or a foreign `.memo` |
| `POST` | `/api/projects/decline` | `{path, declined?}` → remembers "never set up Memo in this folder" (`declined:false` undoes it) |
| `POST` | `/api/projects/permissions` | `{path}` → the project's `.memo/permissions.json` rules and their trust state on this device. Writes nothing |
| `POST` | `/api/projects/permissions/save` | Write the rules to `.memo/permissions.json`. A file with even one bad rule is rejected as a whole |
| `POST` | `/api/projects/permissions/trust` | Approve the file's current content on this device (trust on first use). A file that arrives with a clone, or changes later, is ignored until approved again |

### 🛠️ Developer API Gateway
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`PUT` | `/api/dev-gateway/config` | Get/update the gateway's config (API key requirement, memory integration) — shared by both the Anthropic- and OpenAI-compatible endpoints |
| `GET` | `/api/dev-gateway/models` | List `type/model-id` selectable models across local + configured providers |
| `GET` | `/api/dev-gateway/logs` | Live request log |
| `GET`/`POST` | `/api/dev-gateway/claude-code-cli` | Claude Code CLI connection: `{connected, model}`; POST `{connect, base_url, model}`, where `model` must be one the gateway lists. Claude Code gets its own settings back while Memo is closed |
| `POST` | `/api/dev-gateway/token/rotate` | Rotate the gateway's API key |

### 🔌 MCP server (see [MCP.md](MCP.md))
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `POST`/`GET`/`DELETE` | `/mcp` | MCP Streamable HTTP. Loopback and non-forwarded only; `Authorization: Bearer <client token>` on every request; 503 while the server is off |
| `GET`/`PUT` | `/api/mcp/config` | `{enabled, clients, groups, url}` / `{enabled}`. Clients never include tokens or their hashes; `last_used_at` is missing for one that never called a tool. PUT is admin-only |
| `POST` | `/api/mcp/clients` | `{name, groups?, memory_scope?}` → `{client, token, url, snippets: [{label, file?, text}]}` (ready-to-paste setup per agent). Without `groups` the client gets the defaults, an empty list is refused; `memory_scope` is `general` (default) or `all`. The token is returned only here. Admin-only |
| `PATCH` | `/api/mcp/clients/{id}` | `{groups?, memory_scope?}` → `{client}`. Same token; a removed right ends at once, also for a connected agent. Admin-only |
| `DELETE` | `/api/mcp/clients/{id}` | Revoke a client; its token stops working at once. Admin-only |
| `GET` | `/api/mcp/agents` | Coding agents found on this computer or connected: `{local, agents: [{agent, label, found, connected, manual?, client_id?, config_file?, problem?}]}`. For a caller on another device `local` is false and the list empty. Admin-only |
| `POST` | `/api/mcp/agents/{name}` | Connect an agent, or repair its connection, and turn the server on → `{agent, label, client_id, groups, config_file?, skill_file?, note?, manual?: {file, snippet, reason}}`; `manual` means the user has to add the snippet. Only from this computer (403 otherwise). Admin-only |
| `DELETE` | `/api/mcp/agents/{name}` | Disconnect an agent: undoes what connecting did. Only from this computer. Admin-only |
| `GET` | `/api/mcp/check?folder=` | What `memo mcp doctor` asks: `{version, enabled, memory: {on, ready, by_meaning}, project_root?, cannot_be_project?}`. Writes nothing. Admin-only |
| `GET` | `/api/mcp/approvals` | Calls from the `actions` group waiting for the user (clients without elicitation): `{approvals: [{id, client, tool, message, fields: [{name, value, cut?}], created_at, expires_in}]}`; `fields` start with the recipient, `expires_in` is in seconds. Admin-only |
| `POST` | `/api/mcp/approvals/{id}` | `{approve}` — answer one waiting call. A call waits 55 seconds. `410`: it has expired and nothing was sent; `409`: it was answered already. Admin-only |

### 🔑 Subscriptions & model selector
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` / `POST` | `/api/subscriptions` | Subscriptions (the bundled CLIProxyAPI sidecar): state (bundled?, running?, accounts, models, sign-in in flight) and the actions `login` (`provider`: `antigravity` \| `claude` \| `codex`), `cancel_login`, `logout`. POST is admin-only; GET needs the models permission, never starts the sidecar and waits at most ~2 s for quota figures |
| `GET` | `/api/providers/model?name=<provider>` | That provider's live models. For `Subscriptions` each model may carry `remaining` (0–1), `reset_at` and `quota_window`. Answers from a quota cache at once; add `fresh=1` (the picker's background refresh) to wait up to 3 s for current figures. Needs the models permission — it spends a stored key |
| `PUT` | `/api/providers/model` | `{name, model, activate}` — switch only that provider's model (every other setting survives); `activate` also makes it the active provider, so a selector needs one call |
| `POST` | `/api/providers/models` | `{type, api_key, base_url}` — the chat models a key the *caller* supplies (never a stored one) can use, newest first: `models`, `default` (a sensible one to start with) and `key_checked` (whether the vendor's list proves the key works). A failure looks like the one of `/api/providers/test`. Needs the models permission, because Memo itself calls `base_url` |

Quota comes from the vendor with the token in the credential file, which goes only to the vendor — never to this API, logs or UI. Antigravity reports it per model; Codex and Claude meter the account in windows, so the tightest window is applied to all of that vendor's models. The Claude parser is written from the endpoint's known shape and has not been verified against a live Claude sign-in.

### 🗂️ Skills
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/skills/list` | List installed skills |
| `POST` | `/api/skills/install` | Install a skill |
| `DELETE` | `/api/skills/remove/{name}` | Remove a skill |
| `GET` | `/api/skills/get/{name}` | Get one skill's manifest |
| `GET` / `PUT` | `/api/skills/active-list?chat_id=`, `/api/skills/active` (`{chat_id, names}`) | Get/set the skills active **in one chat**. Activation is per chat; a new chat starts with none |

### 🌐 Interactive Browser Pane
**Beta:** with Settings › Beta Features off, navigate/click/scroll/type answer `{error: "...beta feature..."}` and status reports no session; close stays allowed.

The live browser panel next to the chat drives one isolated Chromium session (`internal/browserengine/`). All session routes need the agent (tool-execution) permission, accept only `http`, `https` and a blank page (no `file://`), and answer `{screenshot_base64, url, error}` so the panel can repaint from a single round trip. `GET`/`PUT /api/browser`, `POST /api/browser/install` and `GET /api/browser/install/progress` manage the optional browser install.

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `POST` | `/api/browser/session/navigate` | `{url}` — an address without a scheme is accepted |
| `POST` | `/api/browser/session/click` | `{x, y}` in the screenshot's pixel space |
| `POST` | `/api/browser/session/type` | `{text, enter}` — typed into whatever the last click focused |
| `POST` | `/api/browser/session/scroll` | `{dx, dy}` |
| `GET` | `/api/browser/session/status` | `{active, url}` |
| `POST` | `/api/browser/session/close` | End the session |

### ✉️ Mail (admin only) — see [`DIGITAL_TWIN_AND_MAIL.md`](DIGITAL_TWIN_AND_MAIL.md), [`MAIL_SECURITY.md`](MAIL_SECURITY.md)
Every mail route needs an admin session except `stats`; `settings` is readable by anyone but writable only by an admin. Mail is off until an account is connected.

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`DELETE` | `/api/mail/accounts` | List connected accounts; `DELETE ?id=` disconnects one |
| `GET`/`POST` | `/api/mail/autodiscover` | `?email=` → IMAP/SMTP settings from the built-in presets (Gmail, Outlook, …) or Thunderbird's autoconfig database |
| `GET`/`POST` | `/api/mail/oauth/start` | Begin the Gmail / Outlook sign-in; returns the URL and a `state` |
| `GET`/`POST` | `/api/mail/oauth/status` | `?state=` → whether the sign-in finished |
| `POST` | `/api/mail/oauth/manual` | `{state, callback_url, email}` — finish a sign-in by pasting the redirect URL (headless and remote setups) |
| `POST` | `/api/mail/accounts/password` | Connect any IMAP/SMTP account with a password |
| `GET` | `/api/mail/inbox` | `?account_id=&limit=` → the account's recent message summaries |
| `GET` | `/api/mail/message` | `?account_id=&seq_num=&uid=` → one full message. `uid` stays with the mail, `seq_num` moves when others are deleted; `404 mail_message_gone` when it is no longer there |
| `GET` | `/api/mail/attachment` | `?account_id=&seq_num=&uid=&part=&filename=` → the attachment bytes (50 MB at most) |
| `GET` | `/api/mail/search` | `?account_id=&q=&limit=` → search the mailbox |
| `POST` | `/api/mail/send` | Send a message. The outgoing secret scan runs first; a match answers `422` with a reason code, never the secret. `mail_send_uncertain`: the server took it but did not confirm, so it may have been delivered |
| `POST` | `/api/mail/draft` | Save a draft in the account's Drafts folder (same secret scan) |
| `POST` | `/api/mail/sync` | Poll the connected accounts now instead of waiting for the next 60-second poll. Returns `{ok, stats}` |
| `GET` | `/api/mail/stats` | The watcher's counters (messages evaluated, filtered, blocked by the security shield). Reason codes only, never message text |
| `POST` | `/api/mail/security/check` | Dry-run the inbound injection shield and the outbound scan on pasted text. Sends nothing, stores nothing, counts nothing |
| `GET`/`PUT` | `/api/mail/settings` | Watcher and triage settings |
| `GET`/`PUT` | `/api/pause` | `{"paused": bool}` — stops everything Memo does by itself: suggestions, routines, briefings, automatic replies, Telegram/WhatsApp notifications. Changing it is admin only. `/pause` and `/resume` in the Telegram and WhatsApp self-chat do the same |
| `GET`/`PUT` | `/api/message-reading` | Whether an AI model may read what others write: `whatsapp_plans`, `mail_ai`, `mail_memory`; the answer also names the models, says for which channel automatic replies or drafts are on (`whatsapp_replies`, `mail_replies`: a model reads its messages whatever the switches say) and whether the one-time notice is open (`told: true` closes it). Admin only |

### 🪞 Digital Twin (admin only) — see [`DIGITAL_TWIN_AND_MAIL.md`](DIGITAL_TWIN_AND_MAIL.md), [`DIGITAL_TWIN_APPROVAL.md`](DIGITAL_TWIN_APPROVAL.md)
One route per operation under `/api/twin/{operation}`. `state`, `activity` and `reminders` are `GET`; every other operation is a `POST` with a JSON body of at most 32 KB and unknown fields are rejected. An unknown operation answers `404`.

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/twin/state` | Everything the Digital Twin panel shows: preferences (autonomy, radar, **briefing**), reply model, contacts, prepared actions, waiting commitments, briefing cards, audit log |
| `GET` | `/api/twin/activity` | The latest autonomous decisions |
| `GET` | `/api/twin/events` | Server-sent change signals such as `autonomy:action_pending` and `autonomy:action_executed`, resumable with `Last-Event-ID`. They carry ids and states only, never a subject, recipient or body; after a reconnect fetch `/api/twin/activity` for the truth |
| `POST` | `/api/twin/preferences` | Save preferences, including `briefing`: `{morning, morning_time, pre_meeting, pre_meeting_minutes, sections[], custom[{title,prompt}], channels[], mail_account, model{provider,model}}` |
| `POST` | `/api/twin/reply_model` | `{provider, model}` — the model that writes reply drafts (independent of the decision model) |
| `POST` | `/api/twin/contact` · `/merge` · `/contact_timeline` | Create or edit a contact (mail + WhatsApp aliases, per-person policy `never`/`draft_only`/`full_auto`), merge two contacts, read one person's timeline across channels |
| `POST` | `/api/twin/delete_contact` · `/delete_history` | `{id}`: forget a person with all stored messages, replies and promises (a `never` rule keeps the empty card: `kept: true`; `409 twin_contact_busy` while a reply is in progress). `{channel}`: the same for everything collected on `mail`, `whatsapp` or (empty) both. `DELETE /api/mail/accounts?delete_messages=1` and `POST /api/whatsapp/logout {delete_messages: true}` do it for one channel |
| `POST` | `/api/twin/approve_action` · `/send_action` · `/hold_action` · `/cancel_action` | Owner decisions on a prepared reply. A second approval answers `409` |
| `POST` | `/api/twin/twin_commitments` · `/resolve_commitment` | List open "waiting on" and "my promise" records; mark one done |
| `POST` | `/api/twin/briefing_read` | `{key}` — mark a briefing card as read |
| `GET` | `/api/twin/reminders` | What to show the owner now: `briefing` (the newest unread card of today, or a meeting note until the meeting begins) and `promises` whose date has come |
| `POST` | `/api/twin/reminder_seen` | `{id}` — close a promise's reminder; the promise stays open |
| `POST` | `/api/twin/check_availability` · `/git_project_status` · `/dev_status` | Read-only evidence tools: masked free/busy, a registered project's git state, unfinished work across projects |
| `POST` | `/api/twin/task_from_action` | Turn a message into an idle Self-Driving task, only on the owner's request |

### 📊 Telemetry (anonymous daily summary) — see [`TELEMETRY.md`](TELEMETRY.md)
On by default in official builds; off in source builds unless enabled. The reads are open; the writes are admin only.

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/telemetry/status` | Whether sharing is on, the person's answer, the install count state |
| `GET`/`POST` | `/api/telemetry/preview` | The exact report that would be sent, before anything is sent |
| `POST` | `/api/telemetry/consent` | `{share: true|false}` — switch daily sharing on or off |
| `POST` | `/api/telemetry/reset-id` | Make a new random install ID |
| `POST` | `/api/telemetry/delete` | Ask for the data held under this install ID to be deleted |

### 🔒 Only on this computer
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`PUT` | `/api/privacy/only-this-computer` | `{"enabled": bool}` — while on, nothing is sent to a model that does not run on this computer; a blocked request fails with a sentence that says so. The answer also carries `local_model_on_this_computer` (false when `api.base_url` points at another computer). Writing is admin only |

### 🔄 In-app updates — see [`AUTO_UPDATE.md`](AUTO_UPDATE.md)
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/update/check` | `?force=` → whether a newer Memo version (or engine) is published; `force` skips the cache |
| `GET`/`POST` | `/api/update/status` | The state of the current download or install and the result of the last attempt |
| `POST` | `/api/update/apply` | Admin only. Download, verify the signed manifest, swap the files in and restart |

### 🧩 Chat sub-agents — see [`CHAT_SUBAGENTS.md`](CHAT_SUBAGENTS.md)
Needs the agent (tool-execution) permission.

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/api/subagents` | `?chat_id=` → the chat's sub-agents (running, finished, history) |
| `GET`/`PUT` | `/api/subagents/settings` | How many run at once (1–16, default 3) |
| `GET` | `/api/subagents/{id}` | `?chat_id=` → one sub-agent: its task, live output and tool calls |
| `POST` | `/api/subagents/{id}/{send\|cancel\|close\|merge\|resume}` | Send it a follow-up, stop it, close it, merge its isolated copy of the project, or resume an interrupted review |

### 💾 Backup / Export / Wipe
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `POST` | `/api/uninstall` | Remove Memo and its data. `{"keep_memory": true}` first moves the memory to a dated `~/memo-memory-backup-…` folder and returns it as `memory_backup`; when that fails nothing is deleted and the call answers 500 |
| `POST` | `/api/export` | Full `.memo` backup (now includes calendar, routines, task lists, permissions, skills, `machine.key`) |
| `POST` | `/api/import` | Restore from a `.memo` backup. Copies the current data to `data/backups` first; when that is not possible it answers 409 `safety_copy_failed` and changes nothing, and `?without_copy=1` goes on anyway. Restart Memo afterwards: until then the restored settings are on disk but not in use |
| `GET`/`PUT` | `/api/backups` | The copies Memo made by itself (`name`, `kind` = `before_restore` or `automatic`, `created_at`, `size`) and `auto` = `{enabled, problem, checked_at}` for the daily ones. `PUT {"auto": false}` switches those off |
| `POST` | `/api/backups/restore` | Put one of them back: `{"name": "...", "without_copy": false}` |
| `POST` | `/api/wipe` | Factory reset: the data folder except downloaded models and engines, and everything personal in `config.yaml`; closes remote access. 409 `wipe_incomplete` when a file could not be deleted |
| `POST` | `/api/sync/trigger`, `/api/sync/pull` | Start a Google Drive backup or restore in the background |
| `GET` | `/api/sync/status` | What runs now, the last backup that worked and the last error |

**Errors.** These endpoints and the ones for accounts and remote access answer a failure with `{"error": "text", "code": "short_code"}`. The codes are listed in `internal/apierr/apierr.go`; other endpoints still answer in plain text.

### 🌐 Remote Access
| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET`/`PUT` | `/api/remote-access` | LAN/ngrok/Tailscale config, requires the access token on remote requests. `reach` (`local`, `network`, `tailnet`, `internet`) says who can reach Memo right now; `{"enabled": true}` opens it to the network until it is turned off, also after a restart, `{"enabled": false}` stops every tunnel and closes the network, with `"ngrok_mode": true` or `"tunnel_mode": "tailscale"` only that tunnel |

---

**Gating.** Every new route needs an explicit decision: destructive actions (export, import, wipe, uninstall, shutdown) are admin-only; state-changing admin settings whose GET is read ambiently are admin-write with a redacted GET; a GET that carries a credential is redacted for callers without the permission; a GET that hands out private text (memory, calendar, messages, task lists) needs the permission itself. The single-user desktop (no credential) is never affected.

*For detailed JSON payloads, refer to `internal/webserver/handlers_flutter.go`, the other `handlers_*.go` files, and `internal/webserver/server.go`.*
