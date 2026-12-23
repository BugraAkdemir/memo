// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/calendar"
	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/routine"
	"memo/internal/websearch"
	"memo/internal/webserver"
	"memo/internal/whatsapp"
)

var _ webserver.RoutineRunBridge = (*App)(nil)

// initRoutines sets up the scheduled-automation ("routine") system: a JSON
// store plus a one-minute ticker loop that generates and delivers due
// routines. Mirrors initLearning's calendar wiring immediately above it.
func (a *App) initRoutines(ctx context.Context) {
	dir := config.DataPath("routines")
	st, err := routine.NewStore(dir)
	if err != nil {
		logx.Printf("WARN: routine store: %v", err)
		return
	}
	a.routineStore = st
	a.routineLoop = routine.NewRoutineLoop(st, a.runRoutineGenerate, a.runRoutineDeliver)
	a.routineLoop.Paused = a.EverythingPaused
	loop := a.routineLoop
	loop.OnFailed = a.tellRoutineFailed
	goRecover("routineLoop.Start", func() { loop.Start(ctx) })
	logx.Info("Routine system initialized")
}

// buildRoutineDecider returns the Decider used to parse free-text routine
// descriptions, reusing the same a.callLLM path buildLearningDecider uses for
// intent extraction (never call providerRouter directly — see AGENTS.md's
// documented anti-pattern history).
func (a *App) buildRoutineDecider() routine.Decider {
	return func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
		msgs := []api.Message{
			api.NewTextMessage("system", systemPrompt),
			api.NewTextMessage("user", userPrompt),
		}
		result := a.callLLM(ctx, msgs, categoryRoutine)
		if isLLMErrorReply(result) {
			return "", fmt.Errorf("routine: llm call failed: %s", result)
		}
		return result, nil
	}
}

// ListRoutines returns all configured routines.
func (a *App) ListRoutines() []routine.Routine {
	if a.routineStore == nil {
		return nil
	}
	return a.routineStore.List()
}

// ParseRoutineText turns a free-text routine description into a Draft,
// resolving the WhatsApp chat to read to an actual JID — the one piece of
// resolution the routine package itself can't do, since it doesn't depend on
// internal/whatsapp — and leaving out channels that are not connected.
func (a *App) ParseRoutineText(ctx context.Context, text string) (routine.Draft, error) {
	extractor := routine.NewExtractor(a.buildRoutineDecider())
	draft, err := extractor.Extract(ctx, text, time.Now())
	if err != nil {
		return routine.Draft{}, err
	}
	can := a.RoutineChannels()
	if draft.DeliveryWhatsApp && !can.WhatsApp {
		draft.DeliveryWhatsApp = false
		draft.NotConnected = append(draft.NotConnected, "whatsapp")
	}
	if draft.DeliveryTelegram && !can.Telegram {
		draft.DeliveryTelegram = false
		draft.NotConnected = append(draft.NotConnected, "telegram")
	}
	if draft.ContextSourceType == string(routine.ContextWhatsApp) {
		if chats, err := a.WhatsAppGetChats(); err == nil {
			if chat, ok := findWhatsAppChat(chats, draft.WhatsAppChatHint); ok {
				draft.WhatsAppSourceJID, draft.WhatsAppSourceName = chat.JID, chat.DisplayName
			}
		}
	}
	return draft, nil
}

// RoutineChannels says where a routine can send its result besides the app.
func (a *App) RoutineChannels() routine.Channels {
	c := routine.Channels{Telegram: a.linkedTelegramOwnerChatID() != 0}
	if own := a.ownWhatsAppJIDs(); len(own) > 0 {
		c.WhatsApp, c.WhatsAppSelfJID = true, own[0]
	}
	return c
}

// ownWhatsAppJIDs returns the forms the linked account's own chat can have, nil
// when no account is linked.
func (a *App) ownWhatsAppJIDs() []string {
	if a.waClient == nil {
		return nil
	}
	return a.waClient.OwnJIDs()
}

// findWhatsAppChat returns the one chat a person means by name: the chat called
// that, or else the only one whose name contains it or is contained in it ("the
// family group" for "Family"). Anything less certain is theirs to pick.
func findWhatsAppChat(chats []whatsapp.ChatSummary, name string) (whatsapp.ChatSummary, bool) {
	fold := func(s string) string {
		return strings.ToLower(strings.NewReplacer("İ", "i", "I", "i", "ı", "i").Replace(strings.TrimSpace(s)))
	}
	want := fold(name)
	if want == "" {
		return whatsapp.ChatSummary{}, false
	}
	only := func(match func(have string) bool) (found whatsapp.ChatSummary, ok bool) {
		n := 0
		for _, c := range chats {
			if have := fold(c.DisplayName); have != "" && match(have) {
				found = c
				n++
			}
		}
		return found, n == 1
	}
	if c, ok := only(func(have string) bool { return have == want }); ok {
		return c, true
	}
	return only(func(have string) bool {
		return strings.Contains(have, want) || (len(have) >= 3 && strings.Contains(want, have))
	})
}

// checkRoutineChats makes sure an enabled routine knows which chat it reads and
// where its result goes, and fills in what only the backend knows. before is the
// stored routine when r is an edit of one.
func (a *App) checkRoutineChats(r, before *routine.Routine) error {
	if r.ContextSource.Type == routine.ContextWhatsApp && r.ContextSource.WhatsAppJID == "" {
		return routine.WithText(routine.ErrInvalid, a.t("Hangi WhatsApp sohbetinin okunacağını seç.", "Choose which WhatsApp chat to read."))
	}
	if r.DeliveryWhatsApp && r.WhatsAppTargetJID == "" {
		return routine.WithText(routine.ErrInvalid, a.t("Sonucun hangi WhatsApp sohbetine gönderileceğini seç.", "Choose which WhatsApp chat gets the result."))
	}
	if r.DeliveryTelegram && r.TelegramTargetChatID == 0 {
		if r.TelegramTargetChatID = a.linkedTelegramOwnerChatID(); r.TelegramTargetChatID == 0 {
			return routine.WithText(routine.ErrInvalid, a.t("Telegram botu bağlı değil. Önce onu bağla ya da Telegram'ı kapat.", "No Telegram bot is linked. Link it first, or switch Telegram off."))
		}
	}
	if own := a.ownWhatsAppJIDs(); len(own) > 0 {
		r.WhatsAppTargetSelf = slices.Contains(own, r.WhatsAppTargetJID)
	} else {
		r.WhatsAppTargetSelf = before != nil && before.WhatsAppTargetSelf && before.WhatsAppTargetJID == r.WhatsAppTargetJID
	}
	return nil
}

// CreateRoutineFromDraft builds and persists a Routine from a (possibly
// user-edited) Draft plus the explicit choices only a human should make:
// the WhatsApp chat the result is sent to (the one that is read comes with the
// draft), whether unattended tool execution is allowed, the client's current
// UI language ("tr"/"en", see Routine.Language's doc comment), and its
// current UTC offset in minutes
// (see Schedule.UTCOffsetMinutes's doc comment, BUG-M4) — the backend has no
// locale or timezone of its own and this is the only point in the routine
// lifecycle where a client is actually asking to have something created, so
// it's the only place that needs to capture either.
//
// Telegram's target is NOT a parameter here, unlike WhatsApp's: a Telegram
// bot only ever has one legitimate delivery target (its linked owner, see
// Routine.TelegramTargetChatID's doc comment) — resolved internally via
// linkedTelegramOwnerChatID whenever d.DeliveryTelegram is set, so callers
// (both the human-driven Routines-tab flow and CreateRoutineFromChat) never
// need to look it up themselves.
func (a *App) CreateRoutineFromDraft(originalText string, d routine.Draft, whatsAppTargetJID string, autoApproveTools bool, language string, utcOffsetMinutes *int) (*routine.Routine, error) {
	if a.routineStore == nil {
		return nil, fmt.Errorf("routine: store not initialized")
	}

	weekdays := make([]time.Weekday, 0, len(d.Weekdays))
	for _, w := range d.Weekdays {
		weekdays = append(weekdays, time.Weekday(w))
	}

	contextType := routine.ContextSourceType(d.ContextSourceType)
	switch contextType {
	case routine.ContextCalendar, routine.ContextWhatsApp, routine.ContextInsight, routine.ContextWebSearch:
	default:
		contextType = routine.ContextNone
	}

	source := routine.ContextSource{Type: contextType, WebSearchQuery: d.WebSearchQuery}
	if contextType == routine.ContextWhatsApp {
		source.WhatsAppJID, source.WhatsAppName = d.WhatsAppSourceJID, d.WhatsAppSourceName
	}
	if !d.DeliveryWhatsApp {
		whatsAppTargetJID, d.WhatsAppTargetName = "", ""
	}

	r := routine.Routine{
		CreatedFromText: originalText,
		Schedule: routine.Schedule{
			TimeOfDay:        d.TimeOfDay,
			Weekdays:         weekdays,
			UTCOffsetMinutes: utcOffsetMinutes,
		},
		Prompt: d.Prompt,
		// AgentMode is always true now (BUG-M6): every routine runs through
		// the agent pipeline regardless of what the extractor's
		// NeedsAgentMode guess was, so agent tools and web_search are always
		// available to a routine if it turns out to need them, not just the
		// ones the extractor happened to classify as needing "real" actions.
		// See runRoutineGenerate's doc comment for the execution side of
		// this.
		AgentMode:          true,
		AutoApproveTools:   autoApproveTools,
		ContextSource:      source,
		DeliveryWhatsApp:   d.DeliveryWhatsApp,
		WhatsAppTargetJID:  whatsAppTargetJID,
		WhatsAppTargetName: d.WhatsAppTargetName,
		DeliveryTelegram:   d.DeliveryTelegram,
		Language:           language,
		Limits:             d.Limits,
		Enabled:            true,
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if err := a.checkRoutineChats(&r, nil); err != nil {
		return nil, err
	}
	return a.routineStore.Create(r)
}

// CreateRoutineFromChat is the create_routine agent tool's backing
// implementation (internal/agent/tools/routine.go) — the conversational
// counterpart to CreateRoutineFromDraft, reachable from any agent-enabled
// chat (normal chat, WhatsApp self-chat, Telegram). text is the routine's
// free-text description; the delivery target is deliberately NEVER taken
// from the model — see selfChatSourceFromContext's doc comment for why:
//
//   - Called from WhatsApp/Telegram self-chat: delivery to that exact
//     surface/chat is always forced on, regardless of what the extractor
//     parsed — the one thing that's never in question. If the user's own
//     text *also* explicitly asked for the other channel too ("...Telegram
//     ve WhatsApp'tan gönder", said from inside WhatsApp self-chat), that
//     channel is added as well — but only ever pointed at that user's own
//     already-connected surface (connectedWhatsAppSelfChatJID/
//     linkedTelegramOwnerChatID), the same as the normal-chat case below —
//     never at a target the extractor merely mentioned in text.
//   - Called from normal chat (no self-chat source on ctx): delivery
//     defaults to whichever self-chat surfaces are actually connected right
//     now (WhatsApp if logged in, Telegram if a bot is linked) — "smart"
//     defaulting instead of asking the model to pick a target, since it has
//     no legitimate target to pick from in the first place.
//
// AgentMode is always true (see CreateRoutineFromDraft) regardless of what
// the extractor inferred — a routine's own Prompt is the actual scope
// review (the human already read and approved what it says at creation
// time), so whether the extractor happened to classify it as needing "real"
// actions no longer gates tool access at all; it only still gates the
// (now cosmetic-only) NeedsAgentMode field surfaced to the create-routine
// UI's own auto-approve-toggle visibility.
//
// AutoApproveTools is unconditionally true.
// Deliberately NOT tied to the live per-surface /auto-perm setting, despite
// that being the first, more "obviously safe" design tried here — direct
// user feedback after using it: a routine's agent/tool access being at the
// mercy of a live toggle that can silently reset (a fresh self-chat
// session, a forgotten manual flip) is worse than just trusting the
// routine, since the human already reviewed and approved *what the routine
// does* at the moment they asked for it to be created — that's the actual
// approval, not a separate live flag that has to happen to still be on
// whenever the scheduler fires it later. runAgentRoutine's live y/n
// permission-asking machinery (routinePermissionCallbacks) is kept, not
// deleted — it still fires for agent-mode routines created via the
// Routines tab's own UI, which has its own independent, per-routine
// AutoApproveTools toggle (routines_auto_approve) that a human may leave
// off on purpose.
func (a *App) CreateRoutineFromChat(ctx context.Context, text string) (string, error) {
	if a.routineStore == nil {
		return "", errors.New(a.t("rutin sistemi hazır değil", "routine system not ready"))
	}

	draft, err := a.ParseRoutineText(ctx, text)
	if err != nil {
		return "", fmt.Errorf(a.t("rutin ayrıştırılamadı: ", "could not parse routine: ")+"%w", err)
	}

	// A routine gives the account behind this chat no more than the chat does.
	draft.Limits = routine.Limits{NoMemory: !tools.MemoryAllowed(ctx), NoMessages: !tools.CommunicationAllowed(ctx), NoCalendar: !tools.CalendarAllowed(ctx)}
	if (draft.Limits.NoMessages && draft.ContextSourceType == string(routine.ContextWhatsApp)) ||
		(draft.Limits.NoCalendar && draft.ContextSourceType == string(routine.ContextCalendar)) ||
		(draft.Limits.NoMemory && draft.ContextSourceType == string(routine.ContextInsight)) {
		return "", errors.New(a.t(
			"bu hesabın bunu okumaya izni yok. Rutin oluşturulmadı; kullanıcıya bunu söyle",
			"this account is not allowed to read that. No routine was created; tell the user so"))
	}

	whatsAppTargetJID, deliveryWhatsApp, deliveryTelegram := a.resolveRoutineDeliveryTarget(ctx, draft.DeliveryWhatsApp, draft.DeliveryTelegram)
	draft.DeliveryWhatsApp = deliveryWhatsApp
	draft.DeliveryTelegram = deliveryTelegram
	if draft.ContextSourceType == string(routine.ContextWhatsApp) && draft.WhatsAppSourceJID == "" {
		return "", fmt.Errorf(a.t(
			"okunacak WhatsApp sohbeti bulunamadı (%q). Rutin oluşturulmadı; kullanıcıya sohbetin WhatsApp'taki tam adını sor",
			"the WhatsApp chat to read was not found (%q). No routine was created; ask the user for the chat's exact name in WhatsApp"),
			draft.WhatsAppChatHint)
	}

	const autoApproveTools = true

	lang := a.GetUILanguage()
	r, err := a.CreateRoutineFromDraft(text, draft, whatsAppTargetJID, autoApproveTools, lang, nil)
	if err != nil {
		return "", err
	}
	return a.summarizeCreatedRoutine(r), nil
}

// resolveRoutineDeliveryTarget decides which channel(s)
// CreateRoutineFromChat should enable and, for WhatsApp, which JID — this
// is the actual security boundary described in CreateRoutineFromChat's doc
// comment, split into its own function so it's testable independent of the
// LLM-dependent draft parsing around it. Telegram never needs a returned
// target value: CreateRoutineFromDraft resolves the bot's linked owner
// chat ID itself whenever DeliveryTelegram is set (see its own doc
// comment), since — unlike WhatsApp — there is only ever one legitimate
// value to resolve to.
//
// draftWantsWhatsApp/draftWantsTelegram are the extractor's own read of the
// user's text (e.g. "...Telegram ve WhatsApp'tan gönder") — consulted only
// to decide whether to ADD the other channel on top of the current
// self-chat surface's forced one, never to pick what that channel's target
// actually is (always the user's own connectedWhatsAppSelfChatJID /
// linkedTelegramOwnerChatID, exactly like the no-source/normal-chat case).
//
// An account that cannot send messages from its chat gets no channel either:
// its result is read in the app.
func (a *App) resolveRoutineDeliveryTarget(ctx context.Context, draftWantsWhatsApp, draftWantsTelegram bool) (whatsAppTargetJID string, deliveryWhatsApp, deliveryTelegram bool) {
	if !tools.CommunicationAllowed(ctx) {
		return "", false, false
	}
	src, hasSource := selfChatSourceFromContext(ctx)

	if hasSource && src.WhatsApp {
		whatsAppTargetJID = src.WhatsAppJID
		deliveryWhatsApp = true
	}
	if hasSource && src.Telegram {
		deliveryTelegram = true
	}

	// Add the other channel(s) on top: unconditionally when there's no
	// self-chat surface to begin with (normal chat's existing "smart
	// default to whatever's connected" behavior), or on top of the forced
	// surface above when the user's own text explicitly asked for it too.
	if !hasSource || draftWantsWhatsApp {
		if jid := a.connectedWhatsAppSelfChatJID(); jid != "" {
			whatsAppTargetJID = jid
			deliveryWhatsApp = true
		}
	}
	if !hasSource || draftWantsTelegram {
		if a.linkedTelegramOwnerChatID() != 0 {
			deliveryTelegram = true
		}
	}

	return whatsAppTargetJID, deliveryWhatsApp, deliveryTelegram
}

// connectedWhatsAppSelfChatJID returns the account's own self-chat JID if
// WhatsApp is currently connected and logged in, or "" otherwise.
func (a *App) connectedWhatsAppSelfChatJID() string {
	if a.waClient == nil || !a.waClient.IsConnected() || !a.waClient.IsLoggedIn() {
		return ""
	}
	own := a.waClient.OwnJIDs()
	if len(own) == 0 {
		return ""
	}
	return own[0]
}

// linkedTelegramOwnerChatID returns the Telegram bot's linked owner chat ID
// if one exists, or 0 otherwise.
func (a *App) linkedTelegramOwnerChatID() int64 {
	if a.tgStore == nil {
		return 0
	}
	st := a.tgStore.Get()
	if !st.Linked() {
		return 0
	}
	return st.OwnerChatID
}

// routineTelegramTarget is the chat a routine writes to and asks in: whoever
// owns the bot now. The chat stored with the routine can belong to an earlier
// owner, or to a whole group, and must get nothing any more.
func (a *App) routineTelegramTarget(r routine.Routine) int64 {
	if a.tgStore == nil {
		return r.TelegramTargetChatID
	}
	return a.linkedTelegramOwnerChatID()
}

// ListRoutinesForChat is the list_routines agent tool's backing
// implementation — every routine, one per line, with its real ID (the only
// way cancel_routine can ever learn one: there is nothing about an ID that
// a model could guess or derive, so a cancellation always has to start
// here).
func (a *App) ListRoutinesForChat(ctx context.Context) (string, error) {
	if a.routineStore == nil {
		return "", errors.New(a.t("rutin sistemi hazır değil", "routine system not ready"))
	}
	routines := a.ListRoutines()
	if len(routines) == 0 {
		return a.t("Hiç rutin yok.", "No routines."), nil
	}
	var b strings.Builder
	for _, r := range routines {
		state := a.t("aktif", "on")
		if !r.Enabled {
			state = a.t("pasif", "off")
		}
		fmt.Fprintf(&b, a.t("id=%s | %s | saat %s (%s) | sonuç: %s | %q", "id=%s | %s | at %s (%s) | result: %s | %q"),
			r.ID, state, r.Schedule.TimeOfDay, a.routineScheduleDays(r), a.routineChannelSummary(r), r.Prompt)
		if r.LastError != "" {
			fmt.Fprintf(&b, a.t(" | son çalışma başarısız: %s", " | last run failed: %s"), r.LastError)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// DeleteRoutineForChat is the cancel_routine agent tool's backing
// implementation.
func (a *App) DeleteRoutineForChat(ctx context.Context, id string) (string, error) {
	if a.routineStore == nil {
		return "", errors.New(a.t("rutin sistemi hazır değil", "routine system not ready"))
	}
	existing, err := a.GetRoutine(id)
	if err != nil {
		return "", fmt.Errorf(a.t("id=%q ile bir rutin bulunamadı — önce list_routines ile gerçek id'yi kontrol et", "no routine found with id=%q — first check the real id via list_routines"), id)
	}
	if err := a.DeleteRoutine(id); err != nil {
		return "", err
	}
	return fmt.Sprintf("Rutin silindi: saat %s, %q", existing.Schedule.TimeOfDay, existing.Prompt), nil
}

// summarizeCreatedRoutine is the create_routine tool's return value — a
// short, model-readable confirmation (not user-facing chat text by itself;
// the LLM turns this into its own reply) of what actually got created,
// since the tool's caller only supplies free text and can't otherwise see
// how it was interpreted (time/weekdays/delivery channel).
func (a *App) summarizeCreatedRoutine(r *routine.Routine) string {
	text := fmt.Sprintf(a.t("Rutin oluşturuldu: %s saat %s. İlk çalışma: %s. Sonuç: %s. Prompt: %q",
		"Routine created: %s at %s. First run: %s. Result: %s. Prompt: %q"),
		a.routineScheduleDays(*r), r.Schedule.TimeOfDay, r.NextRun(time.Now()).Format("2006-01-02 15:04"),
		a.routineChannelSummary(*r), r.Prompt)
	if r.ContextSource.Type == routine.ContextWhatsApp {
		text += fmt.Sprintf(a.t(" Okunan WhatsApp sohbeti: %s.", " WhatsApp chat it reads: %s."), r.ContextSource.WhatsAppName)
	}
	return text
}

// routineScheduleDays formats a routine's weekdays for chat-facing text —
// shared by summarizeCreatedRoutine and ListRoutinesForChat.
func (a *App) routineScheduleDays(r routine.Routine) string {
	if len(r.Schedule.Weekdays) == 0 {
		return a.t("her gün", "every day")
	}
	days := strings.Split(a.t("Pazar,Pazartesi,Salı,Çarşamba,Perşembe,Cuma,Cumartesi",
		"Sunday,Monday,Tuesday,Wednesday,Thursday,Friday,Saturday"), ",")
	names := make([]string, 0, len(r.Schedule.Weekdays))
	for _, w := range r.Schedule.Weekdays {
		if w >= time.Sunday && w <= time.Saturday {
			names = append(names, days[w])
		}
	}
	return strings.Join(names, ", ")
}

// routineChannelSummary says for chat-facing text where a routine's result
// goes. It can always be read in the app.
func (a *App) routineChannelSummary(r routine.Routine) string {
	channels := []string{a.t("Memo'da Rutinler ekranı", "the Routines screen in Memo")}
	if r.DeliveryWhatsApp {
		channels = append(channels, "WhatsApp")
	}
	if r.DeliveryTelegram {
		channels = append(channels, "Telegram")
	}
	return strings.Join(channels, " + ")
}

// routineToolAdapter wraps *App to satisfy tools.Routines (name mismatch
// only — CreateRoutineFromChat/ListRoutinesForChat/DeleteRoutineForChat vs.
// the interface's CreateRoutine/ListRoutines/DeleteRoutine — same
// adapter-for-naming pattern as waToolAdapter in whatsapp.go).
type routineToolAdapter struct{ a *App }

func (r routineToolAdapter) CreateRoutine(ctx context.Context, text string) (string, error) {
	return r.a.CreateRoutineFromChat(ctx, text)
}

func (r routineToolAdapter) ListRoutines(ctx context.Context) (string, error) {
	return r.a.ListRoutinesForChat(ctx)
}

func (r routineToolAdapter) DeleteRoutine(ctx context.Context, id string) (string, error) {
	return r.a.DeleteRoutineForChat(ctx, id)
}

// GetRoutine returns a single routine by ID.
func (a *App) GetRoutine(id string) (*routine.Routine, error) {
	if a.routineStore == nil {
		return nil, fmt.Errorf("routine: store not initialized")
	}
	return a.routineStore.Get(id)
}

// UpdateRoutine persists what the person changed about an existing routine
// (e.g. toggling Enabled). What Memo noted about its runs stays as it is; one
// that is switched on or gets other times counts from now, so a time that has
// already passed today means tomorrow.
func (a *App) UpdateRoutine(r routine.Routine) (*routine.Routine, error) {
	if a.routineStore == nil {
		return nil, fmt.Errorf("routine: store not initialized")
	}
	// Only an enabled routine has to be able to fire. Validating disabled
	// ones too meant a routine stored before validation existed (e.g. at
	// "25:99") could not even be switched off — the Routines tab showed
	// "Could not update: routine: invalid" on its toggle (found live).
	if r.Enabled {
		if err := r.Validate(); err != nil {
			return nil, err
		}
		before, err := a.routineStore.Get(r.ID)
		if err != nil {
			return nil, err
		}
		if err := a.checkRoutineChats(&r, before); err != nil {
			return nil, err
		}
	}
	return a.routineStore.Modify(r.ID, func(cur *routine.Routine) {
		restart := (r.Enabled && !cur.Enabled) || !r.Schedule.SameTimes(cur.Schedule)
		r.CreatedAt, r.RunState = cur.CreatedAt, cur.RunState
		r.Limits = r.Limits.Plus(cur.Limits) // an edit never gives it more rights
		*cur = r
		if restart {
			cur.Restart(time.Now())
		}
	})
}

// RunRoutineNow starts a routine at once; the outcome is written into it.
func (a *App) RunRoutineNow(id string) error {
	if a.routineLoop == nil {
		return fmt.Errorf("routine: loop not initialized")
	}
	return a.routineLoop.RunNow(a.lifecycle(), id)
}

// RoutineRunning reports whether a routine is running at this moment.
func (a *App) RoutineRunning(id string) bool {
	return a.routineLoop != nil && a.routineLoop.Running(id)
}

// RoutineNoticeSeen notes that the person has seen what there was to tell.
func (a *App) RoutineNoticeSeen(id string) error {
	if a.routineStore == nil {
		return fmt.Errorf("routine: store not initialized")
	}
	_, err := a.routineStore.Modify(id, func(r *routine.Routine) { r.Notice = "" })
	return err
}

// tellRoutineFailed is the loop's OnFailed: besides the notice in the app, the
// person hears about it where they wait for the result. Only on their own chats:
// a group that gets the morning message has no use for Memo's errors.
func (a *App) tellRoutineFailed(ctx context.Context, r routine.Routine) {
	en := routineLanguageIsEnglish(r.Language)
	text := fmt.Sprintf("Rutinin çalışamadı: %q\n%s", r.Prompt, r.LastError)
	if en {
		text = fmt.Sprintf("Your routine did not run: %q\n%s", r.Prompt, r.LastError)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if r.DeliveryWhatsApp && a.isOwnRoutineChat(r) {
		if _, err := a.WhatsAppSend(ctx, r.WhatsAppTargetJID, text); err != nil {
			logx.Printf("routine: failure notice over WhatsApp: %v", err)
		}
	}
	if chat := a.routineTelegramTarget(r); r.DeliveryTelegram && chat != 0 {
		if err := a.TelegramSend(ctx, chat, text); err != nil {
			logx.Printf("routine: failure notice over Telegram: %v", err)
		}
	}
}

// isOwnRoutineChat reports whether r's WhatsApp messages go to the account's
// own "message yourself" chat.
func (a *App) isOwnRoutineChat(r routine.Routine) bool {
	return r.WhatsAppTargetSelf || slices.Contains(a.ownWhatsAppJIDs(), r.WhatsAppTargetJID)
}

// DeleteRoutine removes a routine.
func (a *App) DeleteRoutine(id string) error {
	if a.routineStore == nil {
		return fmt.Errorf("routine: store not initialized")
	}
	return a.routineStore.Delete(id)
}

// SyncRoutineUTCOffsets updates every routine's stored UTC offset to match
// minutes — see routine.Store.SyncUTCOffset's doc comment. A no-op (0, nil)
// if the routine system never initialized, matching every other routine
// method's nil-store handling in this file.
func (a *App) SyncRoutineUTCOffsets(minutes int) (int, error) {
	if a.routineStore == nil {
		return 0, nil
	}
	a.noteOwnChats()
	return a.routineStore.SyncUTCOffset(minutes)
}

// noteOwnChats fills in WhatsAppTargetSelf for routines saved before it existed.
// It needs a linked WhatsApp, which is there by the time a client connects.
func (a *App) noteOwnChats() {
	own := a.ownWhatsAppJIDs()
	for _, r := range a.routineStore.List() {
		if !r.DeliveryWhatsApp || r.WhatsAppTargetSelf || !slices.Contains(own, r.WhatsAppTargetJID) {
			continue
		}
		if _, err := a.routineStore.Modify(r.ID, func(cur *routine.Routine) { cur.WhatsAppTargetSelf = true }); err != nil {
			logx.Printf("routine: note own chat: %v", err)
		}
	}
}

// runRoutineGenerate is the routine.GenerateFn wired into the RoutineLoop.
//
// BUG-M6: every routine now runs through runAgentRoutine's full agent/tool
// pipeline unconditionally — this used to branch on Routine.AgentMode,
// running a plain, tool-less LLM call whenever the extractor's
// NeedsAgentMode guess came back false (the common case for routines like
// "her gün AI haberlerini getir", which only *reads*, doesn't act). Direct
// user feedback: a routine's agent/web access silently depending on a
// one-shot text classification made at creation time meant a routine could
// find itself needing a tool mid-run (a search, a status check) that its
// own classification never granted it, with no way to recover short of
// deleting and recreating it. Every Routine, including ones already
// persisted from before this change (Routine.AgentMode is now ignored here
// entirely, not just at creation), gets the same treatment: deterministic
// ContextSource pre-fetch (still guaranteed, doesn't depend on the model
// choosing to fetch it) merged into the prompt exactly as before, PLUS the
// full agent tool registry (including web_search, Safe-DangerLevel so it
// never needs a permission prompt) available on top, for anything the
// pre-fetch didn't cover. Medium/Dangerous tools still respect
// Routine.AutoApproveTools/the live permission-ask flow exactly as they did
// for already-agent-mode routines — this change only ever widens tool
// *availability*, never bypasses the danger-level gate itself.
func (a *App) runRoutineGenerate(ctx context.Context, r routine.Routine) (string, error) {
	// Asked first: gathering the context below can cost a web search or a model
	// call, and a busy routine comes back every minute.
	if !a.streamMu.TryLock() {
		return "", a.routineBusy()
	}
	a.streamMu.Unlock()
	r.Prompt = a.buildRoutinePrompt(ctx, r)
	return a.runAgentRoutine(ctx, r)
}

func (a *App) routineBusy() error {
	return routine.WithText(routine.ErrBusy, a.t(
		"Memo şu an başka bir cevap yazıyor. Biraz sonra yeniden dene.",
		"Memo is writing another reply right now. Try again in a moment."))
}

// routineLanguageIsEnglish reports whether lang (Routine.Language) selects
// the English variant of the backend's own generated routine text — any
// value other than exactly "en" (including the empty string a routine
// created before this field existed always has) defaults to Turkish,
// matching this codebase's Turkish-first convention (see AGENTS.md's
// "Turkish + English mixed user-facing text is intentional" note) rather
// than requiring a migration for old routines.
func routineLanguageIsEnglish(lang string) bool {
	return lang == "en"
}

// routineSystemPrompt is the system message a non-agent routine run sends
// the LLM ahead of its actual prompt — instructs it to reply like a
// standalone notification rather than mid-conversation. Localized per
// Routine.Language (BUG-M1): a routine created under the English UI used to
// still receive this instruction in Turkish, which could bleed into the
// reply's own language.
func routineSystemPrompt(lang string) string {
	if routineLanguageIsEnglish(lang) {
		return "You are now running a task the user scheduled in advance. " +
			"Give a short, natural reply that reads like a standalone message — not like the middle of a conversation."
	}
	return "Bir kullanıcının önceden tanımladığı, zamanlanmış bir görevi şimdi çalıştırıyorsun. " +
		"Kısa, doğal, mesaj gibi okunan bir cevap ver — bir sohbetin ortasındaymış gibi değil, kendi başına bir bildirim gibi."
}

// buildRoutinePrompt assembles the single user-turn text runAgentRoutine
// sends into the routine's own fresh agent chat: the routine's
// deterministically pre-fetched ContextSource data (calendar agenda /
// a specific WhatsApp chat's recent messages / self-insight / a web
// search — see runRoutineGenerate's doc comment for why this pre-fetch is
// kept even though the agent pipeline could now fetch equivalent data
// itself via tools: a guaranteed baseline that doesn't depend on an
// unattended model remembering to call the right tool), followed by
// routineSystemPrompt's "this is a standalone scheduled notification, not
// mid-conversation" framing — carried over from the old non-agent path's
// dedicated system message (runAgentRoutine's chat gets its own regular
// system prompt from buildMessagesForSession, which knows nothing about a
// routine being scheduled vs. a live user turn, so this still needs to be
// said explicitly) — and finally the routine's own user-authored Prompt.
func (a *App) buildRoutinePrompt(ctx context.Context, r routine.Routine) string {
	var extraContext string
	switch r.ContextSource.Type {
	case routine.ContextCalendar:
		extraContext = a.routineAgenda(ctx, r)
	case routine.ContextWhatsApp:
		if r.ContextSource.WhatsAppJID != "" {
			msgs, err := a.WhatsAppGetMessages(r.ContextSource.WhatsAppJID, 50)
			if err == nil {
				extraContext = formatWhatsAppMessagesForRoutine(msgs, r.Language)
			}
		}
	case routine.ContextInsight:
		// Reuses GenerateSelfInsight's own context-building (memory.RecentSince +
		// mood.HistorySince) rather than duplicating it here — the routine's
		// user-authored Prompt becomes the *framing* around that pre-synthesized
		// insight, same "deterministic context" shape as the calendar/whatsapp
		// cases above, just with the insight already summarized.
		insight, err := a.GenerateSelfInsight(ctx, 0, r.Language)
		if err == nil {
			extraContext = insight
		} else {
			logx.Printf("routine: GenerateSelfInsight: %v", err)
		}
	case routine.ContextWebSearch:
		query := r.ContextSource.WebSearchQuery
		if query == "" {
			query = r.Prompt
		}
		results, err := websearch.Search(ctx, query, 5)
		if err == nil {
			extraContext = websearch.FormatForContext(query, results)
		} else {
			logx.Printf("routine: web search: %v", err)
		}
	}

	prompt := r.Prompt
	if extraContext != "" {
		contextLabel := "Bağlam:"
		if routineLanguageIsEnglish(r.Language) {
			contextLabel = "Context:"
		}
		prompt += "\n\n" + contextLabel + "\n" + extraContext
	}
	return routineSystemPrompt(r.Language) + "\n\n" + prompt
}

// routineAgenda is what the calendar holds today and tomorrow, where the person
// is: an evening routine asks about tomorrow, and a model that is not told makes
// it up.
func (a *App) routineAgenda(ctx context.Context, r routine.Routine) string {
	if a.calendarStore == nil {
		return ""
	}
	now := time.Now()
	if offset := r.Schedule.UTCOffsetMinutes; offset != nil {
		now = now.In(time.FixedZone("", *offset*60))
	}
	day := func(n int) ([]calendar.Event, error) {
		start := time.Date(now.Year(), now.Month(), now.Day()+n, 0, 0, 0, 0, now.Location())
		// Not the next midnight: that is when an all-day event of the next day begins.
		events, err := a.calendarStore.List(ctx, start, start.AddDate(0, 0, 1).Add(-time.Second))
		for i := range events {
			events[i].StartTime = events[i].StartTime.In(now.Location())
		}
		return events, err
	}
	today, err := day(0)
	if err != nil {
		logx.Printf("routine: calendar: %v", err)
		return ""
	}
	agenda := strings.TrimSpace(formatEventsForRoutine(today, r.Language))
	tomorrow, err := day(1)
	if err != nil {
		return agenda
	}
	label, none := "Yarın:", "takvimde etkinlik yok."
	if routineLanguageIsEnglish(r.Language) {
		label, none = "Tomorrow:", "no events on the calendar."
	}
	if len(tomorrow) == 0 {
		return agenda + "\n" + label + " " + none
	}
	return agenda + "\n" + label + "\n" + formatEventsForRoutine(tomorrow, r.Language)
}

// runAgentRoutine handles the agent-mode path (e.g. "git pull and report
// status"). It deliberately does NOT call SwitchChat/SetAgentEnabled — that
// pattern (mutating the app's one global active-chat pointer and agent-mode
// flag around a call, with no restore) is the exact anti-pattern
// SendMessageStreamTo's doc comment documents as already found-and-fixed for
// the task loop (internal/app/tasklist.go): forceAgent=true, passed straight
// to sendMessageStreamCore below, already activates tool execution for this
// one call regardless of the global agentEnabled toggle (see routeStream's
// `if forceAgent { agentActive = true }`), and the call already carries its
// own explicit chatID everywhere it's needed — so neither global ever needs
// to move.
//
// It also acquires a.streamMu itself, before touching AutoApproveTools,
// rather than calling sendMessageStreamInnerTo (which only locks internally,
// after the caller has already set any state it wants scoped to the call).
// That gap — set the flag, then attempt the lock — is exactly the window a
// concurrent interactive stream request could win the lock first and
// silently inherit auto-tool-approval it never asked for. Locking here first
// closes that: the flag is only ever true while this call holds streamMu
// exclusively, and thanks to defer's LIFO order below, the restore always
// runs before the unlock, so no other stream can observe the true value
// either before or after this call.
func (a *App) runAgentRoutine(ctx context.Context, r routine.Routine) (string, error) {
	// Before the chat is made: a busy moment must not leave an empty chat behind.
	if !a.streamMu.TryLock() {
		return "", a.routineBusy()
	}
	defer a.streamMu.Unlock()

	// Not activated: a background chat must not take the place of the one the
	// person has open.
	chatID := a.NewAgentChatNoActivate("")
	if chatID == "" {
		return "", fmt.Errorf("routine: could not create agent chat")
	}

	if r.AutoApproveTools {
		prevAuto := a.GetAgentAutoPermission()
		if err := a.SetAgentAutoPermission(true); err != nil {
			return "", fmt.Errorf("routine: set auto permission: %w", err)
		}
		defer a.SetAgentAutoPermission(prevAuto)
	}

	turnCtx := context.WithValue(withoutSkillCalls(ctx), routineTurnCtxKey{}, true)
	if r.Limits.NoMemory {
		turnCtx = tools.WithMemoryAccess(turnCtx, false)
	}
	if r.Limits.NoMessages {
		turnCtx = tools.WithCommunicationAccess(turnCtx, false)
	}
	if r.Limits.NoCalendar {
		turnCtx = tools.WithCalendarAccess(turnCtx, false)
	}
	ch := a.sendMessageStreamCore(turnCtx, chatID, r.Prompt, true)

	// If r.AutoApproveTools was true, SetAgentAutoPermission(true) above
	// already made the pipeline bypass every permission check silently —
	// no permission_request event is ever emitted in that case. Any event
	// actually seen in this loop therefore genuinely needs a live answer;
	// autoApprove is always false here on purpose (the "auto" branch is
	// already handled upstream, not by this loop).
	sendQuestion, awaitAnswer := a.routinePermissionCallbacks(ctx, r)
	buildQuestion := routinePermissionQuestion(r.Language, a.routineAsksOnWhatsApp(r))

	var out strings.Builder
	streamErr := ""
	acted := false // a tool ran: the chat is the record of what it did
	for chunk := range ch {
		if chunk.Error != "" {
			streamErr = chunk.Error
			break
		}
		if chunk.FinishReason == "agent_event" {
			acted = true
			var ev agent.AgentEvent
			if err := json.Unmarshal([]byte(chunk.Content), &ev); err == nil && ev.Type == agent.EventPermissionRequest {
				a.resolveSelfChatPermission(ev, false, buildQuestion, sendQuestion, awaitAnswer)
			}
			continue
		}
		// Only plain chunks are the reply; the rest are markers whose content
		// ("9" memories used, a status name) is not text. See drainToReply.
		if chunk.FinishReason == "" {
			out.WriteString(chunk.Content)
		}
	}
	content := strings.TrimSpace(out.String())
	if streamErr == "" && content != "" {
		return content, nil
	}
	if !acted && content == "" {
		// Nothing to read in there, and the routine itself says what went wrong.
		if err := a.DeleteChat(chatID); err != nil {
			logx.Printf("routine: remove the empty chat: %v", err)
		}
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", errors.New(a.t("Çok uzun sürdü, durduruldu.", "It took too long and was stopped."))
	case streamErr == "":
		streamErr = a.emptyReplyMsg()
	}
	return "", errors.New(strings.TrimSpace(strings.TrimPrefix(a.FriendlyError(streamErr), "⚠️")))
}

// routineTurnCtxKey marks the turn of a routine, see isRoutineTurn.
type routineTurnCtxKey struct{}

// isRoutineTurn reports whether ctx is that of a routine's turn: its message was
// put together by Memo and is not something the person said just now.
func isRoutineTurn(ctx context.Context) bool {
	routineTurn, _ := ctx.Value(routineTurnCtxKey{}).(bool)
	return routineTurn
}

// routinePermissionCallbacks wires resolveSelfChatPermission's
// sendQuestion/awaitAnswer to whichever chat surface this routine actually
// delivers to — the scheduled-routine equivalent of
// handleWhatsAppSelfChatMessage/handleTelegramMessage's own callbacks, and
// deliberately reusing the exact same pending-answer plumbing
// (awaitWhatsAppPermissionAnswer/routeWhatsAppPermissionAnswer and their
// Telegram counterparts): both are keyed purely by chat JID/chat ID, with
// no notion of "this call came from an incoming message specifically", so
// the owner's next WhatsApp/Telegram reply routes here exactly the same way
// it would for a live self-chat permission question. If the routine has no
// live delivery channel to ask through at all, sendQuestion fails
// immediately, which resolveSelfChatPermission already treats as a safe
// default: deny.
func (a *App) routinePermissionCallbacks(ctx context.Context, r routine.Routine) (sendQuestion func(string) error, awaitAnswer func(context.Context) (string, bool)) {
	// Never in somebody else's chat: whoever is in it could answer "yes" to a
	// command on this computer.
	if a.routineAsksOnWhatsApp(r) {
		return func(q string) error {
				_, err := a.WhatsAppSend(ctx, r.WhatsAppTargetJID, q)
				return err
			}, func(waitCtx context.Context) (string, bool) {
				return a.awaitWhatsAppPermissionAnswer(waitCtx, r.WhatsAppTargetJID)
			}
	}
	if chatID := a.routineTelegramTarget(r); r.DeliveryTelegram && chatID != 0 {
		return func(q string) error { return a.TelegramSend(ctx, chatID, q) },
			func(waitCtx context.Context) (string, bool) {
				return a.awaitTelegramPermissionAnswer(waitCtx, chatID)
			}
	}
	return func(string) error { return fmt.Errorf("routine: no chat surface to ask for permission through") },
		func(context.Context) (string, bool) { return "", false }
}

// routineAsksOnWhatsApp reports whether r's permission questions go to WhatsApp.
func (a *App) routineAsksOnWhatsApp(r routine.Routine) bool {
	return r.DeliveryWhatsApp && r.WhatsAppTargetJID != "" && a.isOwnRoutineChat(r)
}

// routinePermissionQuestion builds resolveSelfChatPermission's y/n prompt
// for a routine-triggered permission request, phrased for whichever channel
// it's actually being asked through — see wa_perm_question/tg_perm_question.
func routinePermissionQuestion(lang string, viaWhatsApp bool) func(ev agent.AgentEvent) string {
	return func(ev agent.AgentEvent) string {
		preview := permissionPreviewText(lang, ev)
		if viaWhatsApp {
			return fmt.Sprintf(waT(waLang(lang), "wa_perm_question"), ev.ToolName, preview)
		}
		return fmt.Sprintf(tgT(tgLang(lang), "tg_perm_question"), ev.ToolName, preview)
	}
}

// runRoutineDeliver is the routine.DeliverFn wired into the RoutineLoop —
// fires whichever of WhatsApp/Telegram are enabled, independently: a
// failure on one channel doesn't skip the other, and both failures (if any)
// are reported together via errors.Join rather than one masking the other. The
// loop tries again after an error, so a channel that worked is noted: a group
// must not get the same message four times because Telegram is down.
func (a *App) runRoutineDeliver(ctx context.Context, r routine.Routine, content string) error {
	var errs []error
	if r.DeliveryWhatsApp && !r.SentWhatsApp {
		if r.WhatsAppTargetJID == "" {
			errs = append(errs, fmt.Errorf("routine: no whatsapp target configured"))
		} else if _, err := a.WhatsAppSend(ctx, r.WhatsAppTargetJID, content); err != nil {
			errs = append(errs, fmt.Errorf("whatsapp: %w", err))
		} else {
			r.SentWhatsApp = true
		}
	}
	if r.DeliveryTelegram && !r.SentTelegram {
		if chatID := a.routineTelegramTarget(r); chatID == 0 {
			errs = append(errs, fmt.Errorf("routine: no telegram target configured"))
		} else if err := a.TelegramSend(ctx, chatID, content); err != nil {
			errs = append(errs, fmt.Errorf("telegram: %w", err))
		} else {
			r.SentTelegram = true
		}
	}
	if len(errs) > 0 && (r.SentWhatsApp || r.SentTelegram) && a.routineStore != nil {
		if _, err := a.routineStore.Modify(r.ID, func(cur *routine.Routine) {
			cur.SentWhatsApp, cur.SentTelegram = r.SentWhatsApp, r.SentTelegram
		}); err != nil {
			logx.Printf("routine: note what was sent: %v", err)
		}
	}
	return errors.Join(errs...)
}

func formatEventsForRoutine(events []calendar.Event, lang string) string {
	if len(events) == 0 {
		if routineLanguageIsEnglish(lang) {
			return "No events on today's calendar."
		}
		return "Bugün için takvimde etkinlik yok."
	}
	var b strings.Builder
	allDay := "tüm gün"
	if routineLanguageIsEnglish(lang) {
		allDay = "all day"
	}
	for _, e := range events {
		when := e.StartTime.Format("15:04")
		if e.AllDay {
			when = allDay
		}
		b.WriteString("- ")
		b.WriteString(e.Title)
		b.WriteString(" (")
		b.WriteString(when)
		b.WriteString(")\n")
	}
	return b.String()
}

func formatWhatsAppMessagesForRoutine(msgs []whatsapp.Message, lang string) string {
	if len(msgs) == 0 {
		if routineLanguageIsEnglish(lang) {
			return "No new messages in this chat."
		}
		return "Bu sohbette yeni mesaj yok."
	}
	var b strings.Builder
	for _, m := range msgs {
		from := m.SenderName
		if from == "" {
			// Matches GetWhatsAppMessages' own fallback (internal/agent/tools/
			// whatsapp.go) — a contact with no saved display name used to
			// render as a blank sender here (BUG-L5).
			from = tools.PartsBeforeAt(m.SenderJID)
		}
		b.WriteString("[")
		b.WriteString(m.Timestamp.Format("15:04"))
		b.WriteString("] ")
		b.WriteString(from)
		b.WriteString(": ")
		b.WriteString(m.Text)
		b.WriteString("\n")
	}
	return b.String()
}
