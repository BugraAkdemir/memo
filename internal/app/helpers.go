package app

import (
	"context"
	"fmt"
	"io"
	"memo/internal/logx"
	"memo/internal/provider"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"memo/internal/api"
	"memo/internal/calendar"
	"memo/internal/identity"
	"memo/internal/memory"
	"memo/internal/truncate"
)

// unknownContextBudget is what prompts are packed against while no source has
// published the active model's window yet. It is an internal safety margin for
// trimming history, never shown as the model's capacity (see
// knownContextWindow, which reports 0 instead).
const unknownContextBudget = 128 * 1024

// apiContextBudget returns the context-window token budget for the active API
// provider: the model's real window when a source has published it, else the
// internal safety budget.
func (a *App) apiContextBudget() int {
	a.providerMu.RLock()
	active := a.activeProviderName
	a.providerMu.RUnlock()
	return a.contextBudgetFor(active)
}

// contextBudgetFor returns the context-window token budget for a named
// provider, following the model, never its name or type: an explicit global
// MaxContextTokens override wins, then provider.CachedContextWindow (the
// user's per-provider ContextTokens, else the vendor's own model metadata,
// else the models.dev catalogue), then the internal safety budget. Used by the
// planner/executor mode's context gauge as well as apiContextBudget.
func (a *App) contextBudgetFor(providerName string) int {
	if w := a.knownContextWindowFor(providerName, ""); w > 0 {
		return w
	}
	return unknownContextBudget
}

// knownContextWindow is the active API provider's window as published, or 0 when
// nothing has published it (yet). Unlike apiContextBudget it never substitutes
// a default, so the gauge can say "unknown" instead of a made-up number.
func (a *App) knownContextWindow() int {
	a.providerMu.RLock()
	active := a.activeProviderName
	a.providerMu.RUnlock()
	return a.knownContextWindowFor(active, "")
}

// knownContextWindowFor resolves providerName's window for model ("" = that
// provider's configured model). Answers from memory; a vendor lookup runs in
// the background when nothing is cached.
func (a *App) knownContextWindowFor(providerName, model string) int {
	a.cfgMu.RLock()
	maxContextTokens := a.cfg.Llama.MaxContextTokens
	a.cfgMu.RUnlock()
	if maxContextTokens > 0 {
		return maxContextTokens
	}
	if a.providerCfgMgr == nil || providerName == "" {
		return 0
	}
	for _, p := range a.providerCfgMgr.GetEnabled() {
		if p.Name == providerName {
			w, _ := provider.CachedContextWindow(p, model)
			return w
		}
	}
	return 0
}

// buildMemoryQuery enriches the retrieval query with recent conversation
// context (Memory.QueryHistoryTurns prior user turns, default 1) so that
// follow-up questions like "buna ne demiştik?" can still find relevant
// memories when the current message alone is too vague. The old hardcoded 3
// blended four turns into one near-static vector, so consecutive turns
// retrieved almost the same set regardless of what was asked.
func (a *App) buildMemoryQuery(userMsg string) string {
	a.cfgMu.RLock()
	window := a.cfg.Memory.QueryHistoryTurns
	a.cfgMu.RUnlock()
	if window <= 0 {
		return userMsg
	}
	history := a.getSessionHistory()
	var recent []string
	count := 0
	for i := len(history) - 1; i >= 0 && count < window; i-- {
		if history[i].Role != "user" {
			continue
		}
		text := history[i].GetTextContent()
		if len(strings.Fields(text)) > 3 {
			recent = append([]string{text}, recent...)
			count++
		}
	}
	if len(recent) == 0 {
		return userMsg
	}
	return strings.Join(recent, " | ") + " | " + userMsg
}

// buildMessages builds the prompt for whatever chat is active *right now*.
// Thin wrapper around buildMessagesForSession — see PLAN_chatid_refactor.md
// Phase 2. Kept for callers that are intentionally still tied to the global
// active chat (the WhatsApp bridge's own pipeline; non-streaming
// SendMessage/SendMessageWithImage/SendMessageWithFile, out of this phase's
// scope). Streaming entry points in chat.go capture a chatID once up front
// and call buildMessagesForSession directly instead.
func (a *App) buildMessages(ctx context.Context, userMsg string, extraImageB64 []string) []api.Message {
	sm := a.getSessionManager()
	var chatID string
	if sm != nil {
		chatID = sm.GetActiveID()
	}
	return a.buildMessagesForSession(ctx, chatID, userMsg, extraImageB64, nil)
}

// buildMessagesForSession is buildMessages anchored to an explicit chatID —
// history is read from exactly that chat, not whatever the global "active"
// chat happens to be at call time. This is what lets a stream keep reading
// and (via the sessionID already threaded through routeStream/callLLMStream/
// finishStream) writing to the *same* chat throughout, even if the user
// switches the active chat mid-stream (BUG-H1).
//
// retrievedCountOut, if non-nil, is set to how many memories were actually
// retrieved for this turn — lets a caller that cares (sendMessageStreamCore,
// for the "N anı kullanıldı" badge) learn the count without this function's
// return type changing for its other seven call sites, which have no use
// for it.
func (a *App) buildMessagesForSession(ctx context.Context, chatID, userMsg string, extraImageB64 []string, retrievedCountOut *int) []api.Message {
	// Code Mode (per-chat, resolved in sendMessageStreamCore) is a
	// coding-tuned preset: no persona / mood / time block / personal memory /
	// background LLM calls, but the agent tool loop, the working-set digest
	// and conversation compaction all stay, and the persona is replaced by
	// one compact coding directive. A chat's explicitly activated skills
	// still get their instructions injected here too (budgeted, see
	// skillBudget below) — this comment used to say "no skill" as well, from
	// when Code Mode was added while skill activation was still a single
	// global always-on list; now that activation is per-chat and opt-in
	// (2026-09-19), silently dropping the instructions while still letting
	// the skill's tool dispatch in this chat left the model with a callable
	// tool and no idea when/how to use it.
	code := codeModeActive(ctx)
	route := subscriptionTextRouteFromCtx(ctx)
	localPrompt := route == nil && a.llamaServer != nil && a.llamaServer.IsRunning()
	localBudget := localPrompt || (route != nil && route.auto && routeProvider(route) == "local")

	var memories []memory.MemoryResult
	// A Self-Driving task turn with "task memory" off — or any Code Mode turn
	// — gets no RAG/memory block at all: personal memories are noise (and a
	// privacy surface) for code work, and retrieval also costs an embed call
	// on the shared inference slot.
	// Which pool this chat may read: everything for a plain chat, only its own
	// project's rows for a project chat (see memoryScopeForChat), nothing when
	// the project cannot be identified.
	memScope, scopeOK := a.memoryScopeForChat(chatID)
	projectChat := a.isProjectChat(chatID)
	if projectChat {
		a.noteFeature("projects")
	}
	if a.GetMemoryEnabled() && !taskMemoryDisabled(ctx) && scopeOK && a.memoryAllowedFor(memScope, code) {
		memories = a.retrieveMemory(ctx, memScope, a.buildMemoryQuery(userMsg))
	}
	if retrievedCountOut != nil {
		*retrievedCountOut = len(memories)
	}
	// Read once and reuse below rather than calling GetWebSearchEnabled()/
	// GetAgentEnabled() twice each — a toggle landing between reads could
	// otherwise tell the model one thing via buildCapabilitiesBlock (which
	// only describes what's OFF) than what routeStream actually does with it
	// moments later. Web search itself no longer happens in this function at
	// all — see App.routeStream/callWebSearchAgentStream (chat.go/llm.go):
	// plain (non-agent) chat now gets a scoped web_search tool via native
	// tool-calling in the same completion request, exactly like agent mode's
	// full toolset, instead of this function blindly running a search on
	// every message and injecting the results into the system prompt
	// regardless of whether the message needed one.
	webSearchEnabled := a.GetWebSearchEnabled()
	agentEnabled := a.GetAgentEnabled()
	// Memory formatting is independent of mood — the mood engine must have ZERO
	// influence when disabled.
	// stripAssistant=true: the memory block carries only the user's own past
	// words, not Memo's replies to them. The reply half roughly doubled each
	// conversational memory's token cost and was the thing the "never a
	// template to copy" guardrail existed to police; the durable content is
	// what the user said, which is kept.
	// MinimalMode's promise is "pure model, zero Memo injection". Read through
	// a.identity (the field BuildSystemPrompt just checked), not
	// a.cfg.Identity.MinimalMode — SetMinimalMode's two non-atomic writes
	// could otherwise disagree with this read for the duration of a toggle
	// and produce a half-applied prompt.
	minimal := a.identity.GetMinimalMode()

	// Computed here, before the system prompt, so the local-model branch
	// below can pass BuildSystemPrompt a memory-block budget that actually
	// fits this model's real window — see identity.MaxMemoryContextTokens'
	// doc comment for the bug this closes (a fixed 4096-token memory
	// ceiling was letting memory alone consume an entire small local
	// model's context, e.g. Phi-3-mini-4k, before persona/history/the
	// user's own message ever got a look-in). This block itself is
	// unchanged from where it used to sit further down — it only reads
	// a.llamaServer/a.cfg.Llama/agent tool schema, never systemPrompt or
	// memories, so hoisting it earlier changes nothing about what it
	// computes.
	var tokenBudget int
	// window is the model's real context window; tokenBudget is what the
	// prompt may take of it (a local turn keeps a margin below the wall and
	// leaves room for the tool schema). The gauge reports against window.
	var window int
	// toolTokens is the agent tool schema riding alongside the messages (see
	// agentToolTokens) — context the history may not claim.
	var toolTokens int
	if localPrompt {
		// The window the server was really launched with — see
		// localContextWindow for why this is not simply cfg.CtxSize.
		window = a.localContextWindow()
		maxLocal := window
		// Keep the assembled prompt a margin below that wall: truncate.
		// EstimateTokens is len/3, which slightly UNDER-counts token-dense
		// text (Turkish, code), so a request this budget rates as "exactly
		// fits" can still cross n_ctx once the server really tokenizes it —
		// and under --no-context-shift that is a hard failure, not a silent
		// trim. ~5%, min 256 tokens.
		tokenBudget = maxLocal
		tokenBudget -= max(maxLocal/20, 256)
		// Agent mode sends the tool schema (agent.ToOpenAITools) alongside
		// every request as a separate "tools" field, which the model's chat
		// template folds into the actual prompt it sees — real context-window
		// tokens that this budget must leave room for. Without this, a small
		// local ctx-size (this codebase's own default was 4096 before the
		// bug below) could be exceeded by tool-schema overhead alone even for
		// a one-word message, since nothing here ever accounted for it. Found
		// live: "selam" with agent mode on and a 32B local model produced a
		// ~4800-token request against a 4096 ctx-size — the visible message
		// content was a handful of tokens, the rest was this unbudgeted gap.
		toolTokens = a.agentToolTokensFor(ctx, chatID)
		tokenBudget -= toolTokens
		if tokenBudget < 512 {
			tokenBudget = 512
		}
	} else {
		tokenBudget = a.apiContextBudget()
		if route != nil {
			tokenBudget = routeWindow(route)
			if tokenBudget <= 0 {
				tokenBudget = 128 * 1024
			}
		}
		window = tokenBudget
		if route != nil {
			window = routeWindow(route)
			a.cfgMu.RLock()
			limit := a.cfg.Llama.MaxContextTokens
			a.cfgMu.RUnlock()
			if limit > 0 && limit < tokenBudget {
				tokenBudget = limit
				if window > limit {
					window = limit
				}
			}
			if route.auto && routeProvider(route) == "local" {
				tokenBudget -= max(tokenBudget/20, 256)
			}
		}
		// The local branch above takes the tool schema off the budget itself.
		// An API turn used to ignore it, so a long agent chat could send
		// window − tools + tools… i.e. a request the provider rejects as too
		// long; it is now taken off the history's share below.
		toolTokens = a.agentToolTokensFor(ctx, chatID)
	}

	// Compact profile (compact_mode.go): a model with a small real window
	// (< compactWindowLimit) — either the built-in local server, an active
	// external/custom server (e.g. external llama.cpp via Custom OpenAI), or
	// the auto router's local route. Decided from the window alone, which only
	// changes when a model is loaded, so the system prompt it selects stays
	// byte-stable across the chat. A local server that is running while a
	// cloud provider answers does not count.
	compact := isCompactWindow(window) &&
		((localPrompt && a.GetActiveProvider() == "") ||
			(!localPrompt && route == nil && a.GetActiveProvider() != "") ||
			(route != nil && route.auto && routeProvider(route) == "local"))
	if compact {
		// Tools: load_tools plus the groups this chat loaded, not the full
		// ~10k-token schema (compact_mode.go). The local path had the full
		// schema taken off its budget above; give that back first.
		compactTools := a.compactAgentToolTokens(ctx, chatID)
		if localPrompt {
			tokenBudget += toolTokens - compactTools
		} else if route == nil {
			// External small-context server: keep the same ~5% margin below
			// n_ctx as localPrompt so len/3 undercounting cannot overflow.
			tokenBudget -= max(window/20, 256)
		}
		toolTokens = compactTools
		tokenBudget -= compactReplyReserve(window)
		if tokenBudget < 512 {
			tokenBudget = 512
		}
	} else if a.onDemandToolsActive(ctx) {
		onDemandTools := a.compactAgentToolTokens(ctx, chatID)
		if localPrompt {
			tokenBudget += toolTokens - onDemandTools
			if tokenBudget < 512 {
				tokenBudget = 512
			}
		}
		toolTokens = onDemandTools
	}

	// Memory-block budget: a fraction of this turn's real tokenBudget on a
	// local or compact-window model, so memory can never alone consume a small
	// model's whole window — capped at identity.MaxMemoryContextTokens (never
	// grow memory beyond what that ceiling already considers reasonable just
	// because a local model happens to have a huge context). 0 tells
	// BuildSystemPrompt to fall back to its own default, which is what large
	// API/orchestra turns rely on.
	memoryBudget := 0
	if localBudget || compact {
		memoryBudget = tokenBudget * 2 / 5
		if memoryBudget > identity.MaxMemoryContextTokens {
			memoryBudget = identity.MaxMemoryContextTokens
		}
		if memoryBudget < 256 {
			memoryBudget = 256
		}
		if compact && memoryBudget > compactMemoryShare(window) {
			memoryBudget = max(compactMemoryShare(window), 256)
		}
	}

	// Active-skill budget: same rationale as memoryBudget above, but for
	// buildActiveSkillPrompt's skill-instructions block, which had NO budget
	// at all until now — see that function's doc comment (internal/app/
	// skill.go) for the live incident this closes: 5 simultaneously active
	// Claude-Code-imported skills alone blew a 4096-ctx model's entire
	// budget several times over on a bare "selam". Smaller share than
	// memory's 2/5 — skill instructions are supplementary tool-use
	// guidance, not core to the conversation the way personal memory is.
	// 0 (every non-local, non-compact turn) keeps buildActiveSkillPrompt's
	// pre-existing unbounded behavior, which is fine against a huge API window.
	skillBudget := 0
	if localBudget || compact {
		skillBudget = tokenBudget / 5
		if compact {
			skillBudget = compactSkillShare(window)
		}
		if skillBudget < 256 {
			skillBudget = 256
		}
	}

	// Starts a session in a set-up project (empty under Minimal Mode, when the
	// feature is off, and for plain chats): see projectInstruction.
	projectInstr := ""
	if projectChat && !minimal {
		projectInstr = a.projectInstruction(chatID)
	}

	var systemPrompt string
	// skillTokens is the part of systemPrompt that is active-skill instructions,
	// tracked only so the context gauge can show it apart from the persona.
	skillTokens := 0
	switch {
	case code:
		// One compact directive replaces the whole persona / style / memory
		// stack. Nothing BuildSystemPrompt produces (persona, origin, style,
		// passive, capabilities, memory) is wanted for a coding turn. Which
		// directive depends on the turn's sub-mode (plan/auto/build) — see
		// codeSubModeDirective's doc comment.
		a.cfgMu.RLock()
		am := a.cfg.AgentMode
		a.cfgMu.RUnlock()
		systemPrompt = codeSubModeDirective(am, codeSubModeFromCtx(ctx)) + projectInstr
		// A skill the user explicitly activated in this chat still needs to
		// reach the model in Code Mode — the tool itself was already
		// dispatch-gated per chat (see skill.go), but until now nothing told
		// the model when/how to use it here: the whole persona/skill stack
		// this case replaces was silently taking the skill block with it.
		// Same budget and Minimal Mode gating as the default branch below.
		if !minimal {
			if skillPrompt := a.buildActiveSkillPrompt(chatID, skillBudget); skillPrompt != "" {
				systemPrompt += skillPrompt
				skillTokens = truncate.EstimateTokens(skillPrompt)
			}
		}
	default:
		// No memories here on purpose: the retrieved block differs from turn to
		// turn, and a changing system prompt invalidates the provider's prompt
		// cache (and the local server's KV cache) for the entire conversation
		// after it. The block rides on the current user message below, next to
		// the time block, so everything before it stays byte-identical.
		switch {
		case compact && !minimal:
			// Small local window: only what the turn cannot do without, and
			// nothing personal (so the same prompt serves project chats too).
			systemPrompt = a.identity.BuildCompactSystemPrompt(agentEnabled)
		case projectChat:
			// A project chat is not the person's personal assistant: no name, no
			// learned style notes, no custom persona text that may carry them.
			systemPrompt = a.identity.BuildProjectSystemPrompt(true, agentEnabled, webSearchEnabled, a.whatsappReachable(), a.telegramReachable())
		default:
			systemPrompt = a.identity.BuildSystemPrompt(nil, true, agentEnabled, webSearchEnabled, a.whatsappReachable(), a.telegramReachable())
		}
		systemPrompt += projectInstr
		if !minimal {
			// Mood is fully opt-in. When the engine is disabled the model is driven
			// solely by the configured system prompt: no directive, no neutral block,
			// no self-interest text is injected.
			if a.mood != nil && a.mood.Enabled() && !projectChat && !compact {
				systemPrompt += a.mood.BuildDirective()
				systemPrompt += a.mood.BuildSelfInterestDirective()
			}
			// An active skill is something the user explicitly turned on — but it
			// is still Memo injecting text the bare model wouldn't see, so Minimal
			// Mode strips it too (previously it did not).
			if skillPrompt := a.buildActiveSkillPrompt(chatID, skillBudget); skillPrompt != "" {
				systemPrompt += skillPrompt
				skillTokens = truncate.EstimateTokens(skillPrompt)
			}
		}
	}

	// Volatile per-turn grounding — current time, and the agent working-set
	// digest — kept OUT of systemPrompt. Both change every turn; folded into
	// the front of the prompt (which is what happened when they were part of
	// systemPrompt, since the local-model branch merges systemPrompt into the
	// first history message) they broke the local llama-server's KV-cache
	// prefix match and forced a full re-prefill of the whole conversation on
	// every message — the single biggest reason a long Memo chat crawls
	// compared to raw llama.cpp. They now ride on the *current* user message
	// instead, so everything before it stays byte-identical turn to turn.
	// Skipped entirely under Minimal Mode. Code Mode keeps the working-set
	// digest (it is coding infra, the whole point) but drops the time block
	// (irrelevant to a coding turn, and it is the volatile part).
	volatileCtx := ""
	// Retrieved memories: independent of Minimal Mode (memory has its own
	// switch, and `memories` is empty in Code Mode and when memory is off).
	memoryCtx := ""
	if len(memories) > 0 {
		if projectChat {
			memoryCtx = a.identity.BuildProjectMemoryBlock(memories, true, memoryBudget)
		} else {
			memoryCtx = a.identity.BuildMemoryBlock(memories, true, memoryBudget)
		}
		if memoryCtx != "" {
			volatileCtx += "\n\n" + memoryCtx
		}
	}
	if !minimal && !code {
		volatileCtx += a.timeContextBlockForChat(chatID)
		// Only when the message is about plans/schedule: the block used to ride
		// on every turn, costing tokens and making the model bring up meetings
		// nobody asked about.
		if !projectChat && !compact && !a.calendarViaTool(ctx, chatID) && mentionsCalendar(userMsg) {
			volatileCtx += a.upcomingCalendarContext(ctx, time.Now())
		}
	}
	if !minimal {
		if compact {
			// No sub-agents on a compact window, and a shorter working set.
			volatileCtx += clipToTokens(a.renderWorkingSet(chatID), compactWorkingSetTokens)
		} else {
			volatileCtx += a.renderWorkingSet(chatID)
			// Live state of delegated sub-agents, fresh every turn: without it the model
			// answers "how are they doing?" from stale earlier turns (it kept saying
			// "running" about children that had already failed). Empty when none exist.
			volatileCtx += a.subAgentStatusBlock(chatID)
		}
	}
	effectiveUserMsg := userMsg
	if volatileCtx != "" {
		effectiveUserMsg = userMsg + volatileCtx
	}

	systemTokens := truncate.EstimateTokens(systemPrompt)
	userTokens := truncate.EstimateTokens(effectiveUserMsg)
	historyBudget := tokenBudget - systemTokens - userTokens
	if !localPrompt {
		// API path: tokenBudget is the whole window, so the tool schema (already
		// off the budget on the local path) comes off the history's share here.
		historyBudget -= toolTokens
	}
	// Only lift a small/negative remainder up to a workable minimum — if
	// systemTokens+userTokens have already blown well past tokenBudget (the
	// exact failure mode identity.MaxMemoryContextTokens's fix above closes
	// for the common case), flooring historyBudget to 512 regardless used to
	// pile even more tokens onto an already-oversized request instead of
	// recognizing it was already doomed.
	//
	// The floor for that case is 1, not 0: getSessionHistoryTokenAwareForSession
	// -> truncate.TruncateMessages treats a maxTokens of 0 (or negative) as
	// "no limit at all" and returns the *entire* untruncated history — the
	// opposite of what a deeply negative historyBudget is trying to signal.
	// 1 sidesteps that sentinel while still asking TruncateMessages to trim
	// as hard as it can (it always keeps at least one message when history
	// is non-empty, so this can't produce a broken empty-history request
	// either). There's still no way to shrink an oversized systemPrompt from
	// here, but not making it worse is strictly better than the old
	// unconditional 512 floor.
	if historyBudget < 1 {
		historyBudget = 1
	} else if historyBudget < 512 {
		historyBudget = 512
	}

	history := a.getSessionHistoryTokenAwareForSession(chatID, historyBudget, !minimal && !code)
	// Once history fills most of the budget, condense its oldest stretch into
	// one summary message instead of letting drop-oldest quietly lose early
	// turns. No-op below the threshold, and the summary is cached so the
	// extra LLM call only runs when the condensed region actually changes.
	// Skipped under Minimal Mode — it is a Memo-initiated LLM call, exactly
	// the kind of extra work Minimal Mode promises not to do.
	// Also skipped on a compact window: the summary is one more request on the
	// single local slot (minutes on a CPU); the oldest turns drop instead.
	if !minimal && !compact {
		history = a.maybeCompactHistory(ctx, chatID, history, window, systemTokens+userTokens+toolTokens)
	}
	history = append([]api.Message{}, history...)
	var msgs []api.Message

	// appendUser adds the current turn's user message (with any images).
	appendUser := func() {
		if len(extraImageB64) > 0 {
			msgs = append(msgs, api.NewMultimodalMessage("user", effectiveUserMsg, extraImageB64...))
		} else {
			msgs = append(msgs, api.NewTextMessage("user", effectiveUserMsg))
		}
	}

	if localPrompt {
		if len(history) == 0 {
			combined := effectiveUserMsg
			if systemPrompt != "" {
				combined = systemPrompt + "\n\n" + effectiveUserMsg
			}
			if len(extraImageB64) > 0 {
				msgs = append(msgs, api.NewMultimodalMessage("user", combined, extraImageB64...))
			} else {
				msgs = append(msgs, api.NewTextMessage("user", combined))
			}
		} else {
			// Only rewrite the first history message when there is actually a
			// system prompt to fold in — under Minimal Mode (systemPrompt
			// empty) history stays byte-identical to the previous turn, so the
			// local server reuses its KV cache and only prefills the new text.
			if systemPrompt != "" {
				for i, h := range history {
					if h.Role == "user" {
						history[i] = api.NewTextMessage("user", systemPrompt+"\n\n"+h.GetTextContent())
						break
					}
				}
			}
			msgs = append(msgs, history...)
			appendUser()
		}
	} else {
		if systemPrompt != "" {
			msgs = append(msgs, api.NewTextMessage("system", systemPrompt))
		}
		msgs = append(msgs, history...)
		appendUser()
	}

	histUsed := 0
	for _, h := range history {
		histUsed += truncate.EstimateTokens(h.GetTextContent())
	}
	a.noteContextSnap(chatID, window, history, truncate.EstimateTokens(memoryCtx), systemTokens, skillTokens, toolTokens, userTokens, compact)
	if route != nil && route.auto && chatID != "" {
		a.ctxState.mu.Lock()
		snap := a.ctxState.snaps[chatID]
		snap.provider = routeProvider(route)
		snap.model = routeModel(route)
		a.ctxState.snaps[chatID] = snap
		a.ctxState.mu.Unlock()
	}
	logx.Printf("CONTEXT: minimal=%v budget=%d system=%d user=%d hist_budget=%d hist_used=%d history_msgs=%d total_msgs=%d",
		minimal, tokenBudget, systemTokens, userTokens, historyBudget, histUsed, len(history), len(msgs))
	return msgs
}

// timeGapMentionThreshold is the minimum conversation silence before the
// time-context block mentions the gap at all. Below this, "last message was
// 4 minutes ago" is pure noise — ordinary same-session back-and-forth, and
// every WhatsApp/Telegram self-chat turn (whose user message is persisted
// seconds before buildMessagesForSession runs on some paths), would all read
// as "just now" and teach the model nothing while spending tokens.
const timeGapMentionThreshold = 15 * time.Minute

// timeContextBlock renders the temporal-grounding block injected into every
// system prompt: the current local time always, plus — only when the chat
// has actually been silent for a while — how long ago its last activity was.
// A pure function of its two arguments so threshold/format behavior is
// unit-testable without an App; timeContextBlockForChat is the thin wiring.
func timeContextBlock(now, lastActivity time.Time) string {
	block := "\n\n[Time context] Current local time: " + now.Format("Monday, 2 January 2006, 15:04 -07:00") + "."
	if !lastActivity.IsZero() {
		if gap := now.Sub(lastActivity); gap >= timeGapMentionThreshold {
			block += " Last message in this conversation was " + humanizeGap(gap) + " ago."
		}
	}
	// A recalled memory may contain a time/date value from a past turn — it
	// is history, not the current time. This line is always authoritative.
	block += " Current clock only; past tomorrow/yesterday uses its source date, or calendar dates. Unknown source dates must not be guessed."
	return block
}

// humanizeGap renders a silence duration roughly the way a person would say
// it. Callers guarantee d >= timeGapMentionThreshold, so minutes is the
// smallest unit it ever emits.
func humanizeGap(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= 24*time.Hour:
		return "a day"
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	case d >= time.Hour:
		return "an hour"
	default:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
}

// timeContextBlockForChat is timeContextBlock wired to chatID's real last
// activity. A missing session manager or unknown chatID degrades gracefully
// to current-time-only — a first message in a brand-new chat has no gap to
// mention anyway.
func (a *App) timeContextBlockForChat(chatID string) string {
	var last time.Time
	if sm := a.getSessionManager(); sm != nil && chatID != "" {
		last = sm.LastActivity(chatID)
	}
	return timeContextBlock(time.Now(), last)
}

// buildConversationContext extracts conversation history from messages for orchestra chief.
func buildConversationContext(messages []api.Message, userPrompt string) string {
	var sb strings.Builder

	var prevMsgs []api.Message
	for i := len(messages) - 2; i >= 0; i-- {
		if messages[i].Role == "system" {
			continue
		}
		prevMsgs = append(prevMsgs, messages[i])
	}

	for i := len(prevMsgs) - 1; i >= 0; i-- {
		msg := prevMsgs[i]
		roleLabel := "Kullanıcı"
		if msg.Role == "assistant" {
			roleLabel = "Asistan"
		}
		if text, ok := msg.Content.(string); ok {
			cleanText := stripOrchestraLines(text)
			sb.WriteString(fmt.Sprintf("%s: %s\n", roleLabel, cleanText))
		}
	}

	if sb.Len() > 0 {
		ctx := fmt.Sprintf("Önceki konuşma:\n%s\n---\nYeni mesaj:\nKullanıcı: %s", sb.String(), userPrompt)
		return ctx
	}

	return fmt.Sprintf("Kullanıcı: %s", userPrompt)
}

var orchestraPrefixes = []string{"🎵", "🧙", "🧠", "✅", "❌", "📝", "📋", "🎯", "🤖"}

// stripOrchestraLines removes lines that start with orchestra debug prefixes.
func stripOrchestraLines(text string) string {
	lines := strings.Split(text, "\n")
	var filtered []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		skip := false
		for _, prefix := range orchestraPrefixes {
			if strings.HasPrefix(trimmed, prefix) {
				skip = true
				break
			}
		}
		if !skip && strings.Contains(trimmed, "**: ") {
			for _, role := range []string{"planner", "frontend", "backend", "bug_fixer", "reviewer", "security", "devops", "general"} {
				if strings.HasPrefix(trimmed, "**"+role+"**:") {
					skip = true
					break
				}
			}
		}
		if !skip && strings.HasPrefix(trimmed, "Sistem talimatları:") {
			skip = true
		}
		if !skip {
			filtered = append(filtered, line)
		}
	}
	return strings.Join(filtered, "\n")
}

func (a *App) getSessionHistory() []api.Message {
	return a.getSessionHistoryTokenAware(0)
}

// getSessionHistoryTokenAware returns the active chat's history. Thin
// wrapper around getSessionHistoryTokenAwareForSession — see
// PLAN_chatid_refactor.md Phase 2.
func (a *App) getSessionHistoryTokenAware(tokenBudget int) []api.Message {
	sm := a.getSessionManager()
	if sm == nil {
		return nil
	}
	return a.getSessionHistoryTokenAwareForSession(sm.GetActiveID(), tokenBudget)
}

// getSessionHistoryTokenAwareForSession returns chatID's history, not
// whatever chat happens to be globally active at call time.
func (a *App) getSessionHistoryTokenAwareForSession(chatID string, tokenBudget int, includeDates ...bool) []api.Message {
	sm := a.getSessionManager()
	if sm == nil {
		return nil
	}

	var history []map[string]string
	if len(includeDates) > 0 && includeDates[0] {
		a.cfgMu.RLock()
		maxHistory := a.cfg.Llama.MaxHistory
		a.cfgMu.RUnlock()
		history = sm.GetDatedHistoryForAPIForSession(chatID, tokenBudget, maxHistory)
	} else if tokenBudget > 0 {
		history = sm.GetHistoryForAPITokenAwareForSession(chatID, tokenBudget)
	} else {
		a.cfgMu.RLock()
		maxHistory := a.cfg.Llama.MaxHistory
		a.cfgMu.RUnlock()
		history = sm.GetHistoryForAPIForSession(chatID, maxHistory)
	}

	var msgs []api.Message
	for _, h := range history {
		msgs = append(msgs, api.NewTextMessage(h["role"], h["content"]))
	}
	return msgs
}

func detectMime(path string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	}
	mime := http.DetectContentType(data)
	if mime == "application/octet-stream" {
		return "image/jpeg"
	}
	return mime
}

// downloadFile downloads a GGUF model from HuggingFace synchronously.
func (a *App) downloadFile(ctx context.Context, repoID, filename, destPath string) error {
	downloadURL := fmt.Sprintf("https://huggingface.co/%s/resolve/main/%s", repoID, filename)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	dlClient := &http.Client{Timeout: 10 * time.Minute}
	resp, err := dlClient.Do(req)
	if err != nil {
		return fmt.Errorf("download request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("download status %d: %s", resp.StatusCode, string(body))
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}

	tmpPath := destPath + ".downloading"
	f, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	defer f.Close()

	written, err := io.Copy(f, resp.Body)
	if err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("download write: %w", err)
	}
	f.Close()

	if err := os.Rename(tmpPath, destPath); err != nil {
		if copyErr := copyFile(tmpPath, destPath); copyErr != nil {
			os.Remove(tmpPath)
			return fmt.Errorf("rename and copy fallback both failed: rename: %w, copy: %v", err, copyErr)
		}
		os.Remove(tmpPath)
	}

	logx.Printf("Downloaded %s (%d bytes)", destPath, written)
	return nil
}

// copyFile copies a file from src to dst (cross-device safe).
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}

// calendarViaTool reports whether a plain (non-agent) chat turn gets the
// calendar as a read-only tool instead of an injected block. The model then
// decides, in any language, whether the user's message needs it — no keyword
// list, and no tokens spent on turns that never touch the calendar.
//
// Only for a hosted provider that speaks the tool protocol. A local model keeps
// the injected block (small models call tools unreliably) and so do the cases
// that never reach the tool branch in routeStreamInner: web search mode (its own
// single-tool executor), orchestra, browser-backed web chats (text only),
// project chats, Minimal and Code Mode.
func (a *App) calendarViaTool(ctx context.Context, chatID string) bool {
	if a.calendarStore == nil || !a.calendarStore.HasEvents(ctx) || a.agentExecutor == nil || codeModeActive(ctx) || a.isProjectChat(chatID) {
		return false
	}
	if a.identity.GetMinimalMode() || a.GetWebSearchEnabled() {
		return false
	}
	if a.llamaServer != nil && a.llamaServer.IsRunning() {
		return false
	}
	if subscriptionTextRouteFromCtx(ctx) == nil && a.orchestraConductor != nil && a.orchestraConductor.Config().Enabled {
		return false
	}
	a.providerMu.RLock()
	active := a.activeProviderName
	a.providerMu.RUnlock()
	if active == "" {
		return false
	}
	if cfg, ok := a.providerConfigByName(active); ok && (cfg.Type == provider.ProviderWebChatGPT || cfg.Type == provider.ProviderWebClaude) {
		return false
	}
	return true
}

// calendarKeywords are lower-case word stems (Turkish and English) that mark a
// message as being about the user's schedule. This is only the fallback for
// turns that cannot use the calendar tool (see calendarViaTool): a local model.
// A stem must start a word, so Turkish suffixes ("toplantım", "takvimde")
// match while "explanation" or "prevent" do not.
var calendarKeywords = []string{
	"takvim", "toplant", "randevu", "etkinlik", "müsait", "musait", "yarın", "yarin",
	"bugün", "bugun", "haftaya", "bu hafta", "hatırlat", "hatirlat", "uçuş", "ucus",
	"iptal", "ertele", "ne zaman", "programım", "programim",
	"calendar", "meeting", "appointment", "schedule", "agenda", "tomorrow", "today",
	"this week", "next week", "remind", "coming up", "upcoming", "flight",
	"cancel", "reschedule", "when is",
}

// mentionsCalendar reports whether msg talks about plans or the calendar.
func mentionsCalendar(msg string) bool {
	m := strings.ToLower(msg)
	for _, k := range calendarKeywords {
		for from := 0; ; {
			i := strings.Index(m[from:], k)
			if i < 0 {
				break
			}
			i += from
			if i == 0 {
				return true
			}
			if r, _ := utf8.DecodeLastRuneInString(m[:i]); !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return true
			}
			from = i + len(k)
		}
	}
	return false
}

// upcomingCalendarContext grounds ordinary chat without requiring agent tools.
// Keep volatile dates on the current user message, preserving the system prefix.
// Callers gate it with mentionsCalendar.
func (a *App) upcomingCalendarContext(ctx context.Context, now time.Time) string {
	if a.calendarStore == nil {
		return ""
	}
	// An all-day event of today began at midnight.
	events, err := a.calendarStore.List(ctx, now.AddDate(0, 0, -1), now.AddDate(0, 0, 7))
	if err != nil {
		return ""
	}
	events = slices.DeleteFunc(events, func(e calendar.Event) bool {
		if e.AllDay && e.EndTime != nil {
			return !e.EndTime.After(now)
		}
		return e.StartTime.Unix() < now.Unix()
	})
	if len(events) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Upcoming calendar events] (read-only; mention only what the user asked about)\n")
	for _, event := range events {
		if event.AllDay {
			fmt.Fprintf(&b, "- %s (all day) | %s\n", event.StartTime.Format("2006-01-02"), event.Title)
			continue
		}
		fmt.Fprintf(&b, "- %s | %s", event.StartTime.In(now.Location()).Format("2006-01-02 15:04 MST"), event.Title)
		if event.EndTime != nil {
			fmt.Fprintf(&b, " | until %s", event.EndTime.In(now.Location()).Format("2006-01-02 15:04 MST"))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
