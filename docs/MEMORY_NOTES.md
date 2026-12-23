# Memory notes — Memo's important memory as Markdown

*Türkçe: [docs/tr/MEMORY_NOTES.md](tr/MEMORY_NOTES.md)*

Memo keeps two kinds of memory:

| | Where | You edit it |
|---|---|---|
| **Important memory** — rules, decisions, facts you saved, AI notes, sources | **Markdown notes** (this page) + the search index | yes, in any editor or Obsidian |
| **Chat history and mail** — thousands of conversation pieces | the search index only (`data/memory/memory.db`) | no (Settings › Memory › History lists them) |

The notes are the source of truth for the important memory. The database is its search index: semantic search with a local embedding model, plus keyword search. An edit you make in a note reaches search within a few seconds. Token use does not change. Memo never puts a whole note into a prompt; each turn still gets the few entries relevant to the question.

## Where the notes are

| Pool | Folder |
|---|---|
| General memory | `data/memory/notes/` (`~/.memo/data/memory/notes/` on an installed Memo) |
| Each Memo project (a folder set up with `.memo/`) | `<project>/.memo/memory/` |

The folder a memory is in decides which project it belongs to. `memo notes` prints the folders; so does Settings › Memory › Facts.

A project's notes are kept out of its git repository: the first time Memo creates `.memo/memory/` it adds `memory/` to `.memo/.gitignore`. Remove that line to commit them; Memo will not add it back.

## Linked notes

Each folder has a **hub note** named after the project (`memo.md`), or `Memory.md` for the general pool. A hub links every note in its folder, and a project's hub also links the general memory. Memo writes into one note per kind, opened the first time a memory of that kind arrives. The general pool's notes have short names; a project's carry the project name, so the folders do not clash when they sit in one Obsidian vault:

```
data/memory/notes/
  Memory.md                      ← hub
  Rules.md
  Facts.md
  AI notes.md
~/work/memo/.memo/memory/
  memo.md                        ← hub, links [[Memory]]
  memo - Rules.md
  memo - Decisions.md
  memo - Sources.md
  memo - MCP.md                  ← a note you added
```

Add as many notes as you like to a folder; Memo reads every `.md` in it and links new ones from the hub. Only **top-level list items** are memories. Headings, paragraphs, images and frontmatter are just your notes, and Memo never imports or rewrites them.

```markdown
---
parent: "[[memo]]"
---
# MCP server
Other agents use Memo over MCP. Details: docs/MCP.md

- MCP tools come in groups; sending is never on by default #decision ^m-2b91c0
- Security settings can never be switched over MCP #rule ^m-7ad4e3
- (ai: claude-code · 2026-12-03) [[Codex]] sends no MCP roots; the bridge reports the workdir ^m-c03f11
```

- **`^m-…` is the entry's id.** Keep it. A line you add without one gets an id written back.
- **Kind:** `#rule`, `#decision`, `#source` (Turkish `#kural`, `#karar`, `#kaynak` work too), or the note it sits in (`Rules`, `memo - Rules`). Anything else is a fact.
- **`(ai · date)`** marks what Memo or an agent wrote; `(ai: claude-code · …)` names the agent. Delete the prefix and the entry is yours.
- **Links and tags are decoration.** `[[Codex]]` and `Codex` are the same text, so adding links never re-indexes anything.

Note names follow Memo's interface language, or the system language until the interface has set one (`Kurallar`, `memo - Kurallar`, `#kural` in Turkish). Both languages are read either way. Notes named the older way (`General memory · Rules`, `memo · Rules`) or in the other language are renamed on the next sync, links and headings included; the memories keep their ids.

### Related projects

Link two projects in a hub's frontmatter:

```markdown
---
memo: hub
related: ["[[memo]]"]
---
# shop
```

Obsidian's graph then shows the edge. MCP clients with memory scope `all` label the linked project **"Related project — NOT the current project"** and search it first. An unlinked look-alike stays "Another project", so two similar projects are never mixed up ([MCP.md](MCP.md)).

## What happens when

| You or Memo… | Result |
|---|---|
| edit an entry's text | the memory is updated in place (same id), re-indexed |
| add a list item | a new memory; Memo writes its id into the line |
| delete a list item | the memory is deleted; Settings › Memory › Recently Deleted can bring it back for 30 days |
| move an entry to another note in the same folder | nothing to re-index; only its note changes |
| move an entry into another project's folder | it now belongs to that project |
| delete a whole note | its entries are deleted, restorable for 30 days |
| delete the whole folder | not a mass delete: Memo writes the notes back out |
| Memo saves a fact (chat "remember this", auto-extraction, an MCP agent) | it appears in its kind's note within a second |
| Memo deletes a fact (Settings, Dream) | it leaves the note |
| you edit a fact Memo just deleted | your edit wins; the fact comes back |
| edit a fact in Settings › Memory | the line in its note changes, in place |

Under the hood this is a three-way merge, the way git does it. `data/memory/mirror-state.json` holds the last synced state, and each entry is compared there against the notes (your changes) and the database (Memo's changes). Folders are checked every 2 seconds, and a sync runs once a change has been quiet for 1.5 s. Every minute there is also a full pass, which catches background work like Dream. Nothing runs while Memo's memory is off.

## Obsidian

Point Memo at a vault: Settings › Memory › Facts › *Link to Obsidian*, or

```bash
memo notes vault ~/Documents/MyVault
```

Every folder then appears inside the vault as `Memo memory/<pool>`. These are links, never copies (a junction on Windows when symlinks are not allowed). Running it again is harmless, and an existing folder with the same name is left alone.

## CLI

```bash
memo notes              # where the notes are
memo notes sync         # sync now
memo notes vault <dir>  # show them in an Obsidian vault
```

API (loopback, admin): `GET /api/memory/notes`, `POST /api/memory/notes/sync`, `POST /api/memory/notes/vault {"vault": "/abs/path"}`.

## Limits

- Only the important memory (Memo's pinned set) is in the notes; chat and mail memories stay in search only.
- Memory of a project whose folder is gone or no longer registered is not mirrored. It is still in the database.
- An editor that does not reload changed files can save an old version over a line Memo just added. That line then reads as deleted, which is recoverable, and the next sync shows it.
- Notes are plain text on disk, like the rest of `data/`. Mind where an Obsidian vault syncs to.

Design and decisions: [plans/PLAN_memory_markdown.md](plans/PLAN_memory_markdown.md).
