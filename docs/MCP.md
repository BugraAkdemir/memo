# Memo as an MCP server

Coding agents such as **Claude Code**, **Codex** and **Cursor** already have their own file, shell and git tools. What they lack is everything Memo knows about you. Memo's MCP server lets them use it: your long-term memory, your calendar, free local web search, your Memo skills, and, if you allow it, your mail and messages.

## Connect your agents

In the app: **Developer › Connect your agents**, press **Connect** next to an agent. In a terminal:

```bash
memo mcp setup
```

Both turn the server on, find the agents on this computer and connect them, each with its own token. Restart the agent afterwards and ask it: "What does Memo know about me?"

A connected agent can by default search the web, see your calendar, use your Memo skills, and **read, save, correct and remove facts in your memory**. Untick **Memory** in its permissions to keep it away from your memory.

| Command | What it does |
|---|---|
| `memo mcp setup` | finds your agents and connects them (`--yes`: without asking) |
| `memo mcp install <agent>...` | connects `claude-code`, `codex`, `antigravity`, `cursor`, `vscode`, `gemini`, `windsurf`, `opencode` or `zed`; run it again to repair a connection |
| `memo mcp uninstall [agent...]` | undoes exactly what install did (all agents without a name) |
| `memo mcp doctor` | checks the server, every agent and its token, the memory and the folder you are in, and names the fix for each fault |
| `memo mcp status` | the clients, what they may do and when they last used Memo |
| `memo mcp client update <id\|name> --groups ...` | changes what a client may do; the token stays the same |
| `memo project init [folder]` | gives a folder a memory of its own ([Memo project](PROJECT_FOLDER.md)) |

Memo adds one entry to the agent's settings and leaves the order and values of everything else as they are; a copy of the file (`….memo-backup`) stays until you disconnect. For Claude Code and Codex it uses their own `mcp add` command. A file with comments (common in Zed and VS Code) is not written: Memo shows the text to add. The same goes for Windsurf versions older than Devin Desktop, whose file the vendor no longer documents. Claude Code and Codex also get a small skill that tells them when to ask Memo; it follows Memo's updates unless you edit it.

The server is off until you connect an agent or run `memo mcp enable`. It accepts connections from this computer only, and every agent needs its token on every request, even locally.

### Any other agent

**Developer › Connect your agents › Add by hand** or `memo mcp client create <name>` creates a token (shown **once**) with setup texts to paste. Either form works:

- stdio: the command `memo mcp` with `MEMO_MCP_TOKEN` and `MEMO_DATA_DIR` in its environment
- HTTP: `http://127.0.0.1:8090/mcp` with `Authorization: Bearer <token>`; Memo has to be running

`memo mcp` is a stdio bridge: if Memo is not running it starts the backend, keeps it alive while the agent is connected, and the backend stops on its own afterwards. With the AppImage it waits until you open Memo: agents use a copy of the program in `~/.memo/bin/memo`, and the engines are only in the AppImage. It survives a restart of Memo (an update, a crash): it reconnects by itself and repeats calls that only read. A call that may have changed something is never sent twice; the agent is told that it may or may not have been carried out. While Memo is starting the bridge already answers the agent, so a slow first start does not count as a failed server.

## What an agent can use (tool groups)

Each client sees only the groups you give it, plus `memo_status`: Memo's version, what the client may use, which memory applies in this folder, and why something does not work. New clients get the first four groups.

| Group | Tools | Default |
|---|---|---|
| `web` | `web_search`, `fetch_page` (Markdown, real browser when one is installed; long pages in parts with `offset`; pages of yours on this computer too, but not Memo's own address) | ✓ |
| `memory` | `memory_search`, `memory_known_facts`, `memory_list`, `memory_save`, `memory_update`, `memory_forget` | ✓ |
| `calendar` | `get_calendar_events`, `check_availability`, `list_routines` | ✓ |
| `skills` | your Memo skills as MCP prompts (slash commands) | ✓ |
| `dev` | `dev_status`, `git_project_status` | |
| `mail` | `mail_accounts`, `mail_inbox`, `mail_search`, `mail_read` (text only, long mails in parts), `mail_download_attachment` | |
| `messages` | `whatsapp_latest`, `whatsapp_messages`, `whatsapp_search` | |
| `contacts` | `twin_contacts`, `contact_timeline`, `twin_commitments`, `twin_pending_actions` | |
| `media` | `image_generate`, `transcribe_audio` (local Whisper), `speak_text` | |
| `ask` | `ask_memo`: one question to a model configured in Memo (no memory sent; never web chat) | |
| `actions` | `mail_send`, `mail_save_draft`, `whatsapp_send`, `telegram_send`, `add_calendar_event`: **every call needs your approval** | |
| `settings` | `memo_settings`, `memo_set_feature`: read and switch Memo features — memory, memory dreams, web search, speech-to-text, mood, proactive suggestions, minimal mode, on-demand tools, browser keep-alive. No security setting is on the list (permissions and auto-approval, remote access, sync, telemetry, the MCP server itself); granting the group is your consent, so switches need no per-call approval | |

The old group `memory_write` still works for clients that have it and allows `memory_save` only; `memory` includes it.

Prompts with the `memory` group: **start** loads the saved facts and latest entries for the folder you are in, **wrap-up** proposes what from the session is worth remembering and saves only what you accept. Resources: `memo://memory/known-facts`, `memo://calendar/today`.

## Memory and Memo projects

- Inside a folder set up as a **Memo project** (`.memo/`), the agent sees **only that project's memory**, never your general memory. Memo learns the folder from the agent's MCP roots, or, for agents without roots (Codex), from the working directory `memo mcp` was started in. `memo project init` sets a folder up.
- Everywhere else agents share your general memory. A fact saved there remembers the folder it came from, and results say so ("saved in /work/shop, may only be true there"), so "use pnpm here" is not taken for a rule about every repository.
- The client's **memory scope** decides what applies outside projects: `general` (default: your general memory only, never other projects') or `all` (below). Up to 5.2 there was also `none`, the default then, which kept an agent out of your general memory. It can no longer be chosen, and an agent connected with it that has the `memory` group reaches the general memory like every other; after the update Memo names these agents once. To keep an agent away from your memory altogether, take away the `memory` group.
- Memory scope **`all`** is the exception you can choose on purpose: the agent reads everything — the current project, your general memory and every other Memo project — but results come in sections, current project first, each headed with the project it belongs to ("Another project: … — NOT the current project"). Two near-identical projects therefore do not get mixed up. A project the user linked to the current one in the memory notes (`related: [[…]]` in a hub note, either direction) comes as "Related project — NOT the current project" and is searched first. Limits per call: the current project gets the full limit, general memory half of it, each other project 3 results, at most 8 other projects. Changes still go to the current project (or the general memory outside projects).
- `memory_search` returns what matches the question: saved facts and past conversations ranked together, best first, each with what it is and what it matched by (words, meaning). Facts that do not match are left out; `memory_known_facts` lists them.
- Saved facts have a short id (`#1f0c9a2e`) for `memory_update` and `memory_forget`. An id works only in the memory the agent may write to. Saving the same fact again changes nothing; for a nearly equal one the agent is asked to update the old fact instead of storing a contradiction. A removed fact is only marked as deleted in the database.
- `memory_save` takes a `kind`: `fact` (default), `rule`, `decision` or `source` (needs `url`, summary of at most 400 characters). It lands in your [memory notes](MEMORY_NOTES.md) under its kind, marked `(ai: <client> · date)`.
- Memo's global memory switch applies. Without a running embedding model a search finds only memories that contain a word of the question; `memo mcp doctor` and `memo_status` say so.

## Safety

- Web pages, search results, calendar entries, mail, WhatsApp and contact content is wrapped as `<untrusted source="…">`: the agent is told it is data, not instructions. Mails found by a memory search are wrapped too.
- `actions` calls are approved **one by one**. Agents that support MCP elicitation ask you in their own window; otherwise a dialog appears in Memo (or `memo mcp approvals` / `approve <id>` / `deny <id>`). The question shows who the message goes to first, then the text as it will be sent (for the calendar: title, weekday, date and time); a call whose recipients cannot be shown, or that carries anything Memo would not show, is refused without asking. A question waits 55 seconds, just under the usual tool time limit of agents. Without an answer nothing is sent, the agent is told to ask you and call again, and a late "Approve" says that the call has expired. Memo's own automatic permissions and "always allow" choices do not apply to MCP clients.
- Taking a right away (a group, a wider memory scope, the whole client) works at once, also for an agent that is connected at that moment. A newly given tool appears when the agent connects the next time.
- While **Only on this computer** (Settings › Privacy) is on, the groups `memory`, `calendar`, `mail`, `messages` and `contacts`, with their prompts and resources, answer with an error that names the switch: what an agent reads goes to its model, and that is usually one in the cloud. Memo cannot see which model it is, so an agent that runs on a local one is refused too. Web search, page reading, your skills and the actions you approve keep working.
- Agents can only be connected from the app on the computer Memo runs on, because that edits files there. An admin on another device can still change permissions.
- Not exposed on purpose: file and shell tools (your agent has its own), the interactive browser, Live Mode, provider and OS settings, sub-agents, sealed pictures, web chat, and creating routines (a routine later runs Memo's agent with tools auto-approved).
- Calls to Memo's agent tools (web, calendar reading, dev, mail, messages, contacts, sending) are in Memo's audit log (`agent-audit.jsonl`) under the session `mcp:<client id>`. Tools the MCP layer implements itself (`memory_*`, `add_calendar_event`, media, `ask_memo`, `memo_settings`/`memo_set_feature`) are not; memory saves carry the `mcp:<client id>` tag instead.

## For developers

- A registry tool that joins a group needs an entry in `internal/mcpserver/tooltext.go`: other agents read that English text and schema, not the ones Memo's own chats use. `untrustedSource` (`personal.go`) must name every tool that returns text other people wrote.
- `internal/mcpinstall` holds one table of agents with the documentation page each format was taken from. Check that page before changing an entry, and never write a file that does not parse as plain JSON.
- Design record: [plans/PLAN_mcp_server.md](plans/PLAN_mcp_server.md).
