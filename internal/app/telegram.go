package app

import (
	"context"
	"fmt"
	"memo/internal/logx"
	"net/http"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/config"
	"memo/internal/telegram"
)

// telegramReachable reports whether the Telegram bot bridge is live right
// now (same check GetTelegramStatus's "connected" field uses) — so the
// system prompt (identity.BuildSystemPrompt) can tell the model it's
// actually reachable there.
func (a *App) telegramReachable() bool {
	a.tgMu.Lock()
	client := a.tgClient
	a.tgMu.Unlock()
	return client != nil && client.IsRunning()
}

// telegramHasStoredToken reports whether a bot has previously been
// connected (token saved, previously left enabled) — so Startup can
// auto-reconnect without the user re-pasting the token after every restart,
// the Telegram equivalent of whatsAppHasStoredSession.
func (a *App) telegramHasStoredToken() bool {
	if a.tgStore == nil {
		return false
	}
	st := a.tgStore.Get()
	return st.Enabled && st.BotToken != ""
}

// initTelegram reconnects the bot with the token already on disk. The
// caller holds tgMu when this returns; the actual connect happens on a
// background goroutine that retries with backoff (a.tgClient is set under
// tgMu once it succeeds), so a transient network failure at boot no longer
// leaves the bot dead until a manual reconnect. a.tgStore must already be
// set — mirrors initWhatsApp's contract with StartWhatsApp/Startup.
func (a *App) initTelegram() {
	if a.tgStore == nil {
		a.tgStore = telegram.NewStore(config.DataPath("telegram.json"), nil)
	}
	st := a.tgStore.Get()
	if st.BotToken == "" {
		return
	}
	token := st.BotToken
	store := a.tgStore

	goRecover("initTelegram.retry", func() {
		retryWithBackoff(a.lifecycleCtx, 5*time.Second, 2*time.Minute, func() bool {
			// Give up quietly if the user acted via Settings while we were
			// backing off (connected with a fresh token, or paused the bot).
			a.tgMu.Lock()
			taken := a.tgClient != nil
			a.tgMu.Unlock()
			if taken {
				return true
			}
			if s := store.Get(); s.BotToken == "" || !s.Enabled {
				return true
			}

			ctx, cancel := context.WithTimeout(a.lifecycleCtx, 30*time.Second)
			client := telegram.NewClient(token)
			err := client.Start(ctx)
			cancel()
			if err != nil {
				logx.Printf("Telegram: startup connect failed (%v); will retry", err)
				return false
			}

			a.tgMu.Lock()
			if a.tgClient != nil { // StartTelegram won the race
				a.tgMu.Unlock()
				client.Stop()
				return true
			}
			a.tgClient = client
			a.tgMu.Unlock()
			goRecover("runTelegramIntentLoop", func() { a.runTelegramIntentLoop(a.lifecycleCtx) })
			logx.Info("Telegram client connected")
			return true
		})
	})
	logx.Info("Telegram client initializing (retrying until connected)...")
}

// runTelegramIntentLoop drains the Telegram message channel, ignoring anyone
// who isn't the linked owner. While no owner is linked, only a message with the
// pairing code shown in Memo gets anywhere (pairTelegramOwner).
func (a *App) runTelegramIntentLoop(ctx context.Context) {
	if a.tgClient == nil {
		return
	}
	ch := a.tgClient.MessageChannel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if a.routeTelegramApproval(ctx, msg, true) {
				continue
			}
			if a.routeTelegramPermissionAnswer(msg) {
				continue
			}
			if a.pairTelegramOwner(msg) {
				goRecover("telegramWelcome", func() { a.welcomeTelegramOwner(ctx, msg.ChatID) })
				continue
			}
			if !a.shouldReplyToTelegram(msg) {
				continue
			}
			if a.routeTelegramApproval(ctx, msg, false) {
				continue
			}
			goRecover("telegramMessageReply", func() {
				if msg.Voice != nil {
					if !a.autonomyVoiceEnabled(ctx) || time.Since(msg.Timestamp) > 6*time.Hour {
						return
					}
					a.tgMu.Lock()
					client := a.tgClient
					a.tgMu.Unlock()
					if client == nil {
						return
					}
					data, err := client.DownloadFile(ctx, msg.Voice.FileID)
					if err != nil {
						a.emitEvent("autonomy:voice_failed", "")
						return
					}
					text, err := a.transcribeExternalVoice(ctx, data)
					if err != nil {
						a.emitEvent("autonomy:voice_failed", "")
						return
					}
					msg.Text = text
				}
				a.handleTelegramMessage(msg)
			})
		}
	}
}

// shouldReplyToTelegram reports whether msg came from the linked owner, in
// their own chat with the bot. This is the entire access-control boundary for
// the bot: since Telegram bots are reachable by anyone who knows the username
// or link, without this check a stranger could talk to Memo through the user's
// own bot. Nobody becomes the owner here — see pairTelegramOwner.
func (a *App) shouldReplyToTelegram(msg telegram.Message) bool {
	if a.tgStore == nil {
		return false
	}
	st := a.tgStore.Get()
	return st.Linked() && isPrivateTelegramChat(msg) && isTelegramOwnerMessage(msg.ChatID, st.OwnerChatID)
}

// isTelegramOwnerMessage is shouldReplyToTelegram's pure matching logic,
// split out for unit testing without a live client — mirrors
// isSelfChatMessage in whatsapp.go.
func isTelegramOwnerMessage(chatID, ownerChatID int64) bool {
	return chatID == ownerChatID
}

// handleTelegramMessage generates a reply to an owner message and sends it
// back, the same way handleWhatsAppSelfChatMessage does for WhatsApp
// self-chat — a leading-slash command is handled directly
// (handleTelegramCommand), anything else routes through
// SendMessageStreamTo using a dedicated background session so it never
// collides with the chat open in the UI.
func (a *App) handleTelegramMessage(msg telegram.Message) {
	text := strings.TrimSpace(msg.Text)
	lang := tgLang(a.GetUILanguage())

	reply := func(body string) {
		ctx, cancel := context.WithTimeout(a.lifecycleCtx, 300*time.Second)
		defer cancel()
		if err := a.TelegramSend(ctx, msg.ChatID, body); err != nil {
			logx.Printf("Telegram: send reply error: %v", err)
		}
	}

	// "/image <prompt>" is an explicit request for a picture: it goes to the
	// image model whatever the wording, with the photo (if one came along) as the
	// source to edit.
	prompt, forced := parseImageCommand(text)
	if forced {
		text = prompt
		if text == "" && msg.Image == nil {
			reply(scT(lang, "sc_img_usage"))
			return
		}
	}

	if msg.Image == nil {
		if text == "" {
			return
		}

		if !forced {
			if body, handled := a.handleTelegramCommand(text); handled {
				if body != "" {
					reply(body)
				}
				return
			}

			// Task-loop control: task_list / task_change / dur|devam|atla while
			// focused, or a natural-language instruction for the focused task.
			// Falls through to the normal assistant when nothing is focused.
			if body, handled := a.handleTaskControl(a.lifecycleCtx, taskSurfaceTelegram, text); handled {
				if body != "" {
					reply(body)
				}
				return
			}
		}
	}

	// A photo: fetch it first, so a failed download is said out loud instead of
	// the message vanishing.
	var img *inboundImage
	if msg.Image != nil {
		client := a.telegramClient()
		if client == nil {
			return
		}
		dctx, cancel := context.WithTimeout(a.lifecycleCtx, 60*time.Second)
		data, err := client.DownloadFile(dctx, msg.Image.FileID)
		cancel()
		if err != nil {
			logx.Printf("Telegram: download photo: %v", err)
			reply(fmt.Sprintf(scT(lang, "sc_img_download_fail"), err))
			return
		}
		img = &inboundImage{Data: data, MIME: sniffImageMIME(data, msg.Image.MimeType)}
		if text == "" {
			text = scT(lang, "sc_img_default_prompt")
		}
	}

	sm := a.getSessionManager()
	if sm == nil {
		return
	}

	a.tgMu.Lock()
	if a.tgSelfChatSessionID == "" || !sm.SessionExists(a.tgSelfChatSessionID) {
		a.tgSelfChatSessionID = sm.NewBackgroundChat("Telegram Asistanı")
	}
	chatID := a.tgSelfChatSessionID
	a.tgMu.Unlock()
	if chatID == "" {
		logx.Printf("Telegram: could not create session, dropping message")
		return
	}

	// 300s to match llm.go's own generation-budget contract, not the 120s
	// this used to be — a turn that also has to ask a permission question
	// and wait up to 45s for a y/n reply (see selfchat_permission.go) needs
	// real headroom beyond just the LLM call itself.
	ctx, cancel := context.WithTimeout(a.lifecycleCtx, 300*time.Second)
	defer cancel()
	ctx = withSelfChatSource(ctx, SelfChatSource{Telegram: true, TelegramChatID: msg.ChatID})

	stopComposing := a.startTelegramComposing(ctx, msg.ChatID)
	defer stopComposing()

	turn := a.drainSelfChatTurn(
		a.selfChatStream(ctx, chatID, text, img, forced),
		a.GetTelegramAutoApprovePermissions(),
		a.telegramPermissionQuestion,
		func(q string) error { return a.TelegramSend(ctx, msg.ChatID, q) },
		func(waitCtx context.Context) (string, bool) {
			return a.awaitTelegramPermissionAnswer(waitCtx, msg.ChatID)
		},
	)
	a.deliverSelfChatReply(lang, turn,
		func(body string) error { return a.TelegramSend(ctx, msg.ChatID, body) },
		func(data []byte) error { return a.telegramSendImage(ctx, msg.ChatID, data) },
	)
}

// telegramClient returns the live bot client, or nil.
func (a *App) telegramClient() *telegram.Client {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	return a.tgClient
}

// telegramSendImage sends a picture as a photo; Telegram rejects some sizes and
// proportions for photos, so on a refusal it goes again as a file (no
// recompression, always accepted).
func (a *App) telegramSendImage(ctx context.Context, chatID int64, data []byte) error {
	client := a.telegramClient()
	if client == nil {
		return fmt.Errorf("Telegram not initialized")
	}
	name := "memo" + imageExtension(http.DetectContentType(data))
	if err := client.SendPhoto(ctx, chatID, data, name, ""); err != nil {
		logx.Printf("Telegram: sendPhoto refused (%v); sending as a file", err)
		return client.SendDocumentBytes(ctx, chatID, data, name, "")
	}
	return nil
}

// handleTelegramCommand mirrors handleWhatsAppSelfChatCommand — same
// command set (/new /agent /web /status /help), same
// command-vs-chat-message split, replies via a.GetUILanguage(). See that
// function's doc comment for the fuller rationale.
func (a *App) handleTelegramCommand(text string) (reply string, handled bool) {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return "", false
	}
	cmd := strings.ToLower(fields[0])
	// A command picked from Telegram's menu in a group carries the bot's name.
	if i := strings.Index(cmd, "@"); i > 0 {
		cmd = cmd[:i]
	}
	arg := ""
	if len(fields) > 1 {
		arg = strings.ToLower(fields[1])
	}
	lang := tgLang(a.GetUILanguage())

	a.tgMu.Lock()
	chatID := a.tgSelfChatSessionID
	a.tgMu.Unlock()
	if reply, ok := a.memoryCommand(chatID, text); ok {
		return reply, true
	}

	switch cmd {
	case "/new":
		sm := a.getSessionManager()
		if sm == nil {
			return tgT(lang, "tg_new_no_sessions"), true
		}
		a.tgMu.Lock()
		a.tgSelfChatSessionID = sm.NewBackgroundChat("Telegram Asistanı")
		a.tgMu.Unlock()
		return tgT(lang, "tg_new_ok"), true

	case "/agent":
		switch arg {
		case "on":
			if err := a.SetAgentEnabled(true); err != nil {
				return fmt.Sprintf(tgT(lang, "tg_agent_on_err"), err), true
			}
			return tgT(lang, "tg_agent_on"), true
		case "off":
			if err := a.SetAgentEnabled(false); err != nil {
				return fmt.Sprintf(tgT(lang, "tg_agent_off_err"), err), true
			}
			return tgT(lang, "tg_agent_off"), true
		default:
			return fmt.Sprintf(tgT(lang, "tg_agent_status"), tgOnOff(lang, a.GetAgentEnabled())), true
		}

	case "/web":
		switch arg {
		case "on":
			if err := a.UpdateWebSearchConfig(true); err != nil {
				return fmt.Sprintf(tgT(lang, "tg_web_on_err"), err), true
			}
			return tgT(lang, "tg_web_on"), true
		case "off":
			if err := a.UpdateWebSearchConfig(false); err != nil {
				return fmt.Sprintf(tgT(lang, "tg_web_off_err"), err), true
			}
			return tgT(lang, "tg_web_off"), true
		default:
			return fmt.Sprintf(tgT(lang, "tg_web_status"), tgOnOff(lang, a.GetWebSearchEnabled())), true
		}

	case "/auto-perm":
		switch arg {
		case "on":
			if err := a.SetTelegramAutoApprovePermissions(true); err != nil {
				return fmt.Sprintf(tgT(lang, "tg_autoperm_on_err"), err), true
			}
			return tgT(lang, "tg_autoperm_on"), true
		case "off":
			if err := a.SetTelegramAutoApprovePermissions(false); err != nil {
				return fmt.Sprintf(tgT(lang, "tg_autoperm_off_err"), err), true
			}
			return tgT(lang, "tg_autoperm_off"), true
		default:
			return fmt.Sprintf(tgT(lang, "tg_autoperm_status"), tgOnOff(lang, a.GetTelegramAutoApprovePermissions())), true
		}

	case "/model", "/models":
		ctx, cancel := context.WithTimeout(a.lifecycle(), 30*time.Second)
		defer cancel()
		return a.selfChatModelCommand(ctx, lang, strings.TrimSpace(strings.TrimPrefix(text, fields[0]))), true

	case "/pause", "/resume":
		return a.selfChatPauseCommand(lang, cmd == "/pause"), true

	case "/status":
		return a.telegramStatusText(lang) + a.selfChatPausedLine(lang), true

	// "/start" is what Telegram sends when the chat with the bot is opened.
	case "/help", "/start":
		return tgT(lang, "tg_help"), true

	default:
		return fmt.Sprintf(tgT(lang, "tg_unknown_command"), fields[0], tgT(lang, "tg_help")), true
	}
}

// telegramStatusText builds the /status reply — same shape as
// whatsAppSelfChatStatusText, reporting the Telegram poll connection
// instead of a WhatsApp session.
func (a *App) telegramStatusText(lang string) string {
	a.clientMu.RLock()
	localRunning := a.llamaServer != nil && a.llamaServer.IsRunning()
	a.clientMu.RUnlock()
	if !localRunning {
		_, localRunning = a.localModelToStart() // the next message starts it
	}

	a.providerMu.RLock()
	activeProvider := a.activeProviderName
	a.providerMu.RUnlock()

	var model string
	switch {
	case activeProvider != "":
		model = fmt.Sprintf(tgT(lang, "tg_model_cloud"), a.activeModelLabel())
	case localRunning:
		model = tgT(lang, "tg_model_local")
	default:
		model = tgT(lang, "tg_model_none")
	}

	a.tgMu.Lock()
	tgConnected := a.tgClient != nil && a.tgClient.IsRunning()
	a.tgMu.Unlock()

	return fmt.Sprintf(
		tgT(lang, "tg_status_template"),
		model,
		tgOnOff(lang, a.GetMemoryEnabled()),
		tgOnOff(lang, a.GetAgentEnabled()),
		tgOnOff(lang, a.GetWebSearchEnabled()),
		tgOnOff(lang, a.GetTelegramAutoApprovePermissions()),
		tgOnOff(lang, tgConnected),
		a.version,
	)
}

func tgOnOff(lang string, v bool) string {
	if v {
		return tgT(lang, "tg_on")
	}
	return tgT(lang, "tg_off")
}

// startTelegramComposing sends Telegram's "typing…" chat action and keeps
// refreshing it for as long as a reply is being generated — Telegram clears
// it client-side after ~5s if not renewed. Unlike WhatsApp's composing
// indicator, Telegram's Bot API has no explicit "clear" action, so stop()
// here only needs to stop the refresh loop; the indicator expires on its
// own shortly after.
func (a *App) startTelegramComposing(ctx context.Context, chatID int64) (stop func()) {
	a.tgMu.Lock()
	client := a.tgClient
	a.tgMu.Unlock()
	if client == nil {
		return func() {}
	}
	stopCh := make(chan struct{})
	goRecover("telegramComposingLoop", func() {
		if err := client.SetTyping(ctx, chatID); err != nil {
			logx.Printf("Telegram: set typing error: %v", err)
			return
		}
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := client.SetTyping(ctx, chatID); err != nil {
					return
				}
			}
		}
	})
	return func() { close(stopCh) }
}

// StartTelegram validates botToken against the Telegram API, persists it
// (encrypted, via tgStore) and begins polling. Reconnecting with a new
// token first stops any existing connection.
func (a *App) StartTelegram(ctx context.Context, botToken string) error {
	botToken = strings.TrimSpace(botToken)
	if botToken == "" {
		return fmt.Errorf("bot token boş olamaz")
	}
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	return a.connectTelegramLocked(ctx, botToken)
}

// ReconnectTelegram re-establishes the bot connection using the token
// already on disk — no token needs to travel from the client. This is what
// the Settings "reconnect" action calls when a previously-working bot has
// gone dead (e.g. the network was down at boot before the startup retry
// loop got it, or a long outage). No-op-ish error if nothing was ever
// configured.
func (a *App) ReconnectTelegram(ctx context.Context) error {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgStore == nil {
		a.tgStore = telegram.NewStore(config.DataPath("telegram.json"), nil)
	}
	token := strings.TrimSpace(a.tgStore.Get().BotToken)
	if token == "" {
		return fmt.Errorf("kayıtlı bot token yok — önce bağlan")
	}
	return a.connectTelegramLocked(ctx, token)
}

// connectTelegramLocked does the actual validate→start→persist→wire work
// shared by StartTelegram (token from the user) and ReconnectTelegram
// (token from disk). Caller must hold a.tgMu.
func (a *App) connectTelegramLocked(ctx context.Context, botToken string) error {
	if a.tgStore == nil {
		a.tgStore = telegram.NewStore(config.DataPath("telegram.json"), nil)
	}

	if a.tgClient != nil {
		a.tgClient.Stop()
		a.tgClient = nil
	}

	client := telegram.NewClient(botToken)
	info, err := client.GetMe(ctx)
	if err != nil {
		if telegram.ErrorCode(err) == telegram.CodeInvalidToken {
			return fmt.Errorf("%s: %w", a.t("bot token geçersiz", "the bot token is not valid"), err)
		}
		return fmt.Errorf("%s: %w", a.t("Telegram'a ulaşılamadı", "Telegram could not be reached"), err)
	}
	if err := client.Start(ctx); err != nil {
		return err
	}

	st := a.tgStore.Get()
	st.Enabled = true
	st.BotToken = botToken
	st.BotUsername = info.Username
	a.tgStore.Set(st)

	a.tgClient = client
	goRecover("runTelegramIntentLoop", func() { a.runTelegramIntentLoop(a.lifecycleCtx) })
	goRecover("telegramPublishCommands", func() { a.publishTelegramCommands(client) })
	logx.Printf("Telegram: connected as @%s", info.Username)
	return nil
}

// telegramCommandMenu is the "/" menu shown in the Telegram chat, in the UI
// language. Only the commands worth finding by browsing; /help lists the rest.
func (a *App) telegramCommandMenu() []telegram.BotCommand {
	lang := tgLang(a.GetUILanguage())
	return []telegram.BotCommand{
		{Command: "model", Description: scT(lang, "sc_menu_model")},
		{Command: "image", Description: scT(lang, "sc_menu_image")},
		{Command: "remember", Description: scT(lang, "sc_menu_remember")},
		{Command: "forget", Description: scT(lang, "sc_menu_forget")},
		{Command: "new", Description: scT(lang, "sc_menu_new")},
		{Command: "pause", Description: scT(lang, "sc_menu_pause")},
		{Command: "status", Description: scT(lang, "sc_menu_status")},
		{Command: "help", Description: scT(lang, "sc_menu_help")},
	}
}

// publishTelegramCommands sets the bot's command menu. Best effort: a refusal
// only means the menu is missing, never that the bot is.
func (a *App) publishTelegramCommands(client *telegram.Client) {
	ctx, cancel := context.WithTimeout(a.lifecycle(), 20*time.Second)
	defer cancel()
	if err := client.SetCommands(ctx, a.telegramCommandMenu()); err != nil {
		logx.Printf("Telegram: could not publish the command menu: %v", err)
	}
}

// StopTelegram pauses polling. The bot token and any linked owner are kept
// on disk (a later StartTelegram call skips re-linking), but Enabled is
// persisted as false so a subsequent app restart does NOT auto-resume a
// connection the user explicitly paused.
func (a *App) StopTelegram() {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgClient != nil {
		a.tgClient.Stop()
	}
	if a.tgStore != nil {
		st := a.tgStore.Get()
		st.Enabled = false
		a.tgStore.Set(st)
	}
}

// DisconnectTelegram stops polling and wipes the stored bot token and owner
// link entirely — the Telegram equivalent of LogoutWhatsApp. A future
// reconnect (even with the same token) needs a new pairing code, exactly like a
// fresh setup.
func (a *App) DisconnectTelegram() error {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgClient != nil {
		a.tgClient.Stop()
		a.tgClient = nil
	}
	if a.tgStore != nil {
		a.tgStore.Clear()
	}
	a.tgPairing = telegramPairing{}
	a.tgSelfChatSessionID = ""
	return nil
}

// GetTelegramStatus reports the bot's configuration/connection state for
// the Settings UI.
func (a *App) GetTelegramStatus() map[string]interface{} {
	a.tgMu.Lock()
	client := a.tgClient
	store := a.tgStore
	pairing := a.tgPairing.valid(time.Now())
	a.tgMu.Unlock()

	if store == nil {
		return map[string]interface{}{
			"configured":   false,
			"paused":       false,
			"connected":    false,
			"reconnecting": false,
			"last_error":   "",
			"bot_username": "",
			"owner_linked": false,
			"owner_name":   "",
		}
	}
	st := store.Get()
	connected := client != nil && client.IsRunning()
	reconnecting := client != nil && client.IsReconnecting()
	lastErr, lastCode := "", ""
	if client != nil {
		lastErr, lastCode = client.LastError(), client.LastErrorCode()
	}
	return map[string]interface{}{
		"configured":      st.BotToken != "",
		"paused":          st.BotToken != "" && !st.Enabled,
		"connected":       connected,
		"reconnecting":    reconnecting,
		"last_error":      lastErr,
		"last_error_code": lastCode,
		"bot_username":    st.BotUsername,
		"owner_linked":    st.Linked(),
		"owner_name":      st.OwnerName,
		// Only whether a code is waiting: anybody who may see the status can read
		// this, the code itself has its own gated route.
		"pairing_active": pairing && !st.Linked(),
	}
}

// TelegramSend sends a text message via the Telegram bot.
func (a *App) TelegramSend(ctx context.Context, chatID int64, text string) error {
	a.tgMu.Lock()
	client, store := a.tgClient, a.tgStore
	a.tgMu.Unlock()
	if client == nil {
		return fmt.Errorf("Telegram not initialized")
	}
	if store != nil {
		st := store.Get()
		// A paused bot keeps its client, but must not write to anybody.
		if !st.Enabled {
			return fmt.Errorf("%s", a.t("Telegram botu duraklatıldı", "the Telegram bot is paused"))
		}
		// An answer that was still being written when the owner was changed, or a
		// chat id stored earlier, must not reach the former owner.
		if !st.Linked() || chatID != st.OwnerChatID {
			return fmt.Errorf("%s", a.t("bu Telegram sohbeti botun sahibi değil", "this Telegram chat does not own the bot"))
		}
	}
	return client.SendMessage(ctx, chatID, text)
}

// GetTelegramAutoApprovePermissions reports whether the Telegram bot skips
// agent tool-call permission prompts (AllowOnce every request) instead of
// asking a y/n question in the chat.
func (a *App) GetTelegramAutoApprovePermissions() bool {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgStore == nil {
		return false
	}
	return a.tgStore.Get().AutoApprovePermissions
}

// SetTelegramAutoApprovePermissions toggles it, persisting via tgStore.
func (a *App) SetTelegramAutoApprovePermissions(enabled bool) error {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgStore == nil {
		return fmt.Errorf("Telegram not initialized")
	}
	st := a.tgStore.Get()
	st.AutoApprovePermissions = enabled
	a.tgStore.Set(st)
	logx.Printf("Telegram auto-approve permissions: enabled=%v", enabled)
	return nil
}

// telegramPermissionQuestion formats the y/n prompt sent to the bot's owner
// when a tool call needs approval — see selfchat_permission.go.
func (a *App) telegramPermissionQuestion(ev agent.AgentEvent) string {
	lang := tgLang(a.GetUILanguage())
	return fmt.Sprintf(tgT(lang, "tg_perm_question"), ev.ToolName, a.permissionPreview(ev))
}

// awaitTelegramPermissionAnswer blocks until routeTelegramPermissionAnswer
// delivers the next message on chatID, or ctx is done. See the
// tgPendingPermAnswerCh/tgPendingPermChatID fields' doc comment (app.go).
func (a *App) awaitTelegramPermissionAnswer(ctx context.Context, chatID int64) (string, bool) {
	answerCh := make(chan string, 1)
	a.tgMu.Lock()
	a.tgPendingPermAnswerCh = answerCh
	a.tgPendingPermChatID = chatID
	a.tgMu.Unlock()
	defer func() {
		a.tgMu.Lock()
		if a.tgPendingPermAnswerCh == answerCh {
			a.tgPendingPermAnswerCh = nil
			a.tgPendingPermChatID = 0
		}
		a.tgMu.Unlock()
	}()

	select {
	case ans := <-answerCh:
		return ans, true
	case <-ctx.Done():
		return "", false
	}
}

// routeTelegramPermissionAnswer delivers msg to an outstanding permission
// question instead of letting runTelegramIntentLoop treat it as a new chat
// turn, if one is currently pending for this exact chat. Reports whether it
// consumed the message.
func (a *App) routeTelegramPermissionAnswer(msg telegram.Message) bool {
	a.tgMu.Lock()
	answerCh := a.tgPendingPermAnswerCh
	pendingID := a.tgPendingPermChatID
	a.tgMu.Unlock()
	if answerCh == nil || msg.ChatID != pendingID {
		return false
	}
	// The question may have gone out before the owner was changed: only the owner
	// of today decides what a tool may do.
	if a.tgStore != nil && !a.shouldReplyToTelegram(msg) {
		return false
	}
	select {
	case answerCh <- strings.TrimSpace(msg.Text):
	default:
	}
	return true
}
