package replcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"memo/internal/api"
	"memo/internal/logx"
)

// Run starts the interactive terminal chat loop against the Memo backend at
// baseURL. Every run starts a brand-new agent-mode chat rooted at
// projectPath — it never auto-resumes an old one, so the terminal and its
// context always start clean. /session lists every chat from every client
// (CLI and GUI alike) and lets the user explicitly resume any of them. It
// then reads lines from in and writes all output to out until EOF or the
// user types /exit. /clear and /session let the user reset or switch chats
// mid-run. ownBackend tells the welcome panel whether
// this process just started the backend itself (main.go) — only then is an
// embedding-model auto-start race actually possible, so only then is it
// worth briefly retrying the memory status before reporting it as off.
//
// When in is a real terminal the whole session runs in raw mode with a
// dedicated line editor: a live slash-command dropdown (type "/" and
// navigate with the arrows immediately, Claude Code style), input history on
// Up/Down, cursor editing, and Esc/Ctrl+C to cancel a streaming reply. Piped
// input (tests, scripts) keeps the plain line-scanner behavior.
// onClientRegistered, if given, is invoked with the client ID right after a
// successful RegisterClient — main.go uses it to unregister directly from
// its external-signal branch, since that branch can't wait for this
// function's own deferred unregister (the goroutine running Run is left
// blocked on stdin and abandoned when the process exits on signal).
func Run(baseURL, projectPath string, in io.Reader, out io.Writer, ownBackend bool, onClientRegistered ...func(clientID string)) error {
	var keys *keySource
	var ed *editor
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fd := int(f.Fd())
		if oldState, err := term.MakeRaw(fd); err == nil {
			defer term.Restore(fd, oldState)
			out = crlfWriter{out}
			// Bracketed paste (xterm's ESC[200~/ESC[201~ wrapping around
			// pasted text) lets keys.go's readBracketedPaste tell a paste
			// apart from real keystrokes — without it every embedded
			// newline in a multi-line paste reads as a real Enter press.
			// Must be disabled again before the terminal leaves raw mode.
			fmt.Fprint(out, "\033[?2004h")
			defer fmt.Fprint(out, "\033[?2004l")
			keys = newKeySource(f)
			ed = &editor{
				out:         out,
				keys:        keys,
				projectPath: projectPath,
				theme:       loadSavedTheme(),
				width: func() int {
					// GetSize can return (0, 0, nil) — no error, but no
					// winsize either — for a pty whose window size was
					// never reported (some pty setups, a resize event lost
					// mid-flight). render()'s maxVis clamps to a minimum of
					// 8 either way, but falling all the way to that instead
					// of the normal 80-column assumption made the composer
					// wrap after a handful of characters for no visible
					// reason. Treat non-positive the same as an error.
					if w, _, err := term.GetSize(fd); err == nil && w > 0 {
						return w
					}
					return 80
				},
			}
		}
	}

	clearScreen(out)

	ctx := context.Background()
	client := NewClient(baseURL)

	// Follow the language chosen in Memo. Best-effort: an unreachable or older
	// backend counts as "nobody chose one yet" (see ResolveLanguage).
	savedLang, _ := client.GetUILanguage(ctx)
	SetLanguage(ResolveLanguage(savedLang))

	// Attach to the backend's client registry (internal/app/clients.go) so
	// a backend spawned on demand for this session knows to stay up while
	// this CLI is running, and can shut itself down once every attached
	// client (this one, and any GUI opened via /gui) is gone — instead of
	// dying the moment whichever process happened to start it exits.
	// Best-effort: an older/incompatible backend that doesn't know this
	// route just means no heartbeat loop runs, nothing else changes.
	if clientID, err := client.RegisterClient(ctx); err == nil && clientID != "" {
		for _, cb := range onClientRegistered {
			cb(clientID)
		}
		hbCtx, hbCancel := context.WithCancel(ctx)
		defer hbCancel()
		go logx.GoRecover("replcli.heartbeatLoop", func() { heartbeatLoop(hbCtx, client, clientID) })
		defer func() {
			unregCtx, unregCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer unregCancel()
			_ = client.UnregisterClient(unregCtx, clientID)
		}()
	}

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	// loadSavedTheme is read again here rather than reusing ed.theme so
	// piped/non-terminal runs (ed nil) still pick the right welcome-banner
	// style, not always the same zero-value fallback.
	s := &session{client: client, ctx: ctx, out: out, scanner: scanner, ownBackend: ownBackend, keys: keys, ed: ed, projectPath: projectPath, theme: loadSavedTheme(), webTools: true}

	if ed != nil {
		// Auto-permission is THIS session's own setting (off until Shift+Tab):
		// the backend's global flag belongs to whoever else is using it (the
		// desktop app), and is neither read nor written from here.
		ed.autoPermission = s.autoPermission
		ed.onToggleAutoPermission = s.toggleAutoPermission
	}

	if err := s.startFreshChat(); err != nil {
		return err
	}
	s.printWelcome()

	for {
		// A blank line always precedes the prompt — separates this turn's
		// prompt from whatever was printed above it (previous reply, command
		// output, or the welcome panel), so input and output never look
		// stuck together.
		fmt.Fprintln(out)
		line, ok := s.readInput()
		if !ok {
			fmt.Fprintln(out)
			return nil
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "/exit" {
			return nil
		}
		if strings.HasPrefix(line, "/") {
			if s.handleCommand(line) {
				return nil
			}
			continue
		}

		fmt.Fprintln(out)
		s.sendMessage(line)
	}
}

// session carries the state a single streamed turn needs to react to
// mid-stream agent events (in particular, blocking for a permission answer
// read from the same input source the outer prompt loop uses), and the
// slash-command handlers in commands.go.
type session struct {
	client     *Client
	ctx        context.Context
	out        io.Writer
	scanner    *bufio.Scanner
	ownBackend bool

	// projectPath is this REPL run's project root, tagged onto every chat it
	// creates (NewAgentChat) — purely metadata now, since startup no longer
	// filters or resumes by it.
	// chatID is the backend chat ID currently active in this session,
	// updated by startFreshChat and every /clear or /session switch.
	projectPath string
	chatID      string

	// autoPermission and webTools are this session's own settings. They are
	// sent with every request (Client.SendStreamWith) and never written to the
	// backend, so a desktop app on the same backend keeps its own agent / web
	// search / auto-permission choices, and the two can be used side by side.
	// The REPL is a coding client: agent tools are always on (every chat it
	// makes is an agent chat in Code Mode) and web tools start on.
	autoPermission bool
	webTools       bool

	// mailAcctID is the mailbox "/mail use" picked, "" for the first one.
	mailAcctID string

	// theme selects the welcome-banner/status-bar style (see theme.go,
	// editor.go's statusBarLine). Loaded once at Run() startup and changed
	// only via /theme.
	theme replTheme

	// keys and ed are non-nil only when stdin is a real terminal. keys is
	// the one shared key stream (editor, menus and the mid-stream interrupt
	// watcher all read from it); ed is the raw-mode line editor.
	keys *keySource
	ed   *editor

	// interruptCancel + watcher wire Esc/Ctrl+C to the in-flight request's
	// context while a reply streams. The watcher must be paused whenever
	// something else needs the keyboard mid-stream (permission prompts).
	interruptCancel func()
	watcher         *interruptWatch

	// aiTurnStarted tracks whether the reply marker has already been printed
	// for the turn in progress — a turn can arrive as several chunks, but
	// the marker belongs only in front of the first one that has content.
	// Reset at the start of every sendMessage call.
	aiTurnStarted bool

	// line is the kind of line being written live right now (thinking or the
	// model's text), so the next thing printed knows to finish it first.
	// textStreamed means the current step's text was already printed live as it
	// arrived, so the same words must not be printed again when the step ends.
	// Both are reset at the start of every turn.
	line         liveLine
	textStreamed bool

	// sp is the in-flight turn's status-line spinner, non-nil only between
	// sendMessage starting and finishing a turn. handleAgentEvent reuses it
	// to show live tool-call activity instead of printing a permanent line
	// per tool call; askPermission stops and restarts it around its own
	// question. nil outside of sendMessage — every user is a nil-guarded
	// no-op, so calling one from outside a turn is harmless.
	sp *spinner
}

// promptStyle is the main composer prompt. Kept at display width 2 so the
// editor's column math stays trivial.
var promptStyle = bold(gold("❯ "))

// allChats returns every known chat, newest first — CLI-created (agent,
// tagged with a project path) and GUI-created (plain) alike, exactly the
// same set the Flutter GUI's chat list shows. This is the set /session
// lists and picks from, so any chat started in the GUI can be resumed from
// the CLI and vice versa.
func (s *session) allChats() ([]SessionInfo, error) {
	chats, err := s.client.ListChats(s.ctx)
	if err != nil {
		return nil, err
	}
	return codingChats(chats), nil
}

// codingChats keeps the chats that belong to a project — the ones the REPL and
// the desktop app's Code Mode create. The terminal client is for coding, not
// for casual conversation; plain chats stay in the desktop app.
func codingChats(all []SessionInfo) []SessionInfo {
	out := make([]SessionInfo, 0, len(all))
	for _, c := range all {
		if c.ProjectPath != "" {
			out = append(out, c)
		}
	}
	return out
}

// startFreshChat creates a brand-new agent chat rooted at s.projectPath and
// makes it active — the shared core of /clear.
func (s *session) startFreshChat() error {
	id, err := s.client.NewAgentChat(s.ctx, s.projectPath)
	if err != nil {
		return fmt.Errorf(t("chat_create_failed"), err)
	}
	return s.activateChat(id)
}

// activateChat records id as this session's current chat. It deliberately does
// NOT switch the backend's active chat: that is global, so doing it moved the
// desktop app (open on the same backend) to this chat. Every request names its
// chat (chat_id), so nothing here needs the backend to agree.
//
// It also no longer forces agent mode or web search on. Both used to be global
// toggles, so a REPL launch silently overrode a desktop user's own choice. The
// REPL needs neither: every chat it makes is an agent chat in Code Mode (tool
// execution is forced per call for such a chat), and its web tools are a
// session setting sent with each request.
func (s *session) activateChat(id string) error {
	s.chatID = id
	return nil
}

// replayHistory prints the active chat's saved messages into the terminal so
// a resumed session reads like an uninterrupted conversation instead of
// silently forgetting everything before this run.
func (s *session) replayHistory() {
	msgs, err := s.client.MessagesFor(s.ctx, s.chatID)
	if err != nil || len(msgs) == 0 {
		return
	}
	fmt.Fprintln(s.out)
	fmt.Fprintln(s.out, dim(t("history_divider_start")))
	for _, m := range msgs {
		switch m.Role {
		case "user":
			fmt.Fprintln(s.out, promptStyle+m.Content)
			if m.FileName != "" {
				fmt.Fprintln(s.out, dim("  ["+m.FileName+"]"))
			}
		case "assistant":
			fmt.Fprintln(s.out, bold(brightMagenta("● "))+m.Content)
		}
	}
	fmt.Fprintln(s.out, dim(t("history_divider_end")))
}

// readInput reads one top-level line: through the raw-mode editor on a real
// terminal, through the scanner otherwise (tests, piped input).
func (s *session) readInput() (string, bool) {
	if s.ed != nil {
		return s.ed.readLine(promptStyle)
	}
	fmt.Fprint(s.out, userInputStart+"> ")
	ok := s.scanner.Scan()
	// Reset right away, win or lose — the background must never bleed
	// into anything printed after the user's own line (blank line,
	// command output, the reply).
	fmt.Fprint(s.out, colorReset)
	if !ok {
		return "", false
	}
	return s.scanner.Text(), true
}

// promptLine reads a secondary, free-form answer (y/n, a search term) with
// whichever input path is active. No history, no dropdown.
func (s *session) promptLine(prompt string) (string, bool) {
	if s.ed != nil {
		return s.ed.readLinePlain(prompt)
	}
	fmt.Fprint(s.out, prompt)
	if !s.scanner.Scan() {
		return "", false
	}
	return s.scanner.Text(), true
}

// promptSecret is promptLine for a key or password: dots on the screen.
func (s *session) promptSecret(prompt string) (string, bool) {
	if s.ed == nil {
		return s.promptLine(prompt)
	}
	s.ed.masked = true
	defer func() { s.ed.masked = false }()
	return s.ed.readLinePlain(prompt)
}

// startInterruptWatch resumes the Esc/Ctrl+C watcher for the in-flight turn,
// if one is in flight and the keyboard is ours to watch.
func (s *session) startInterruptWatch() {
	if s.keys != nil && s.interruptCancel != nil && s.watcher == nil {
		s.watcher = s.keys.watchInterrupt(s.interruptCancel)
	}
}

// stopInterruptWatch fully detaches the watcher from the key stream so the
// editor or a menu can read keys again.
func (s *session) stopInterruptWatch() {
	if s.watcher != nil {
		s.watcher.Stop()
		s.watcher = nil
	}
}

// sendMessage sends one line to the backend and streams the reply. The
// spinner is stopped unconditionally after SendStream returns — not just
// from inside the chunk callback — because a turn that ends with zero
// chunks (an empty response body, a request that errors before emitting
// anything) would otherwise leave the spinner's goroutine running forever,
// racing the next prompt for the same stdout and garbling both.
func (s *session) sendMessage(line string) {
	s.aiTurnStarted = false
	s.line, s.textStreamed = lineNone, false

	// Only worth checking for a save confirmation if embedding is actually
	// running — otherwise every message would pay the polling delay below
	// for a save that was never going to happen.
	memoryLikely := false
	if status, err := s.client.EmbeddingStatus(s.ctx); err == nil && status.Running {
		memoryLikely = true
	}

	var lastSeqBefore uint64
	if memoryLikely {
		if events, err := s.client.Events(s.ctx); err == nil && len(events) > 0 {
			lastSeqBefore = events[len(events)-1].Seq
		}
	}

	// Esc or Ctrl+C during the stream cancels this turn's request instead of
	// killing the whole app.
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	s.interruptCancel = cancel
	s.startInterruptWatch()

	s.sp = newSpinner(s.out)
	onChunk := func(chunk api.StreamChunk) error {
		return s.handleChunk(chunk)
	}
	auto, web := s.autoPermission, s.webTools
	err := s.client.SendStreamWith(ctx, s.chatID, line, SendOptions{AutoPermission: &auto, WebTools: &web}, onChunk)
	s.stopSpinner()
	s.sp = nil

	// Stop watching for Esc/Ctrl+C as soon as the stream itself ends, not
	// deferred to when sendMessage returns. reportMemorySaved below can
	// block for up to ~2.4s after this point (whenever memory/embedding is
	// enabled) — watchInterrupt's goroutine (keys.go) reads every key from
	// the shared byte channel and silently discards anything that isn't
	// Esc/Ctrl+C, so leaving it attached during that window ate every
	// keystroke (or a whole pasted block) the user typed the moment the
	// reply looked finished, with nothing to show for it — the most likely
	// cause of the CLI "randomly" losing input right after a reply.
	s.stopInterruptWatch()
	s.interruptCancel = nil

	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			fmt.Fprintln(s.out, dim(t("cancelled_stream")))
			return
		}
		fmt.Fprintln(s.out, errorf(t("error_prefix"), friendlyError(err.Error())))
		return
	}
	// The reply is raw model text, typewriter-revealed exactly as received —
	// it does not reliably end with its own newline. Without this, whatever
	// gets printed next (the memory-saved confirmation, or just the blank
	// line the main loop prints before the following prompt) could glue
	// directly onto the tail of the reply instead of starting fresh.
	fmt.Fprintln(s.out)
	if memoryLikely {
		s.reportMemorySaved(lastSeqBefore)
	}
	// Memory can transition from "loading" to "active" mid-session with no
	// explicit command (auto-start finishing in the background) — keep the
	// g-theme status bar's memory dot honest after every turn, not just at
	// checkpoints that involve an explicit model/provider change.
	s.refreshLiveStatus()
}

// reportMemorySaved briefly polls /api/events for a memory:saved event that
// wasn't already there before this turn started. Memory is saved on a
// background worker well after the reply is sent, so this can only ever
// report a save that actually happened — not something inferred from just
// having sent a message. Silently gives up after ~2.4s so a slow/disabled
// save never blocks the prompt from coming back.
func (s *session) reportMemorySaved(afterSeq uint64) {
	const attempts = 6
	const interval = 400 * time.Millisecond
	for range attempts {
		time.Sleep(interval)
		events, err := s.client.Events(s.ctx)
		if err != nil || len(events) == 0 {
			continue
		}
		if memorySavedSince(events, afterSeq) {
			fmt.Fprintln(s.out, dim(t("memory_saved")))
			return
		}
		// A save was attempted and actually failed (backend already emits
		// memory:error for this — autoStartEmbeddingModel/startupEmbeddingModel/
		// saveMemorySync, internal/app/*.go) — surface it instead of silently
		// giving up after this loop, which used to look exactly like nothing
		// happened even though the backend knew perfectly well why.
		if msg, ok := eventDataSince(events, afterSeq, "memory:error"); ok {
			// No forced "⚠ " prefix: several memory:error messages
			// (llama.go's embedding-not-found one, in particular — visible
			// in the very screenshot that prompted this fix) already embed
			// their own "⚠️", and yellow() alone already reads as a warning
			// everywhere else in this file.
			fmt.Fprintln(s.out, yellow(msg))
			return
		}
	}
}

// eventDataSince returns the Data of the most recent event named `name`
// with Seq > afterSeq (afterSeq 0 means "search all of events" — real Seq
// values start at 1, so nothing can be lost that way).
func eventDataSince(events []Event, afterSeq uint64, name string) (string, bool) {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Name == name && events[i].Seq > afterSeq {
			return events[i].Data, true
		}
	}
	return "", false
}

// memorySavedSince reports whether a memory:saved event with Seq > afterSeq
// occurs in events. Keying off Seq rather than the event's Name+Data (or
// identity with a snapshotted "before" event) is deliberate: every
// memory:saved event carries the exact same empty Data, so on two
// back-to-back turns that each produce a save — the ordinary case for a
// real conversation — a value-equality check for "the snapshotted before
// event, recurring" cannot tell the *previous* turn's save apart from the
// *new* one, since they're structurally identical. That collapsed the new
// save into "not new," which is exactly what a live multi-turn CLI probe
// (Fatih persona, 2026-07-15) hit: every turn after the first showed
// [memory:none-detected] despite the backend log showing a real, fast
// (<300ms) SaveInteraction completing each time. Seq is assigned once, at
// push time (internal/app/app.go's eventRing), and never repeats.
//
// MemorySavedSince/EventDataSince below are the exported forms, for
// callers outside this package (main.go's `-p` print mode) that need the
// same "did a save happen since this snapshot" check the interactive REPL
// uses.
func memorySavedSince(events []Event, afterSeq uint64) bool {
	return slices.ContainsFunc(events, func(e Event) bool { return e.Name == "memory:saved" && e.Seq > afterSeq })
}

func MemorySavedSince(events []Event, afterSeq uint64) bool {
	return memorySavedSince(events, afterSeq)
}

func EventDataSince(events []Event, afterSeq uint64, name string) (string, bool) {
	return eventDataSince(events, afterSeq, name)
}

// printWelcome dispatches to the active theme's welcome rendering (see
// theme.go) and then refreshes the status bar's cached live-data segment —
// every path that lands here (startup, /clear, /session, /theme) should
// leave the status bar showing this chat's actual current model/memory
// state, not whatever was true the last time it was refreshed.
func (s *session) printWelcome() {
	if s.theme == themeDefault {
		s.printWelcomeDefault()
	} else {
		s.printWelcomeClaudeCode()
	}
	s.refreshLiveStatus()
}

// printWelcomeClaudeCode is the original boxed two-column welcome panel.
func (s *session) printWelcomeClaudeCode() {
	active := s.memoryActive()
	// Best-effort: an older/incompatible backend or a transient error just
	// means the title line omits the version suffix, nothing else degrades.
	version, _ := s.client.Version(s.ctx)

	// Short deadline, deliberately shorter than the client's own default
	// 10s: CheckVersionUpdate's backend handler makes an external network
	// call, and this is a startup nicety, not something worth stalling the
	// welcome panel over on a slow or absent connection — it just silently
	// falls back to a filler tip instead of an update notice.
	updateNotice := ""
	checkCtx, cancel := context.WithTimeout(s.ctx, 2500*time.Millisecond)
	if latest, err := s.client.CheckVersionUpdate(checkCtx); err == nil && latest != "" {
		updateNotice = fmt.Sprintf(t("update_available"), strings.TrimLeft(latest, "Vv"))
	}
	cancel()

	termWidth := 0
	if s.ed != nil && s.ed.width != nil {
		termWidth = s.ed.width()
	}
	fmt.Fprintln(s.out, welcomePanel(version, s.projectPath, s.modelSummary(), updateNotice, termWidth))

	// The panel itself shows no memory/embedding status row — the backend's
	// status is not trustworthy enough to print as fact (see leftColumn's
	// note: a bare port ping can report "running" for a session whose memory
	// isn't working). What replaces it is this one actionable line, shown
	// only while embedding looks down, telling the user the exact command
	// that fixes it. Running /embedding successfully makes it go away on the
	// next panel draw (/clear, /session, or the next launch).
	if s.keywordOnly(active) {
		fmt.Fprintln(s.out, yellow("⚠ "+t("memory_off_hint")))
		// Embedding auto-start (autoStartEmbeddingModel/startupEmbeddingModel,
		// internal/app/llama.go+embedding.go) can fail for reasons the hint
		// above doesn't cover — no model file found, a failed download, or a
		// port already occupied by something else. The backend already emits
		// a memory:error event carrying the real reason; print it underneath
		// as the detail line, dim so the actionable hint stays the headline.
		if events, err := s.client.Events(s.ctx); err == nil {
			if msg, ok := eventDataSince(events, 0, "memory:error"); ok {
				fmt.Fprintln(s.out, dim("  "+msg))
			}
		}
	}
}

// printWelcomeDefault is the default theme's welcome: one line (mascot name,
// model, project, memory dot) instead of a bordered box, matching the same
// live-data-over-chrome spirit as the status bar. The tips a claude-code
// theme launch would have shown in its right column aren't lost — they're
// still reachable via /help — just not printed unconditionally on every
// launch.
func (s *session) printWelcomeDefault() {
	active := s.memoryActive()
	keywordOnly := s.keywordOnly(active)

	project := filepath.Base(s.projectPath)
	if s.projectPath == "" {
		project = ""
	}

	line := bold(bronze("memo")) + "  " + dim(s.modelSummary())
	if project != "" {
		line += dim(" · " + project)
	}
	line += dim(" · "+t("live_status_memory_label")+" ") + memoryDot(active, keywordOnly)
	fmt.Fprintln(s.out, line)

	if keywordOnly {
		fmt.Fprintln(s.out, yellow("⚠ "+t("memory_off_hint")))
		if events, err := s.client.Events(s.ctx); err == nil {
			if msg, ok := eventDataSince(events, 0, "memory:error"); ok {
				fmt.Fprintln(s.out, dim("  "+msg))
			}
		}
	}
}

// refreshLiveStatus recomputes themeDefault's cached status-bar prefix
// ("<model> · hafıza ●/○") and pushes it into the editor. A no-op under
// the claude-code theme or a piped/non-terminal session (s.ed nil) — callers don't
// need to guard either case themselves. Deliberately called only at natural
// checkpoints (welcome, a model/provider change, a finished reply), not
// per keystroke — see editor.statusBarLine's doc comment for why refreshing
// this on every render would mean a backend round trip per character typed.
func (s *session) refreshLiveStatus() {
	if s.ed == nil || s.theme != themeDefault {
		return
	}
	active := s.memoryActive()
	s.ed.liveStatusPrefix = dim(s.modelSummary()) + dim("  ·  "+t("live_status_memory_label")+" ") + memoryDot(active, s.keywordOnly(active))
}

// memoryDot is the dot beside "memory": green, yellow while memory searches by
// keyword only, empty when it is switched off.
func memoryDot(active, keywordOnly bool) string {
	switch {
	case active:
		return green("●")
	case keywordOnly:
		return yellow("●")
	}
	return dim("○")
}

// modelSummary describes which model/provider is actually going to answer —
// an external provider if one is active, otherwise the local chat model if
// one is running, otherwise a clear "nothing loaded yet" hint.
func (s *session) modelSummary() string {
	if name, err := s.client.ActiveProviderName(s.ctx); err == nil && name != "" {
		if providers, err := s.client.ListProviders(s.ctx); err == nil {
			for _, p := range providers {
				if p.Name == name {
					if p.Model != "" {
						return fmt.Sprintf("%s (%s)", name, p.Model)
					}
					return name
				}
			}
		}
		return name
	}
	if status, err := s.client.ModelStatus(s.ctx); err == nil {
		switch {
		case status.Running && status.ModelName != "":
			return status.ModelName
		case status.Running:
			return t("local_model")
		case status.Starting != "":
			return fmt.Sprintf(t("model_loading"), status.Starting)
		case status.NextModel != "":
			return fmt.Sprintf(t("model_starts_with_message"), status.NextModel)
		}
	}
	return t("model_not_loaded_hint")
}

// memoryActive reports whether the embedding model (and therefore RAG
// memory) looks like it's running. When this process just started the
// backend itself (ownBackend), an embedding model can still be mid-load in
// the background — briefly retry before declaring memory off, so the
// welcome panel doesn't flash a "run /embedding" warning at someone whose
// embedding finishes loading half a second later. Attaching to an
// already-running backend has no such race — its embedding status is
// already settled, so a single check is both correct and instant.
//
// This only ever gates a hint, never a status claim: the underlying backend
// check can report "running" off a bare port ping, so it is not reliable
// enough to print as fact (see leftColumn, color.go).
func (s *session) memoryActive() bool {
	attempts := 1
	if s.ownBackend {
		attempts = 6
	}
	const interval = 400 * time.Millisecond
	for i := range attempts {
		if status, err := s.client.EmbeddingStatus(s.ctx); err == nil && status.Running {
			return true
		}
		if i < attempts-1 {
			time.Sleep(interval)
		}
	}
	return false
}

// keywordOnly reports whether memory is on without its model (active is what
// memoryActive said): Memo remembers then, but searches by keyword only. With
// memory switched off in Settings there is nothing to say.
func (s *session) keywordOnly(active bool) bool {
	if active {
		return false
	}
	on, err := s.client.MemoryEnabled(s.ctx)
	return on || err != nil
}

func (s *session) handleChunk(chunk api.StreamChunk) error {
	if chunk.Error != "" {
		s.stopSpinner()
		s.endLine()
		fmt.Fprintln(s.out, errorf("%s", friendlyError(chunk.Error)))
		return nil
	}

	// The model's thinking, as it arrives: dim, on its own line, so it reads as
	// working-out rather than as the answer.
	if chunk.Thinking != "" {
		s.beginLine(lineThinking)
		fmt.Fprint(s.out, dim(chunk.Thinking))
		if chunk.Content == "" && chunk.FinishReason == "" {
			return nil
		}
	}

	switch chunk.FinishReason {
	case "status":
		s.stopSpinner()
		s.endLine()
		if name, ok := strings.CutPrefix(chunk.Content, "model_starting:"); ok {
			// The message waits for the local model (internal/app/local_model.go).
			fmt.Fprintln(s.out, dim(fmt.Sprintf(t("model_loading"), name)))
			return nil
		}
		fmt.Fprintln(s.out, dim(fmt.Sprintf("[%s]", chunk.Content)))
	case "agent_event":
		var ev AgentEvent
		if err := json.Unmarshal([]byte(chunk.Content), &ev); err != nil {
			return nil // malformed event payload — skip, matches SSE tolerance
		}
		return s.handleAgentEvent(ev)
	case "generated_image":
		// Image-generation turn (see internal/app/imagegen.go) — Content is
		// the saved file's absolute path. A terminal can't show the image,
		// so print where it landed.
		s.stopSpinner()
		s.endLine()
		s.aiTurnStarted = true
		line := PrivatePictureNote(chunk.Content)
		if line == "" {
			line = fmt.Sprintf(t("image_saved"), chunk.Content)
		}
		fmt.Fprintln(s.out, dim(line))
	case "usage", "activity", "memory_used", "browser_frame", "model_route":
		// Structured/metadata payloads not needed by the terminal REPL —
		// ignored. memory_used and browser_frame belong here too: falling
		// through to default below typewriter-printed their raw Content
		// (a bare memory count like "9", a JSON browser frame) straight
		// into the reply text, the same leak drainToReply's doc comment
		// (internal/app/chat.go) describes for the WhatsApp path.
	default:
		// "" (plain streamed token) or "stop" (may carry trailing text).
		if chunk.Content == "" {
			return nil
		}
		if s.textStreamed {
			// The agent loop streams its text live (narration events), and the
			// final answer is the last of those: it is already on screen, and
			// printing it again here would show it twice.
			s.textStreamed = false
			s.aiTurnStarted = true
			return nil
		}
		// A reply that was not streamed live (a plain chat turn, an older
		// backend, a provider that cannot stream tools) arrives whole, so
		// reveal it with a typewriter effect instead of dumping it at once.
		s.endLine()
		if !s.aiTurnStarted {
			s.stopSpinner()
			s.aiTurnStarted = true
			fmt.Fprint(s.out, bold(brightMagenta("● ")))
		}
		typewriter(s.out, chunk.Content)
	}
	return nil
}

// liveLine is what the REPL is writing live on the current terminal line.
type liveLine int

const (
	lineNone liveLine = iota
	lineThinking
	lineText
)

// beginLine starts (or continues) a live line of the given kind: a different
// kind that is still open is finished first, the status spinner gives the line
// up, and the kind's marker is printed once.
func (s *session) beginLine(kind liveLine) {
	if s.line == kind {
		return
	}
	s.endLine()
	s.stopSpinner()
	switch kind {
	case lineThinking:
		fmt.Fprint(s.out, dim("✻ "))
	case lineText:
		fmt.Fprint(s.out, bold(brightMagenta("● ")))
	}
	s.line = kind
}

// endLine finishes a live line with a newline.
func (s *session) endLine() {
	if s.line != lineNone {
		fmt.Fprintln(s.out)
		s.line = lineNone
	}
}

// ensureSpinner brings the status spinner back if a live line stopped it, so a
// tool that starts next still shows what it is doing. Outside a turn (s.sp nil)
// it does nothing.
func (s *session) ensureSpinner() {
	if s.sp != nil && s.sp.isStopped() {
		s.sp = newSpinner(s.out)
	}
}

// printToolLine leaves one permanent line per finished tool call — what ran and
// how it went — so a coding session reads as a record of what the agent did.
// Running state stays on the transient spinner line.
func (s *session) printToolLine(ev AgentEvent) {
	s.stopSpinner()
	s.endLine()
	what := toolArgSummary(ev.Tool, ev.Args)
	if what != "" {
		what = " " + what
	}
	took := ""
	if ev.DurationMs > 0 {
		took = dim(fmt.Sprintf("  %dms", ev.DurationMs))
	}
	switch ev.Type {
	case "tool_error":
		msg := ev.Error
		if r := []rune(msg); len(r) > 120 {
			msg = string(r[:120]) + "…"
		}
		fmt.Fprintln(s.out, red("  ✗ "+ev.Tool+what)+dim("  "+visibleText(msg)))
	case "permission_denied":
		fmt.Fprintln(s.out, yellow("  ⊘ "+ev.Tool+what))
	default:
		fmt.Fprintln(s.out, green("  ✓ ")+dim(ev.Tool+what)+took)
	}
	s.ensureSpinner()
}

// toolArgSummary is the one-line "what exactly" of a tool call: the command,
// the path, the pattern, the query.
func toolArgSummary(tool string, raw json.RawMessage) string {
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		// Some providers send the arguments as a string holding the object.
		var asString string
		if json.Unmarshal(raw, &asString) != nil || json.Unmarshal([]byte(asString), &args) != nil {
			return ""
		}
	}
	keys := []string{"path", "command", "pattern", "query", "url"}
	switch tool {
	case "run_command", "run_command_readonly":
		keys = []string{"command"}
	case "search_files", "search_content":
		keys = []string{"pattern"}
	case "web_search":
		keys = []string{"query"}
	case "fetch_page", "browser_navigate":
		keys = []string{"url"}
	}
	for _, k := range keys {
		if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
			one := visibleText(strings.Join(strings.Fields(v), " "))
			if r := []rune(one); len(r) > 120 {
				one = string(r[:120]) + "…"
			}
			return one
		}
	}
	return ""
}

// stopSpinner halts the current turn's status-line spinner, if one is
// active — used right before printing something that needs the line to
// itself (an error, a status chunk, the reply's first token, a permission
// question). A no-op outside a turn (s.sp nil) or once already stopped
// (spinner.Stop is idempotent).
func (s *session) stopSpinner() {
	if s.sp != nil {
		s.sp.Stop()
	}
}

// resumeSpinner restarts the status-line spinner after stopSpinner — used
// by askPermission once its question is answered, so any further tool
// calls later in the same turn still get a live status line instead of the
// terminal looking frozen. Only does anything if a turn is actually in
// progress (s.sp was set by sendMessage, not nil'd out yet).
func (s *session) resumeSpinner() {
	if s.sp != nil {
		s.sp = newSpinner(s.out)
	}
}

// PrivatePictureNote is the sentence for a picture that was drawn in Incognito,
// which is kept in memory only and arrives as a name no file has. It is "" for
// every other picture: there content is the path of the file.
func PrivatePictureNote(content string) string {
	if !strings.HasPrefix(content, "incognito-") {
		return ""
	}
	return t("image_private")
}

// handleAgentEvent reflects one agent tool-call event as the current turn's
// status-line text rather than a permanent printed line — see spinner.go's
// SetLabel doc comment for why. permission_request is the one event type
// that still needs its own dedicated line (askPermission), since it's an
// actual question needing an answer, not just a status update.
func (s *session) handleAgentEvent(ev AgentEvent) error {
	if s.sp == nil {
		return nil // no turn in flight to attach a status update to
	}
	switch ev.Type {
	case "narration_delta":
		// A piece of the model's current step, live. Whether it is narration or
		// the final answer is only known when the step ends.
		s.beginLine(lineText)
		fmt.Fprint(s.out, ev.Content)
		s.textStreamed = true
	case "narration":
		// The step ended with tool calls: its text was narration. Already on
		// screen if it streamed; otherwise (an older backend, a provider that
		// does not stream) print it whole now.
		if s.textStreamed {
			s.endLine()
		} else if strings.TrimSpace(ev.Content) != "" {
			s.stopSpinner()
			s.endLine()
			fmt.Fprintln(s.out, bold(brightMagenta("● "))+ev.Content)
		}
		s.textStreamed = false
		s.ensureSpinner()
	case "tool_executing":
		s.endLine()
		s.ensureSpinner()
		s.sp.SetLabel(dim(fmt.Sprintf(t("tool_running"), ev.Tool)))
	case "tool_result", "tool_error", "permission_denied":
		s.printToolLine(ev)
	case "permission_request":
		s.endLine()
		s.ensureSpinner()
		return s.askPermission(ev)
	}
	return nil
}

// toggleAutoPermission flips THIS session's auto-permission (Shift+Tab) and
// returns the resulting state for the editor's status bar. It is sent with every
// request, so on the next turn permission_request events stop arriving — every
// tool call is approved before the backend ever emits one. Nothing is written to
// the backend: its own flag (the desktop app's Shift+Tab) is a different
// setting that this session neither reads nor changes.
func (s *session) toggleAutoPermission(current bool) bool {
	s.autoPermission = !current
	return s.autoPermission
}

// askPermission prompts for a single tool call. Mirrors the Flutter GUI's
// PermissionDialog (frontend/lib/widgets/agent/permission_dialog.dart) on
// two points it previously didn't: showing the tool's DangerLevel with
// proportional visual weight instead of identical wording for every tool
// regardless of risk, and offering "allow for this session" (backend
// already understands AllowSession, internal/agent/permissions.go) for
// non-dangerous tools, instead of re-prompting for the identical call every
// single time it recurs in one session.
func (s *session) askPermission(ev AgentEvent) error {
	// The interrupt watcher and the permission prompt would otherwise race
	// for the same key stream — pause it for the duration of the question.
	s.stopInterruptWatch()
	defer s.startInterruptWatch()

	// The status-line spinner would otherwise keep overwriting the same
	// line the question and its y/n prompt need — give it the line back
	// once answered, so any further tool calls later in this turn still
	// get a live status instead of the terminal looking frozen.
	s.stopSpinner()
	defer s.resumeSpinner()

	warnPrefix := "⚠"
	if ev.DangerLevel == "dangerous" {
		warnPrefix = t("danger_prefix")
	}
	fmt.Fprintln(s.out, "\n"+yellow(fmt.Sprintf(t("permission_ask"), warnPrefix, visibleText(ev.Tool), describeToolCall(ev))))

	allowSession := ev.DangerLevel != "dangerous"
	prompt := t("permission_prompt_simple")
	if allowSession {
		prompt = t("permission_prompt_session")
	}

	switch ev.Remember {
	case "command":
		fmt.Fprintln(s.out, dim(t("permission_always_command")))
	case "tool":
		fmt.Fprintln(s.out, dim(t("permission_always_tool")))
	}
	// Best effort: an older backend has no such route and keeps its short wait.
	_ = s.client.PermissionSeen(s.ctx, ev.RequestID)

	policy := "deny_once"
	if answer, ok := s.promptLine(bold(prompt)); ok {
		answer = strings.ToLower(strings.TrimSpace(answer))
		switch {
		case ev.Remember != "" && answer == "k":
			policy = "allow_forever"
		case allowSession && (answer == "a" || answer == "always" || answer == "oturum"):
			policy = "allow_session"
		case answer == "y" || answer == "yes" || answer == "e" || answer == "evet":
			policy = "allow_once"
		}
	}
	if err := s.client.SendPermission(s.ctx, ev.RequestID, policy); err != nil {
		if !strings.Contains(err.Error(), "409 Conflict") {
			return err
		}
		// Too late: the agent went on without the answer, and so does the turn.
		fmt.Fprintln(s.out, yellow(t("permission_closed")))
	}
	return nil
}

// friendlyError rewrites the raw dial/transport errors a missing model
// produces into a plain-language hint, instead of dumping a Go error string
// straight into the chat.
func friendlyError(raw string) string {
	if strings.Contains(raw, "connection refused") {
		return t("friendly_no_model_error")
	}
	return raw
}
