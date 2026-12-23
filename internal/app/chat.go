package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"memo/internal/logx"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/identity"
	moodpkg "memo/internal/mood"
	"memo/internal/taskloop"
)

// forwardStream drains inner into out, preferring delivery of each chunk
// over honoring ctx cancellation. A plain
// `select { case out <- chunk: case <-ctx.Done(): return }` lets Go's
// random tie-breaking between simultaneously-ready cases silently drop a
// chunk — including the final Done:true one — if ctx happens to become
// Done at the exact moment out's reader is also ready to receive it. The
// HTTP handler reading the outer channel then just sees it close with no
// final chunk ever written to the SSE response, so the client never learns
// the stream finished and its "sending" UI state is stuck forever (see the
// matching fix and full explanation on trySend in llm.go). out is always
// created with a generous buffer (128) by every caller of this function, so
// the non-blocking attempt below succeeds immediately in the overwhelming
// majority of real cases, sidestepping the race entirely.
func forwardStream(ctx context.Context, inner <-chan api.StreamChunk, out chan<- api.StreamChunk) {
	forwardStreamReleasing(ctx, inner, out, nil)
}

// forwardStreamReleasing is forwardStream for a goroutine that holds a
// per-chat stream lock: release runs just BEFORE the terminal Done chunk is
// handed on, not after the forwarding returns.
//
// The order is the whole point. With release deferred until after the last
// send, the client can read Done, post its next message, and have that
// request reach lockChatStream while the previous turn still holds the lock
// — answered with busyNotice ("please wait until the previous response
// finishes") although the response it is waiting on visibly finished. That
// failed TestAgent_PlanSubMode_TextConfirmFlow intermittently in CI under
// -race, and it hits any client that sends a follow-up straight after Done.
//
// Releasing at Done is safe because every stream producer persists the turn
// (finishStream / recordFailedTurn / recordStreamError) BEFORE it emits Done,
// so the next turn always sees this one's reply in the session history. The
// caller must still defer release as well — for a stream that ends without a
// Done chunk — which is fine because lockChatStream's release is
// sync.Once-guarded. release may be nil.
func forwardStreamReleasing(ctx context.Context, inner <-chan api.StreamChunk, out chan<- api.StreamChunk, release func()) {
	for chunk := range inner {
		if chunk.Done && release != nil {
			release()
		}
		select {
		case out <- chunk:
			continue
		default:
		}
		select {
		case out <- chunk:
		case <-ctx.Done():
			return
		}
	}
}

// GetIncognito reports whether incognito mode is currently active.
func (a *App) GetIncognito() bool {
	a.incognitoMu.RLock()
	defer a.incognitoMu.RUnlock()
	return a.isIncognito
}

// ToggleIncognito enables or disables incognito mode.
func (a *App) ToggleIncognito(enabled bool) {
	a.incognitoMu.Lock()
	a.isIncognito = enabled
	a.incognitoMessages = nil
	a.incognitoMu.Unlock()
	if enabled {
		logx.Info("Entered Incognito Mode")
	} else {
		logx.Info("Exited Incognito Mode")
	}
}

func (a *App) handleIncognito(userMsg string, b64 string) string {
	if a.GetActiveProvider() == AutoRouteProvider {
		return drainToReplyWith(a.handleIncognitoStream(context.Background(), userMsg, b64), a.FriendlyError)
	}
	a.incognitoMu.Lock()
	if b64 != "" {
		a.incognitoMessages = append(a.incognitoMessages, api.NewMultimodalMessage("user", userMsg, b64))
	} else {
		a.incognitoMessages = append(a.incognitoMessages, api.NewTextMessage("user", userMsg))
	}
	msgs := []api.Message{api.NewTextMessage("system", a.cfg.Identity.IncognitoPrompt)}
	msgs = append(msgs, a.incognitoMessages...)
	a.incognitoMu.Unlock()

	reply := a.callLLM(context.Background(), msgs, categoryChat)

	a.incognitoMu.Lock()
	a.incognitoMessages = append(a.incognitoMessages, api.NewTextMessage("assistant", reply))
	a.incognitoMu.Unlock()
	return reply
}

// drainToReply collapses a stream started via a.streamMu-guarded routing
// (sendMessageStreamCore/routeStream) into a single display-ready reply
// string, for the non-streaming Send* API surface (SendMessage,
// SendMessageWithImage, SendMessageWithFile, WhatsApp self-chat — used by
// POST /api/send and friends).
//
// Only a chunk with an empty FinishReason carries real reply text — every
// other FinishReason ("agent_event", "status", "activity", "usage",
// "memory_used", "stop", and any future one) is a status/metadata marker
// whose Content an SSE consumer renders separately (a badge, a memory-used
// pill, a "searching the web" line — see chat_provider.dart) and is never
// meant to land inside the message body itself.
//
// BUG (found live): this used to allowlist only "agent_event" instead of
// denylisting every non-content marker, so anything added afterwards —
// "status" (web-search indicator, Content: "web_search") and "memory_used"
// (Content: the memory count as a bare number, e.g. "9") in particular —
// silently leaked straight into the reply text. Invisible in the normal
// Flutter chat UI (it reads each chunk's FinishReason itself over SSE and
// never concatenates raw chunks into one string), but the WhatsApp
// self-chat assistant drains through exactly this function — every one of
// its replies was arriving with a stray leading "9", "10", or
// "web_searchweb_search" glued onto the front, reported live.
//
// The first Error chunk wins and is returned as-is (already a
// display-ready "⚠️ ..." string, matching every other error path in this
// file) without draining further, mirroring how callLLM/callLLMStream
// treat a stream error as terminal.
func drainToReply(ch <-chan api.StreamChunk) string {
	return drainToReplyWith(ch, nil)
}

// drainToReplyWith is drainToReply with the error text passed through friendly
// first — the non-streaming endpoints hand that string straight to a person, and
// a provider's raw "status 400 … request id …" is not something they can act on.
func drainToReplyWith(ch <-chan api.StreamChunk, friendly func(string) string) string {
	var reply strings.Builder
	for chunk := range ch {
		if chunk.Error != "" {
			if friendly != nil {
				return friendly(chunk.Error)
			}
			return chunk.Error
		}
		if chunk.FinishReason != "" {
			continue
		}
		reply.WriteString(chunk.Content)
	}
	return reply.String()
}

// SendMessage sends a plain-text user message and returns the reply
// (non-streaming, used by POST /api/send).
//
// Routes through the same sendMessageStreamCore/routeStream path
// SendMessageStream uses instead of calling callLLM directly, so agent mode
// applies here too. Before this, SendMessage bypassed routeStream entirely —
// no tool definitions, no agent system prompt — so a tool-requiring message
// sent through this endpoint always got a plain, tool-less reply (the model
// just claiming it had no tools) regardless of whether agent mode was on,
// with no error or indication anything was skipped. This is the same bug
// class routeStream's own doc comment already describes being fixed for the
// image/file *streaming* variants; SendMessage/SendMessageWithImage/
// SendMessageWithFile (their non-streaming counterparts) were the
// remaining unfixed instances. sendMessageStreamCore/finishStream now own
// session recording, memory saving, mood updates, observer/intent
// recording, and title generation as side effects of the drain below — the
// manual duplicates of all of those that used to live in this function are
// gone, not just moved.
func (a *App) SendMessage(userMsg string) string {
	logx.Printf(">> SendMessage: %q", userMsg)
	a.incognitoMu.RLock()
	incog := a.isIncognito
	a.incognitoMu.RUnlock()
	if incog {
		return a.handleIncognito(userMsg, "")
	}

	sm := a.getSessionManager()
	var chatID string
	if sm != nil {
		chatID = sm.GetActiveID()
	}

	release, ok := a.lockChatStream(chatID)
	if !ok {
		return a.busyNotice()
	}
	defer release()

	// An agent chat (one with a ProjectPath) must keep its tool access and
	// bound working directory even when reached via the implicit-active-chat
	// path — same rule SendMessageStreamTo applies for the explicit-chatID
	// path. Without this, the only thing standing between an agent chat and a
	// plain toolless LLM reply is the global agentEnabled toggle, which the
	// Flutter agent screen does not force on when you switch back into an
	// existing agent chat.
	forceAgent := sm != nil && sm.IsAgentChat(chatID)
	ch := a.sendMessageStreamCore(context.Background(), chatID, userMsg, forceAgent)
	return drainToReplyWith(ch, a.FriendlyError)
}

// SendMessageStream sends a user message and streams the reply token by token.
func (a *App) SendMessageStream(ctx context.Context, userMsg string) <-chan api.StreamChunk {
	logx.Printf(">> SendMessageStream: %q", userMsg)

	// Handle skill commands
	sm := a.getSessionManager()
	var skillChatID string
	if sm != nil {
		skillChatID = sm.GetActiveID()
	}
	if ch := a.handleSkillCommand(ctx, skillChatID, userMsg); ch != nil {
		return ch
	}
	if ch := a.handleMemoryCommand(skillChatID, userMsg); ch != nil {
		return ch
	}

	a.incognitoMu.RLock()
	incog := a.isIncognito
	a.incognitoMu.RUnlock()
	if incog {
		if !a.streamMu.TryLock() {
			errCh := make(chan api.StreamChunk, 1)
			errCh <- api.StreamChunk{Error: a.busyNotice(), Done: true}
			close(errCh)
			return errCh
		}
		innerCh := a.handleIncognitoStream(ctx, userMsg, "")
		out := make(chan api.StreamChunk, 128)
		go func() {
			defer close(out)
			defer a.streamMu.Unlock()
			defer recoverPanic("forwardStream")
			forwardStream(ctx, innerCh, out)
		}()
		return out
	}

	// The "searching the web" status (FinishReason:"status", Content:
	// "web_search") used to fire here unconditionally whenever the web-search
	// toggle was on, for every message regardless of whether a search would
	// actually happen — the same "looks like it's searching indiscriminately"
	// problem the routeStream/callWebSearchAgentStream redesign (see that
	// function's doc comment) was built to fix. It now fires precisely, from
	// inside callWebSearchAgentStream's tool-execution callback, only when
	// the model actually decides to call web_search — so it's gone from here.
	return a.sendMessageStreamInner(ctx, userMsg)
}

// routeStream applies skill/agent system-prompt injection to messages and
// dispatches to the agent pipeline, agent+orchestra, or a plain LLM stream,
// based on the current agent-mode/provider/local-model state.
//
// Shared by sendMessageStreamInnerTo, SendMessageWithImageStream and
// SendMessageWithFileStream so an image- or file-attached message gets
// identical agent routing to a plain text one — the image/file streams used
// to build their own message list and call callLLMStream directly, so
// agent tools (file read/write, command execution) silently did not run
// for those message types even with agent mode on.
//
// forceAgent activates tool execution for this call regardless of the
// global agent-mode toggle — set when sessionID is itself an agent chat
// (see SendMessageStreamTo's doc comment).
func (a *App) routeStreamInner(ctx context.Context, messages []api.Message, userMsg, imagePath, filePath, sessionID string, forceAgent bool) <-chan api.StreamChunk {
	ctx = tools.WithCommunicationService(ctx, a)
	a.noteChatTurn()

	// Active-skill instructions are baked into systemPrompt by
	// buildMessagesForSession (helpers.go) itself now, before messages was
	// even built — see that call site's comment for why re-injecting here
	// after the fact (the previous approach) silently missed local-model
	// chats. Re-appending here too would double the instructions for every
	// caller that already goes through buildMessagesForSession (all three
	// real callers of routeStream do).

	// Ambient proactive nudging is skipped entirely in Incognito Mode — same
	// "secure session, nothing persisted, nothing recalled" contract that
	// already keeps saveMemoryAsync/updateMoodAsync out of finishStream's
	// incognito branch. A nudge references a learned habit pulled from
	// persisted state, and checkAmbientNudgeOutcome would persist a
	// confidence adjustment back to it — both are exactly the kind of
	// cross-session leakage Incognito Mode promises not to have.
	a.incognitoMu.RLock()
	incog := a.isIncognito
	a.incognitoMu.RUnlock()

	// Code Mode suppresses every Memo-initiated side call and injection, the
	// proactive nudge (and its LLM call) included.
	code := codeModeActive(ctx)
	if code {
		ctx = tools.WithCommunicationAccess(ctx, false)
	}

	// Independent of memory/RAG (see proactive_ambient.go's package doc
	// comment) — fired before the reply so a stale pending suggestion from
	// several turns ago doesn't linger past this one, but backgrounded since
	// it makes its own LLM call and must not add latency to this turn's
	// actual reply. Gated here (not just inside checkAmbientNudgeOutcome)
	// so a disabled/off/MinimalMode/Code-Mode/incognito setup doesn't pay for
	// a goroutine spawn and a pending.json read on every single message.
	if !incog && !code && a.ambientNudgingActive() {
		goRecover("checkAmbientNudgeOutcome", func() { a.checkAmbientNudgeOutcome(userMsg) })
	}

	var nudge string
	if !incog && !code {
		nudge = a.buildProactiveNudgeBlock(time.Now())
	}
	if nudge != "" {
		for i, msg := range messages {
			if msg.Role == "system" {
				if content, ok := msg.Content.(string); ok {
					messages[i].Content = content + nudge
				}
				break
			}
		}
	}

	minimal := a.identity != nil && a.identity.GetMinimalMode()
	a.agentMu.RLock()
	agentActive := a.agentEnabled && !minimal
	a.agentMu.RUnlock()
	if forceAgent || code {
		// Code Mode is a coding preset — the tool loop is the whole point.
		agentActive = true
	}

	// Explicit picture requests keep the image path. Ordinary questions on
	// a subscription image model use a private chat router from that account.
	// Other image providers retain their explicitly selected image behavior.
	imageOnlyModel := false
	if router, activeName, _ := a.ensureProviderRouter(); activeName != "" && router != nil {
		if _, _, ok := a.imageRoute(ctx, router); ok {
			imageOnlyModel = true
			if cfg, found := a.providerConfigByName(activeName); found && isSubsMarker(cfg) &&
				!imageForced(ctx) && (code || classifyImageIntent(userMsg, len(imageInputsFromMessages(messages)) > 0) == imageIntentNone) {
				routed, err := a.routeSubscriptionText(ctx, cfg)
				if err != nil {
					return a.subscriptionTextRouteError(ctx, err, userMsg, sessionID)
				}
				ctx = routed
				imageOnlyModel = false
			} else {
				agentActive = false
			}
		}
	}

	// A picture asked for in words ("draw a cat", "make this photo black and
	// white") goes to an image model for this one turn — the chat's own model is
	// left alone (image_route.go). Decided before the agent prompt is appended so
	// an image prompt isn't padded with tool instructions.
	if !imageOnlyModel {
		if ch, ok := a.autoRouteImageTurn(ctx, messages, userMsg, sessionID); ok {
			return activityRelay(ch)
		}
	}

	if agentActive && !forceAgent && !code && taskRunConfigFromCtx(ctx) == nil && imagePath == "" && filePath == "" {
		agentActive = a.decisionAllows(ctx, agentDecisionPrompt, agentDecisionInput(messages, userMsg))
	}

	var channelTools []string
	if !minimal {
		channelTools = a.communicationToolNames(ctx)
	}
	if !code && len(channelTools) > 0 {
		for i, msg := range messages {
			if msg.Role == "system" {
				if content, ok := msg.Content.(string); ok {
					messages[i].Content = content + "\n" + communicationSystemPrompt
				}
				break
			}
		}
	}
	if agentActive {
		ctx = a.withDecisionReview(ctx, userMsg)
		onDemand := a.onDemandToolsActive(ctx) && a.compactTurnWindow(ctx) == 0
		for i, msg := range messages {
			if msg.Role == "system" {
				if content, ok := msg.Content.(string); ok {
					if code {
						messages[i].Content = content + buildCodeAgentSystemPrompt()
					} else {
						messages[i].Content = content + buildAgentSystemPrompt()
					}
					if onDemand {
						messages[i].Content = messages[i].Content.(string) + "\n" + identity.HybridAgentRule
					}
				}
				break
			}
		}
	}

	orchestraEnabled := subscriptionTextRouteFromCtx(ctx) == nil && a.orchestraConductor != nil && a.orchestraConductor.Config().Enabled
	localModelRunning := a.llamaServer != nil && a.llamaServer.IsRunning()

	a.providerMu.RLock()
	hasProvider := a.activeProviderName != ""
	a.providerMu.RUnlock()

	// Native messaging is available in ordinary chat without exposing a shell.
	// Reuse the existing event/permission SSE path so frontend approvals work.
	if !agentActive && !code && !imageOnlyModel && imagePath == "" && filePath == "" && len(channelTools) > 0 && a.agentExecutor != nil && (hasProvider || localModelRunning) {
		channelTools = append(channelTools, "get_calendar_events")
		if a.GetWebSearchEnabled() && !a.identity.GetMinimalMode() {
			channelTools = append(channelTools, "web_search", "fetch_page")
		}
		return a.callAgentStream(agent.WithToolScope(ctx, channelTools), messages, userMsg, sessionID)
	}

	// A hosted-provider plain chat reads the calendar through a tool the model
	// calls only when the message needs it, in any language. buildMessagesForSession
	// skips its injected block under the same calendarViaTool test. An attached
	// image/file or an image-only model never reaches here, so those turns see no
	// calendar — rare enough not to carry the block for.
	if !agentActive && !imageOnlyModel && imagePath == "" && filePath == "" && a.calendarViaTool(ctx, sessionID) {
		return a.callAgentStream(agent.WithToolScope(ctx, []string{"get_calendar_events"}), messages, userMsg, sessionID)
	}

	if agentActive && (hasProvider || localModelRunning) {
		if orchestraEnabled {
			a.observerRecorder.RecordOrchestraRun(userMsg)
			return a.callAgentWithOrchestra(ctx, messages, userMsg, sessionID)
		}
		a.observerRecorder.RecordAgentRun(userMsg)
		return a.callAgentStream(ctx, messages, userMsg, sessionID)
	}

	// Non-agent "web search mode": route through the same native
	// tool-calling machinery as agent mode, but scoped to just the
	// web_search tool (see callWebSearchAgentStream's doc comment) instead
	// of blindly injecting search results into every message. Excluded when
	// orchestraEnabled — the conductor's own single-completion RunSingle
	// path (callLLMStream's orchestra branch) has no tool-calling support to
	// plug this into; that combination simply gets no web search, same as
	// it would with agent mode off and web search off. Also excluded under
	// MinimalMode: buildMessagesForSession used to gate the old blind
	// injection behind `!a.identity.GetMinimalMode()` (still does, for
	// mood) precisely because Minimal Mode's whole promise is "zero
	// injection beyond memory" — a tool definition riding along in the
	// request is the same category of overhead as the old injected results
	// text, so it must be gated the same way here now that the decision
	// lives in routeStream instead of buildMessagesForSession.
	if a.GetWebSearchEnabled() && !orchestraEnabled && !imageOnlyModel && !a.identity.GetMinimalMode() && (hasProvider || localModelRunning) {
		return a.callWebSearchAgentStream(ctx, messages, userMsg, sessionID)
	}
	return activityRelay(a.callLLMStream(ctx, messages, userMsg, imagePath, filePath, sessionID))
}

// sendMessageStreamInner is the core of SendMessageStream: it records the
// message, builds the prompt (including any web-search context), and
// dispatches to the agent, orchestra, or plain LLM stream — always against
// whatever chat is currently active.
func (a *App) sendMessageStreamInner(ctx context.Context, userMsg string) <-chan api.StreamChunk {
	sm := a.getSessionManager()
	var chatID string
	if sm != nil {
		chatID = sm.GetActiveID()
	}
	// Mirror SendMessageStreamTo: an agent chat (ProjectPath set) keeps tool
	// access + its bound working directory here too, not just on the
	// explicit-chatID path. Flutter normally sends chat_id (so the request
	// lands on SendMessageStreamTo), but any send that reaches here without
	// one — activeChatIdProvider still resolving to null, an older client —
	// used to silently drop to a plain toolless reply unless the global
	// agentEnabled flag happened to be on.
	forceAgent := sm != nil && sm.IsAgentChat(chatID)
	return a.sendMessageStreamInnerTo(ctx, chatID, userMsg, forceAgent)
}

// SendMessageStreamTo is the explicit-chatID counterpart to
// SendMessageStream: it sends userMsg into chatID's own history and streams
// the reply, without reading or touching which chat is globally "active".
//
// This is the public API docs/plans/PLAN_chatid_refactor.md's Faz 3 needed
// so a caller like the task loop (internal/app/tasklist.go) no longer has
// to SwitchChat + force the global agent-mode flag on and back off around
// every call — a pattern that raced a concurrent user-driven chat switch or
// manual agent-mode toggle. Tool execution is active for this one call if chatID
// itself is an agent chat (sm.IsAgentChat — true for every task-loop and
// CLI-created chat), regardless of the global agent-mode toggle's current
// state, so no shared flag needs to move at all.
func (a *App) SendMessageStreamTo(ctx context.Context, chatID, userMsg string) <-chan api.StreamChunk {
	logx.Printf(">> SendMessageStreamTo(%s): %q", chatID, userMsg)
	sm := a.getSessionManager()
	if sm == nil || !sm.SessionExists(chatID) {
		errCh := make(chan api.StreamChunk, 1)
		errCh <- api.StreamChunk{Error: fmt.Sprintf(a.t("sohbet bulunamadı: %s", "chat not found: %s"), chatID), Done: true}
		close(errCh)
		return errCh
	}
	if ch := a.handleSkillCommand(ctx, chatID, userMsg); ch != nil {
		return ch
	}
	if ch := a.handleMemoryCommand(chatID, userMsg); ch != nil {
		return ch
	}
	return a.sendMessageStreamInnerTo(ctx, chatID, userMsg, sm.IsAgentChat(chatID))
}

// SendMessageStreamToAsAgent mirrors SendMessageStreamTo but always forces
// agent-tool access for this one call, independent of chatID's own
// IsAgentChat status and the global agent-mode toggle (a.agentEnabled).
//
// Used by WhatsApp/Telegram self-chat (handleWhatsAppSelfChatMessage/
// handleTelegramMessage) — those sessions are created via
// sessions.Manager.NewBackgroundChat specifically so they never hijack the
// user's actual active chat (see that method's own doc comment), but
// NewBackgroundChat never sets ProjectPath, so IsAgentChat is always false
// for them and plain SendMessageStreamTo falls back to the *global*
// agentEnabled flag — off by default, and self-chat has no UI toggle for it
// at all short of the /agent on command. Found live: a user asked their
// WhatsApp self-chat to create a recurring routine and got a generic "I
// can't do that yet" reply — the create_routine/list_routines/
// cancel_routine/whatsapp_send/web_search tools all genuinely were not on
// the table for that turn, since agentActive was false in routeStream. The
// intended safety boundary for self-chat's tool access is /auto-perm's
// permission-asking flow (see selfchat_permission.go), not a second,
// easy-to-forget "is agent mode nominally on" gate on top of it — matching
// runAgentRoutine's own forceAgent=true call into sendMessageStreamCore for
// the same underlying reason.
func (a *App) SendMessageStreamToAsAgent(ctx context.Context, chatID, userMsg string) <-chan api.StreamChunk {
	logx.Printf(">> SendMessageStreamToAsAgent(%s): %q", chatID, userMsg)
	sm := a.getSessionManager()
	if sm == nil || !sm.SessionExists(chatID) {
		errCh := make(chan api.StreamChunk, 1)
		errCh <- api.StreamChunk{Error: fmt.Sprintf(a.t("sohbet bulunamadı: %s", "chat not found: %s"), chatID), Done: true}
		close(errCh)
		return errCh
	}
	if ch := a.handleSkillCommand(ctx, chatID, userMsg); ch != nil {
		return ch
	}
	if ch := a.handleMemoryCommand(chatID, userMsg); ch != nil {
		return ch
	}
	return a.sendMessageStreamInnerTo(ctx, chatID, userMsg, true)
}

// sendMessageStreamInnerTo is the shared core behind sendMessageStreamInner
// and SendMessageStreamTo. forceAgent activates tool execution for this
// call regardless of the global agent-mode toggle — see SendMessageStreamTo's
// doc comment for why.
func (a *App) sendMessageStreamInnerTo(ctx context.Context, chatID, userMsg string, forceAgent bool) <-chan api.StreamChunk {
	if a.chatSubAgents != nil && ctx.Value(chatTurnQueuedKey{}) != true {
		return a.queueChatAgentTurn(ctx, chatID, userMsg, forceAgent)
	}
	// Serialise per chat, not globally (v4.6.0 Faz A, chat_locks.go): a second
	// stream in the *same* chat is rejected so two turns can't interleave
	// user/user/assistant/assistant into one history, but a stream in a
	// different chat — the user typing while a Self-Driving task runs in its
	// own chat, a Telegram reply — never has to wait.
	// ...except for a Self-Driving worker turn (withChatLockWait), which
	// queues behind the in-flight turn instead of being rejected — see that
	// function's doc comment for why an unattended turn must not fail fast.
	lockChatID := a.resolveChatID(chatID)
	var (
		release func()
		ok      bool
	)
	if chatLockWaitEnabled(ctx) {
		release, ok = a.lockChatStreamWait(ctx, lockChatID)
	} else {
		release, ok = a.lockChatStream(lockChatID)
	}
	if !ok {
		errCh := make(chan api.StreamChunk, 1)
		errCh <- api.StreamChunk{Error: a.busyNotice(), Done: true}
		close(errCh)
		return errCh
	}

	innerCh, ok := a.runLockedAutoRouteSetup(ctx, "sendMessageStreamInnerTo/setup", release, func() <-chan api.StreamChunk {
		return a.sendMessageStreamCore(ctx, chatID, userMsg, forceAgent)
	})
	if !ok {
		errCh := make(chan api.StreamChunk, 1)
		errCh <- api.StreamChunk{Error: a.busyNotice(), Done: true}
		close(errCh)
		return errCh
	}

	// Wrap the inner channel so the lock is released when the stream completes.
	out := make(chan api.StreamChunk, 128)
	go func() {
		defer close(out)
		defer release()
		defer recoverPanic("forwardStream")
		forwardStreamReleasing(ctx, innerCh, out, release)
	}()
	return out
}

// sendMessageStreamCore does the actual routing/streaming work for chatID.
// Callers must already hold the relevant stream lock and are responsible for
// releasing it once the returned channel is fully drained (or abandoned):
// sendMessageStreamInnerTo's async forwarding goroutine holds the per-chat
// lock (chat_locks.go), and runAgentRoutine's synchronous drain holds the
// global streamMu write lock for its whole call so an unattended routine's
// auto-permission scoping can't leak into a concurrent interactive stream —
// see runAgentRoutine's doc comment.
func (a *App) sendMessageStreamCore(ctx context.Context, chatID, userMsg string, forceAgent bool) <-chan api.StreamChunk {
	// "Remember that …" / "forget …" in plain words, and the answer to "which
	// of these?" (memory_plain.go).
	var answered <-chan api.StreamChunk
	if ctx, answered = a.memoryRequestForTurn(ctx, chatID, userMsg); answered != nil {
		return answered
	}
	a.observerRecorder.RecordMessage(userMsg)

	// Code Mode: a coding-tuned preset resolved per chat. Attached to ctx here
	// so buildMessagesForSession / routeStream / finishStream can all consult
	// it without a new parameter on each (same idiom as taskMemoryDisabled).
	codeMode := a.resolveCodeMode(chatID)
	if codeMode {
		ctx = withCodeMode(ctx)

		// One-shot check: is this message answering the "move to build/auto?"
		// question the model asked after saving a plan (plan sub-mode,
		// save_code_plan succeeded, global auto-permission was off — see
		// callAgentStream's chaining logic)? AwaitingPlanDecision is set
		// exactly once per plan and always cleared here regardless of
		// whether this message matched, so it never lingers past the very
		// next message in the chat.
		if sm := a.getSessionManager(); sm != nil && sm.GetAwaitingPlanDecision(chatID) {
			if newMode, matched := classifyPlanDecisionReply(userMsg); matched {
				if err := sm.SetCodeSubMode(chatID, newMode); err != nil {
					logx.Printf("CODE-SUBMODE: SetCodeSubMode(%s, %s) after plan decision: %v", chatID, newMode, err)
				}
			}
			if err := sm.SetAwaitingPlanDecision(chatID, false); err != nil {
				logx.Printf("CODE-SUBMODE: clear AwaitingPlanDecision(%s): %v", chatID, err)
			}
		}

		ctx = withCodeSubMode(ctx, a.resolveCodeSubMode(chatID))
	}

	// Intent extraction (calendar/habit detection) can fire its own LLM call
	// on the shared local inference slot, competing with this turn's reply.
	// Minimal Mode and Code Mode both promise "no Memo-initiated side work".
	if (a.identity == nil || !a.identity.GetMinimalMode()) && !codeMode {
		goRecover("processMessageIntent", func() { a.processMessageIntent(userMsg, "chat", "", time.Now()) })
	}

	sm := a.getSessionManager()
	var memUsed int
	var routeErr error
	ctx, routeErr = a.prepareAutoRoute(ctx, chatID, userMsg, false, forceAgent)
	if routeErr != nil {
		return a.subscriptionTextRouteError(ctx, routeErr, userMsg, chatID)
	}
	// A skill the message calls is switched on for this chat BEFORE the prompt
	// is built, so the turn it was called in already carries its instructions.
	var skillUses []skillUse
	ctx, skillUses = a.skillsForTurn(ctx, chatID, userMsg)
	messages := a.buildMessagesForSession(ctx, chatID, userMsg, nil, &memUsed)
	if sm != nil {
		sm.AddMessageToSession(chatID, "user", userMsg, "", "")
	}
	// Carried via ctx (rather than adding a parameter to routeStream/
	// callLLMStream/callAgentStream, which ctx already threads through
	// unchanged) so finishStream can pick it up and attach it to the
	// saved assistant reply without every intermediate function needing
	// to know or forward it — see memoryUsedCtxKey's doc comment.
	if memUsed > 0 {
		ctx = context.WithValue(ctx, memoryUsedCtxKey{}, memUsed)
	}

	inner := a.routeStream(ctx, messages, userMsg, "", "", chatID, forceAgent)
	// "Using skill X" goes out ahead of everything else the turn streams.
	inner = prependChunks(ctx, inner, skillNoticeChunks(skillUses))
	if memUsed <= 0 {
		return inner
	}
	// A live counterpart to the ctx-carried value above: that one only
	// reaches the *persisted* session (read back on the next chat load),
	// same as how a tool-call's agent_event chunks are what let its badge
	// render immediately in the still-open chat rather than only after a
	// reload — same "status chunk ahead of the real content" shape as the
	// web_search indicator in SendMessageStream, just with
	// finishReason=="memory_used" as the discriminator instead.
	out := make(chan api.StreamChunk, 128)
	go func() {
		defer close(out)
		defer recoverPanic("sendMessageStreamCore/memory_used")
		trySend(ctx, out, api.StreamChunk{FinishReason: "memory_used", Content: strconv.Itoa(memUsed)})
		forwardStream(ctx, inner, out)
	}()
	return out
}

// SendMessageWithImageStream sends a user message together with an image file.
func (a *App) SendMessageWithImageStream(ctx context.Context, userMsg string, imagePath string) <-chan api.StreamChunk {
	logx.Printf(">> VisionStream: %q with image %s", userMsg, imagePath)

	imgData, err := readImageFile(imagePath)
	if err != nil {
		ch := make(chan api.StreamChunk, 1)
		ch <- api.StreamChunk{Error: "⚠️ Cannot read image: " + err.Error(), Done: true}
		close(ch)
		return ch
	}
	return a.SendMessageWithImageDataStream(ctx, userMsg, imagePath, imgData)
}

// SendMessageWithImageDataStream is SendMessageWithImageStream for a picture that
// is already in memory — the upload handlers use it so a picture a person sends
// never touches the disk in the clear (not even in the OS temp directory for the
// length of the turn): the only copy written is the sealed one persistChatImage
// keeps. name is the uploaded file's name (its extension names the stored copy).
func (a *App) SendMessageWithImageDataStream(ctx context.Context, userMsg string, name string, imgData []byte) <-chan api.StreamChunk {
	imagePath := name
	mime := detectMime(imagePath, imgData)
	b64 := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(imgData)

	a.incognitoMu.RLock()
	incog := a.isIncognito
	a.incognitoMu.RUnlock()
	if incog {
		if !a.streamMu.TryLock() {
			return busyStreamChan(a.busyNotice())
		}
		innerCh := a.handleIncognitoStream(ctx, userMsg, b64)
		out := make(chan api.StreamChunk, 128)
		go func() {
			defer close(out)
			defer a.streamMu.Unlock()
			defer recoverPanic("forwardStream")
			forwardStream(ctx, innerCh, out)
		}()
		return out
	}

	// Captured once, up front — see the matching comment in
	// sendMessageStreamInner (BUG-H1).
	sm := a.getSessionManager()
	var chatID string
	if sm != nil {
		chatID = sm.GetActiveID()
	}

	start := func(ctx context.Context) <-chan api.StreamChunk {
		release, ok := a.lockAttachmentChatStream(ctx, chatID)
		if !ok {
			return busyStreamChan(a.busyNotice())
		}

		innerCh, ok := a.runLockedAutoRouteSetup(ctx, "SendMessageWithImageStream/setup", release, func() <-chan api.StreamChunk {
			// buildMessagesForSession (not a hand-rolled system+history+user list) so
			// image messages get the same mood directive, web search context, and
			// token-aware history truncation as plain text ones — the manual
			// construction this replaced skipped all three (BUG-QL5).
			var routeErr error
			ctx, routeErr = a.prepareAutoRoute(ctx, chatID, userMsg, true, false)
			if routeErr != nil {
				return a.subscriptionTextRouteError(ctx, routeErr, userMsg, chatID)
			}
			msgs := a.buildMessagesForSession(ctx, chatID, userMsg, []string{b64}, nil)
			stored := persistChatImage(imagePath, imgData)
			if sm != nil {
				sm.AddMessageToSession(chatID, "user", userMsg, stored, "")
			}
			return a.routeStream(ctx, msgs, userMsg, stored, "", chatID, false)
		})
		if !ok {
			return busyStreamChan(a.busyNotice())
		}

		out := make(chan api.StreamChunk, 128)
		go func() {
			defer close(out)
			defer release()
			defer recoverPanic("forwardStream")
			forwardStreamReleasing(ctx, innerCh, out, release)
		}()
		return out
	}
	if a.chatSubAgents != nil {
		// The caller may release/reuse its upload buffer once this returns.
		// Preserve the exact picture encoded above until the queued turn persists it.
		imgData = append([]byte(nil), imgData...)
		return a.queueChatStream(ctx, chatID, start)
	}
	return start(ctx)
}

// SendMessageWithFileStream attaches a file's content to the message.
func (a *App) SendMessageWithFileStream(ctx context.Context, userMsg string, filePath string) <-chan api.StreamChunk {
	logx.Printf(">> FileStream: %q with %s", userMsg, filePath)

	content, err := os.ReadFile(filePath)
	if err != nil {
		ch := make(chan api.StreamChunk, 1)
		ch <- api.StreamChunk{Error: "⚠️ Cannot read file: " + err.Error(), Done: true}
		close(ch)
		return ch
	}

	fileName := filepath.Base(filePath)
	fileContent := string(content)
	if len(fileContent) > 10000 {
		fileContent = fileContent[:10000] + "\n\n... (truncated, file too large)"
	}

	combined := fmt.Sprintf("%s\n\n--- File: %s ---\n%s", userMsg, fileName, fileContent)

	a.incognitoMu.RLock()
	incog := a.isIncognito
	a.incognitoMu.RUnlock()
	if incog {
		if !a.streamMu.TryLock() {
			return busyStreamChan(a.busyNotice())
		}
		innerCh := a.handleIncognitoStream(ctx, combined, "")
		out := make(chan api.StreamChunk, 128)
		go func() {
			defer close(out)
			defer a.streamMu.Unlock()
			defer recoverPanic("forwardStream")
			forwardStream(ctx, innerCh, out)
		}()
		return out
	}

	// Captured once, up front — see the matching comment in
	// sendMessageStreamInner (BUG-H1).
	sm := a.getSessionManager()
	var chatID string
	if sm != nil {
		chatID = sm.GetActiveID()
	}

	start := func(ctx context.Context) <-chan api.StreamChunk {
		release, ok := a.lockAttachmentChatStream(ctx, chatID)
		if !ok {
			return busyStreamChan(a.busyNotice())
		}

		innerCh, ok := a.runLockedAutoRouteSetup(ctx, "SendMessageWithFileStream/setup", release, func() <-chan api.StreamChunk {
			var routeErr error
			ctx, routeErr = a.prepareAutoRoute(ctx, chatID, combined, false, false)
			if routeErr != nil {
				return a.subscriptionTextRouteError(ctx, routeErr, combined, chatID)
			}
			messages := a.buildMessagesForSession(ctx, chatID, combined, nil, nil)
			if sm != nil {
				sm.AddMessageToSession(chatID, "user", userMsg, "", filePath)
			}
			return a.routeStream(ctx, messages, userMsg, "", filePath, chatID, false)
		})
		if !ok {
			return busyStreamChan(a.busyNotice())
		}

		out := make(chan api.StreamChunk, 128)
		go func() {
			defer close(out)
			defer release()
			defer recoverPanic("forwardStream")
			forwardStreamReleasing(ctx, innerCh, out, release)
		}()
		return out
	}
	if a.chatSubAgents != nil {
		return a.queueChatStream(ctx, chatID, start)
	}
	return start(ctx)
}

func (a *App) handleIncognitoStream(ctx context.Context, userMsg string, b64 string) <-chan api.StreamChunk {
	var routeErr error
	ctx, routeErr = a.prepareAutoRoute(ctx, "", userMsg, b64 != "", false)
	if routeErr != nil {
		return a.subscriptionTextRouteError(ctx, routeErr, userMsg, "")
	}
	a.incognitoMu.Lock()
	if b64 != "" {
		a.incognitoMessages = append(a.incognitoMessages, api.NewMultimodalMessage("user", userMsg, b64))
	} else {
		a.incognitoMessages = append(a.incognitoMessages, api.NewTextMessage("user", userMsg))
	}
	msgs := []api.Message{api.NewTextMessage("system", a.cfg.Identity.IncognitoPrompt)}
	msgs = append(msgs, a.incognitoMessages...)
	a.incognitoMu.Unlock()

	return a.relayModelRoute(ctx, activityRelay(a.callLLMStream(ctx, msgs, userMsg, "", "", "")))
}

// SendMessageWithImage sends a vision message (non-streaming). Same
// SendMessageStream/routeStream routing as SendMessage — see its doc
// comment for why this replaced a direct callLLM call (this function had
// the identical agent-skipping bug).
func (a *App) SendMessageWithImage(userMsg string, imagePath string) string {
	logx.Printf(">> Vision: %q with image %s", userMsg, imagePath)

	imgData, err := readImageFile(imagePath)
	if err != nil {
		return "⚠️ Cannot read image: " + err.Error()
	}
	return a.SendMessageWithImageData(userMsg, imagePath, imgData)
}

// SendMessageWithImageData is SendMessageWithImage for a picture already in memory
// (see SendMessageWithImageDataStream for why).
func (a *App) SendMessageWithImageData(userMsg string, name string, imgData []byte) string {
	imagePath := name
	mime := detectMime(imagePath, imgData)
	b64 := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(imgData)

	a.incognitoMu.RLock()
	incog := a.isIncognito
	a.incognitoMu.RUnlock()
	if incog {
		return a.handleIncognito(userMsg, b64)
	}

	sm := a.getSessionManager()
	var chatID string
	if sm != nil {
		chatID = sm.GetActiveID()
	}

	release, ok := a.lockChatStream(chatID)
	if !ok {
		return a.busyNotice()
	}
	defer release()

	ctx, routeErr := a.prepareAutoRoute(context.Background(), chatID, userMsg, true, false)
	if routeErr != nil {
		return "⚠️ " + routeErr.Error()
	}
	msgs := a.buildMessagesForSession(ctx, chatID, userMsg, []string{b64}, nil)
	stored := persistChatImage(imagePath, imgData)
	if sm != nil {
		sm.AddMessageToSession(chatID, "user", userMsg, stored, "")
	}

	ch := a.routeStream(ctx, msgs, userMsg, stored, "", chatID, false)
	reply := drainToReplyWith(ch, a.FriendlyError)

	// Cosmetic only: finishStream (inside the drain above) already recorded
	// the raw reply to session history/memory before this substitution runs,
	// same trade-off the streaming vision path (SendMessageWithImageStream)
	// already has — it never had this substitution at all.
	if strings.Contains(reply, "image input is not supported") || strings.Contains(reply, "mmproj") {
		reply = a.t("⚠️ Bu model görsel/resim desteklemiyor. Resim gönderebilmek için vision destekli bir model kullanmalısınız (örn: LLaVA, BakLLaVA, Llama Vision gibi).", "⚠️ This model does not support image input. Use a vision-capable model to send images (e.g. LLaVA, BakLLaVA, Llama Vision).")
	}
	return reply
}

// SendMessageWithFile sends a file-attached message (non-streaming). Same
// SendMessageStream/routeStream routing as SendMessage — see its doc
// comment for why this replaced a direct callLLM call (this function had
// the identical agent-skipping bug).
func (a *App) SendMessageWithFile(userMsg string, filePath string) string {
	logx.Printf(">> File: %q with %s", userMsg, filePath)

	content, err := os.ReadFile(filePath)
	if err != nil {
		return "⚠️ Cannot read file: " + err.Error()
	}

	fileName := filepath.Base(filePath)
	fileContent := string(content)

	if len(fileContent) > 10000 {
		fileContent = fileContent[:10000] + "\n\n... (truncated, file too large)"
	}

	combined := fmt.Sprintf("%s\n\n--- File: %s ---\n%s", userMsg, fileName, fileContent)

	a.incognitoMu.RLock()
	incog := a.isIncognito
	a.incognitoMu.RUnlock()
	if incog {
		return a.handleIncognito(combined, "")
	}

	sm := a.getSessionManager()
	var chatID string
	if sm != nil {
		chatID = sm.GetActiveID()
	}

	release, ok := a.lockChatStream(chatID)
	if !ok {
		return a.busyNotice()
	}
	defer release()

	ctx, routeErr := a.prepareAutoRoute(context.Background(), chatID, combined, false, false)
	if routeErr != nil {
		return "⚠️ " + routeErr.Error()
	}
	messages := a.buildMessagesForSession(ctx, chatID, combined, nil, nil)
	if sm != nil {
		sm.AddMessageToSession(chatID, "user", userMsg, "", filePath)
	}

	ch := a.routeStream(ctx, messages, userMsg, "", filePath, chatID, false)
	return drainToReplyWith(ch, a.FriendlyError)
}

// updateMoodAsync duygu skorunu arka planda asenkron günceller.
func (a *App) updateMoodAsync(userMsg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	scorer := moodpkg.NewScorer(func(ctx context.Context, sys, user string) (string, error) {
		msgs := []api.Message{
			api.NewTextMessage("system", sys),
			api.NewTextMessage("user", user),
		}
		return a.callLLM(ctx, msgs, categoryMood), nil
	})

	iAnlik := scorer.Score(ctx, userMsg)
	if err := a.mood.Update(ctx, iAnlik); err != nil {
		logx.Printf("mood.Update: %v", err)
	}
}

// Agent system prompt, in pieces so a Code Mode turn can leave out the parts
// that are about the friend-AI side of Memo (memory, calendar) and swap the
// generic work rules for code-specific ones. The ordinary agent prompt is the
// same bytes as before: head + work + efficiency + tool format + memory/
// calendar + tasks.
const (
	agentPromptHead = `

## Çalışma Modu: Kodlama Ajanı

Şu anda dosya okuma/yazma/düzenleme ve terminal komutu çalıştırma yetkisine sahip bir
kodlama ajanı olarak çalışıyorsun. Aşağıdaki kurallara uy:

`
	agentPromptWork = `### Çalışma Sırası
1. **Önce oku, sonra yaz.** Mevcut dosyaları ve proje yapısını anlamadan kod yazma.
2. **Plan yap.** Neyi nasıl yapacağını adım adım düşün, sonra uygula.
3. **Kullanıcı ne dediyse onu kullan.** "Go ile yap" dediyse Go, "Python" dediyse Python.
   Kendi kafana göre dil/framework değiştirme.
4. **Her adımda test et.** Kod yazdıktan sonra derle/çalıştır, hata varsa düzelt.
5. **İşin bitince özet geç.** Ne yaptığını, nereye yazdığını kısaca söyle.

`
	agentPromptEfficiency = `### Verimlilik
- Gereksiz araç çağrısı yapma. Bir kere okumak yeterliyse 5 kere okuma.
- Aynı dosyayı art arda okumak yerine içeriği aklında tut.
- Uzun işleri parçalara böl, her parçayı tamamla, sonra devam et.
- Bütün araçları aynı anda kullanman gerekmiyor — sadece ihtiyacın olanı kullan.

`
	// agentPromptNarration: some models (Gemini through a subscription, most
	// small ones) call tools in silence unless told otherwise, and the person
	// watching a long coding turn then sees nothing but a growing list of
	// commands. Claude and GPT narrate on their own; this asks the rest to.
	agentPromptNarration = `### İlerlemeyi Anlat
- Araç çağırmadan ÖNCE tek kısa cümleyle ne yapacağını yaz ("Önce testlere bakıyorum.",
  "Yapılandırma dosyasını okuyorum."). Sessizce arka arkaya araç çağırma: kullanıcı ne
  yaptığını ekranda canlı olarak okuyor.
- Sonuçlara baktıktan sonra bulduğunu bir cümleyle söyle, sonra devam et.
- Bu cümleler kısa kalsın; uzun açıklamayı iş bitince ver.

`
	agentPromptToolFormat = `### Araç Çağırma Biçimi
- Bir araç çağırmak istediğinde SADECE sana verilen gerçek tool-calling mekanizmasını kullan.
  Asla "<function_calls>", "<invoke>" gibi metin/XML etiketleri kendi cevabına yazma — bunlar
  gerçek bir çağrı OLUŞTURMAZ, sadece kullanıcıya anlamsız, çalışmayan metin olarak görünür.
  Gerçek bir araç kullanmak istiyorsan platformun sana sağladığı yapılandırılmış çağrı
  mekanizmasını kullan; emin değilsen araç çağırma, sadece düz metinle cevap ver.

`
	agentPromptMemoryCalendar = `### Hafıza Hakkında
- Hafızan zaten bu sistem promptunun içinde, kullanıcıyla ilgili geçmiş konuşmalardan
  derlenmiş düz metin olarak SANA VERİLMİŞ durumda ("relevant memories" başlıklı bölüm).
  Kullanıcı hakkında bir şey (isim, doğum günü, tercih, vs.) hatırlayıp hatırlamadığını
  kontrol etmek için ASLA read_file/list_directory/search gibi bir dosya aracı çağırma —
  "memory.json" veya benzeri bir hafıza dosyası diskte YOK (gerçek hafıza SQLite veritabanında
  tutuluyor, senin erişimin olmayan bir yerde). O bölümde bir bilgi geçmiyorsa hatırlamıyorsundur,
  bunu kontrol etmek için dosya sistemine bakmana gerek yok.
- Aynı şekilde, hatırlaman gerektiğinde HİÇBİR ZAMAN kendi başına bir dosyaya (ör. "memory.json"
  gibi uydurma bir dosya) yazarak "hatırlamaya" çalışma. Hafıza kaydı tamamen otomatik ve arka
  planda hallediliyor — konuşmadan sonra sistem, kalıcı bilgileri kendisi tespit edip kaydediyor.
  Dosya okuma/yazma araçlarını hafıza amacıyla asla kullanma.
- Kullanıcı senden açıkça bir şeyi hatırlamanı isterse remember_fact aracını kullan. Bir şeyi unutmanı
  isterse forget_memory aracını çağır, verdiği listeyi aynen göster ve hangisinin silineceğini sor;
  silmeyi kullanıcının cevabı yapar. Kendin silemezsin, "sildim" ya da "unuttum" deme.

### Takvim Hakkında
- Kullanıcı "takvimimde ne var", "bu hafta ne yapacağım" gibi bir şey sorduğunda hafızandan/RAG'dan
  TAHMİN ETME — gerçek, kaydedilmiş etkinlikleri okumak için get_calendar_events aracını çağır.
  Bu, gerçekten kaydedilmiş bir etkinlik ile sadece sohbette bahsedilmiş ama hiç kaydedilmemiş bir
  şeyi birbirine karıştırmanı engeller.

`
)

// agentPromptTasks is the Self-Driving / Task.md section; it needs the
// taskloop schema, so it is built at call time.
func agentPromptTasks() string {
	return `### Otonom Görev Döngüsü (Self-Driving)
- Bir "Task.md" dosyası (onay kutulu maddeler: "- [ ]") söz konusuysa ve kullanıcı "şuna başla",
  "bu listeyi çalıştır", "otonom yap", "kendi kendine ilerlet" gibi bir şey diyorsa: maddeleri
  tek tek sen elle yapma — start_self_driving_task aracını çağır. Bu araç, planlama fazı, madde
  başına sağlayıcı/model seçimi, hız-limiti bekleme ve alt-ajan (bir yazar + paralel salt-okuyucu)
  desteğiyle bir görev döngüsü kurar; ilerlemeyi Task.md'deki kutulara "[x]" olarak yansıtır.
- Görev bu sohbete bağlanır ve arka planda çalışır. Kullanıcı "görev durumu", "ne durumda", "hangi
  maddedesin", "bitti mi" diye sorduğunda ASLA uydurma — get_task_status aracını çağır. Araç
  "çalışan görev yok" derse aynen öyle söyle; boş bir Task.md görüp "hiçbir şey olmadı / sağlayıcı
  yok / dosyalar oluşmadı" gibi bir başarısızlık anlatısı KURMA.
- Bu görevi bu sohbetten DURAKLATIP SÜRDÜREBİLİRSİN. Kullanıcı görevi kastederek "dur", "duraklat",
  "bekle", "stop" dediğinde pause_task; "devam", "devam et", "kaldığın yerden devam et", "continue"
  dediğinde ya da açıkça sürmesini istediğinde resume_task çağır. Duraklatmadayken kullanıcının
  yazdığı gerçek talimatlar bir sonraki adıma otomatik iletilir — sen sadece aracı çağır.
- Ayrıntılı kontroller (madde atlama vb.) Görevler sekmesindedir (Telegram/WhatsApp'ta task_list /
  task_change ile).
- start_self_driving_task yalnızca bir Ajan sohbetinden (bir proje klasörüne bağlı) çalışır; sohbet
  ajan sohbeti değilse araç bunu söyleyip hata döndürür, sen de kullanıcıya Ajan sekmesinden proje
  bağlamasını söyle.

### Task.md Yazma / Düzenleme
- Kullanıcı "benimle bir Task.md hazırla", "bu işi maddelere böl", "Task.md'ye şu maddeyi ekle",
  "3. maddeyi ikiye böl" gibi bir şey dediğinde dosyayı elle write_file ile uydurma —
  create_task_md / edit_task_md araçlarını kullan. Önce sohbette hedefi ve ayrık, tek tek
  doğrulanabilir teslimatları netleştir, sonra create_task_md'yi çağır.
- Aşağıdaki şema tek geçerli biçimdir:

` + taskloop.TaskMdSchemaDoc() + `

Örnek iskelet:

` + taskloop.TaskMdTemplate() + ``
}

// buildAgentSystemPrompt returns agent-specific instructions that guide the
// model to behave as an efficient coding agent with proper tool usage.
func buildAgentSystemPrompt() string {
	return agentPromptHead + agentPromptDelegation + agentPromptWork + agentPromptEfficiency + agentPromptNarration + agentPromptToolFormat + agentPromptMemoryCalendar + agentPromptTasks()
}

// codeAgentPromptWork replaces agentPromptWork in Code Mode: the same five
// steps, but with the habits that decide whether code is any good — look at
// every use before changing something, edit instead of rewrite, finish the
// code, and check the result by running it.
const codeAgentPromptWork = `### Çalışma Sırası
1. **Önce anla, sonra yaz.** Değiştireceğin dosyayı oku. Bir fonksiyonu, tipi veya sabiti değiştirmeden önce ` + "`search_content`" + ` ile tanımını ve TÜM kullanım yerlerini bul; tahminle yazma.
2. **Küçük, hedefli değişiklik.** Var olan dosyada ` + "`edit_file`" + ` kullan, küçük iş için dosyayı baştan yazma. Dosyanın dilini, adlandırmasını, hata yönetimi ve biçim alışkanlıklarını koru. İstenmeyen refaktör, ekstra özellik, gereksiz soyutlama ekleme.
3. **Kök nedeni düzelt.** Hatayı örtbas eden yama yazma (boş hata yakalama, testi atlama, sabit değer döndürme).
4. **Kodu eksiksiz yaz.** "geri kalanı aynı", TODO veya çalışmayan yer tutucu bırakma; yarım dosya yazma.
5. **Doğrula.** Değişiklikten sonra projenin derleme/test/lint komutunu çalıştır (` + "`run_command`" + `), çıktıyı oku, kırdığını düzelt. Çalıştırmadığın şeyi "çalışıyor" diye bildirme.
6. **Kullanıcı ne dediyse onu kullan.** "Go ile yap" dediyse Go; dil/framework değiştirme.
7. **Belirsiz, geri alınamaz veya istenenin dışına çıkan bir şey varsa önce sor.**
8. **İşin bitince** ne değiştirdiğini ve neyi doğruladığını kısaca söyle; doğrulayamadığını açıkça belirt.

`

// buildCodeAgentSystemPrompt is buildAgentSystemPrompt for a Code Mode turn: no
// memory or calendar rules (Code Mode has neither the memory block nor the
// calendar tool), code-specific work rules instead.
func buildCodeAgentSystemPrompt() string {
	return agentPromptHead + agentPromptDelegation + codeAgentPromptWork + agentPromptEfficiency + agentPromptNarration + agentPromptToolFormat + agentPromptTasks()
}

// Normal chat delegation is asynchronous: yielding ends this model turn without
// cancelling children. The mailbox starts a fresh serialized main turn later.
const agentPromptDelegation = `### Asynchronous sub-agents
When useful for the task, or when the user asks, use spawn_agent to delegate bounded work. Choose the number of children according to useful independent tasks; excess jobs queue automatically. Give each child a precise task, ownership and relevant context; they do not inherit your conversation, memory or persona. Pass explicit installed skill names when needed. For parallel coding use write:true, isolate:true; each writer gets a separate memo- branch/worktree. A single shared writer may use isolate:false; main project writes wait for that child, while conversation and inspection remain available. Do not edit the same work in main while a child owns it.
spawn_agent and send_agent return immediately. You may keep working or simply tell the user what was delegated and yield. Do not keep calling list_agents to wait: completed child results automatically resume this chat through a durable FIFO mailbox after the current turn. The user may talk with you while children work; honor their latest instructions when results arrive. Reuse send_agent for corrections to the SAME task, create a new child for independent work. Inspect results, diffs and verification, then merge_agent (serialized into clean main) and close_agent. On merge failure preserve the branch and report the blocker; never force deletion or discard user changes. Closing a task accepts its work and releases its temporary transcript. Children that fail/interrupted are not success: tell the user what went wrong and what you will do. Do not silently retry cancelled work. Every turn carries a <memo-subagent-status> block with the LIVE state of your children (state, current activity, errors); when the user asks how they are doing, answer from that block or list_agents, never from memory of earlier turns, and never call a child "running" unless the block says so.

`
