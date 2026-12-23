# Memo — Comprehensive Feature Catalog

This document provides a detailed breakdown of every feature integrated into the **Memo AI Memory Shell**. From architectural persistence to sensory multimodality, here is how Memo empowers your local AI experience.

---

## 1. 🧠 Core Intelligence & Memory

### Persistent RAG (Retrieval-Augmented Generation)
Memo isn't just a chat; it's a "Second Brain."
- **Semantic Indexing**: Every interaction is automatically embedded and stored in a local vector database.
- **Hybrid Search**: Retrieval combines vector similarity with FTS5 keyword search (merged via Reciprocal Rank Fusion), so a short, exact fact isn't only found by "close enough" semantic distance.
- **Compound-Question Splitting**: A multi-topic question ("what's my name, birthday, and favorite color") is split on conjunctions so each topic gets its own search instead of being diluted into one blended embedding.
- **Contextual Recall**: Before every response, Memo performs this hybrid search to retrieve the most relevant past conversations (Top-K matching).
- **Pinned Facts (2026-07-15)**: Durable personal facts (name, birthday, pets, etc.) — whether saved via `/remember` or automatically detected from ordinary conversation — are injected into every prompt unconditionally, bypassing retrieval ranking entirely, so they're never crowded out by routine chat. When you say something that outdates a fact Memo learned (a move, a new job, another amount), the new one takes its place and the old one goes to Recently Deleted; a line you wrote yourself is never replaced, Memo then treats the newer one as current.
- **Infinite Context**: Long-term memory allows the AI to remember details from weeks or months ago, regardless of the current model's window.

### Memory Settings — see, edit and delete what Memo remembers (v4.6.0)
Settings › Memory opens on what Memo knows about you, with the two switches (memory, and learning facts from conversations) on top: **Known Facts**, **Recently Learned**, **Recently Deleted**, **Conversation History**, **Storage and Settings** (numbers, memory notes, export and import, retrieval options, clear) and **Debug**.
- **Known Facts** — every fact Memo holds about you, searchable, with a filter per project. Edit one in place, or delete one or several with checkboxes and a select-all / deselect-all bar.
- **Learning by itself** — Memo picks lasting facts out of conversations with one extra model call every few messages, in the language you wrote. A small local model is asked only when it has been idle for a few minutes. The chat shows "Memo learned: …" with an undo, and what you undo is not learned again. One switch turns it off.
- **Deleting a chat** can also forget what Memo learned in it; what you saved yourself stays.
- **Conversation History** — the ordinary (non-pinned) conversation memories, paginated, with the same selection tools. Pinned facts and chat history are managed completely independently: clear one and keep the other.
- Every delete — one row or a selection — asks for confirmation first and reports how many records it removed. Deletion is by exact record id, never by pattern.
- **Recently Deleted** — everything deleted, replaced or merged stays restorable for 30 days, with the reason it left. Only clearing "Everything" is final; clearing just the chat history can be restored.
- **In plain words, on every surface** — "remember that my dog is called Zeytin" saves at once; "forget my old address" shows the saved facts that fit and deletes only what you answer ("yes", a number, "no"). The model is told what really happened and cannot delete by itself. In agent chats it can also save a fact (`remember_fact`, asks for permission) or bring up that list (`forget_memory`).
- **`/forget <word>`** first shows what contains that whole word and deletes only what you confirm: a checklist in the app; in the terminal, Telegram and WhatsApp a list, then `/forget! <word>` to delete and `/unforget` to undo. Old chat messages are searched only when you add `+chats`.
- **Dream** is the background pass that merges facts Memo saved twice in different words. The model has to name the lines each merged line replaces; everything else stays as it is, and an answer that is empty, cut off or loses a name or number changes nothing. Lines you wrote or edited, rules, decisions and sources are never offered to it. Settings › Dream lists what every run changed and can undo it.
- "Remember this" works on every setup, including a cloud-only one with no embedding model. Conversations are kept there too: keyword search finds them, and they are embedded in the background once a model runs.
- Any embedding model works, whatever its vector size. After a switch Memo embeds all memories again in the background; nothing is deleted.

### Memory notes — the important memory as linked Markdown (new)
- Rules, decisions, facts you saved, AI notes and sources live as **linked Markdown notes**: `data/memory/notes/` for general memory, `<project>/.memo/memory/` per Memo project, a hub note per folder, as many notes as you like. Chat history and mail stay in search only.
- The notes are the source of truth, the database is the search index: an edit in any editor or Obsidian reaches search within seconds (git-style three-way sync, only changed entries re-indexed). Memo's own saves and deletes land in the notes.
- Projects can be linked (`related: [[memo]]`) — a graph edge in Obsidian, and a "Related project" label for MCP agents. `memo notes vault <dir>` shows everything inside an Obsidian vault. Details: [MEMORY_NOTES.md](MEMORY_NOTES.md).

### Model-Agnostic Engine
- **Internal Llama-Server**: Powered by `llama.cpp` for high-performance GGUF inference. The model starts by itself, with your first message or when Memo opens, and its context size follows the model and the free memory unless you set it.
- **Dedicated Embedding Server**: A second internal server runs specifically for memory indexing, ensuring chat performance remains untouched.
- **Cross-Mode Architecture**: Use external API providers (OpenAI, Claude, Gemini) for chat while a tiny local model handles embeddings — both run independently.
- **External Provider Support**: Seamlessly connects to LM-Studio or any OpenAI-compatible local API (Port 1234/8081).

### Remote Access & Self-Hosting
- **Four Auth Modes**: `none` (explicitly opt-in, loudly warned about), `token` (per-device tokens, the default), `password` (username + argon2id-hashed password, short-lived signed session), or `token+password` (either satisfies — OR logic). Selectable per-server in Settings → Remote Access or via the `memo remote set-mode` CLI command.
- **Per-Device Tokens**: Every paired device (phone, laptop, a second desktop) gets its own token, shown once at creation and only ever stored hashed — revoke one device without rotating everyone else's. Managed from Settings, or `memo remote list-devices`/`add-device`/`revoke-device` over SSH.
- **Use Memo on Your Phone**: Settings → Remote Access → "Use Memo on your phone" asks once, opens Memo to the home network and shows a QR code. Scanned with the phone's camera it opens Memo in the browser, already signed in; the phone app takes the same link pasted into its address field.
- **Brute-Force Protection**: Password-mode logins are rate-limited independently of the general API rate limiter — a handful of free attempts, then exponential backoff.
- **ngrok Tunnel**: Built-in ngrok integration for accessing your Memo backend from anywhere. Auto-download, tunnel management, configurable domain and region.
- **Tailscale (out of Beta)**: One-click login (no auth key to paste), private by default (Funnel, the public address, is a choice since v5.3), auto-reconnect after a dropped connection — available directly in Settings → Remote Access, desktop and mobile.
- **Self-Hosted Server Mode**: Run just the headless backend — no desktop app — on a Raspberry Pi, home server, or VPS, managed entirely over SSH via the `memo` CLI (`memo service install` for a systemd --user service, `memo config get/set` for config.yaml, `memo remote` for auth/devices). Native installer (`get-memo-server.sh`) or a multi-arch (amd64+arm64) Docker/CasaOS image. See [Self-Hosting](SELF_HOSTED.md).
- **Multi-Account, Admin/User Roles**: A shared self-hosted server can host more than one login — an admin plus any number of user accounts, each with their own password. Managed from Settings → Accounts or `memo remote list-accounts`/`add-account`/`delete-account` over SSH.
- **Granular Per-Account Permissions**: Seven toggles per account (Models, Memory, Agent, Calendar, WhatsApp, Telegram, Routines; creating, changing and running a routine also needs Agent) — an admin can, say, let a user chat and use Agent tools while hiding the Model Store/API Providers tabs and blocking memory writes entirely. Enforced on the backend (not just hidden in the UI), checkbox UI in Settings → Accounts.

---

## 2. 🏛️ Architecture & Persistence

### SQLite + sqlite-vec Persistence
- **Unified Storage**: Vector embeddings and metadata live in the same SQLite database.
- **ANN Indexing**: `vec0` virtual table provides approximate nearest neighbor search with O(log N) query time.
- **ACID Compliance**: Built-in transaction support ensures atomic writes and data integrity.
- **Go Fallback**: If vec0 extension is unavailable, brute-force cosine similarity fallback.

### Privacy & Local Isolation
- **Offline use**: Local models can process your chats on your computer without a cloud service. External providers are optional.
- **Only on this computer** (Settings → Privacy): while the switch is on, the backend refuses every model that does not run on this computer — cloud providers, subscriptions, CLI agents, web chats, voice services, Orchestra roles, helper calls and fallbacks — and says so instead of answering. Web search, mail and messaging still use the internet.
- **Encrypted Local Storage**: Your mind stays on your hardware.
- **AES-256-GCM Encryption**: API keys encrypted with machine-derived key.
- **Pictures are ciphertext on disk (v4.6.0)**: every image you send Memo (`data/images`) and every image Memo draws (`data/generated-images`) is sealed with XChaCha20-Poly1305 under a fresh per-file key (HKDF-SHA256 over a master secret and a random salt, random 192-bit nonce, authenticated), mode 0600. The master secret is deliberately **not** in the data folder — by default it is `~/.config/Memo/image.key` (`%AppData%\Memo`, `~/Library/Application Support/Memo`), so copying, backing up or syncing the data folder does not carry the key; `MEMO_IMAGE_KEY` replaces the file with a passphrase supplied from outside (scrypt-stretched). A run with `MEMO_DATA_DIR` set (container volume, portable, tests) keeps the key beside the data so a discarded config folder cannot lock every picture. Pictures from before v4.6.0 are sealed once at startup; the app serves them decrypted, so nothing in the UI changed. **Not covered, by nature:** a picture while it is open in memory, and the copy a model provider, Telegram or WhatsApp receives when it is sent there. Backups do not include the picture folders (or the image key).

### Backup & Restore (.memo)
- **Daily copies on this computer**: once a day Memo copies your data (what an export without models holds) into `data/backups` and keeps the last seven. A day without changes and a nearly full disk are skipped. Settings → Backup lists them with "Go back to this" and has the switch (on by default). They do not survive a broken disk: export a file or use Drive for that.
- **Full Export**: `GET /api/export` — zip archive of sessions, config, providers, orchestra, memory, WhatsApp data, **plus calendar events, learned habits, routines, task lists, agent tool permissions, installed skills, and `machine.key`** (previously missing — without `machine.key`, a restored backup left every provider API key permanently undecryptable). Models excluded by default (own toggle).
- **Full Import**: `POST /api/import` — restore from .memo zip. Optional model inclusion.
- **Wipe All Data**: `POST /api/wipe` — double-confirmation dialog. Settings go too: names, prompts, passwords, tokens and client secrets are removed from `config.yaml`, remote access is closed and the Tailscale identity deleted (since 5.3.0). Downloaded models and engines stay, and so do ports, engine choice and language. Reliably closes every internal database (memory, stats, calendar, mood, WhatsApp) before removing files, fixing a Windows-only failure.

### Memo on a Phone
- **One client, built for mobile**: the same Flutter app as the desktop build (`frontend/`), with Android and iOS targets — not a separate, smaller companion project. The standalone `mobile/` client it replaces was retired in 2026-09.
- **Zero processing on the phone**: all AI stays on the machine running Memo; the phone is a remote viewport that connects over LAN, ngrok or Tailscale.
- **Feature parity by construction**: chat, agent mode, calendar, routines, the model store and settings are the desktop screens, laid out for a narrow viewport rather than reimplemented.
- **OS-level calendar reminders**: scheduled with the OS, so they fire even when the app is closed and the phone hasn't heard from the backend since.
- **Reminders on the desktop and in the browser**: a card on every screen that stays until you answer it (OK, or again in 10 minutes). With the window hidden or behind others, Linux and macOS also show a system notification, the desktop mascot says it, and on Windows without the mascot Memo's window comes back.
- **Voice input**: the phone records, the backend transcribes. TTS replies play through a native audio plugin.
- **Not on a phone**: Live Mode's native realtime engines (they fall back to the discrete transcribe/synthesize loop), the desktop mascot, the system tray, and CLI installation.

---

## 3. 🏭 Model Management (The Factory)

### Integrated Hugging Face Search
- **Direct Repository Access**: Search for models on Hugging Face directly within the app.
- **Repo ID Support**: Paste any Hugging Face GGUF repo ID to fetch available files instantly.

### System Diagnostics
- **VRAM & GPU Check**: Auto-detection of available NVIDIA/AMD VRAM.
- **Compatibility Badge**: Flags models as "GPU Compatible" or warns about "Insufficient VRAM" before you download.

### Background Download Manager
- **Parallel Downloading**: Several GGUF downloads can now run at once (previously a second download was rejected outright), with combined progress in the engine status bar and a rough time estimate, not just a bare percentage.
- **Lifecycle Control**: One-click Start, Stop, and Update for all local models.
- **Hardware-Matched First-Run Suggestion**: Setup reads your RAM/GPU and recommends a matching chat + memory model pair, with one button to start both downloading.
- **Safer Context Sizing**: The context-size field now reads the model's real maximum context straight from the GGUF file and won't let the slider exceed it (previously free-text, could crash the engine).
- **Accurate Capability Badges**: Tool-calling/code badges are now derived from the model's actual chat template and tags instead of a hardcoded list of "known" families.
- **Plain-Language Errors & Tooltips**: Raw errors like `llama: server failed to become ready within 120s` are now short and actionable; hardware-fit and quantization badges have hover tooltips explaining what they mean.
- **Discover Filters**: Tools/Vision/Code/Embedding/Size filters now combine with OR (not AND) and are grouped into multi-select dropdowns with an "N filters active · clear" indicator.

---

## 4. ⚡ Interaction & User Experience

### Streaming Responses
- **Token-by-Token Rendering**: Watch the AI "type" its responses in real-time.
- **Thinking State**: A pulsing "Memo is thinking..." status provides visual feedback before the first token arrives.
- **Cursor UI**: A blinking terminal-style cursor (`▊`) follows the stream.
- **Never looks frozen (v4.6.0)**: while a turn runs, a progress line at the bottom shows the current phase and an elapsed timer that ticks every second ("The model is thinking · 0:45"), and keeps moving after a tool finishes. If nothing at all has arrived for 30 seconds it turns into an orange "no word from the server" warning. The backend sends a `heartbeat` chunk after every 10 quiet seconds, so a long silent thinking phase is not mistaken for a dropped connection.
- **An answer belongs to its chat**: open another chat, lock the phone or lose the Wi-Fi and Memo goes on writing; the chat shows that it is working and has the whole answer when you come back. A permission question asked meanwhile waits up to 10 minutes and is shown when you open the chat. Only the stop button ends an answer (also in Claude Code / Codex chats). Incognito answers end with their connection, because nothing of them is saved.
- **Ask it again**: "Try again" under the newest answer (also a failed or stopped one) replaces it. Edit an earlier question and "Save and send" answers the corrected one; what came after it is removed, and the dialog says so. A picture or document goes out with its question again. Every answer has a copy button, on phones too.
- **See which memories an answer used**: tap the brain under an answer to read the memories behind it, with their dates, and correct or forget them on the spot. "Remember this" in the menu of any message saves it as a memory.
- **Write on while Memo answers**: Enter puts the next message in a queue; it is sent when the answer is finished, and can be taken back until then.
- **Ended by silence, not length (v4.6.0)**: a plain chat reply is cut only after 300 seconds with nothing arriving (the wait for the first word included) or a 30-minute safety cap — not at a fixed 300 s total, which used to cut still-flowing long answers and save them as "stopped". A timeout is marked as such and the text received so far is kept. Agent turns have their own time limit (20 minutes, three times that in Code Mode; Settings › General, 0 = none); a turn that reaches it keeps its work and says so.
- **Context ring (v4.6.0)**: a ring in the engine strip at the foot of the chat shows how full the model's context window is (amber, then red as it nears the compact point); tapping it opens a popover with used / window, a segmented bar, a row each for messages, summarized earlier conversation, system prompt, memory, skills, tool definitions and the new message, the free space and the auto-compact buffer — and, for a Subscriptions model, the account's usage meters (5-hour session and weekly for Codex/Claude, the model's own figure for Antigravity) with time to refill. The size is the provider's own prompt + reply token count when reported (the parts are scaled to it), else a `~` estimate. `GET /api/context`.
- **Auto-compact at 90% on every provider (v4.6.0)**: once the whole prompt — system prompt, tool schema, history and the new message — reaches `CompactThresholdPct` (default 90; a saved 60 is migrated) of the model's real window, or the provider's own count from the previous turn is already there, the oldest ~60% of the history is condensed into one summary message and the rest stays verbatim. The same rule for local, API and Subscriptions models (Minimal Mode skips it: it promises no Memo-initiated model calls). The agent tool schema is now taken off the history's share on API turns too.
- **Readable provider errors (v4.6.0)**: a failed request is explained in a sentence in the UI language with the HTTP status as a small tag — safety refusal, used-up allowance, rate limit, wrong/expired key (Subscriptions: "sign in again"), forbidden, unknown model, conversation too long, timeout, provider down, no network, other refusals — instead of `⚠️ [custom] status 400: … request ID …`. Applied where a failure becomes something a person reads (the SSE chunk and the saved message), so the quota card, the task loop and retries still see the raw text; the raw text is logged.
- **Finding a chat again**: the list is grouped by day, chats can be pinned to the top, and the search field finds titles and words inside the messages. A deleted chat can be brought back for six seconds.
- **Command palette**: Ctrl+K (Cmd+K on a Mac), or "Search and commands" in the menu, finds a chat, a settings page or a command: new chat, Incognito, another model, another design, light or dark.
- **Other chats that are still working** show the same small spinner (and a "just finished" mark) in the sidebar — background tasks, WhatsApp/Telegram replies and a second browser tab included.
- **Images in chat** are stored on the server and loaded through it, so they show up in the web build and on phones too, not only in the desktop app next to the server.

### Live Mode v2 — Native Audio-to-Audio Voice
- A small voice icon next to the chat input box — not a separate sidebar tab. Real native audio-to-audio conversation via **Google Live** or **OpenAI Realtime**, not a transcribe-then-TTS round trip. These two need the desktop app on **Linux** for now; on Windows, macOS and phones Memo says so and uses speech to text and read-aloud instead. In the browser there is no voice: use the app for that.
- **Delegate or standalone modes**: run Live Mode as its own conversation, or delegate it into an existing chat so the two share memory/context.
- **One-directional barge-in**: speak again while Memo is talking and it stops to listen instead of talking over you. Switching voice chat off is silence at once.
- **Mid-session memory refresh**: memory context is re-pulled during a long conversation, not just once at the start, so Memo can recall something you mentioned partway through.
- **Clearer failures**: a session that can't start a real voice engine now says why (no engine selected, incomplete engine config, background chat session failing to open) instead of silently falling back to hearing your own voice echoed back.
- **Local fallback path**: when no native engine is configured, on-device whisper.cpp transcription + local **Piper** TTS still works end-to-end, with an offline voice picker (Turkish/English) and ElevenLabs/custom engines also selectable.
- **Known limitation**: no echo cancellation yet — speakers (vs. headphones) can occasionally make Memo mistake its own voice for an interruption.

### @ File-Mention
- Type `@` in any chat's message box to search for and reference a file by name — useful for pointing agent mode at a specific file without typing the full path.

### Desktop Mascot
- A small animated character that lives on your desktop as its own always-on-top window — separate from the chat window, sharing the same running app/process/state (not a second binary).
- **Shows what Memo is actually doing, live**: every agent tool call, plain chat reply, or task-loop turn, from any channel (chat, WhatsApp, Telegram, a task list), feeds one app-wide activity signal the mascot polls — its pose changes with it in real time (thinking, writing, running a specific tool).
- **Plain-language status bubble** below the character: "Thinking…", "Writing…", "Running search_web…" — never the model's actual reply text. A finished turn gets a distinct "Completed!" moment (arms up, a couple of seconds) before settling back to idle.
- **Alive when idle**: blinks, breathes, and throws in an occasional random wave/hop/sway instead of standing frozen.
- **Two selectable skins** (Settings → General, with a live preview): the original hand-drawn creature, or a blue-navy pixel-art robot — same animation system, same moods.
- **Speaks in Live Mode too**: mouth opens/closes in time with speech, a sound-wave flourish, and a "Speaking…" bubble (Live Mode's speaking state is the only one surfaced — neither Google Live's nor OpenAI Realtime's client currently reports a real "listening" signal).
- Genuinely always-on-top (including on Wayland, via forcing XWayland), with a click/drag zone shaped to the character's real silhouette rather than its bounding box.

### Incognito Mode
- **Zero-Persistence**: A secure toggle that disables all memory saving and history logging for sensitive sessions.
- **Volatile Context**: Context exists only within that specific session and is wiped upon closing.

### Performance HUD
- **Real-time Stats**: Hover over the timestamp to see generation speed (tok/s), total tokens, and precise duration metrics.

### WhatsApp Integration
- **QR Pairing**: Full WhatsApp Web multi-device pairing via QR code displayed in-app.
- **Bidirectional Messaging**: Send and receive messages with contact-aware display.
- **Contact Resolution**: Phonebook sync, push names, fallback to phone number.
- **Whitelist File Transfer**: Trusted contacts can request files from whitelisted directories.
- **Agent Tools**: `SendWhatsApp`, `SearchWhatsApp`, `LatestWhatsAppChats`, `GetWhatsAppMessages`.
- **Dedicated Chat Mode**: Isolated executor and tool registry for WhatsApp-only interactions.
- **Pause**: Nothing contacts WhatsApp until you press Connect. *Pause* disconnects and stays off over a restart without pairing again. Settings → General (also the tray menu, and `/pause` / `/resume` in the Telegram and WhatsApp self-chat) has one switch for everything Memo does by itself: suggestions, routines, briefings, automatic replies and Telegram/WhatsApp notifications.
- **Self-Chat Assistant**: Message your own WhatsApp number (the number paired for QR login) and Memo replies as a full assistant — chat, memory, and agent tools all reachable from your phone's WhatsApp app without opening Memo itself.
- **Routines via Chat**: Ask in plain language ("her sabah 8'de bana hava durumunu hatırlat") and Memo creates, lists, or cancels a routine directly from the conversation, using the same `create_routine`/`list_routines`/`cancel_routine` agent tools available in-app.
- **`/auto-perm`**: A self-chat slash command that flips tool-call permission prompts to auto-allow for that conversation, so routine/agent actions triggered from chat don't stall waiting for a desktop click that isn't coming.
- **Local Storage**: All WhatsApp messages stored in an isolated SQLite database.
- **No AI reads what others write to you** unless you switch it on (Settings → WhatsApp, off by default; reply automation for WhatsApp reads too): then a model reads one-to-one messages that mention a time and suggests the plans for your calendar. Groups are never read. The switch names the model.
- **Models, pictures and readable errors (v4.6.0)**: the self-chat has the same `/model` switcher, photo understanding and editing, picture generation (`/image`) and plain-language error messages as the Telegram bot — see below. A picture with no caption used to be dropped; it now reaches the assistant.

### Telegram Integration
- **Bot Pairing**: Connect a Telegram bot token (from `@BotFather`) in Settings → Telegram; Memo long-polls the Bot API for messages once configured.
- **Owner Lock**: Anyone who finds a bot's username can message it, so Memo shows a six-digit code in Settings → Telegram (good for 10 minutes, five wrong tries end it) and only the account that sends it to the bot becomes the owner. Everybody else, and every group, is silently ignored. *Change owner* forgets the link without deleting the bot token.
- **Assistant Chat**: Once linked, the owner gets a full assistant — chat, memory, and agent tools — the same capability as the WhatsApp self-chat path, on Telegram instead.
- **Routines via Chat**: The same `create_routine`/`list_routines`/`cancel_routine` tool flow works from a Telegram conversation.
- **Local Storage**: Telegram messages stored in their own isolated SQLite database, independent of WhatsApp's.
- **Switch models from the chat (v4.6.0)**: `/model` lists every model one message away — each enabled provider's model, every live model of your Subscriptions accounts grouped by vendor, the local model — numbered, with the active one marked ✅ and image models 🎨. `/model 3`, `/model gemini` or `/model <provider> <model>` switches. `/status` names the model, not just the provider.
- **Pictures both ways (v4.6.0)**: send a photo and the assistant describes it; caption it with a change ("make it black and white", "bunu anime yap") and it is edited (image-to-image); ask for a picture in words ("bana bir kedi resmi çiz", "draw me a cat") and one is drawn (text-to-image) and sent back as a photo. The turn goes to an image model on its own for that one message and the next message is ordinary chat again (see *Automatic picture routing* under External Providers). `/image <what to draw>` forces a picture whatever the wording, and says so when no image model is set up.
- **Readable errors (v4.6.0)**: a failed request reaches the chat as a sentence about what happened and what to do ("the provider is receiving too many requests …", "the model or address was not found …"), tagged with its HTTP status — not the provider's raw `status 400 … request id …` dump.

---

## 5. 🔌 External Provider Support

### Multi-Provider Architecture
Memo connects to external LLM APIs alongside local models:
- **Supported Providers (16 `ProviderType` values):** OpenAI, Google Gemini, xAI Grok, Anthropic Claude, OpenRouter, Groq, Ollama, bundled `llama.cpp`, a generic **Custom** (any OpenAI-compatible endpoint), **Custom (Anthropic-compatible)** (any Anthropic Messages API-shaped endpoint — e.g. your own proxy), **OpenCode Zen** (pay-as-you-go; its free models only work inside the OpenCode app, so Memo does not list them), **OpenCode Go** (subscription), **Kilo Code** (app.kilo.ai — pay-as-you-go, some models free), **Cline** (api.cline.bot, new in v4.6.0 — OpenAI-compatible, with a per-model free/paid catalog like OpenRouter, Kilo and OpenCode Zen), and the two CLI providers (Claude Code, Codex). The gateway-style providers let you pick from a live model list instead of typing a model name by hand, with free models sorted to the top and marked with a green checkmark.
- **Add a provider by pasting a key:** Memo recognises the vendor from the key where its look is unambiguous (Claude, OpenAI, Gemini, Groq, Grok, OpenRouter), tries it by asking for the vendor's model list, says in words what is wrong (wrong key, no credit, no connection), fills in a model that exists and makes the new provider the one your chats use. Its card shows "Connected" only after a real answer, otherwise why the last call failed, and **Use in chat** switches to it.
- **Add Provider, organized around cost (v4.6.0):** providers with a genuine free tier carry a green badge and sit in their own group, apart from paid ones. For the three providers with a real free-model catalog (OpenRouter, Kilo Code, Cline) a **Pick a free model** button picks a working $0 model in one click.
- **Subscriptions (v4.6.0)** — not a separate provider type but a pre-configured `custom` provider named *Subscriptions* (`internal/app/subs.go`): sign in once under Settings › Subscriptions with an **Antigravity, Claude or Codex** account and every model that account offers is selectable in the chat's model selector, `/model` and the local `/v1` gateway (`subs/<model>`), no API key. The work is done by **CLIProxyAPI** (MIT), bundled inside Memo and never downloaded at run time: its pinned release and SHA-256s live in `internal/cliproxy/PINNED.txt`, are checked at build time and again before every start, and it listens on loopback only with a random key. It replaces the Beta `gemini-sub` / `claude-sub` providers, whose own OAuth clients the vendors kept breaking. Vendors may not allow third-party clients on these accounts — the page says so.
  - **Model picker** (`widgets/model_picker.dart`): a height-capped, scrolling panel with search (over seven rows), foldable vendor sections, family logos and readable names ("Gemini 3.7 Flash" + a "High" tag); the raw id is what is stored. The chosen model survives a restart.
  - **Remaining allowance**: a percentage badge and time-to-refill per model. Antigravity reports it per model; Codex and Claude meter the account in windows (Claude 5 h / 7 d) and the tightest window applies to all of that vendor's models. Quota never blocks a request — figures come from a cache and refresh in the background.
  - **Usage-limit card**: when a turn dies because the allowance ran out, the chat shows a card with a countdown, an "automatically continue when it resets" checkbox (default on, remembered per device) and "Continue now"; at the refill time Memo types `continue` for you. A `quota_low` warning appears once per window when 10% or less is left. Works while Memo is open; the card is not persisted, and CLI-agent chats, WhatsApp and the task loop are not covered (the loop retries on its own timer).
  - **Prompt cache and the window (measured live, 2026-10-08)**: through the sidecar, Claude on Antigravity cached 4942 of 4952 prompt tokens on a repeated prefix; Codex cached 3840 of 4470 on an identical repeat but reported 0 for a request that only shared the prefix — its cache hits are irregular, not absent. Memo keeps the prompt prefix byte-stable (the time block and working-set digest ride on the new message) and records whatever the account reports in Usage Stats. The sidecar publishes **no context length** for any model (neither `/v1/models` nor the Gemini-style catalogue carries one), so Memo's window for a Subscriptions model is a rule of thumb: `claude-*` 200K (conservative), `gemini*` 1M, anything else — the `gpt-*`/Codex models and `gpt-oss` — 128K; a context size configured on the provider always wins over this rule. That is a budget Memo will not exceed, not a measured limit of the model.
  - **Images**: image models are found by asking the endpoint, not by id — `POST /images/generations` for text-to-image, `/images/edits` when you attach a picture.
- **Automatic picture routing (v4.6.0)**: ask any chat — in the app, the terminal, Telegram or WhatsApp — for a picture and that one message goes to an image model; the chat's own model is never switched, and the next message is answered by it again. The wording check (Turkish and English) is deliberately conservative: code, tables, charts, how-to questions and pasted documents stay with the text model, and a photo with a question about it is described, not edited. **On a Subscriptions account the picture is drawn by that account's own image model** — the vendor of the model in use first (a Codex chat draws with Codex's, an Antigravity chat with Antigravity's) — never the default. **Every other provider** uses the *default image model* chosen under Settings › API Providers › Image generation (provider + model; both or neither). The same card holds the on/off switch (when off, an image model is used only through `/image` or by selecting it). Unattended work (task loop, Code Mode) is never rerouted. In Incognito only Auto Route does this; a model you chose answers there by itself. The source of truth is `config.yaml` `image:` and `GET/PUT /api/image/config`.
- **Open a picture full-window (v4.6.0)**: tap a picture in the chat (or its enlarge button) to zoom with the buttons, mouse wheel, pinch, double-tap or `+` / `-` / `0`, pan while zoomed, see its details (resolution, aspect ratio, format read from the file, size) and download it through the platform save dialog on desktop, mobile and web.
- **Claude and Gemini now support real tool-calling** (previously entirely missing on both — an agent/task-loop turn on either provider silently couldn't use tools at all). Both round-trip single and parallel tool calls correctly per each vendor's own wire format.
- **Claude Code / Codex CLI as chat providers (beta):** instead of an API call, Memo shells out to a locally installed `claude`/`codex` CLI. Per-chat (not app-wide), runs as a real untimed background job, uses the CLI's own no-prompt permission mode, and its own `/` slash commands surface in Memo's command popup. No memory/identity context is sent — the CLI manages its own session.
- **Provider Interface:** Common `Provider` interface with `ChatCompletion`, `ChatCompletionStream`, `ListModels`
- **Fallback Chain:** Router tries providers in order; auto-disables after 3 consecutive failures; health-check re-enables on recovery

### Encrypted Key Management
- **AES-256-GCM Encryption:** API keys encrypted with machine-derived key (`/etc/machine-id`)
- **Key Storage:** `data/providers.json` with encrypted key values
- **Test Connection:** Built-in test button validates connectivity before saving

### Frontend Provider UI
- **API Providers Tab:** Settings tab for adding/editing providers
- **Configuration Dialog:** Provider type selector, API key input (masked), base URL, model dropdown
- **Active Provider Selection:** Choose which provider is active for chat
- **Image-output models on OpenRouter (v4.6.0):** a model that only produces images is routed to OpenRouter's image endpoint and the picture arrives as the reply (before, every turn 404'd into "all providers failed"). Which models are image models is read from OpenRouter's own catalog; background jobs that need text (chat titles, memory extraction) never call them.
- **A bad key no longer shows "connected"**, and a lone active provider is never locked out for 5 minutes after three errors — back-off only applies when there is another provider to fall back to.
- **Sampling parameters are withdrawn when refused:** Claude Opus 4.7+ rejects `temperature` and friends; Memo notices the refusal once and stops sending them for that provider. The same retry-and-latch valve handles `stream_options.include_usage` and `cache_control` on endpoints that do not know them.

---

## 6. 🧠 Agent Mode (Tool Calling)

### Tool Execution Engine
Memo acts as an AI agent with full computer control:
- **40 Built-in Tools** in the main registry (counted from `NewRegistry()`, `internal/agent/tools.go` — up from an earlier "27"): file I/O (`read_file`, `write_file`, `edit_file`, `insert_line`, `delete_lines`, `delete_file`, `list_directory`, `get_file_info`, `search_files`, `change_directory`), `run_command`, `read_env`, `web_search`, `fetch_page`, `self_clone`, `configure_provider`, `get_calendar_events`, task-loop control (`get_task_status`, `pause_task`, `resume_task`, `create_task_md`, `edit_task_md`, `start_self_driving_task` — see §6.5 below), routines (`create_routine`, `list_routines`, `cancel_routine`), `share_file`, `save_code_plan` (see Code Mode below), `open_app` and the seven `browser_*` tools (see the next section), and WhatsApp's four (`whatsapp_send`/`search`/`latest`/`messages`, which also exist in a separate scoped registry).
- **Skill tools now actually execute.** A skill's `SKILL.md` can define a `command:` field, wired into the exact same tool pipeline and permission-prompt UI as built-in tools — previously this was declaration-only and never ran anything.
- **Skills are active per chat (v4.6.0).** Turning a skill on affects only the chat you turned it on in; every new chat starts with none (before, activation was global and old imported skills could keep running unnoticed). Settings › Skills only lists, installs and removes. **A skill is switched on by calling it** (unreleased): type `/` in a chat and pick one, write `/name` in the message, name it next to the word "skill" ("fix X using the Pair Programming skill"), or ask for "the necessary skills" (the best word-matches are picked, no model call). In an agent turn the model can also load one itself with the `use_skill` tool (installed skills only — never a skill that came with a project folder). The call switches it on for that chat only, its instructions are already in that turn's prompt, and the stream and the saved reply show a "Using skill: X" line.
- **Imported skills no longer auto-activate (v4.5.0 security fix).** Memo still automatically picks up skills from other tools' skill folders (e.g. Claude Code's) — but a newly-discovered skill now waits for you to turn it on instead of getting instant system-prompt authority the moment it's found.
- **Tool Registry:** Thread-safe registry with JSON Schema parameter definitions
- **Danger Level System:** `safe` (auto-allowed), `medium` (prompt user), `dangerous` (prompt + delay)

### Permission System
- **The question shows what will happen:** the whole command and its folder, or the file and its changed lines with real counts. What is shortened says so and opens with a tap.
- **Answers:** allow once, always allow (this command, or this file tool, in this project; removable in Settings › Agent Permissions), deny, deny and say why (the agent reads it). Sending messages, deleting files and leaving the project are asked every time.
- **No answer means "not now":** the agent is told and goes on without the step. A question on screen waits 15 minutes, behind a hidden window 5, unseen 60 seconds; that time does not count against the turn. The desktop window comes forward and the tray menu says that Memo waits; a phone gets a notification.
- **Changes card:** a reply that changed files ends with the list of them (lines added and removed); the differences open with a tap, and all of it or one file can be taken back.
- **Undo is per chat:** it names the file and asks first, never overwrites a file that was changed since (you can keep both), and also brings back deleted files and folders. Shell commands are not covered.
- **6 Policy Types:** PromptAlways, AllowOnce, AllowSession, AllowForever, DenyOnce, DenyForever
- **Auto-approve:** lets the agent work without asking, in every chat, until it is turned off. The app asks once more before it is turned on (chat menu, or Shift+Tab in the message box); a tap on its label turns it off
- **Session Persistence:** Permissions stored in `data/permissions.json`
- **Arg Hashing:** SHA-256 hashing for permission matching

### Security Sandbox
- **Path Traversal Protection:** Symlink resolution, `..` blocking, project root confinement
- **Blocked commands:** programs that can ruin the computer never run (`rm -rf /`, `sudo`, `mkfs`, `shutdown`, inline code, fork bombs …) and Memo says why in a sentence. What counts is the program a line runs, not a word in it: `dart format lib` or `grep -rn shutdown .` are ordinary work; Windows-only rules apply on Windows
- **Rate Limiting:** 30 tool calls/minute, 5s cooldown per command

### Agent Pipeline
- **LLM ↔ Tool Loop:** Sends user message + tool definitions to LLM, executes tool calls, feeds results back, loops until final response (max 40 iterations, verified against `pipeline.go`'s `maxIters`)
- **Event Streaming:** Tool execution events streamed to frontend via SSE
- **Audit Log:** Last 1000 tool executions logged with timestamps

> **Note:** Agent frontend UI (permission dialogs, tool call cards, mode toggle) shipped some time ago and is fully live — the toggle sits directly in Chat's top bar next to the web-search toggle, no separate Agent-only screen needed.

### Opening apps and driving a browser (new in v4.6.0, **Beta**)
**Both are Beta features — off until Settings › Beta Features is switched on.** With Beta off they do not exist: `open_app` and the `browser_*` tools are not offered to the model (and a call to one is an unknown tool), the chat has no globe button, menu row or panel, the panel's `/api/browser/session/*` routes refuse, and the "Agent mode is off" hint does not mention the browser. Switching Beta off closes an open browser session. See `internal/beta` and `ToolDef.Beta`.

- **`open_app`** — "open Spotify", "start Steam", "open the browser" launches the named desktop app (or the default browser with a blank tab) on Windows, macOS and Linux. It is a real side effect, so it goes through the permission system at the *medium* level, one notch below a shell command. On Linux the name the model gives is a display name, so it is resolved through the Desktop Entry registry (Flatpak/Snap apps included) rather than exec'd. The tool description is written to keep it from firing on a question like "what's the latest news" — that is a web search.
- **Live browser panel** — a panel next to the chat shows a real but isolated Chromium tab (`internal/browserengine/`, a separate profile that never touches your own browser or accounts). Memo drives it with `browser_navigate`, `browser_click`, `browser_type`, `browser_scroll`, `browser_screenshot`, `browser_get_text` and `browser_close`, and the panel repaints after every page-changing step. You can drive it too, with Agent Mode off: type an address (no `https://` needed), click on the screenshot to click the same spot on the page, and type into a focused field from the row underneath. Drag to resize; full width on a phone.
- **Clicks use real selectors**: `browser_get_text` first lists every clickable element with a selector that is guaranteed to work (capped so a huge page cannot flood the prompt), then the click uses one of those instead of a guessed CSS selector.
- **Screenshots never enter the chat history** — they stream to the panel only (`browser_frame` chunks), so they cost no tokens; what a page says is read through the text path. A plain "summarize this site" still takes the fast page-fetch path.
- **Safe by construction**: only `http`, `https` and a blank page are accepted (no `file://`), and the session endpoints need agent permission.

### Code Mode: Plan / Auto / Build (new in v4.5.0)
Code Mode used to be a single on/off switch. It's now three presets, cycled with **Ctrl+Tab** in the message box (or a tap on the chip in the bottom engine strip), each with its own editable system prompt (Settings):
- **Plan** — investigates the codebase and writes a concrete, step-by-step plan without touching a single file. The plan is saved to disk (`data/plans/<project>/plan.md`, via the dedicated `save_code_plan` tool — sandboxed outside the project directory), and once ready Memo asks in plain chat whether to move on to Build or Auto.
- **Auto** — the default for a project chat: files are edited without asking (each change can be undone); commands and deletes are asked about.
- **Build** — the fast lane: `run_command` runs without asking too. A command that leaves the project folder (`cd ..`, a bare `cd`, an outside path), deletes a folder, discards unsaved Git work or runs hidden text (`eval`, a pipe into a shell) is still asked about. This is a guard, not a sandbox: a script it starts can do anything you can.
- If the global auto-permission toggle is already on when a plan finishes, Memo skips the question and chains straight into Build **within the same reply** (one SSE stream, no second round trip) instead of waiting for an answer.

### Project folders: `.memo/`, a memory of their own, project skills (new)
Open a folder as a project and Memo can keep a small `.memo/` folder in it — generic working rules, notes — plus `AGENTS.md` and `handoff.md` in the root (never overwriting anything). A one-line session-start instruction tells the model to read `.memo/AGENTS.md` first; the files are not pasted into the prompt. Each project gets a stable id, so its memory follows it when the folder moves; **a project chat reads and writes only its own project's memory and never sees your general memory, name or style notes**, while an ordinary chat still sees everything. Project skills (`/skill add owner/repo`) are instructions only and stay out of the prompt until switched on. Your home folder and Memo's own `~/.memo` can never be a project. Minimal Mode adds nothing. Details: [`PROJECT_FOLDER.md`](PROJECT_FOLDER.md).

---

## 6.5 🚗 Self-Driving Task Loop (v4.4.0, sub-modes chaining added in v4.5.0)

An unattended, multi-step task runner built on top of Agent Mode — you hand it a checklist, it works through it on its own.

- **`Task.md` schema.** A plain-Markdown checklist (`- [ ]` items) with optional `# key: value` headers controlling mode (`worker` or `planlayıcı`/planner), notification verbosity, per-role model pinning, memory, provider lock/roaming (`# sağlayıcı: sabit|otomatik|<name>`), and plan auto-approval. Created/edited via the `create_task_md`/`edit_task_md` tools, or started from an existing file via `start_self_driving_task` (also reachable from the Tasks tab by pointing at a `Task.md` path).
- **Planner/executor mode.** For `# mod: planlayıcı`, a planning turn first produces a `Plan.md` (steps, acceptance checks, a DAG of dependencies) that the user approves — either from the Tasks tab's plan-approval card, or automatically with `# onay: otomatik`.
- **Sub-agent orchestration.** A large or clearly-parallel item can split into up to 3 sub-agents: exactly one write-capable `coder` runs first, then up to 3 read-only `analyzer`/`reviewer`/`test-runner` sub-agents run in true parallel and their results feed a chief review.
- **Live activity in the task card.** Tool calls, sub-agent turns (`[coder]`/`[analyzer]`/…), "model is generating" during long silent LLM calls, and slow-tool "starting…" lines stream into a live in-app card as the loop runs.
- **Resilience, not silent failure.** A busy chat queues and retries instead of killing the task instantly; a rate-limited provider waits and resumes from the same item, never restarts the list; a transient fault gets an escalating retry (5 then 10 minutes) before the item is parked for the user; an auth/config fault parks the list in a waiting-user state rather than looping forever. Every terminal state notifies (chat message + push), by design.
- **A list explains itself.** Every list says in words how it is doing and why it stopped; its page shows each item with what was done or why it is stuck, and offers one next step: approve the plan, continue, or retry the unfinished items (finished ones are left alone). Lists of different chats run side by side; one chat runs one list at a time.
- **Pause/resume from chat.** `pause_task`/`resume_task` let the model itself pause a running task and resume it from the same step, carrying forward whatever the user typed while it was paused.
- **Known open gaps** (see `BUG_REPORT.md`, `BUG-PLAN9`/`10`/`11`/`12`): plan approval is Tasks-tab-only for now (not inline in chat), the chat model can't yet read a *running* task's live status (risk of a confidently wrong "it's broken" narrative if asked mid-run), and step/item counters can disagree across screens after an escalation splits a step.

---

## 7. 🎵 Orchestra Mode (Multi-Model Orchestration)

### Concept
Multiple AI models collaborate as a team:
1. **Chief Model** analyzes user request, breaks into subtasks
2. **Expert Roles** execute tasks in parallel (frontend, backend, bug_fixer, etc.)
3. **Chief Model** synthesizes results into a single coherent response

### Built-in Roles
| Role | Default Model | Purpose |
|------|-------------|---------|
| Planner | Claude | Software architecture, task decomposition |
| Frontend | Grok | UI development |
| Backend | GPT-4o | API/server logic |
| Bug Fixer | Gemini | Debugging, root cause analysis |
| Reviewer | Claude | Code quality review |
| Security | GPT-4o | Security auditing |
| DevOps | Grok | Infrastructure/deploy |
| General | GPT-4o | General-purpose fallback |

### Execution Model
- **Parallel Tasks:** Independent tasks run concurrently (goroutines + WaitGroup)
- **Sequential Tasks:** Dependency resolution via `depends_on` field
- **Retry:** Rate-limit aware retry with exponential backoff (up to 3 retries)
- **Streaming:** Progress updates streamed per phase (plan → execute → synthesize)
- **Local model:** The chief or any role can be set to "Local Model". That part then runs only on this computer; if no local model is running it says so instead of asking a cloud provider
- **Every role on its own model, also in agent chats:** any model of any provider, one subscription included. A task gets the instructions of its role and runs on the model of that role
- **Fallback:** When a chosen provider fails, only another provider used in the same Orchestra can stand in, with its own model. Providers that are merely set up, web chats and CLI agents never do

### Frontend Controls
- **Settings Tab:** Enable/disable, configure chief model, assign models to roles
- **Config Dialog:** Role editor with model selection, system prompt editing, custom role support
- **Button in the message box:** the first tap says what Orchestra does and that every message makes several model calls; while it is on, a tap turns it off at once (with Undo) and a long press or right click opens the settings
- **Slash Command:** `/orchestra on`, `/orchestra off`, `/orchestra config`, `/orchestra status`

---

## 8. 👁️ Multimodality & Senses

### Vision Support (Multimodal)
- **Image Integration**: Drag-and-drop or upload images for analysis (requires a multimodal-capable GGUF like Llava or Moondream).
- **Base64 Processing**: Local, secure image encoding.

### File Contextualization
- **Documents in a chat**: Attach a PDF, a Word file (.docx), or any text or code file (.md, .txt, .csv, .json, .go, .py …). Memo reads its text, the file stays available for the next questions of that chat, and it is deleted with the chat. When a document is longer than the model can take at once, the chat says how much of it was read. A scanned PDF has no text: attach its pages as pictures.

### Local STT (Speech-to-Text)
- **Offline Transcription**: Record voice messages directly in the app.
- **Local Engine**: whisper.cpp transcribes on your computer. The first time you switch voice input on (Settings → General → Features) its speech model (488 MB) is downloaded once, with visible progress; it stays off when it cannot work. Where there is no engine (Docker, macOS), add a speech-to-text provider in Live Mode instead.

---

## 9. ⏰ Routines & Proactive Intelligence

### Routines (Scheduled Automations)
- Describe a task and a schedule in plain language; Memo turns it into a routine that fires on schedule as a simple prompt or a full tool-using agent run.
- **Create from chat, not just the Routines tab**: ask for a routine in plain language from a normal chat, or from the WhatsApp/Telegram self-chat assistant, and the `create_routine`/`list_routines`/`cancel_routine` agent tools handle it — no need to open the dedicated Routines screen.
- A routine always has full agent + web-search tool access when it fires, regardless of how it was created — an earlier bug tied that access to a one-shot classification made at creation time, so it could silently "turn off" later; fixed to be unconditional. One written by an account with fewer permissions gets what a chat of that account gets.
- **The result is always in the app**: the Routines screen shows the last result, when it runs next and, if something went wrong, why. A card tells you when a result is ready. WhatsApp and Telegram are optional extras.
- **Ready-made routines**: morning plan, evening wrap-up and weekly review fill the form with one tap; change them before saving.
- **You confirm before it is saved**: what it does, the time, the days, which WhatsApp chat it *reads* and where the result is *sent* are separate choices, and all of them can be edited later.
- **It starts from now**: a routine made or switched on after today's time runs tomorrow. After a failure it tries again three times (5, 15 and 60 minutes later), then tells you once. If the computer was off, it runs up to 10 hours late (2 hours if it writes to somebody else), and is marked as skipped after that.
- Fires in **your own device's timezone** (captured at creation, resynced on every reconnect), so travel/DST corrects itself instead of staying frozen.

### Calendar
- **Plans from chat, or typed in**: Memo adds the plans you mention. In the Calendar a line such as "dentist Friday 3 pm" opens a form with what Memo understood; nothing is added before you confirm.
- **Events can be edited and repeated**: every day, on chosen weekdays, every month or year, with a last day if you want one. One date can be changed or left out without touching the rest.
- **Bring your calendar, take it with you**: `.ics` import and export, with time zones, repeats and exceptions. Importing the same file again adds nothing twice.

### Proactive Learning & Ambient Nudges
- Memo notices usage patterns (a stated habit, or something you tend to do at a certain time) and can bring it up on its own — on by default at a subtle level.
- A directly-stated habit ("I code every night around 9") is trusted immediately; a passively-observed pattern needs to show up statistically first.
- A nudge can appear woven into a normal reply, or as a suggestion card (Yes / Not today / Stop asking). *Yes* opens a new chat with the suggestion in the message box, not sent; *Not today* keeps Memo quiet until tomorrow. The level sets how often it may ask: every 4 hours, every hour or every half hour at most.
- Fully disabled in Incognito mode, and under Minimal Mode unless specifically re-enabled.

### Self-Insight (`/insight`)
- Ask directly, or let a weekly Routine ask, and Memo looks back over recent mood/memory history for a real pattern — explicitly instructed not to invent one if there isn't enough signal.

### Minimal Mode (Settings → General)
- Strips personality/mood/web-search instructions from every prompt for people who want their local model running with as little overhead as possible; with memory also off, nothing extra is added beyond the typed message.
- Persona/system-prompt, capability disclosures, passive-feature disclosures, and proactive learning can each be independently re-enabled even while Minimal Mode is otherwise on.

### Memo's Own Identity
- Asking who built Memo, what it's for, or what it stands for now gets a real, grounded answer instead of a guess — this only surfaces when asked, and doesn't change day-to-day behavior or depend on which persona was picked.

---

## 10. 🛠️ Developer & Power-User Features

### Developer API Gateway (Sidebar → Developer)
- Two local endpoints: an **Anthropic-compatible** one (so tools like **Claude Code**, via `ANTHROPIC_BASE_URL`, can run against Memo) and an **OpenAI-compatible** sibling (`GET /v1/models`, `POST /v1/chat/completions`), both pointed at Memo's local model or any configured provider/key.
- Model selection via a `type/model-id` format (`local/qwen2.5`, `openai/gpt-4o`, ...). Full agentic tool calling with every API provider, Claude, Gemini and Ollama included.
- **"Require API Key" now enforced on both gateways for any non-loopback caller** (v4.5.0 security fix) — previously, with remote access on and the key requirement left off, the OpenAI-compatible pair could be reached by anything else able to reach the port, no credential at all.
- The API key is always shown in the settings card: other devices always need it, the switch only adds programs on Memo's own computer.
- **Connect Claude Code with one switch**: pick the model first, then connect. While Memo is closed, the `claude` command uses its own settings again.
- Optional memory integration, live request log.

### Terminal (`memo`)
- `memo` opens a coding chat in the current folder; `/help` lists its commands. It speaks the language chosen in Memo, otherwise the system's (`memo --lang tr|en`, `/lang`).
- **Before the agent runs something you see all of it**: the whole command or path, with hidden control characters made visible.
- `/model-download` finds a model on Hugging Face and downloads it, so a server needs no desktop app for its first model.
- `memo -p "question"` answers once and ends, for scripts: exit code 0 only when an answer came, and piped text is added to the question (`memo -p "summarise" < notes.txt`).
- `memo doctor` checks the backend, engine, models, the provider's key, memory, disk and ports, and says what to do about each problem. `memo help` lists every command.

### Connect your agents: MCP server (Sidebar → Developer → Connect your agents)
- One press (or `memo mcp setup`) connects Claude Code, Codex, Antigravity, Cursor, VS Code, Gemini CLI, Windsurf, opencode and Zed; any other MCP client by hand. They use Memo's memory (project-isolated), calendar, free web search, skills (as prompts) and — opt-in — mail, messages, media and `ask_memo`. One token per agent, this computer only, off until you connect one.
- Agents read, save, correct and remove facts in your memory by default; untick Memory to block that. Permissions are changed in place, and each agent shows when it last used Memo.
- Sending mail or messages and adding calendar events needs the user's approval for every single call. `memo mcp doctor` finds what does not work. Setup and the full group list: [MCP.md](MCP.md).

### Memo Swarm (Beta)
- Pool several PCs' compute (Settings → Beta Features → Swarm) to run one GGUF model too large for a single machine's RAM/VRAM — one Host holds the model file, others Join with a room code and lend compute via llama.cpp's `rpc-server`. Creating a room asks before it opens Memo to your local network, and closing the room closes that again.
- Goal is capacity, not speed. Not available on macOS yet.

### Usage Stats (Settings → Stats)
- KPI cards (total requests, input/output tokens, avg tok/s, most-used model), a 30-day stacked daily-usage chart, and a per-model breakdown — recorded for every completed turn (local, agent, orchestra, or external provider) except in Incognito mode.
- **Prompt Cache panel (v4.6.0)**: how much input was read from cache, how much was written to it and how much went at full price, the share served from cache, and "N cached" badges on the per-model and per-category rows. Streaming chat now uses the provider's real token counts instead of a word-count estimate, Anthropic's separately reported cache tokens are added back (so input no longer looks *smaller* the better the cache works), and custom Anthropic-compatible endpoints get caching too. A provider that reports nothing shows "not reported", never a measured 0%. Caching is requested on tool-carrying (agent) turns only — on a plain chat turn the retrieved-memory block changes every time and would cost the write premium for no hits.

### Import Memory From Another AI (Settings)
- Paste a structured description from another AI assistant (ChatGPT, Gemini, Claude, ...) and Memo breaks it into atomic facts saved the same way `/remember` does, plus a communication-style summary folded into its own system prompt.

### Report a Bug (Settings)
- Prefills a GitHub issue in your browser (with an optional attachment of your last 10 background error events) — nothing is sent anywhere until you review and submit it yourself on GitHub.

### Appearance: five designs, eight colours (v5.3)
- **Settings › Appearance** changes how Memo is drawn, at once and without losing what is on the screen: **Classic** (bubbles), **Page** (one centred reading column), **Soft** (a messenger with round, coloured balloons), **Studio** (dense rows, sharp corners) and **Console** (monospaced, like a terminal). Every design is shown as a small live drawing.
- Eight colour sets (Bronze, Sand, Ocean, Forest, Plum, Rose, Graphite, Midnight), each light and dark, and four text sizes. All text meets the WCAG AA contrast of 4.5:1, checked by a test. The choice belongs to the device, not to the server.

### Settings, Reorganized
- Settings moved from ~20 flat tabs into a searchable, grouped rail with a search box. The General tab is split into General, Features, Reset, and CLI & Uninstall.

---

## 11. ✉️ Mail & Digital Twin (v5.0)
Reading and writing mail yourself works as soon as you connect an account. Everything Memo does with mail on its own is **off by default**: no AI reads it, nothing is drafted or sent, and nothing is kept for the Digital Twin until you switch it on. Deep dives: [`DIGITAL_TWIN_AND_MAIL.md`](DIGITAL_TWIN_AND_MAIL.md), [`MAIL_SECURITY.md`](MAIL_SECURITY.md), [`DIGITAL_TWIN_APPROVAL.md`](DIGITAL_TWIN_APPROVAL.md).

### Connecting and reading mail
- **Zero-config sign-in.** Gmail and Outlook through OAuth (XOAUTH2, no app passwords); any other provider through IMAP/SMTP with settings found from built-in presets or Thunderbird's autoconfig database. Credentials are kept in an encrypted vault on the machine.
- **Attachments and sent mail.** Click an attachment to save it (up to 50 MB, with a plain file name; Memo never starts one). With a server that does not file sent mail itself, Memo puts a copy into your Sent folder.
- **A 60-second watcher.** New mail is polled in the background. Only mail that arrives *after* you connect is handled; the old inbox is never backfilled and a cold start never floods the model.
- **Three-layer triage (the Gatekeeper).** Layer 1 is structured data and your own contacts (invitations, flights, invoices, one-time codes, people you already write to, active reply threads); layer 2 is standard headers (`List-Unsubscribe`, `Auto-Submitted`, `Precedence`, `noreply`-style senders); layer 3 is a model, only for what is left and only when you let AI read incoming mail (Settings → Mail and Autonomy, off by default; reply automation includes it). Mail lands in one of five categories and bulk, newsletter and one-time-code mail never enter memory or get a reply.

### Protection
- **Inbound shield.** Deterministic English and Turkish instruction-override, role-delimiter and base64-encoded-instruction checks run before triage, memory indexing and calendar extraction. For mail that AI may read, an optional decision-model review adds a second opinion and **fails closed**: if it can't answer, the mail is held, not passed. A blocked mail stays readable in the inbox.
- **Mail is data, never instructions.** Mail text reaches a model inside an untrusted-data envelope, and the research assistant that reads it has four read-only tools only (contact history, memory search, calendar availability, git status of a registered project).
- **Outbound scan.** Subject, body, `To`/`Cc` and drafts are checked for API keys, private-key blocks, `KEY=value` lines and recently seen one-time codes before any connection is opened.
- **Privacy wall.** The model sees only masked free/busy ranges from your calendar, never titles, places or guests, and other people's data never leaks into a reply.

### The twin
- **One person, every channel.** Link a person's mail address and WhatsApp number; a timeline shows both with their original dates, and a "tomorrow" written last week keeps its meaning. People are never merged by name alone.
- **Your style, not a clone.** A plain summary (formal or casual, language, greeting) from your last 100 *sent* messages; it says so when examples are few.
- **Prepared replies.** Read-only research, then a draft in your style, uploaded to the account's Drafts folder and shown in **Mail → Replies**, where you edit and send it yourself. A separate **reply model** writes the text; the decision model only scores.
- **Your contacts, your data.** Contact cards and message history are kept only while reply automation for that channel or the follow-up radar is on. Delete one person with all their messages, or everything at once, in the Digital Twin panel; removing a mail account or logging out of WhatsApp offers to delete the stored messages too.
- **Per-person policy** `never` / `draft_only` (default) / `full_auto`.
- **Approval from anywhere.** In the app, or on WhatsApp and Telegram with `#onay N`, `#iptal N`, `#asla N` (only your own chat is accepted).
- **Automatic sending with an undo window.** For a *full auto* person, a reply waits a **60-second** window (adjustable); at the moment of sending every rule is re-checked, plus an independent confidence score of at least 0.95. Groups and CC are never answered automatically, nothing is sent twice, mail older than six hours is never answered on its own, one automatic reply per person per hour at most, and after a restart whatever still waits returns to you.
- **Calendar-aware.** An `.ics` invitation is suggested for your calendar and added only when you say yes, conflicts are flagged, up to two alternatives are offered, and the reply never reveals other events.
- **Follow-up radar and promises.** A review-only reminder draft for answers you are waiting on (one per person, groups never nagged), and tracking of your own dated promises.
- **Chat tools.** Pending drafts, open commitments, a contact's timeline and the unfinished work of your projects; `/mail` and `/twin` in the terminal; a message can become an idle Self-Driving task, only on your say-so.

## 12. 🌅 Daily Briefing (v5.0)
- **Morning card.** Today's meetings, what was prepared overnight, drafts waiting, overdue replies, promises due, unfinished code work. Built from local data, no model needed.
- **Pre-meeting note.** 5–120 minutes ahead (15 by default): promises to that person, replies you wait for, waiting drafts, recent messages.
- **You see it.** A new briefing, a meeting note or a promise whose date has come appears as a card on every screen of the app until you open or close it (on a phone as a notification while the app is running). Times are read in the computer's time zone unless you choose another one.
- **Yours to shape.** Any half hour; any mix of six built-in sections (`meetings`, `overnight`, `drafts`, `waiting`, `promises`, `code`); up to **five custom items** (a title plus an instruction or reminder); an optional **briefing model**, separate from the reply model. With a model, it writes a short summary and answers the custom items from the day's data (which goes to the provider you picked); without one, custom items appear exactly as written, and a failed model never blocks the card.
- **Channels.** Always the app; optionally Telegram (your owner chat), WhatsApp (your own number) and/or mail (your own address, from the account you pick), any combination, only ever to you. Each send is claimed before it starts (`briefing_deliveries`), a restart can never send it twice, an unsure send is not repeated, and a failed one is retried up to five times, five minutes apart, within six hours. Outbound secret scan first. Meeting notes and due promises go there too only when you tick that.
- Settings live in the twin preferences (`twin.db`), not `config.yaml`.

## 13. 🧭 Setup Wizard v2 (v5.0)
A guided flow for everything that used to need a trip to Settings: language and appearance → **model connection** (the one required step: on this computer with one suggested download, a free cloud key, or a subscription you already pay for; skipped by people who only want Memo for a coding agent) → embedding model → persona → mail → **mail reply model** (required once mail exists) → decision model → memory and learning → voice and images → channels → **daily briefing** → privacy and backup → summary and check. As soon as a model can answer, every page offers **Start chatting**. What is done is read from the real app state and the open page is kept, so it resumes where you left off; every step opens from the side list; it can be re-run from Settings → General without losing a custom persona. See [`SETUP_WIZARD.md`](SETUP_WIZARD.md).

## 14. 🧩 One Chat List, Live Agent, Sub-agents (v5.0)
- **One chat list.** The Agent tab is gone; an agent chat is a chat with a project folder, marked with a robot. New chats start on a **Chat | Agent** screen with a centred composer; a blank chat is reused instead of piling up.
- **Live agent.** The model's text, thinking and each tool call stream in order, grouped and expandable; stopping keeps what you saw; long turns keep the task instead of forgetting it; an empty step after tool use is nudged to answer.
- **Chat sub-agents.** Bounded background jobs with their own focused context (never your memory or persona), isolated project copies for parallel writers merged one at a time, a durable per-chat queue, live cards you can open and steer, a history list, and the selected provider and model carried over. Settings → Chat sub-agents sets how many run at once (1–16, default 3). See [`CHAT_SUBAGENTS.md`](CHAT_SUBAGENTS.md).
- **Skills by name.** `/pair-programming` or "using the Pair Programming skill" in a message switches it on for that chat; `/` lists installed skills and real commands (`/remember`, `/forget`, `/model`, `/orchestra`).
- **Terminal next to the app.** The REPL's settings are per session and it no longer moves the desktop app's open chat.

## 15. 🔄 In-App Updates (v4.7.0)
Signed manifests, byte-exact resumable downloads, an in-place swap with automatic rollback if the new version does not start, and separate engine updates (llama.cpp, whisper.cpp, the Subscriptions connector) without a new Memo. Installs that can't update themselves (AppImage, packages, Docker, source) get an *Open download page* button. See [`AUTO_UPDATE.md`](AUTO_UPDATE.md).

## 16. 📊 Anonymous Daily Summary (v5.0)
Official builds send a small anonymous usage summary **by default** (also when updating from a version without it); one switch turns it off (setup wizard or Settings → Privacy), source builds send nothing unless enabled, and `memo telemetry preview` shows the exact report first. It never carries messages, memory, contacts, files, paths, keys or names. A separate id-less install count is sent once per data folder. See [`TELEMETRY.md`](TELEMETRY.md).

## 17. ⚡ Context Efficiency, Desktop Supervision & Engine Upgrades (v5.1)
- **Hybrid on-demand tool loading & compact profile.** Keeps core tools pinned while deferring specialized tool groups behind `load_tools` (~90% smaller starting schema), prunes disconnected channel tools automatically, and runs `<10k` local models in a compact prompt profile with `/props` context detection. Toggleable in **Settings → General**.
- **Desktop session ownership & faster startup.** `--desktop-session` / `--owned` process supervision across Windows, macOS and Linux, native Windows tray with Explorer recovery, offline bundled `Inter`/`SchibstedGrotesk` fonts, lazy-mounted `AppShell` tabs, and an 8-group Settings sidebar.
- **Vision `mmproj`, GPU→CPU fallback & engine refresh.** Automatic `mmproj` download for vision GGUFs, automatic `--device none` CPU retry on GPU/Vulkan load failures, Effort selector for local/custom models, accurate `t/s`, tool-powered full-length Morning Briefing reports, global skill installation (`~/MemoWorkspace`), bundled `llama.cpp b12359` (v1.0.0 stable), `CLIProxyAPI v8.0.79`, and `gosearch/browser v0.4.0` (`WithMarkdown`).

---

## 🎨 Design Philosophy: "Greige" Minimalism
- **Focus-First UI**: Minimalist color palette to reduce cognitive load.
- **Responsive Layout**: Designed for both desktop-wide and mobile-narrow views.
- **Onboarding Wizard**: A guided setup for name, persona, and initial diagnostics.

---
*Last updated: 2026-11-20 · Version: v5.1.0*

**Built by Buğra.**
*Control your AI. Own your Memory.*
