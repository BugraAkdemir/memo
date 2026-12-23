# Setup wizard

The wizard walks a new user through everything that used to need a trip to
Settings. Required steps carry a trailing `*`; "Next" is off on a required step
that is not done, and the final button is off while any required step is
missing. As soon as something can answer, every page offers **Start chatting**,
which leaves the wizard for a new chat; the rest is in Settings. The side list
scrolls (there are up to thirteen steps) and every row can be opened directly;
compact windows use a single column and open the list from the step counter. Plan
and unit history:
`docs/plans/PLAN_setup_wizard_v2.md`.

## Steps (`*` required)

| Step | What it does |
|---|---|
| Language & appearance | Defaults are preselected. |
| **Model connection \*** | One of the ways is marked as recommended, from the hardware (`localAnswersWell`). **On this computer**: one suggested model with its size and download time and one button; "Choose another model" opens the Model Store as a window. **Free cloud key**: the provider dialog with a vendor that has a free quota preselected, or any other provider. **I already pay for ChatGPT, Claude or Gemini**: the subscription sign-in inline. Done when a provider is active **or** a local chat model is downloaded. An embedding model alone is not a chat model. Whoever only wants Memo for Claude Code or Codex says so here; then no model is required and the setup ends on the page that connects the agent. |
| Embedding model | Recommended, skippable. Download the recommended one, pick another in the store, or skip; skipping says plainly that memory then searches by keyword only. Independent of how the chat model is connected. |
| Persona | Name and persona prompt. |
| Mail (optional) | Gmail, Outlook or custom IMAP/SMTP, using the same dialogs as the Mail screen. |
| **Mail reply model \*** | Appears only once a mail account exists. The model that writes reply drafts (same setting as Settings). Also: a safe switch "prepare reply drafts" (always draft-only mode, nothing is sent on its own) and the time zone, suggested from the device's UTC offset. |
| Decision model | The Settings section itself; recommended when mail is connected because it performs the incoming-mail security review. |
| Memory & learning | Memory, the nightly dream consolidation, proactive suggestions, minimal mode. |
| Voice & images | Speech to text, text to speech and voice, image model (Settings sections). |
| Channels | WhatsApp and Telegram pairing (Settings tabs, folded). |
| Daily briefing (optional) | Right after Channels, so WhatsApp and Telegram are already paired. Switches the morning briefing on and sets its time (any half hour), then the same editor as Settings: which sections it holds, up to five custom items, which channels it is also sent to (Telegram, WhatsApp, mail), and an optional briefing model. Also asks the time zone, which a briefing time is read in. Never blocks finishing. |
| Privacy & backup | Usage sharing, OS notification permission where available, encrypted cloud backup. |
| Summary & check | Every step as Done / Looked at / Skipped / Missing / Downloading; a row goes back to that step. "Looked at" is for pages whose outcome Memo cannot look up; for the others only the real state counts. Also the system check. |

## How it decides

The rules are pure functions of a snapshot of the real application state
(`frontend/lib/widgets/setup/setup_progress.dart`): active provider, downloaded
chat models, embedding model, mail accounts, the twin reply model. There is no
separate progress record of what is done, so the wizard stays right when something
is changed elsewhere. Only the open page, the pages looked at and the unfinished
persona answers are kept on the device (`memo_setup_draft`, removed when the setup
ends), so closing Memo half way goes on at the same page. Language and theme apply
at once. The model step is required unless Memo is only wanted for a coding agent;
the reply model step is required only while a mail account exists; everything else is
optional.

Leaving early without having opened the embedding page lets Memo fetch its small
memory model in the background; passing that page without one counts as "no".

## Running it again

Settings -> General can restart the wizard. A re-run starts from the theme in use
and writes the persona prompt only if it was touched in the wizard, so a custom
prompt survives (`memo_setup_rerun` flag, cleared when the run finishes). A re-run
can be cancelled on every page.

## Tests

`frontend/test/widgets/setup_progress_test.dart` (rules),
`setup_steps_test.dart` (step widgets, time zone and drafts writes, both
languages) and `setup_wizard_test.dart` (gating, mail requirement, store window,
summary, re-run, the full flow in Turkish and English at 360x900, 1100x900 and
1100x600).
