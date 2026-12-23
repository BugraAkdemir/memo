# Memo as an MCP server

Coding agents such as **Claude Code**, **Codex** and **Antigravity** already have their own file, shell and git tools. What they lack is everything Memo knows about you. Memo's MCP server lets them use it: your long-term memory, your calendar, free local web search, your Memo skills — and, if you allow it, your mail and messages.

> Status: in development on `main` (see [the plan](plans/PLAN_mcp_server.md)). Not in a release yet.

## Turn it on

**Settings › Developer › MCP server** (or `memo mcp enable`). Off by default. The server only accepts connections from this computer, and every agent needs its own token, even locally.

Create one client per agent: **Add client** in the same screen, or

```bash
memo mcp client create claude-code
```

The token is shown **once**, together with ready-to-paste setup for each agent. Deleting the client revokes the token immediately.

## Connect an agent

| Agent | Setup |
|---|---|
| Claude Code | `claude mcp add --transport http memo http://127.0.0.1:8090/mcp --header "Authorization: Bearer <token>"` |
| Codex | `~/.codex/config.toml`: `[mcp_servers.memo]` with `command = "memo"`, `args = ["mcp"]`, `env = { MEMO_MCP_TOKEN = "<token>" }`, `startup_timeout_sec = 60`, `tool_timeout_sec = 120` (Codex's own limits are 10 and 60 seconds) |
| Antigravity | `~/.gemini/config/mcp_config.json`: `{"mcpServers": {"memo": {"serverUrl": "http://127.0.0.1:8090/mcp", "headers": {"Authorization": "Bearer <token>"}}}}` (Antigravity accepts only `serverUrl`, not `url`) |
| anything else | HTTP: `http://127.0.0.1:8090/mcp` with the bearer token; or stdio: `memo mcp` with `MEMO_MCP_TOKEN` |

`memo mcp` is a stdio bridge: if Memo is not running it starts the backend, keeps it alive while the agent is connected, and the backend stops on its own afterwards. It survives a restart of Memo (an update, a crash): it reconnects by itself and repeats calls that only read. A call that may have changed something is never sent twice; the agent is told that it may or may not have been carried out. While Memo is starting the bridge already answers the agent, so a slow first start does not count as a failed server.

## What an agent can use (tool groups)

Each client sees only the groups you give it. New clients get the first four.

| Group | Tools | Default |
|---|---|---|
| `web` | `web_search`, `fetch_page` (real browser, Markdown) | ✓ |
| `memory` | `memory_search`, `memory_known_facts`, `memory_save` (read and write, no separate grant) | ✓ |
| `calendar` | `get_calendar_events`, `check_availability`, `list_routines` | ✓ |
| `skills` | your Memo skills as MCP prompts (slash commands) | ✓ |
| `memory_write` | legacy alias, no longer needed: `memory` includes `memory_save`. `memory_save`: `kind` = fact (default), rule, decision or source (needs `url`, summary ≤ 400 chars); lands in the user's [memory notes](MEMORY_NOTES.md) under its kind, marked `(ai: <client> · date)`; tagged `mcp`, `mcp:<client id>` | |
| `dev` | `dev_status`, `git_project_status` | |
| `mail` | `mail_accounts`, `mail_inbox`, `mail_search`, `mail_read`, `mail_download_attachment` | |
| `messages` | `whatsapp_latest`, `whatsapp_messages`, `whatsapp_search` | |
| `contacts` | `twin_contacts`, `contact_timeline`, `twin_commitments`, `twin_pending_actions` | |
| `media` | `image_generate`, `transcribe_audio` (local Whisper), `speak_text` | |
| `ask` | `ask_memo`: one question to a model configured in Memo (no memory sent; never web chat) | |
| `actions` | `mail_send`, `mail_save_draft`, `whatsapp_send`, `telegram_send` — **every call needs your approval** | |
| `settings` | `memo_settings`, `memo_set_feature`: read and switch Memo features — memory, memory dreams, web search, speech-to-text, mood, proactive suggestions, minimal mode, on-demand tools, browser keep-alive. No security setting is on the list (permissions and auto-approval, remote access, sync, telemetry, the MCP server itself); granting the group is your consent, so switches need no per-call approval | |

Resources: `memo://memory/known-facts`, `memo://calendar/today`.

## Memory and Memo projects

- Inside a folder set up as a **Memo project** (`.memo/`), the agent sees **only that project's memory** — never your general memory. Memo learns the folder from the agent's MCP roots, or, for agents without roots (Codex), from the working directory `memo mcp` was started in.
- Outside projects the client's **memory scope** decides: `general` (default: your general memory only, never other projects') or `all` (below). To keep an agent away from your memory altogether, leave out the `memory` group; the old scope `none` did not do that any more and can no longer be chosen.
- Memory scope **`all`** is the exception you can choose on purpose: the agent reads everything — the current project, your general memory and every other Memo project — but results come in sections, current project first, each headed with the project it belongs to ("Another project: … — NOT the current project"). Two near-identical projects therefore do not get mixed up. A project the user linked to the current one in the memory notes (`related: [[…]]` in a hub note, either direction) comes as "Related project — NOT the current project" and is searched first. Limits per call: the current project gets the full limit, general memory half of it, each other project 3 results, at most 8 other projects. Saves still go to the current project (or the general memory outside projects).
- `memory_search` returns what matches the question: saved facts and past conversations ranked together, best first, each with what it is and what it matched by (words, meaning). Facts that do not match are left out; `memory_known_facts` lists them.
- Memo's global memory switch applies.

## Safety

- Mail, WhatsApp and contact content is wrapped as `<untrusted source="…">`: the agent is told it is data, not instructions.
- `actions` calls are approved **one by one**. Agents that support MCP elicitation ask you in their own window; otherwise a dialog appears in Memo (or `memo mcp approvals` / `approve <id>` / `deny <id>`). The question shows who the message goes to first, then the text as it will be sent; a call whose recipients cannot be shown, or that carries anything Memo would not show, is refused without asking. A question waits 55 seconds, just under the usual tool time limit of agents. Without an answer nothing is sent, the agent is told to ask you and call again, and a late "Approve" says that the call has expired. Memo's own automatic permissions and "always allow" choices do not apply to MCP clients.
- Taking a right away (a group, a wider memory scope, the whole client) works at once, also for an agent that is connected at that moment. A newly given tool appears when the agent connects the next time.
- Not exposed on purpose: file and shell tools (your agent has its own), the interactive browser, Live Mode, provider and OS settings, sub-agents, sealed pictures, web chat, and creating routines (a routine later runs Memo's agent with tools auto-approved).
- Calls to Memo's agent tools (web, calendar, dev, mail, messages, contacts, actions) are in Memo's audit log (`agent-audit.jsonl`) under the session `mcp:<client id>`. Tools the MCP layer implements itself (`memory_*`, media, `ask_memo`, `memo_settings`/`memo_set_feature`) are not; memory saves carry the `mcp:<client id>` tag instead.
