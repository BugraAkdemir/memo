package replcli

import (
	"context"
	"errors"
	"fmt"
	"memo/internal/bysystem"
	"memo/internal/mail"
	"memo/internal/memory/memcmd"
	"memo/internal/twin"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// handleCommand dispatches a "/"-prefixed line typed at the prompt. /exit is
// handled by the caller before this is reached. Returns true if the REPL
// should exit (only possible via the "/" arrow-key menu's Exit entry).
func (s *session) handleCommand(line string) bool {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false
	}
	cmd, args := fields[0], fields[1:]

	switch cmd {
	case "/":
		return s.showCommandMenu()
	case "/help":
		fmt.Fprint(s.out, t("help_text"))
	case "/models":
		s.cmdModels()
	case "/model":
		s.cmdModel(args)
	case "/embedding":
		s.cmdEmbedding(args)
	case "/model-download":
		s.cmdModelDownload(args)
	case "/connect":
		s.cmdConnect(args)
	case "/disconnect":
		s.cmdDisconnect()
	case "/web":
		s.cmdWeb(args)
	case "/skill":
		s.cmdSkill(args)
	case "/gui":
		s.cmdGui()
	case "/clear":
		s.cmdClear()
	case "/session":
		s.cmdSession(args)
	case "/remote":
		s.cmdRemote()
	case "/tasklist":
		if args, ok := s.taskListArgs(strings.TrimPrefix(strings.TrimSpace(line), cmd)); ok {
			s.cmdTaskList(args)
		}
	case "/mail":
		s.cmdMail(args)
	case "/twin":
		s.cmdTwin(args)
	case "/update":
		s.cmdUpdate()
	case "/lang":
		s.cmdLang(args)
	case "/theme":
		s.cmdTheme(args)
	default:
		// /remember, /forget, /unforget and their Turkish names are answered
		// by the backend, in this chat's memory.
		if _, ok := memcmd.Parse(line); ok {
			s.sendMessage(line)
			return false
		}
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("unknown_command"), cmd)))
	}
	return false
}

// showCommandMenu renders the arrow-key command picker for a bare "/". Falls
// back to the plain help text if stdin isn't a real terminal (selectFromMenu
// returns -1 in that case) or the user cancels. Returns true if the user
// picked Exit. The entries come from the same slashCommands list the live
// dropdown uses, so the two menus can never drift apart.
func (s *session) showCommandMenu() bool {
	cmds := slashCommands()
	items := make([]menuItem, 0, len(cmds)+8)
	for _, c := range cmds {
		items = append(items, menuItem{Label: c.label, Hint: c.hint})
	}
	// The installed skills follow the commands. Best-effort: with the skill list
	// unavailable the menu is just the commands.
	skills := s.skillRows()
	for _, k := range skills {
		items = append(items, menuItem{Label: "skill: " + k.Name, Hint: k.hint()})
	}
	idx := selectFromMenu(s.out, s.keys, t("menu_title_commands"), items)
	if idx < 0 {
		fmt.Fprint(s.out, t("help_text"))
		return false
	}
	if idx >= len(cmds) {
		s.toggleSkill(skills[idx-len(cmds)].Name)
		return false
	}

	switch items[idx].Label {
	case "/help":
		fmt.Fprint(s.out, t("help_text"))
	case "/models":
		s.cmdModels()
	case "/model":
		s.cmdModel(nil)
	case "/embedding":
		s.pickAndStartModel(true)
	case "/model-download":
		s.cmdModelDownload(nil)
	case "/connect":
		s.cmdConnect(nil)
	case "/disconnect":
		s.cmdDisconnect()
	case "/web":
		s.cmdWeb(nil)
	case "/skill":
		s.cmdSkill(nil)
	case "/gui":
		s.cmdGui()
	case "/clear":
		s.cmdClear()
	case "/session":
		s.pickSession()
	case "/remote":
		s.cmdRemote()
	case "/tasklist":
		s.cmdTaskListInteractive()
	case "/mail":
		s.cmdMail(nil)
	case "/twin":
		s.cmdTwin(nil)
	case "/update":
		s.cmdUpdate()
	case "/lang":
		s.cmdLang(nil)
	case "/theme":
		s.pickTheme()
	case "/remember", "/forget":
		s.sendMessage(items[idx].Label) // without words it explains itself
	case "/exit":
		return true
	}
	return false
}

// cmdRemote opens (or reports) an ngrok tunnel to this backend so it can be
// reached from outside the local machine — the terminal equivalent of the
// desktop app's Settings > Remote Access > ngrok toggle. Prompts for an
// ngrok authtoken the first time one hasn't been configured yet.
func (s *session) cmdRemote() {
	status, err := s.client.RemoteAccessStatus(s.ctx)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("remote_status_failed"), err))
		return
	}

	if status.NgrokMode && status.Running && status.NgrokURL != "" {
		fmt.Fprintln(s.out, green(fmt.Sprintf(t("ngrok_already_running"), status.NgrokURL)))
		s.warnRemoteExposure()
		return
	}

	token := status.NgrokToken
	if token == "" {
		fmt.Fprintln(s.out, dim(t("ngrok_token_needed")))
		input, ok := s.promptLine(t("ngrok_token_prompt"))
		if !ok || strings.TrimSpace(input) == "" {
			fmt.Fprintln(s.out, dim(t("cancelled_dot")))
			return
		}
		token = strings.TrimSpace(input)
	}

	port := s.backendPort()
	if port <= 0 {
		// Plain red(), not errorf(): errorf's Sprintf wrapping over a
		// non-constant, zero-arg format string is exactly the pattern go
		// vet's printf check flags ("non-constant format string") — there's
		// nothing to substitute here, so there's no reason to route through
		// Sprintf at all.
		fmt.Fprintln(s.out, red(t("backend_port_unknown")))
		return
	}

	fmt.Fprintln(s.out, dim(t("ngrok_starting")))
	if err := s.client.StartNgrok(s.ctx, port, token); err != nil {
		fmt.Fprintln(s.out, errorf(t("start_failed"), err))
		return
	}

	const attempts = 10
	const interval = 500 * time.Millisecond
	for range attempts {
		time.Sleep(interval)
		st, err := s.client.RemoteAccessStatus(s.ctx)
		if err != nil {
			continue
		}
		if st.NgrokURL != "" {
			fmt.Fprintln(s.out, green(fmt.Sprintf(t("remote_access_open"), st.NgrokURL)))
			s.warnRemoteExposure()
			return
		}
		if st.NgrokError != "" {
			fmt.Fprintln(s.out, errorf(t("ngrok_error"), st.NgrokError))
			return
		}
	}
	fmt.Fprintln(s.out, yellow(t("ngrok_started_link_pending")))
}

// warnRemoteExposure spells out what an active ngrok tunnel actually exposes —
// the full Memo API, unauthenticated — since this is easy to gloss over next
// to a shiny public URL.
func (s *session) warnRemoteExposure() {
	fmt.Fprintln(s.out, yellow(t("remote_exposure_warning")))
}

// backendPort extracts the port this CLI is talking to from the client's own
// base URL, so /remote can ask the backend to tunnel the exact server this
// session is already connected to.
func (s *session) backendPort() int {
	u, err := url.Parse(s.client.baseURL)
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return 0
	}
	return port
}

// cmdClear starts a brand-new, empty agent chat in place of the current one
// and clears the screen — the terminal equivalent of Claude Code's /clear.
// The old chat is left on disk (recoverable via /session), it just stops
// being the active one.
func (s *session) cmdClear() {
	if err := s.startFreshChat(); err != nil {
		fmt.Fprintln(s.out, errorf("%v", err))
		return
	}
	clearScreen(s.out)
	s.printWelcome()
	fmt.Fprintln(s.out)
	fmt.Fprintln(s.out, green(t("chat_cleared")))
}

// cmdTheme switches between "default" (live status bar, no boxed welcome
// panel) and "claude-code" (the original boxed panel + static hint bar,
// modeled on Claude Code's own CLI) composer styles. A typed argument
// applies directly; bare /theme on a real terminal opens the same kind of
// arrow-key picker /session and /model use (pickTheme) instead of making
// the user type the theme's name — piped/non-terminal input falls back to
// reporting the current one, since there's no keyboard to drive a picker
// with.
func (s *session) cmdTheme(args []string) {
	if len(args) == 0 {
		if s.keys != nil {
			s.pickTheme()
			return
		}
		fmt.Fprintln(s.out, fmt.Sprintf(t("theme_current"), s.theme))
		return
	}
	th, ok := parseTheme(args[0])
	if !ok {
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("theme_unknown"), args[0])))
		return
	}
	s.applyTheme(th)
}

// pickTheme lets the user choose a theme with the arrow keys instead of
// typing its name. Falls back to reporting the current theme when keys is
// nil (selectFromMenu would just return -1 silently in that case, which
// would otherwise look identical to a real cancellation).
func (s *session) pickTheme() {
	if s.keys == nil {
		fmt.Fprintln(s.out, fmt.Sprintf(t("theme_current"), s.theme))
		return
	}
	choices := themeChoices()
	items := make([]menuItem, len(choices))
	for i, th := range choices {
		items[i] = menuItem{Label: string(th)}
		if th == s.theme {
			items[i].Hint = t("theme_current_hint")
		}
	}
	idx := selectFromMenu(s.out, s.keys, t("menu_title_theme"), items)
	if idx < 0 {
		return
	}
	s.applyTheme(choices[idx])
}

// applyTheme is the shared tail of both the typed ("/theme <name>") and
// picked (pickTheme) paths: updates in-memory state, persists the choice
// (theme.go, best-effort — a read-only data dir just means it doesn't
// survive a restart, still applied for the rest of this session), and
// re-renders the welcome banner immediately so the switch is visible
// without waiting for /clear.
func (s *session) applyTheme(th replTheme) {
	s.theme = th
	if s.ed != nil {
		s.ed.theme = th
	}
	_ = saveTheme(th)
	fmt.Fprintln(s.out, green(fmt.Sprintf(t("theme_switched"), th)))
	s.printWelcome()
}

// cmdLang shows or changes the language Memo speaks. Unlike /theme this is
// Memo's own setting, not the terminal's: it is saved in the backend, because
// on a server without the desktop app there is no other place to choose it.
func (s *session) cmdLang(args []string) {
	choice := ""
	switch {
	case len(args) > 0:
		choice = parseLanguage(args[0])
		if choice == "" {
			fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("lang_unknown"), args[0])))
			return
		}
	case s.keys != nil:
		codes := []string{"en", "tr"}
		idx := selectFromMenu(s.out, s.keys, t("menu_title_lang"), []menuItem{{Label: "English"}, {Label: "Türkçe"}})
		if idx < 0 {
			return
		}
		choice = codes[idx]
	default:
		fmt.Fprintln(s.out, t("lang_current"))
		return
	}

	err := s.client.SetUILanguage(s.ctx, choice)
	SetLanguage(choice)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("lang_save_failed"), err))
	} else {
		fmt.Fprintln(s.out, green(t("lang_switched")))
	}
	s.refreshLiveStatus()
}

// cmdSession dispatches /session's subcommands: bare (interactive picker on
// a terminal, plain listing otherwise), "new", "list", or a name/number
// identifying a chat to switch to directly.
func (s *session) cmdSession(args []string) {
	if len(args) == 0 {
		if s.keys != nil {
			s.pickSession()
			return
		}
		s.printSessionList()
		return
	}
	switch args[0] {
	case "new":
		s.cmdClear()
	case "list":
		s.printSessionList()
	default:
		s.switchSessionByQuery(strings.Join(args, " "))
	}
}

// sessionHint formats a chat's list/menu hint: timestamp, message count, and
// — for agent chats tagged with a project path (i.e. CLI-created) — the
// project's base name, so chats started from the GUI (no project path) are
// visually distinguishable from ones started via the CLI in another
// directory.
func sessionHint(c SessionInfo) string {
	if c.ProjectPath != "" {
		return fmt.Sprintf(t("session_hint_with_project"), c.UpdatedAt, c.MsgCount, filepath.Base(c.ProjectPath))
	}
	return fmt.Sprintf(t("session_hint_plain"), c.UpdatedAt, c.MsgCount)
}

// printSessionList prints every chat — from the CLI and the GUI alike — as
// a plain, numbered list, used for piped input and the explicit
// "/session list".
func (s *session) printSessionList() {
	chats, err := s.allChats()
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("chats_list_failed"), err))
		return
	}
	if len(chats) == 0 {
		fmt.Fprintln(s.out, dim(t("no_saved_chats")))
		return
	}
	for i, c := range chats {
		marker := "  "
		if c.ID == s.chatID {
			marker = green("▶ ")
		}
		fmt.Fprintf(s.out, "%s%d. %s %s\n", marker, i+1, c.Title, dim("("+sessionHint(c)+")"))
	}
}

// pickSession opens an arrow-key menu over every chat — CLI and GUI alike —
// plus a leading "+ Yeni sohbet" entry, and switches to (or creates)
// whichever is chosen. Falls back to the plain list when stdin isn't a real
// terminal.
func (s *session) pickSession() {
	chats, err := s.allChats()
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("chats_list_failed"), err))
		return
	}
	if s.keys == nil {
		s.printSessionList()
		return
	}

	items := make([]menuItem, 0, len(chats)+1)
	items = append(items, menuItem{Label: t("new_chat_entry")})
	for _, c := range chats {
		items = append(items, menuItem{Label: c.Title, Hint: sessionHint(c)})
	}
	idx := selectFromMenu(s.out, s.keys, t("menu_title_pick_chat"), items)
	if idx < 0 {
		fmt.Fprintln(s.out, dim(t("cancelled_dot")))
		return
	}
	if idx == 0 {
		s.cmdClear()
		return
	}
	s.switchToChat(chats[idx-1])
}

// switchSessionByQuery resolves query against every known chat — either as
// a 1-based index into the /session-list ordering, or a case-insensitive
// substring of a chat's title — and switches to the match.
func (s *session) switchSessionByQuery(query string) {
	chats, err := s.allChats()
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("chats_list_failed"), err))
		return
	}
	if n, convErr := strconv.Atoi(query); convErr == nil {
		if n < 1 || n > len(chats) {
			fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("invalid_chat_number"), n)))
			return
		}
		s.switchToChat(chats[n-1])
		return
	}
	lower := strings.ToLower(query)
	for _, c := range chats {
		if strings.Contains(strings.ToLower(c.Title), lower) {
			s.switchToChat(c)
			return
		}
	}
	fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("chat_query_not_found"), query)))
}

// switchToChat activates c and replays its saved history into the terminal.
func (s *session) switchToChat(c SessionInfo) {
	if err := s.activateChat(c.ID); err != nil {
		fmt.Fprintln(s.out, errorf("%v", err))
		return
	}
	clearScreen(s.out)
	s.printWelcome()
	s.replayHistory()
}

func (s *session) cmdModels() {
	fmt.Fprintln(s.out, bold(t("local_models_title")))
	models, err := s.client.ListLocalModels(s.ctx)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("models_list_failed"), err))
	} else if len(models) == 0 {
		fmt.Fprintln(s.out, dim(t("no_local_models")))
	} else {
		chatStatus, _ := s.client.ModelStatus(s.ctx)
		embedStatus, _ := s.client.EmbeddingStatus(s.ctx)

		for _, m := range models {
			tag := t("kind_chat")
			running := chatStatus.Running && chatStatus.ModelPath == m.Path
			if m.IsEmbedding {
				tag = t("kind_embedding")
				running = embedStatus.Running && embedStatus.ModelPath == m.Path
			}
			marker := "  "
			if running {
				marker = green("▶ ")
			}
			fmt.Fprintf(s.out, "%s%s %s\n", marker, m.Filename, dim("["+tag+"]"))
		}
	}

	fmt.Fprintln(s.out)
	fmt.Fprintln(s.out, bold(t("api_providers_title")))
	providers, err := s.client.ListProviders(s.ctx)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("providers_list_failed"), err))
		return
	}
	if len(providers) == 0 {
		fmt.Fprintln(s.out, dim(t("no_providers_configured")))
		return
	}
	activeName, _ := s.client.ActiveProviderName(s.ctx)
	for _, p := range providers {
		marker := "  "
		if p.Name == activeName && activeName != "" {
			marker = green("▶ ")
		}
		state := dim(t("provider_inactive"))
		if p.Enabled {
			state = dim(t("provider_active"))
		}
		fmt.Fprintf(s.out, "%s%s %s %s\n", marker, p.Name, dim("("+p.Model+")"), state)
	}
}

// pickExternalModel handles /model while an external provider is active and
// offers a model list — the Subscriptions provider fronts every signed-in
// vendor account, so "/model" must list THOSE models, not local GGUF files.
// It reports whether it dealt with the command; false means "not applicable,
// carry on with the local-model behavior" (no external provider, no list, no
// terminal for a menu, or a typed name that matches none of its models).
func (s *session) pickExternalModel(args []string) bool {
	active, err := s.client.ActiveProviderName(s.ctx)
	if err != nil || active == "" {
		return false
	}
	list, err := s.client.ListProviderModels(s.ctx, active)
	if err != nil || len(list.Models) == 0 {
		return false
	}

	if len(args) == 0 {
		if s.keys == nil {
			return false
		}
		items := make([]menuItem, len(list.Models))
		for i, m := range list.Models {
			hint := m.OwnedBy
			if m.ID == list.Current {
				if hint != "" {
					hint += " · "
				}
				hint += t("current_marker")
			}
			items[i] = menuItem{Label: m.ID, Hint: hint}
		}
		idx := selectFromMenu(s.out, s.keys, fmt.Sprintf(t("menu_title_pick_provider_model"), active), items)
		if idx < 0 {
			fmt.Fprintln(s.out, dim(t("cancelled_dot")))
			return true
		}
		s.switchProviderModel(active, list.Models[idx].ID)
		return true
	}

	// A typed name: an exact id wins, otherwise a substring that matches
	// exactly one model. Anything else is not ours to guess at.
	query := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	var partial []string
	for _, m := range list.Models {
		id := strings.ToLower(m.ID)
		if id == query {
			s.switchProviderModel(active, m.ID)
			return true
		}
		if strings.Contains(id, query) {
			partial = append(partial, m.ID)
		}
	}
	if len(partial) == 1 {
		s.switchProviderModel(active, partial[0])
		return true
	}
	return false
}

func (s *session) switchProviderModel(provider, model string) {
	if err := s.client.SetProviderModel(s.ctx, provider, model); err != nil {
		fmt.Fprintln(s.out, errorf(t("provider_model_switch_failed"), err))
		return
	}
	fmt.Fprintln(s.out, green(fmt.Sprintf(t("provider_model_switched"), model, provider)))
}

func (s *session) cmdModel(args []string) {
	if s.pickExternalModel(args) {
		return
	}
	if len(args) == 0 {
		// On a real terminal a bare /model opens the arrow-key picker (the
		// natural follow-up when it was chosen from the live dropdown);
		// piped input still gets the usage line.
		if s.keys != nil {
			s.pickAndStartModel(false)
			return
		}
		fmt.Fprintln(s.out, yellow(t("model_usage")))
		return
	}
	model, err := s.findModel(strings.Join(args, " "), false)
	if err != nil {
		fmt.Fprintln(s.out, errorf("%v", err))
		return
	}
	s.startAndReport(model, false)
}

func (s *session) cmdEmbedding(args []string) {
	var target *LocalModel

	if len(args) == 0 {
		models, err := s.client.ListLocalModels(s.ctx)
		if err != nil {
			fmt.Fprintln(s.out, errorf(t("models_list_failed_plain"), err))
			return
		}
		for i := range models {
			if models[i].IsEmbedding {
				target = &models[i]
				break
			}
		}
		if target == nil {
			fmt.Fprintln(s.out, yellow(t("no_embedding_model")))
			return
		}
	} else {
		m, err := s.findModel(strings.Join(args, " "), true)
		if err != nil {
			fmt.Fprintln(s.out, errorf("%v", err))
			return
		}
		target = m
	}

	s.startAndReport(target, true)
}

// pickAndStartModel offers an arrow-key pick among the locally available
// models of the requested kind, then starts the chosen one. Used by the "/"
// menu's /model and /embedding entries instead of requiring a typed name.
func (s *session) pickAndStartModel(wantEmbedding bool) {
	models, err := s.client.ListLocalModels(s.ctx)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("models_list_failed_plain"), err))
		return
	}

	var filtered []LocalModel
	for _, m := range models {
		if m.IsEmbedding == wantEmbedding {
			filtered = append(filtered, m)
		}
	}
	kind := t("kind_chat")
	if wantEmbedding {
		kind = t("kind_embedding")
	}
	if len(filtered) == 0 {
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("no_kind_model_found"), kind)))
		return
	}

	items := make([]menuItem, len(filtered))
	for i, m := range filtered {
		items[i] = menuItem{Label: m.Filename}
	}
	title := t("menu_title_pick_chat_model")
	if wantEmbedding {
		title = t("menu_title_pick_embed_model")
	}
	idx := selectFromMenu(s.out, s.keys, title, items)
	if idx < 0 {
		fmt.Fprintln(s.out, dim(t("cancelled_dot")))
		return
	}
	s.startAndReport(&filtered[idx], wantEmbedding)
}

// startAndReport starts model (as a chat or embedding model, per
// wantEmbedding) and prints the outcome. Loading can take up to a few
// minutes (internal/llama's WaitReady budget), so this runs cancellable —
// Esc/Ctrl+C stops the CLI from waiting on it, the same as a streaming
// reply — and shows a spinner so it never looks frozen. Cancelling only
// walks away from the wait: the backend's handler doesn't watch the request
// context, so a load already in flight keeps running there; a cancelled
// /model just means checking /models a bit later instead of sitting here.
func (s *session) startAndReport(model *LocalModel, wantEmbedding bool) {
	kind := t("kind_word_chat_model")
	if wantEmbedding {
		kind = t("kind_word_embedding_model")
	}
	fmt.Fprintf(s.out, t("starting_model"), model.Filename, kind)

	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	s.interruptCancel = cancel
	s.startInterruptWatch()
	defer func() {
		s.stopInterruptWatch()
		s.interruptCancel = nil
	}()

	sp := newSpinner(s.out)
	var err error
	if wantEmbedding {
		err = s.client.StartEmbedding(ctx, model.Path, -1)
	} else {
		err = s.client.StartModel(ctx, model.Path, 0, 0, -1)
	}
	sp.Stop()

	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			fmt.Fprintln(s.out, dim(t("wait_cancelled")))
			return
		}
		fmt.Fprintln(s.out, errorf(t("start_failed"), err))
		return
	}
	fmt.Fprintln(s.out, green(fmt.Sprintf(t("model_started"), model.Filename)))
	s.refreshLiveStatus()

	// The REPL runs with agent mode on by default (tool-using requests),
	// but a model's own tool-calling support is a property of its embedded
	// chat template (internal/gguf.Metadata.SupportsTools), not something
	// every GGUF file has. Warn right after starting a chat model that
	// doesn't declare it — a silent gap otherwise, and the same missing
	// capability contributes to the tool-schema-vs-ctx-size mismatch fixed
	// separately in buildMessagesForSession.
	if !wantEmbedding && !model.SupportsTools {
		fmt.Fprintln(s.out, yellow(t("model_no_tools_warning")))
	}
}

// cmdConnect connects an external provider. Typed in full it takes the three
// values as arguments; bare on a real terminal it asks for them one by one, so
// that nobody has to know the order and the key is neither shown nor kept in
// the input history.
func (s *session) cmdConnect(args []string) {
	if len(args) == 0 && s.keys != nil {
		var ok bool
		if args, ok = s.askConnection(); !ok {
			fmt.Fprintln(s.out, dim(t("cancelled_dot")))
			return
		}
	}
	if len(args) < 3 {
		fmt.Fprintln(s.out, yellow(t("connect_usage")))
		return
	}
	cfg := ProviderConfig{
		Type:    "custom",
		Name:    "cli",
		BaseURL: args[0],
		APIKey:  args[1],
		Model:   args[2],
		Enabled: true,
	}
	if err := s.client.UpdateProvider(s.ctx, cfg); err != nil {
		fmt.Fprintln(s.out, errorf(t("connect_failed"), err))
		return
	}
	if err := s.client.SetActiveProvider(s.ctx, cfg.Name); err != nil {
		fmt.Fprintln(s.out, errorf(t("provider_activate_failed"), err))
		return
	}
	fmt.Fprintln(s.out, green(fmt.Sprintf(t("connected_to"), cfg.BaseURL, cfg.Model)))
	s.refreshLiveStatus()
}

// askConnection asks for the address, the key (may stay empty: a local server
// such as Ollama has none) and the model of a provider.
func (s *session) askConnection() (args []string, ok bool) {
	address, ok := s.promptLine(t("connect_ask_url"))
	address = strings.TrimSpace(address)
	if !ok || address == "" {
		return nil, false
	}
	if !strings.Contains(address, "://") {
		scheme := "https://"
		host := address
		if i := strings.IndexAny(host, ":/"); i >= 0 {
			host = host[:i]
		}
		if host == "localhost" || net.ParseIP(host) != nil {
			scheme = "http://" // a server at home seldom has a certificate
		}
		address = scheme + address
	}
	key, ok := s.promptSecret(t("connect_ask_key"))
	if !ok {
		return nil, false
	}
	model, ok := s.promptLine(t("connect_ask_model"))
	model = strings.TrimSpace(model)
	if !ok || model == "" {
		return nil, false
	}
	return []string{address, strings.TrimSpace(key), model}, true
}

// cmdDisconnect clears the backend's active external/CLI provider so this
// REPL's messages route back to whatever local model is loaded (if any).
//
// This is the only way to escape it: activeProviderName is process-wide,
// not per-client or per-chat, and the LLM routing priority (Orchestra →
// external provider → local model) means an active external provider wins
// even if a local model is running. Nothing else clears it — /model only
// starts a local model without touching the active-provider selection, and
// /clear only replaces the current chat. If the active provider was set
// from elsewhere (the GUI's Providers tab, or a CLI provider — Claude Code
// CLI / Codex CLI — picked there for a normal, non-chat-tagged send), a
// concurrently-running REPL session silently inherited it with previously
// no way back short of going to the GUI to change it again.
func (s *session) cmdDisconnect() {
	current, _ := s.client.ActiveProviderName(s.ctx)
	if current == "" {
		fmt.Fprintln(s.out, dim(t("disconnect_already_none")))
		return
	}
	if err := s.client.SetActiveProvider(s.ctx, ""); err != nil {
		fmt.Fprintln(s.out, errorf(t("disconnect_failed"), err))
		return
	}
	fmt.Fprintln(s.out, green(fmt.Sprintf(t("disconnected_from"), current)))
	s.refreshLiveStatus()
}

// cmdWeb turns this session's web tools (web_search, fetch_page) on or off, or
// with no argument reports the state. It is a SESSION setting sent with each
// request: the desktop app's own web-search toggle is global, and changing that
// from here silently overrode a concurrent desktop user's choice. Starts on —
// the REPL is a coding client and the model reads docs through these tools.
func (s *session) cmdWeb(args []string) {
	if len(args) == 0 {
		if s.webTools {
			fmt.Fprintln(s.out, t("web_status_on"))
		} else {
			fmt.Fprintln(s.out, t("web_status_off"))
		}
		return
	}

	switch args[0] {
	case "on":
		s.webTools = true
		fmt.Fprintln(s.out, green(t("web_turned_on")))
	case "off":
		s.webTools = false
		fmt.Fprintln(s.out, green(t("web_turned_off")))
	default:
		fmt.Fprintln(s.out, yellow(t("web_usage")))
		return
	}
	s.refreshLiveStatus()
}

// cmdGui launches the Flutter desktop app as a detached background process
// so the REPL and the GUI can be used side by side against the same running
// backend. The installed CLI binary lives one level deeper than the bundled
// GUI (~/.memo/bin/memo vs. ~/.memo/memo_flutter), so both the executable's
// own directory and its parent are searched — the same pattern
// binarySearchBasesFrom uses in internal/llama for bundled binaries.
func (s *session) cmdGui() {
	if err := LaunchGUI(); err != nil {
		fmt.Fprintln(s.out, errorf("%v", err))
		return
	}
	fmt.Fprintln(s.out, green(t("gui_started")))
}

// LaunchGUI starts the bundled Flutter desktop app as a detached background
// process and returns once it has been spawned — it does not wait for the
// window. Exported because `memo --gui` (main.go) needs exactly the same
// binary-discovery rules as the REPL's own /gui command, and having two
// copies of them is how they drift apart.
func LaunchGUI(args ...string) error {
	guiPath, err := GUIPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(guiPath, args...)
	// The Flutter build's lib/ and flutter_assets/ live next to the binary
	// itself, not next to the CLI — run from guiPath's own directory.
	cmd.Dir = filepath.Dir(guiPath)
	if bysystem.Installed() {
		cmd.Env = append(os.Environ(), GUIBackendEnv(bysystem.Port()))
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf(t("gui_start_failed"), err)
	}
	return nil
}

// GUIBackendEnv is the environment entry that tells the desktop app where the
// backend listens.
func GUIBackendEnv(port int) string {
	return fmt.Sprintf("MEMO_BACKEND_URL=http://127.0.0.1:%d", port)
}

// GUIPath finds the bundled desktop app.
func GUIPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf(t("exe_path_not_found"), err)
	}
	var lastTried string
	for _, dir := range guiSearchDirs(exe) {
		lastTried = filepath.Join(dir, guiBinaryName())
		if _, err := os.Stat(lastTried); err == nil {
			return lastTried, nil
		}
	}
	return "", fmt.Errorf(t("gui_not_found"), lastTried)
}

// guiSearchDirs returns the directories to look for the bundled GUI binary
// in, given the CLI's own executable path: its own directory, then that
// directory's parent.
func guiSearchDirs(exePath string) []string {
	exeDir := filepath.Dir(exePath)
	dirs := []string{exeDir}
	if parent := filepath.Dir(exeDir); parent != exeDir {
		dirs = append(dirs, parent)
	}
	return dirs
}

func guiBinaryName() string { return guiBinaryNameFor(runtime.GOOS) }

func guiBinaryNameFor(goos string) string {
	switch goos {
	case "windows":
		return "memo_flutter.exe"
	case "darwin":
		// PRODUCT_NAME in frontend/macos/Runner/Configs/AppInfo.xcconfig.
		return "Memo.app/Contents/MacOS/Memo"
	default:
		return "memo_flutter"
	}
}

// findModel looks up a model by case-insensitive substring match on its
// filename, restricted to embedding or chat models depending on wantEmbedding.
func (s *session) findModel(name string, wantEmbedding bool) (*LocalModel, error) {
	models, err := s.client.ListLocalModels(s.ctx)
	if err != nil {
		return nil, fmt.Errorf(t("models_list_failed_lower"), err)
	}
	lower := strings.ToLower(name)
	for i := range models {
		m := &models[i]
		if m.IsEmbedding != wantEmbedding {
			continue
		}
		if strings.Contains(strings.ToLower(m.Filename), lower) {
			return m, nil
		}
	}
	kind := t("kind_chat")
	if wantEmbedding {
		kind = t("kind_embedding")
	}
	return nil, fmt.Errorf(t("model_query_not_found"), name, kind)
}

// cmdUpdate re-runs the platform installer to bring Memo up to the latest
// release — the exact one-liner README.md already documents for this
// (get-memo.sh/.ps1 auto-detect an existing install and update it instead
// of doing a fresh install, per update.sh/get-memo.sh's own logic). Shows
// the literal command before running it and asks for confirmation first:
// this downloads and executes a remote script, the same class of action
// /remote's ngrok-token prompt and every agent tool permission prompt in
// this codebase already treat carefully, never silently.
func (s *session) cmdUpdate() {
	if bysystem.Installed() {
		fmt.Fprintln(s.out, dim(t("update_by_system")))
		return
	}
	script, shellCmd, shellArgs := UpdateScript()

	fmt.Fprintln(s.out, dim(script))
	input, ok := s.promptLine(bold(t("update_confirm_prompt")))
	if !ok {
		fmt.Fprintln(s.out, dim(t("cancelled_dot")))
		return
	}
	switch strings.ToLower(strings.TrimSpace(input)) {
	case "y", "yes", "e", "evet":
	default:
		fmt.Fprintln(s.out, dim(t("cancelled_dot")))
		return
	}

	fmt.Fprintln(s.out, dim(t("update_running")))
	cmd := exec.Command(shellCmd, shellArgs...)
	cmd.Stdout = s.out
	cmd.Stderr = s.out
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(s.out, errorf(t("update_failed"), err))
		return
	}
	fmt.Fprintln(s.out, green(t("update_done")))
}

func (s *session) cmdTaskList(args []string) {
	if len(args) == 0 {
		_ = s.cmdTaskListList()
		return
	}
	switch args[0] {
	case "list":
		_ = s.cmdTaskListList()
	case "create":
		if len(args) < 3 {
			fmt.Fprintln(s.out, yellow(t("tasklist_create_usage")))
			return
		}
		title := args[1]
		items := args[2:]
		chatID := s.chatID
		if chatID == "" {
			chatID = "default"
		}
		tl, err := s.client.CreateTaskList(s.ctx, chatID, title, items)
		if err != nil {
			fmt.Fprintf(s.out, "%s\n", red(fmt.Sprintf(t("generic_error"), err)))
			return
		}
		fmt.Fprintf(s.out, "%s\n", green(fmt.Sprintf(t("tasklist_created"), len(items), title, tl.ID)))
	case "show":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("tasklist_show_usage")))
			return
		}
		tl, err := s.client.GetTaskList(s.ctx, args[1])
		if err != nil {
			fmt.Fprintf(s.out, "%s\n", red(fmt.Sprintf(t("generic_error"), err)))
			return
		}
		fmt.Fprintf(s.out, t("tasklist_summary_line"), bold(tl.Title), taskStatusText(tl.Status), len(tl.Items))
		if tl.Note != "" {
			fmt.Fprintln(s.out, "  "+yellow(tl.Note))
		}
		for i, item := range tl.Items {
			symbol := "○"
			colorFn := dim
			switch item.Status {
			case "done":
				symbol = green("✓")
			case "stuck":
				symbol = red("✗")
				colorFn = red
			case "running":
				symbol = cyan("●")
				colorFn = cyan
			}
			note := ""
			if item.Note != "" {
				note = dim(fmt.Sprintf(t("tasklist_note_suffix"), item.Note))
			}
			roundsInfo := ""
			if item.Rounds > 0 {
				roundsInfo = dim(fmt.Sprintf(t("tasklist_rounds_suffix"), item.Rounds))
			}
			fmt.Fprintf(s.out, "  %s %s%s%s\n", symbol, colorFn(item.Text), roundsInfo, note)
			_ = i
		}
	case "start":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("tasklist_start_usage")))
			return
		}
		if err := s.client.StartTaskList(s.ctx, args[1]); err != nil {
			fmt.Fprintf(s.out, "%s\n", red(fmt.Sprintf(t("generic_error"), err)))
			return
		}
		fmt.Fprintln(s.out, green(t("tasklist_started")+args[1]))
	case "retry":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("tasklist_retry_usage")))
			return
		}
		if err := s.client.RetryTaskList(s.ctx, args[1]); err != nil {
			fmt.Fprintf(s.out, "%s\n", red(fmt.Sprintf(t("generic_error"), err)))
			return
		}
		fmt.Fprintln(s.out, green(t("tasklist_retried")))
	case "stop":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("tasklist_stop_usage")))
			return
		}
		if err := s.client.StopTaskList(s.ctx, args[1]); err != nil {
			fmt.Fprintf(s.out, "%s\n", red(fmt.Sprintf(t("generic_error"), err)))
			return
		}
		fmt.Fprintln(s.out, green(t("tasklist_stopped")))
	case "delete":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("tasklist_delete_usage")))
			return
		}
		if err := s.client.DeleteTaskList(s.ctx, args[1]); err != nil {
			fmt.Fprintf(s.out, "%s\n", red(fmt.Sprintf(t("generic_error"), err)))
			return
		}
		fmt.Fprintln(s.out, green(t("tasklist_deleted")))
	default:
		fmt.Fprintln(s.out, yellow(t("tasklist_usage_general")))
	}
}

func (s *session) cmdTaskListList() error {
	lists, err := s.sortedTaskLists()
	if err != nil {
		fmt.Fprintf(s.out, "%s\n", red(fmt.Sprintf(t("generic_error"), err)))
		return err
	}
	if len(lists) == 0 {
		fmt.Fprintln(s.out, dim(t("tasklist_none_yet")))
		return nil
	}
	fmt.Fprintf(s.out, t("tasklist_lists_header"), bold(t("tasklist_lists_title")), len(lists))
	for i, tl := range lists {
		fmt.Fprintf(s.out, "  %s %s %s %s — %s (%d/%d)\n",
			bold(fmt.Sprintf("%d.", i+1)),
			tl.Title,
			dim(shortID(tl.ID)),
			taskStatusText(tl.Status),
			dim(tl.UpdatedAt),
			tl.DoneCount,
			tl.ItemCount,
		)
	}
	return nil
}

// taskStatusText says in words, and in colour, how a task list is doing.
func taskStatusText(status string) string {
	key := "taskstatus_" + strings.ReplaceAll(status, "-", "_")
	text := t(key)
	if text == key { // a status this client does not know
		return status
	}
	switch status {
	case "running", "planning", "executing", "done":
		return green(text)
	case "failed", "cancelled":
		return red(text)
	case "idle":
		return dim(text)
	}
	return yellow(text)
}

func (s *session) cmdTaskListInteractive() {
	_ = s.cmdTaskListList()
	fmt.Fprintln(s.out, dim(t("tasklist_interactive_footer")))
}

// skillRow is an installed skill and whether it is active in THIS session's chat.
type skillRow struct {
	SkillInfo
	Active bool
}

func (k skillRow) hint() string {
	state := t("skill_state_off")
	if k.Active {
		state = t("skill_state_on")
	}
	if k.Description == "" {
		return state
	}
	return state + " · " + k.Description
}

// skillRows lists the installed skills with their state in this session's chat,
// or nil when they cannot be read.
func (s *session) skillRows() []skillRow {
	skills, err := s.client.ListSkills(s.ctx)
	if err != nil || len(skills) == 0 {
		return nil
	}
	active := map[string]bool{}
	if names, err := s.client.ChatSkills(s.ctx, s.chatID); err == nil {
		for _, n := range names {
			active[n] = true
		}
	}
	rows := make([]skillRow, len(skills))
	for i, k := range skills {
		rows[i] = skillRow{SkillInfo: k, Active: active[k.Name]}
	}
	return rows
}

// cmdSkill lists the installed skills, or turns one on/off. Skills are scoped to
// the chat — the REPL session's own — so activating one here never changes
// another chat, whether it is open in the desktop app or in another terminal.
func (s *session) cmdSkill(args []string) {
	if len(args) == 0 {
		rows := s.skillRows()
		if len(rows) == 0 {
			fmt.Fprintln(s.out, dim(t("skill_none")))
			return
		}
		fmt.Fprintln(s.out, bold(t("skill_list_header")))
		for _, k := range rows {
			mark := "  "
			if k.Active {
				mark = green("✓ ")
			}
			line := "  " + mark + k.Name
			if k.Description != "" {
				line += dim("  " + k.Description)
			}
			fmt.Fprintln(s.out, line)
		}
		fmt.Fprintln(s.out, dim(t("skill_usage")))
		return
	}
	if len(args) < 2 || (args[0] != "on" && args[0] != "off") {
		fmt.Fprintln(s.out, yellow(t("skill_usage")))
		return
	}
	name := strings.Join(args[1:], " ")
	s.setSkill(name, args[0] == "on")
}

// toggleSkill flips one skill in this session's chat (the "/" menu entry).
func (s *session) toggleSkill(name string) {
	names, err := s.client.ChatSkills(s.ctx, s.chatID)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("skill_failed"), err))
		return
	}
	on := true
	for _, n := range names {
		if n == name {
			on = false
		}
	}
	s.setSkill(name, on)
}

func (s *session) setSkill(name string, on bool) {
	known := false
	for _, k := range s.skillRows() {
		if strings.EqualFold(k.Name, name) {
			name, known = k.Name, true
		}
	}
	if !known {
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("skill_not_found"), name)))
		return
	}
	cur, err := s.client.ChatSkills(s.ctx, s.chatID)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("skill_failed"), err))
		return
	}
	next := make([]string, 0, len(cur)+1)
	for _, n := range cur {
		if n != name {
			next = append(next, n)
		}
	}
	if on {
		next = append(next, name)
	}
	if err := s.client.SetChatSkills(s.ctx, s.chatID, next); err != nil {
		fmt.Fprintln(s.out, errorf(t("skill_failed"), err))
		return
	}
	if on {
		fmt.Fprintln(s.out, green(fmt.Sprintf(t("skill_turned_on"), name)))
	} else {
		fmt.Fprintln(s.out, green(fmt.Sprintf(t("skill_turned_off"), name)))
	}
}

// mailAccount is the account /mail works with: the one picked with "/mail
// use", otherwise the first.
func (s *session) mailAccount(accts []mail.Account) mail.Account {
	for _, a := range accts {
		if a.ID == s.mailAcctID {
			return a
		}
	}
	return accts[0]
}

func (s *session) cmdMail(args []string) {
	accts, err := s.client.MailAccounts(s.ctx)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("generic_error"), err))
		return
	}
	if len(accts) == 0 {
		fmt.Fprintln(s.out, dim(t("mail_no_accounts")))
		return
	}
	acct := s.mailAccount(accts)
	acctID := acct.ID

	sub := "inbox"
	if len(args) > 0 {
		sub = args[0]
	}

	switch sub {
	case "inbox", "list":
		fmt.Fprintf(s.out, "%s\n", bold(t("mail_accounts_header")))
		for i, a := range accts {
			mark := "  "
			if a.ID == acctID {
				mark = green("▶ ")
			}
			fmt.Fprintf(s.out, "  %s%d. %s\n", mark, i+1, bold(a.Email))
		}
		if len(accts) > 1 {
			fmt.Fprintln(s.out, dim(t("mail_use_usage")))
		}
		if stats, err := s.client.MailStats(s.ctx); err == nil && stats != nil {
			fmt.Fprintf(s.out, dim(t("mail_stats_line"))+"\n", stats.TotalEvaluated, stats.DroppedMarketing, stats.IndexedInRAG, stats.SecurityBlocked)
		}
		inbox, err := s.client.MailInbox(s.ctx, acctID, 10)
		if err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		if len(inbox.Messages) == 0 {
			fmt.Fprintln(s.out, dim(t("mail_inbox_empty")))
			return
		}
		fmt.Fprintf(s.out, t("mail_inbox_header")+"\n", bold(acct.Email), inbox.Total)
		for _, m := range inbox.Messages {
			unread := " "
			if !m.Seen {
				unread = yellow("●")
			}
			fmt.Fprintf(s.out, "  %s [%d] %s — %s (%s)\n", unread, m.SeqNum, bold(m.Subject), m.From, dim(m.Date))
		}
		fmt.Fprintln(s.out, dim(t("mail_usage_footer")))

	case "use":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("mail_use_usage")))
			return
		}
		for i, a := range accts {
			if fmt.Sprint(i+1) == args[1] || strings.EqualFold(a.Email, args[1]) || a.ID == args[1] {
				s.mailAcctID = a.ID
				fmt.Fprintln(s.out, green(fmt.Sprintf(t("mail_using"), a.Email)))
				return
			}
		}
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("mail_account_not_found"), args[1])))

	case "read":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("mail_read_usage")))
			return
		}
		seq, err := strconv.Atoi(args[1])
		if err != nil || seq <= 0 {
			fmt.Fprintln(s.out, yellow(t("mail_read_usage")))
			return
		}
		msg, err := s.client.MailRead(s.ctx, acctID, seq)
		if err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		fmt.Fprintf(s.out, "%s [%d] %s\n", bold(t("mail_subject_label")), msg.SeqNum, bold(msg.Subject))
		fmt.Fprintf(s.out, "%s %s  ·  %s\n", dim(t("mail_from_label")), msg.From, dim(msg.Date))
		if len(msg.Attachments) > 0 {
			fmt.Fprintf(s.out, "%s (%d):\n", bold(t("mail_attachments_label")), len(msg.Attachments))
			for _, att := range msg.Attachments {
				fmt.Fprintf(s.out, "  📎 [%s] %s (%s, %d B)\n", att.PartID, att.Filename, att.ContentType, att.Size)
			}
		}
		fmt.Fprintln(s.out, strings.Repeat("─", 48))
		body := strings.TrimSpace(msg.TextBody)
		if body == "" {
			body = strings.TrimSpace(msg.HTMLBody)
		}
		fmt.Fprintln(s.out, body)

	case "search":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("mail_search_usage")))
			return
		}
		q := strings.Join(args[1:], " ")
		msgs, err := s.client.MailSearch(s.ctx, acctID, q, 10)
		if err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		if len(msgs) == 0 {
			fmt.Fprintln(s.out, dim(t("mail_search_empty")))
			return
		}
		for _, m := range msgs {
			fmt.Fprintf(s.out, "  [%d] %s — %s (%s)\n", m.SeqNum, bold(m.Subject), m.From, dim(m.Date))
		}

	case "sync":
		stats, err := s.client.MailSync(s.ctx)
		if err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		fmt.Fprintf(s.out, green(t("mail_synced"))+"\n", stats.TotalEvaluated)

	default:
		fmt.Fprintln(s.out, yellow(t("mail_usage_footer")))
	}
}

func (s *session) cmdTwin(args []string) {
	st, err := s.client.TwinState(s.ctx)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("generic_error"), err))
		return
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}

	switch sub {
	case "status":
		enabled := red(t("twin_state_off"))
		if st.Preferences.Autonomy.Enabled {
			enabled = green(t("twin_state_on"))
		}
		mode := st.Preferences.Autonomy.Mode
		if mode == "" {
			mode = "draft_only"
		}
		fmt.Fprintf(s.out, "%s %s  ·  %s: %s\n", bold(t("twin_header")), enabled, dim(t("twin_mode_label")), bold(mode))
		fmt.Fprintf(s.out, t("twin_counts_line")+"\n", len(st.Contacts), len(st.Actions), len(st.Commitments), len(st.AuditLog))
		if len(st.Actions) > 0 {
			fmt.Fprintln(s.out, bold(t("twin_pending_header")))
			for _, a := range st.Actions {
				code := a.ID
				if len(code) >= 8 {
					code = code[:8]
				}
				if a.ApprovalCode > 0 {
					code = fmt.Sprintf("#%d", a.ApprovalCode)
				}
				fmt.Fprintf(s.out, "  [%s] %s → %s (%s): %s\n", yellow(code), a.Channel, a.Recipient, a.State, a.Body)
			}
		}
		fmt.Fprintln(s.out, dim(t("twin_usage_footer")))

	case "contacts":
		if len(st.Contacts) == 0 {
			fmt.Fprintln(s.out, dim(t("twin_no_contacts")))
			return
		}
		for _, c := range st.Contacts {
			name := c.Name
			if name == "" {
				name = c.ID
			}
			fmt.Fprintf(s.out, "  • %s (%s) — %s\n", bold(name), dim(c.ID), c.AutonomyPolicy)
		}

	case "commitments":
		if len(st.Commitments) == 0 {
			fmt.Fprintln(s.out, dim(t("twin_no_commitments")))
			return
		}
		for _, c := range st.Commitments {
			label := c.Subject
			if c.Summary != "" {
				label = c.Summary
			}
			fmt.Fprintf(s.out, "  • [%s] %s — %s (%dh)\n", c.Kind, bold(c.ContactName), label, c.AgeHours)
		}

	case "audit":
		if len(st.AuditLog) == 0 {
			fmt.Fprintln(s.out, dim(t("twin_no_audit")))
			return
		}
		for _, e := range st.AuditLog {
			fmt.Fprintf(s.out, "  • %s [%s] %s\n", dim(e.At.Format("2006-01-02 15:04")), bold(e.Action), e.ContactID)
		}

	case "approve", "send":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("twin_approve_usage")))
			return
		}
		idOrCode := s.resolveTwinActionID(st.Actions, args[1])
		op := "approve_action"
		if sub == "send" {
			op = "send_action"
		}
		if err := s.client.TwinActionOp(s.ctx, op, idOrCode); err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		fmt.Fprintf(s.out, green(t("twin_action_approved"))+"\n", idOrCode)

	case "cancel":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("twin_cancel_usage")))
			return
		}
		idOrCode := s.resolveTwinActionID(st.Actions, args[1])
		if err := s.client.TwinActionOp(s.ctx, "cancel_action", idOrCode); err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		fmt.Fprintf(s.out, green(t("twin_action_cancelled"))+"\n", idOrCode)

	case "on", "off":
		prefs := st.Preferences
		prefs.Autonomy.Enabled = sub == "on"
		if err := s.client.TwinSavePreferences(s.ctx, prefs); err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		if prefs.Autonomy.Enabled {
			fmt.Fprintln(s.out, green(t("twin_turned_on")))
		} else {
			fmt.Fprintln(s.out, green(t("twin_turned_off")))
		}

	case "mode":
		if len(args) < 2 {
			fmt.Fprintln(s.out, yellow(t("twin_mode_usage")))
			return
		}
		prefs := st.Preferences
		prefs.Autonomy.Mode = args[1]
		if err := s.client.TwinSavePreferences(s.ctx, prefs); err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		fmt.Fprintf(s.out, green(t("twin_mode_changed"))+"\n", prefs.Autonomy.Mode)

	default:
		fmt.Fprintln(s.out, yellow(t("twin_usage_footer")))
	}
}

func (s *session) resolveTwinActionID(actions []twin.Action, query string) string {
	q := strings.TrimSpace(query)
	rawCode := strings.TrimPrefix(q, "#")
	for _, a := range actions {
		codeStr := fmt.Sprintf("%d", a.ApprovalCode)
		if a.ID == q || (a.ApprovalCode > 0 && codeStr == rawCode) || strings.HasPrefix(a.ID, q) {
			return a.ID
		}
	}
	return q
}
