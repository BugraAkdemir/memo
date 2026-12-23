package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"memo/internal/logx"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/memory"
	"memo/internal/models"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/stats"
	"memo/internal/truncate"
)

// estimateContentTokens gives a rough token count for a UI display label and
// for the usage-stats fallback when a provider reports no real token count.
// It delegates to truncate.EstimateTokens (len/3) so this estimate, the
// context-budget math in buildMessagesForSession, and the pipeline's
// intra-turn truncation all speak the same units — they used to disagree
// (this was words*1.3, the budgeter len/3, one orchestra spot len/4).
func estimateContentTokens(s string) int {
	return truncate.EstimateTokens(s)
}

// estimateMessagesTokens sums estimateContentTokens across a conversation —
// a rough prompt-token count for usage stats, consistent across every
// callLLMStream/callAgentStream branch regardless of how each builds its
// actual provider request.
func estimateMessagesTokens(messages []api.Message) int {
	total := 0
	for _, m := range messages {
		total += estimateContentTokens(m.GetTextContent())
	}
	return total
}

// usageMeta identifies which provider/model produced a completed turn, for
// the persisted usage-stats store (internal/stats). nil means "don't record"
// — used on degenerate error paths where no model was actually resolved.
type usageMeta struct {
	Provider     string
	Model        string
	Category     string
	PromptTokens int
	// PromptReal is true when PromptTokens is the provider's own count rather
	// than the len/3 estimate it is seeded with — the context gauge only trusts
	// a real figure as the conversation's size.
	PromptReal bool
	// Cache is the prompt-cache split of PromptTokens for this turn, when the
	// provider reported one. Zero-valued on every path that falls back to the
	// len/3 estimate (no provider figure to split) and on providers that
	// report no cache accounting at all — see cacheTokens' doc comment for
	// why that is not the same as "nothing was cached".
	Cache cacheTokens
	// TTFTMs is the time from sending the request to the first token, in
	// milliseconds. 0 = not measured (non-streaming paths). Feeds the speed
	// buckets of the optional daily telemetry summary (internal/telemetry).
	TTFTMs int
}

// cacheTokens carries the two prompt-cache figures a provider can report for
// one call, kept together so every accounting path threads them as a unit
// instead of growing two more int parameters.
//
// Read is the part of the prompt served from cache (cheap, no prefill);
// Write is the part this call stored into the cache (Anthropic only, and
// billed at a premium). Both are subsets of the same PromptTokens total —
// see provider.Usage's doc comment for how each provider's native shape is
// normalized before it gets here.
//
// A zero pair means "the provider reported no cache figures", which is
// deliberately indistinguishable from a genuine miss: an OpenAI-compatible
// backend that caches automatically but omits prompt_tokens_details, and one
// that never cached anything, look identical over the wire. Don't present a
// zero as proof that caching is off.
type cacheTokens struct {
	Read  int
	Write int
}

// completionCount prefers the provider's own completion-token count over the
// received-chunk count. tokenCount is the number of SSE content chunks the
// stream delivered, which has never been a token count — it was simply the
// only number available on this path. Falls back to it when the provider
// reported nothing, so behaviour on a silent endpoint is unchanged.
func completionCount(reported, chunkCount int) int {
	if reported > 0 {
		return reported
	}
	return chunkCount
}

// usageCacheTokens extracts the cache split from a provider usage report,
// tolerating nil (every "the provider told us nothing" path).
func usageCacheTokens(u *provider.Usage) cacheTokens {
	if u == nil {
		return cacheTokens{}
	}
	return cacheTokens{Read: u.CachedPromptTokens, Write: u.CacheWriteTokens}
}

// Usage event categories — see stats.Event.Category's doc comment. Every
// call site that constructs a usageMeta (streaming) or calls callLLM
// (single-shot) picks exactly one of these, so the Stats tab's category
// breakdown can show "which kind of call is spending my tokens," not just
// which model/provider.
const (
	categoryChat           = "chat"
	categoryAgent          = "agent"
	categoryFactExtraction = "fact_extraction"
	categoryDream          = "dream"
	categoryConsolidation  = "consolidation"
	categoryMemoryImport   = "memory_import"
	categoryMood           = "mood"
	categoryTitle          = "title"
	categoryLearning       = "learning"
	categoryRoutine        = "routine"
	categoryProactive      = "proactive"
	categoryInsight        = "insight"
	categoryWebSearch      = "web_search"

	// Self-Driving task loop internals — previously unrecorded entirely, so a
	// long autonomous run's real token spend never reached /api/stats/usage.
	categoryTaskReview   = "task_review"   // worker-mode CEO review, planexec fuzzy acceptance checks, finish reports
	categoryTaskPlan     = "task_plan"     // planner-mode plan generation, pre-run plan-config
	categoryTaskStep     = "task_step"     // planner-mode per-step coder runs, one-step escalation re-plans
	categoryTaskSubagent = "task_subagent" // worker-mode parallel sub-agent runs
	categoryCompaction   = "compaction"    // plan-state / conversation compaction LLM calls
)

// currentProviderLabel returns the active external provider's name, or
// "local" when none is set (matching resolveAgentProvider's own fallback).
func (a *App) currentProviderLabel() string {
	a.providerMu.RLock()
	name := a.activeProviderName
	a.providerMu.RUnlock()
	if name == "" {
		return "local"
	}
	return name
}

// activeProviderModel looks up the configured model for a given provider
// name, mirroring the lookup resolveAgentProvider does inline for the agent
// pipeline (internal/app/llm.go:54-66).
func (a *App) activeProviderModel(name string) string {
	a.providerMu.RLock()
	cfgMgr := a.providerCfgMgr
	a.providerMu.RUnlock()
	if cfgMgr == nil {
		return ""
	}
	for _, p := range cfgMgr.GetEnabled() {
		if p.Name == name {
			return p.Model
		}
	}
	return ""
}

// activeProviderEffortLevel mirrors activeProviderModel above, for
// provider.ProviderConfig.EffortLevel — deliberately per-provider-config,
// not a single global setting like Temperature/TopP (a.cfg.Llama.*) are
// today, since the valid values (and even the request shape) differ by
// vendor. See provider/effort.go's package doc comment.
func (a *App) activeProviderEffortLevel(name string) string {
	a.providerMu.RLock()
	cfgMgr := a.providerCfgMgr
	a.providerMu.RUnlock()
	if cfgMgr == nil {
		return ""
	}
	for _, p := range cfgMgr.GetEnabled() {
		if p.Name == name {
			return p.EffortLevel
		}
	}
	return ""
}

// localModelName returns the currently loaded local llama.cpp model's name,
// mirroring resolveAgentProvider's own fallback (internal/app/llm.go:72-75).
func (a *App) localModelName() string {
	if a.llamaServer == nil {
		return ""
	}
	status := a.llamaServer.GetStatus()
	if status.ModelName != "" {
		return status.ModelName
	}
	return provider.DefaultModels[provider.ProviderLlamaCPP]
}

// ensureProviderRouter returns the current provider router, active
// provider name, and config manager, all read under one lock for a
// consistent snapshot — lazily rebuilding a.providerRouter from
// a.providerCfgMgr first if activeProviderName is set but the router is
// nil (e.g. a partial restore/manual providers.json edit left
// activeProviderName pointing at a provider nothing ever routed). The
// write lock is held continuously during the nil->router creation window
// to prevent a second goroutine from racing in and creating a second
// router (which would silently replace the first one).
//
// Originally lived only inside resolveAgentProvider (agent-mode calls
// self-healed this way already); callLLMStream's plain-chat path used to
// read a.providerRouter directly with no equivalent recovery, so the exact
// same activeProviderName-set-but-router-nil state that agent mode quietly
// repaired left plain chat silently falling through to the local-model
// branch instead — a confusing "local model not loaded" error telling the
// user to do something they'd already done. Factored out so both paths
// share one self-heal implementation rather than two copies that could
// drift.
func (a *App) ensureProviderRouter() (router *provider.Router, activeName string, cfgMgr *provider.ConfigManager) {
	a.providerMu.Lock()
	activeName = a.activeProviderName
	router = a.providerRouter
	cfgMgr = a.providerCfgMgr

	var (
		healthCtx    context.Context
		healthCancel context.CancelFunc
	)
	if activeName != "" && router == nil && cfgMgr != nil {
		if configs := cfgMgr.GetEnabled(); len(configs) > 0 {
			a.providerRouter = provider.NewRouter(configs)
			a.providerRouter.SetActiveProvider(activeName)
			router = a.providerRouter
			// Every other place that builds a.providerRouter (UpdateProvider,
			// DeleteProvider, the config-reload path in providers.go) starts a
			// HealthCheck goroutine alongside it; this lazy-init branch didn't,
			// so a router built here never got one. Router.recordFailure
			// permanently disables a provider entry after 3 consecutive
			// failures — with no health check ever probing it back, a transient
			// blip (rate limit, brief network outage) disabled the provider for
			// the rest of the process's life, with no way to recover short of
			// touching Settings or restarting.
			if a.healthCheckCancel != nil {
				a.healthCheckCancel()
			}
			healthCtx, healthCancel = context.WithCancel(a.lifecycleCtx)
			a.healthCheckCancel = healthCancel
		}
	}
	a.providerMu.Unlock()

	if healthCtx != nil {
		rt := router
		goRecover("providerRouter.HealthCheck", func() { rt.HealthCheck(healthCtx, 5*time.Minute) })
	}
	return router, activeName, cfgMgr
}

// resolveAgentProvider returns the provider router, model name, and
// resolved EffortLevel (see activeProviderEffortLevel's doc comment; empty
// for the local llama.cpp fallback, which has no such stored setting) the
// agent pipeline should use.
func (a *App) resolveAgentProvider() (*provider.Router, string, string, error) {
	providerRouter, activeName, providerCfgMgr := a.ensureProviderRouter()

	if activeName != "" {
		if providerRouter == nil || !providerRouter.HasActiveProvider() {
			return nil, "", "", errors.New(a.t("Agent modu için bir sağlayıcı (provider) yapılandırmadınız. Ayarlar > Sağlayıcılar bölümünde bir API sağlayıcısı ekleyin veya yerel bir model başlatın.", "No provider configured for Agent mode. Add an API provider under Settings > Providers or start a local model."))
		}
		if providerCfgMgr == nil {
			return nil, "", "", fmt.Errorf("provider system not initialized")
		}
		modelName := ""
		effortLevel := ""
		for _, p := range providerCfgMgr.GetEnabled() {
			if p.Name == activeName {
				modelName = p.Model
				effortLevel = p.EffortLevel
				break
			}
		}
		if modelName == "" {
			for _, p := range providerCfgMgr.GetEnabled() {
				modelName = p.Model
				effortLevel = p.EffortLevel
				break
			}
		}
		return providerRouter, modelName, effortLevel, nil
	}

	if a.llamaServer != nil && a.llamaServer.IsRunning() {
		status := a.llamaServer.GetStatus()
		modelName := status.ModelName
		if modelName == "" {
			modelName = provider.DefaultModels[provider.ProviderLlamaCPP]
		}
		cfg := provider.ProviderConfig{
			Type:    provider.ProviderLlamaCPP,
			Name:    "Local (llama.cpp)",
			BaseURL: a.llamaServer.GetBaseURL(),
			Model:   modelName,
			Enabled: true,
			// Without this, modelContextWindow (internal/agent/executor.go)
			// finds no ContextTokens on this config, doesn't recognize
			// ProviderLlamaCPP as one of its type-based fallback cases
			// (Claude/Gemini), and falls all the way through to its final
			// 128*1024 default — meaning the agent pipeline's own per-turn
			// token budget (maxTokens in Executor.RunStream) thought a
			// small local model like Phi-3-mini-4k had a 128K window
			// instead of its real 4096, and assembled a prompt sized
			// accordingly. Found live: an agent-mode "selam" turn on
			// Phi-3-mini-4k-instruct produced an 18147-token request
			// against the model's real 4096-token window. CtxSize() is
			// the server's actual running window (post-clampContextSize),
			// the same value buildMessagesForSession's local-model path
			// already budgets against for the *non*-agent chat path.
			ContextTokens: a.llamaServer.CtxSize(),
		}
		return provider.NewRouter([]provider.ProviderConfig{cfg}), modelName, "", nil
	}

	return nil, "", "", errors.New(a.t("Agent modu için bir API sağlayıcısı seçin ya da yerel bir model başlatın (Modeller bölümünden).", "Select an API provider for Agent mode or start a local model (from the Models section)."))
}

// agentRouterFromProviderName builds a single-provider router for the given
// provider name + model, used as the agent's fallback in combined Orchestra+Agent
// mode when no separate active provider is configured. Also returns that
// provider's own configured EffortLevel (pc keeps every field from the
// matched config except Model, which the caller overrides; "" keeps it too).
func (a *App) agentRouterFromProviderName(providerName, model string) (*provider.Router, string, string, error) {
	if orchestra.IsLocal(providerName) {
		return a.localLlamaAgentRouter()
	}
	a.providerMu.RLock()
	cfgMgr := a.providerCfgMgr
	a.providerMu.RUnlock()
	if cfgMgr == nil {
		return nil, "", "", fmt.Errorf("no provider config manager")
	}
	enabled := cfgMgr.GetEnabled()
	// Match on Name (the new identifier) first.
	for _, p := range enabled {
		if p.Name == providerName {
			pc := p
			if model != "" {
				pc.Model = model
			}
			return provider.NewRouter([]provider.ProviderConfig{pc}), pc.Model, pc.EffortLevel, nil
		}
	}
	// Fall back to Type match for backward compatibility: the Orchestra ChiefType
	// holds a provider *type* string ("claude") both in legacy orchestra.json files
	// and in the current default config, so a Name-only lookup would miss it.
	for _, p := range enabled {
		if string(p.Type) == providerName {
			pc := p
			if model != "" {
				pc.Model = model
			}
			return provider.NewRouter([]provider.ProviderConfig{pc}), pc.Model, pc.EffortLevel, nil
		}
	}
	return nil, "", "", fmt.Errorf("orchestra chief provider %q is not enabled", providerName)
}

func (a *App) callAgentStream(ctx context.Context, messages []api.Message, userMsg, sessionID string) <-chan api.StreamChunk {
	outCh := make(chan api.StreamChunk, 128)

	go func() {
		defer close(outCh)
		defer recoverStreamPanic(ctx, outCh, "callAgentStream")

		pMsgs := make([]provider.Message, len(messages))
		for i, m := range messages {
			pMsgs[i] = provider.Message{Role: m.Role, Content: m.Content}
		}

		// A Self-Driving worker turn carries its own provider/model snapshot on
		// the ctx (see tasklist_run.go). Absent that, this is an ordinary
		// interactive call and the path below is unchanged.
		exec := a.agentExecutor
		var agentRouter *provider.Router
		var modelName, effortLevel string
		if trc := taskRunConfigFromCtx(ctx); trc != nil {
			exec = trc.exec
			agentRouter = trc.exec.ActiveRouter()
			modelName, effortLevel = trc.model, trc.effortLevel
			if agentRouter == nil || !agentRouter.HasActiveProvider() {
				msg := a.t("Bu görev için ayarlı bir sağlayıcı yok. Ayarlar › API Sağlayıcıları'ndan bir tane ekle ya da seç veya yerel bir model başlat.",
					"No provider is set up for this task. Add or choose one under Settings › API Providers, or start a local model.")
				a.recordStreamError(ctx, userMsg, "⚠️ "+msg, sessionID)
				trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ " + msg, Done: true})
				return
			}
		} else {
			var err error
			agentRouter, modelName, effortLevel, err = a.resolveAgentProviderForContext(ctx)
			if err != nil {
				a.recordStreamError(ctx, userMsg, "⚠️ "+err.Error(), sessionID)
				trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ " + err.Error(), Done: true})
				return
			}
		}

		// Let "this chat" agent tools (start_self_driving_task) resolve the
		// chat that asked. Not for a Self-Driving worker turn — a task loop
		// must not be able to launch nested task loops.
		if taskRunConfigFromCtx(ctx) == nil {
			ctx = withCurrentChatID(ctx, sessionID)
			// No sub-agents for a message to a list that names its provider: the
			// turn that picks up their result runs on the one of the chat.
			if a.chatSubAgents != nil && sessionID != "" && !staysWithItsProvider(ctx) {
				ctx = tools.WithChatSubAgentService(ctx, chatSubAgentAdapter{a: a, chatID: sessionID})
				ctx = context.WithValue(ctx, chatDelegationRouteKey{}, newChatDelegationRoute(agentRouter, modelName, effortLevel))
			}
		}

		sm := a.getSessionManager()
		projectPath := ""
		if sessionID != "" && sm != nil {
			projectPath = sm.GetWorkingDir(sessionID)
		}

		// PromptTokens here is only a seed-message word-count estimate; it is
		// overwritten with the provider's real prompt-token count in
		// drainAgentStream once the pipeline reports usage on its terminal
		// chunk. It stays as the fallback for providers that report no usage.
		usageMetaVal := usageMeta{Provider: a.turnProviderLabel(ctx), Model: modelName, Category: categoryAgent, PromptTokens: estimateMessagesTokens(messages)}

		if a.chatSubAgents != nil {
			ctx = agent.WithMutationGuard(ctx, a.lockSubAgentProject)
		}

		start := time.Now()
		agentEvents := &agentEventLog{}

		// A Self-Driving worker turn mirrors its tool calls into the list's
		// live activity block, the same way the planner/executor mode's coder
		// step does (emitStepToolActivity). Without this the task card showed
		// nothing but "planning" / "Model: …" for minutes at a time while the
		// worker was in fact reading and writing files — indistinguishable
		// from a hang, which is exactly how users read it.
		taskListID := ""
		if trc := taskRunConfigFromCtx(ctx); trc != nil {
			taskListID = trc.listID
		}

		// Aggregate wall-clock ceiling for one interactive agent turn (see
		// withTurnBudget). The Self-Driving worker path is exempt — the task
		// loop runs its own idle/retry timing.
		turnCtx := ctx
		if taskListID == "" {
			var cancel context.CancelFunc
			turnCtx, cancel = a.withTurnBudget(ctx)
			defer cancel()
			// An interactive turn shows the model's text as it is written.
			turnCtx = agent.WithLiveNarration(turnCtx)
		}
		// The system tools quote the person on the approval screen.
		turnCtx = agent.WithAskedFor(turnCtx, userMsg)
		// Hide built-in integration tools whose backing service is inactive or
		// unconfigured, and load tool groups on demand when active.
		if excluded := a.excludedAgentTools(ctx); len(excluded) > 0 {
			turnCtx = agent.WithExcludedTools(turnCtx, excluded)
		}
		if taskListID == "" {
			if c := a.compactToolsFor(ctx, sessionID); c != nil {
				turnCtx = agent.WithCompactTools(turnCtx, c)
			}
		}

		// Code Mode raises the loop ceilings (coding tasks are long, and the
		// turn has no chat cruft eating the budget), and the sub-mode
		// (plan/auto/build) decides which tools flow without a permission
		// prompt — see codeModeToolAutoApproveSet's doc comment.
		codeMode := codeModeActive(ctx)
		subMode := codeSubModeFromCtx(ctx)
		var am config.AgentModeConfig
		if codeMode {
			a.cfgMu.RLock()
			am = a.cfg.AgentMode
			a.cfgMu.RUnlock()
			if subMode == "" {
				subMode = "auto"
			}
			// CodeModeAutoApproveEdits is "auto" sub-mode's own on/off switch
			// for its auto-approve set — turning it off makes "auto" behave
			// like "plan" for tool approval (still prompts for every edit)
			// without changing the sub-mode itself or its system prompt. It
			// has no effect on "plan" (already prompts for everything) or
			// "build" (its own fixed set has no toggle).
			approveSubMode := subMode
			if subMode == "auto" && !am.CodeModeAutoApproveEdits {
				approveSubMode = ""
			}
			turnCtx = agent.WithTurnOverrides(turnCtx, agent.TurnOverrides{
				MaxIters:         am.CodeModeMaxIterations,
				MaxContinuations: am.CodeModeMaxContinuations,
				CodeSubMode:      approveSubMode,
			})
		}

		// planSaved is set from the pipeline's own goroutine inside onEvent,
		// strictly before that goroutine's eventual terminal send on
		// streamCh (same happens-before relationship agentEventLog already
		// relies on) — safe to read plainly after RunStreamWithRouter's
		// channel is fully drained below, no atomic needed for a single
		// write-then-single-read across that boundary, but atomic.Bool costs
		// nothing and removes any doubt.
		var planSaved atomic.Bool
		onEvent := func(ev agent.AgentEvent) {
			// A piece of the model's text as it streams is live-only: forwarded
			// to the client, never recorded (the whole step arrives afterwards
			// as one EventNarration, which is).
			if ev.Type == agent.EventNarrationDelta {
				agentEvents.noteDelta(ev.Content)
				chunkData, _ := json.Marshal(ev)
				trySend(ctx, outCh, api.StreamChunk{Content: string(chunkData), FinishReason: "agent_event"})
				return
			}
			if ev.Type == agent.EventNarration {
				agentEvents.resetLive()
			}
			agentEvents.add(ev)
			a.recordWorkingSetEvent(sessionID, ev)
			if taskListID != "" {
				a.emitStepToolActivity(taskListID, ev)
			}
			if ev.Type == agent.EventToolResult && ev.ToolName == "save_code_plan" && ev.Error == "" {
				planSaved.Store(true)
			}
			emitBrowserFrame(ctx, outCh, ev)
			chunkData, _ := json.Marshal(ev)
			trySend(ctx, outCh, api.StreamChunk{
				Content:      string(chunkData),
				FinishReason: "agent_event",
			})
		}

		streamCh, err := exec.RunStreamWithRouter(turnCtx, agentRouter, sessionID, modelName, effortLevel, pMsgs, onEvent, projectPath)
		if err != nil {
			logx.Printf("Agent error: %v", err)
			a.noteProviderFailure(usageMetaVal.Provider, usageMetaVal.Model, err.Error())
			a.recordStreamError(ctx, userMsg, "⚠️ "+err.Error(), sessionID)
			trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ " + err.Error(), Done: true})
			return
		}

		finishReason, chainable, stats := a.drainAgentStream(turnCtx, streamCh, outCh, start, userMsg, sessionID, &usageMetaVal, agentEvents)
		if !chainable {
			return // drainAgentStream already sent its own terminal Done (or error+Done)
		}

		// Code Mode "plan" sub-mode chaining (decision 1/4 of
		// docs/plans/PLAN_code_submodes.md): only when this pass actually
		// saved a plan, only when the turn is genuinely in "plan" sub-mode
		// (not e.g. already "build"), and only for an ordinary interactive
		// turn (never a Self-Driving worker turn — task lists are a
		// completely separate orchestration this feature doesn't touch).
		if !codeMode || subMode != "plan" || !planSaved.Load() || taskListID != "" {
			trySend(ctx, outCh, api.StreamChunk{Done: true, FinishReason: finishReason, Stats: stats})
			return
		}

		// Local-model turns fold the system prompt into a user-role message
		// instead of a separate system-role one (buildMessagesForSession's
		// a.llamaServer.IsRunning() branch, internal/app/helpers.go) — the
		// pMsgs[0]-is-the-system-message rewrite below assumes an
		// external-provider turn and would silently corrupt a local turn's
		// first history message instead. Rather than build a second,
		// role-agnostic rewrite path for a narrow combination (Code Mode +
		// local model + plan sub-mode + auto-permission on), fall back to
		// the plain-text-confirm flow below exactly as if auto-permission
		// were off — see docs/plans/PLAN_code_submodes.md's "Bilinen sınır"
		// section for the reasoning.
		localModelTurn := a.localTurn()
		// Defensive: the direct-continuation rewrite below assumes pMsgs[0]
		// is the turn's system-role message, true today for every non-local
		// Code Mode turn (helpers.go always prepends a non-empty
		// codeSubModeDirective as msgs[0] there) — if that ever stops
		// holding, fail safe into the ask-by-text path instead of silently
		// overwriting the wrong message.
		firstMsgIsSystem := len(pMsgs) > 0 && pMsgs[0].Role == "system"

		if localModelTurn || !firstMsgIsSystem || !a.agentExecutor.GetAutoPermission() {
			// Ask-by-text path: the model's own reply (guided by
			// codePlanDirective) already asked the user whether to move to
			// build/auto. Mark this chat as awaiting that answer so the very
			// next user message gets a one-shot check (chat.go's
			// sendMessageStreamCore) instead of routing straight through.
			if sm := a.getSessionManager(); sm != nil {
				if err := sm.SetAwaitingPlanDecision(sessionID, true); err != nil {
					logx.Printf("CODE-SUBMODE: SetAwaitingPlanDecision(%s): %v", sessionID, err)
				}
			}
			trySend(ctx, outCh, api.StreamChunk{Done: true, FinishReason: finishReason, Stats: stats})
			return
		}

		// Auto-permission is on: switch this chat to "build" and continue
		// executing the plan immediately, in this same SSE response — a
		// second, separate stream would arrive after the client's original
		// request already closed (see drainAgentStream's doc comment on why
		// only one terminal Done can ever go out per response).
		if sm := a.getSessionManager(); sm != nil {
			if err := sm.SetCodeSubMode(sessionID, "build"); err != nil {
				logx.Printf("CODE-SUBMODE: SetCodeSubMode(%s, build): %v", sessionID, err)
			}
		}
		trySend(ctx, outCh, api.StreamChunk{FinishReason: "code_submode_changed", Content: "build"})

		buildSystemPrompt := codeSubModeDirective(am, "build") + buildAgentSystemPrompt()
		pMsgs[0] = provider.Message{Role: "system", Content: buildSystemPrompt}
		pMsgs = append(pMsgs, provider.Message{
			Role:    "user",
			Content: "<memo-internal>Auto-permission is on. The plan you just saved was approved automatically — continue and execute it now in build mode.</memo-internal>",
		})
		turnCtx = agent.WithTurnOverrides(turnCtx, agent.TurnOverrides{
			MaxIters:         am.CodeModeMaxIterations,
			MaxContinuations: am.CodeModeMaxContinuations,
			CodeSubMode:      "build",
		})

		buildStreamCh, err := exec.RunStreamWithRouter(turnCtx, agentRouter, sessionID, modelName, effortLevel, pMsgs, onEvent, projectPath)
		if err != nil {
			logx.Printf("Agent error (build continuation): %v", err)
			a.noteProviderFailure(usageMetaVal.Provider, usageMetaVal.Model, err.Error())
			// The plan step already ran its tools: they stay on the message.
			a.recordStreamError(ctx, userMsg, "⚠️ "+err.Error(), sessionID, agentEvents.snapshot())
			trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ " + err.Error(), Done: true})
			return
		}
		buildFinishReason, buildChainable, buildStats := a.drainAgentStream(turnCtx, buildStreamCh, outCh, start, userMsg, sessionID, &usageMetaVal, agentEvents)
		if buildChainable {
			trySend(ctx, outCh, api.StreamChunk{Done: true, FinishReason: buildFinishReason, Stats: buildStats})
		}
	}()

	return outCh
}

// agentEventLog accumulates agent tool-execution events across the lifetime
// of one callAgentStream call. Two goroutines touch it: the pipeline's own
// worker goroutine appends to it (via the onEvent callback passed to
// agent.Executor.RunStream, which starts that goroutine and returns
// immediately — RunStream does not block until the pipeline finishes), while
// callAgentStream's goroutine reads it once the stream completes, to hand
// the full event list to finishStream for session recording. A plain
// `var agentEvents []interface{}` (the previous shape) raced on exactly
// that: append vs. read with no synchronization (caught by
// TestSendMessage_AgentModeOn_SendsToolDefinitions under -race, the first
// test to actually drive a real agent pipeline run to completion). It was
// also silently wrong even ignoring the race — the read happened once,
// immediately after RunStream returned (i.e. right as the pipeline started,
// before any tool call could have run), and that stale near-empty snapshot
// is what got passed into drainAgentStream and ultimately persisted as the
// turn's agent-event history, regardless of how many tool calls actually
// ran before the stream later finished. snapshot() must be called only
// once the stream is actually done (drainAgentStream's two finishStream
// call sites), not at RunStream's return time.
type agentEventLog struct {
	mu     sync.Mutex
	events []interface{}
	// live is the text of the step the model is writing right now: pieces of
	// it arrive as EventNarrationDelta (live-only, never recorded) and it is
	// cleared when the whole step lands as EventNarration. A turn the user
	// stops in the middle of a step would otherwise lose exactly what they
	// had been watching.
	live strings.Builder
}

// noteDelta remembers a piece of the step that is still being written.
func (l *agentEventLog) noteDelta(s string) {
	if l == nil || s == "" {
		return
	}
	l.mu.Lock()
	l.live.WriteString(s)
	l.mu.Unlock()
}

// resetLive forgets the in-progress step (it arrived whole, or the step ended).
func (l *agentEventLog) resetLive() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.live.Reset()
	l.mu.Unlock()
}

// stopState reads the in-progress step and the recorded events in ONE locked
// step: read separately, a narration event landing between the two reads would
// save the same words twice (as the reply and as a narration event).
func (l *agentEventLog) stopState() (live string, events []interface{}) {
	if l == nil {
		return "", nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	live = l.live.String()
	if len(l.events) > 0 {
		events = make([]interface{}, len(l.events))
		copy(events, l.events)
	}
	return live, events
}

func (l *agentEventLog) add(ev interface{}) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if now, ok := ev.(agent.AgentEvent); ok && now.Type == agent.EventFileChanges {
		// Each one replaces the shorter list the turn sent before.
		l.events = slices.DeleteFunc(l.events, func(old interface{}) bool {
			e, ok := old.(agent.AgentEvent)
			return ok && e.Type == agent.EventFileChanges && e.TurnID == now.TurnID
		})
	}
	l.events = append(l.events, ev)
}

// snapshot returns a defensive copy — the caller (finishStream, eventually
// sessions.Manager) must not share backing storage with a slice this log
// might still be appending to concurrently.
func (l *agentEventLog) snapshot() []interface{} {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.events) == 0 {
		return nil
	}
	out := make([]interface{}, len(l.events))
	copy(out, l.events)
	return out
}

// drainAgentStream reads streamCh (the agent pipeline's own output) until it
// closes or ctx is cancelled, forwarding content to outCh and finishing the
// turn (finishStream + a terminal Done/Error chunk) on every exit path.
//
// Extracted out of callAgentStream's closure so this exact fan-in logic is
// directly unit-testable against a hand-built streamCh, without needing a
// real agent.Executor/Pipeline round trip — see
// TestDrainAgentStream_EmptyChannelSendsTerminalChunk (BUG_REPORT.md SF-5):
// every current Pipeline.RunStream exit path already sends a terminal chunk
// before closing its channel, so the bug this guards against (streamCh
// closing with zero chunks ever received) isn't reachable through today's
// real pipeline — this is deliberate defense-in-depth against a future
// change to that pipeline (or a different agent.Executor implementation)
// introducing exactly that gap, matching the same "every branch sends a
// terminal chunk" rule already enforced in internal/agentcli's own
// ChatCompletionStream implementations.
// drainAgentStream reads streamCh (the pipeline's raw provider-level stream)
// to completion, persisting the turn via finishStream and forwarding
// content chunks onto outCh. Three of its four exit paths — context
// cancellation, a mid-stream error, and an empty final reply — always send
// their own terminal Done chunk and return chainable=false: those must end
// the SSE response immediately, exactly as this method did before it grew a
// return value at all.
//
// The remaining path ("stop": either the provider's own terminal chunk.Done,
// or the fallback case of a non-empty reply with no explicit Done) does NOT
// send Done itself — it returns (finishReason, true) so the caller decides
// whether to send Done now or run another pass onto the same outCh first.
// This exists for callAgentStream's Code Mode "plan" sub-mode chaining: a
// real SSE response can carry exactly one terminal Done
// (handlers_flutter.go's streamSSE returns the instant it sees one), so a
// build-mode continuation appended after a plan is saved must run BEFORE
// this call's Done goes out, never as a second, separate stream. Every
// other caller (callWebSearchAgentStream, and this file's own tests) simply
// sends Done itself when chainable is true — see callWebSearchAgentStream's
// call site for the minimal pattern.
func (a *App) drainAgentStream(ctx context.Context, streamCh <-chan provider.StreamChunk, outCh chan<- api.StreamChunk, start time.Time, userMsg, sessionID string, usageMetaVal *usageMeta, agentEvents *agentEventLog) (finishReason string, chainable bool, stats *api.MessageStats) {
	var fullReply strings.Builder
	var fullThinking strings.Builder
	// The agent pipeline attaches a real cross-iteration token accounting to
	// its terminal chunk (see internal/agent/pipeline.go). Fold it into
	// usageMetaVal.PromptTokens (which otherwise holds only a word-count
	// estimate of the seed messages) and pass the real completion count on to
	// finishStream instead of the historical literal 0.
	completionTokens := 0
	var firstGenAt time.Time
	applyUsage := func(u *provider.Usage) {
		if u == nil {
			return
		}
		if u.PromptTokens > 0 && usageMetaVal != nil {
			usageMetaVal.PromptTokens = u.PromptTokens
			usageMetaVal.PromptReal = true
			// The cache split belongs to the same report as PromptTokens and
			// must move with it: assigned here rather than in its own
			// `if u.CachedPromptTokens > 0` block, so a later usage report
			// with a real prompt total but no cache hit (a fresh window, a
			// provider that stopped reporting) overwrites a stale split
			// instead of leaving the previous turn's figures attached to it.
			usageMetaVal.Cache = usageCacheTokens(u)
		}
		if u.CompletionTokens > 0 {
			completionTokens = u.CompletionTokens
		}
	}
	// soFar is what the turn had produced when it was cut short. Agent turns
	// mostly write next to their tool calls, so the reply proper is often still
	// empty then: fall back to the step that was being written, which is what was
	// on screen.
	soFar := func() (partial string, events []interface{}) {
		partial = fullReply.String()
		live, events := agentEvents.stopState()
		if strings.TrimSpace(partial) == "" {
			partial = live
		}
		return partial, events
	}
	// interrupted ends a turn that was cut from outside: the person pressed stop,
	// or its time was up.
	interrupted := func() (string, bool, *api.MessageStats) {
		partial, events := soFar()
		a.endInterruptedTurn(withThinking(ctx, fullThinking.String()), outCh, start, completionTokens, partial, fullReply.Len() > 0, userMsg, sessionID, usageMetaVal, events)
		return "", false, nil
	}
	for {
		chunk, ok, ctxDone := recvChunk(ctx, streamCh)
		if ctxDone {
			return interrupted()
		}
		if !ok {
			break
		}
		applyUsage(chunk.Usage)
		if chunk.Thinking != "" {
			if firstGenAt.IsZero() {
				firstGenAt = time.Now()
			}
			fullThinking.WriteString(chunk.Thinking)
			trySend(ctx, outCh, api.StreamChunk{Thinking: chunk.Thinking})
		}
		if chunk.Error != "" {
			// The pipeline notices the cancelled context too and reports it as an
			// error of its own ("Agent execution cancelled").
			if ctx.Err() != nil {
				return interrupted()
			}
			a.noteProviderFailure(usageMetaVal.Provider, usageMetaVal.Model, chunk.Error)
			errMsg := "⚠️ " + chunk.Error
			partial, events := soFar()
			a.recordFailedTurn(withThinking(ctx, fullThinking.String()), userMsg, partial, errMsg, sessionID, events)
			trySend(ctx, outCh, api.StreamChunk{Error: errMsg, Done: true})
			return "", false, nil
		}

		if chunk.Content != "" {
			if firstGenAt.IsZero() {
				firstGenAt = time.Now()
			}
			fullReply.WriteString(chunk.Content)
			trySend(ctx, outCh, api.StreamChunk{Content: chunk.Content})
		}

		if chunk.Done {
			st := a.finishStream(withEvalStart(withThinking(ctx, fullThinking.String()), firstGenAt), start, completionTokens, chunk.FinishReason, fullReply.String(), userMsg, sessionID, usageMetaVal, agentEvents.snapshot())
			return chunk.FinishReason, true, st
		}
	}

	if ctx.Err() != nil {
		return interrupted()
	}
	if fullReply.Len() > 0 {
		st := a.finishStream(withEvalStart(withThinking(ctx, fullThinking.String()), firstGenAt), start, completionTokens, "stop", fullReply.String(), userMsg, sessionID, usageMetaVal, agentEvents.snapshot())
		return "stop", true, st
	}
	a.recordStreamError(withThinking(ctx, fullThinking.String()), userMsg, a.t("⚠️ Agent boş yanıt döndürdü", "⚠️ Agent returned an empty response"), sessionID, agentEvents.snapshot())
	trySend(ctx, outCh, api.StreamChunk{Error: a.t("⚠️ Agent boş yanıt döndürdü", "⚠️ Agent returned an empty response"), Done: true})
	return "", false, nil
}

// callWebSearchAgentStream runs a scoped (web_search + fetch_page only)
// agent pipeline for plain (non-agent) chat when the web-search toggle is
// on — see agent.NewWebSearchExecutor's doc comment for why. It replaces
// the old design (buildMessagesForSession used to blindly run
// websearch.Search on every single message, injecting results into the
// system prompt whether or not the message actually needed them, and only
// skipped this when agent mode was also on — see BUG_REPORT/handoff history
// for the two separate user reports this caused: results built from the
// raw, un-distilled user message, and the search running "indiscriminately"
// even for a bare greeting). The model decides per message, via native
// function-calling, whether it needs either tool at all — at zero extra
// network/LLM cost when it decides not to — same shape full agent mode
// already uses for its whole toolset, just scoped to these two.
//
// Deliberately does not forward agent_event chunks to outCh (unlike
// callAgentStream) and does not record them into agentEvents either — full
// agent mode's tool-badge UI (_AgentStatusBar/_AgentStatusBadge in
// chat_message_list.dart) is intentionally not part of this mode's UX; the
// only visible signal is the existing "Webde aranıyor.../Sayfa okunuyor..."
// typing-line status (streamingStatusProvider), fired here exactly when a
// tool actually starts executing — not, like the old design's pre-emptive
// chunk in SendMessageStream, unconditionally on every message regardless
// of whether a search happens.
func (a *App) callWebSearchAgentStream(ctx context.Context, messages []api.Message, userMsg, sessionID string) <-chan api.StreamChunk {
	outCh := make(chan api.StreamChunk, 128)

	go func() {
		defer close(outCh)
		defer recoverStreamPanic(ctx, outCh, "callWebSearchAgentStream")

		pMsgs := make([]provider.Message, len(messages))
		for i, m := range messages {
			pMsgs[i] = provider.Message{Role: m.Role, Content: m.Content}
		}

		agentRouter, modelName, effortLevel, err := a.resolveAgentProviderForContext(ctx)
		if err != nil {
			a.recordStreamError(ctx, userMsg, "⚠️ "+err.Error(), sessionID)
			trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ " + err.Error(), Done: true})
			return
		}

		sm := a.getSessionManager()
		projectPath := ""
		if sessionID != "" && sm != nil {
			projectPath = sm.GetWorkingDir(sessionID)
		}

		usageMetaVal := usageMeta{Provider: a.turnProviderLabel(ctx), Model: modelName, Category: categoryWebSearch, PromptTokens: estimateMessagesTokens(messages)}

		start := time.Now()
		agentEvents := &agentEventLog{}

		// RunStreamWithRouter, not SyncRouter+RunStream — a.webSearchExecutor
		// is one shared Executor every web-search-mode chat turn uses (unlike
		// task/WhatsApp/sub-agent executors, which each get their own private
		// instance), and streams are only serialized per chat ID, not
		// globally (chat_locks.go). Two concurrent web-search turns on
		// different chats could otherwise interleave their SyncRouter calls
		// with each other's RunStream, silently running one chat's tools
		// against the other chat's resolved provider — see
		// RunStreamWithRouter's own doc comment (O5), which already fixed
		// the identical race for a.agentExecutor; this executor had been
		// left on the old, still-racy two-step pattern.
		turnCtx, cancel := a.withTurnBudget(ctx)
		defer cancel()
		streamCh, err := a.webSearchExecutor.RunStreamWithRouter(turnCtx, agentRouter, sessionID, modelName, effortLevel, pMsgs, func(ev agent.AgentEvent) {
			if ev.Type == agent.EventToolExecuting && (ev.ToolName == "web_search" || ev.ToolName == "fetch_page") {
				trySend(ctx, outCh, api.StreamChunk{FinishReason: "status", Content: ev.ToolName})
			}
		}, projectPath)

		if err != nil {
			logx.Printf("Web search agent error: %v", err)
			a.noteProviderFailure(usageMetaVal.Provider, usageMetaVal.Model, err.Error())
			a.recordStreamError(ctx, userMsg, "⚠️ "+err.Error(), sessionID)
			trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ " + err.Error(), Done: true})
			return
		}

		// This call path never chains an extra pass (that's Code Mode "plan"
		// sub-mode-only, in callAgentStream) — a "normal stop" here always
		// just means send Done immediately, same as every other exit.
		if finishReason, chainable, stats := a.drainAgentStream(turnCtx, streamCh, outCh, start, userMsg, sessionID, &usageMetaVal, agentEvents); chainable {
			trySend(ctx, outCh, api.StreamChunk{Done: true, FinishReason: finishReason, Stats: stats})
		}
	}()

	return outCh
}

// callAgentWithOrchestra runs when both agent mode and orchestra mode are enabled.
func (a *App) callAgentWithOrchestra(ctx context.Context, messages []api.Message, userMsg, sessionID string) <-chan api.StreamChunk {
	outCh := make(chan api.StreamChunk, 128)

	go func() {
		defer close(outCh)
		defer recoverStreamPanic(ctx, outCh, "callAgentWithOrchestra")

		start := time.Now()

		var userPrompt string
		var systemPrompt string
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == "user" {
				if text := messages[i].GetTextContent(); text != "" {
					userPrompt = text
					break
				}
			}
		}
		for _, msg := range messages {
			if msg.Role == "system" {
				if text, ok := msg.Content.(string); ok {
					systemPrompt = text
				}
				break
			}
		}
		if userPrompt == "" {
			trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ No user message found", Done: true})
			return
		}

		conversationCtx := buildConversationContext(messages, userPrompt)
		if systemPrompt != "" {
			// Active-skill instructions are already part of systemPrompt by
			// the time messages reaches here (baked in by
			// buildMessagesForSession, helpers.go) — appending
			// buildActiveSkillPrompt() again here would duplicate them for
			// every real caller of this function, which all build messages
			// that way.
			conversationCtx = "System instructions: " + systemPrompt + "\n\n---\n\n" + conversationCtx
		}

		// Only the chief talks to the user with its own words. Plan/task
		// activity lives in the right-side activity panel; each task's real
		// tool activity (permission dialogs, tool results) streams as normal
		// agent_event chunks, exactly like a non-Orchestra agent chat turn.
		var fullBuf strings.Builder
		var fullBufMu sync.Mutex
		// outAccum tracks total model output tokens (specialists + chief) for
		// the token counter. Guarded by fullBufMu because parallel tasks
		// invoke the callback concurrently.
		var outAccum int

		// emitActivity streams a structured step to the right-side activity panel.
		// It's additive to the human text — the panel renders these as live cards.
		emitActivity := func(step map[string]interface{}) {
			payload, err := json.Marshal(step)
			if err != nil {
				return
			}
			trySend(ctx, outCh, api.StreamChunk{Content: string(payload), FinishReason: "activity"})
		}

		// Live token counter (Claude-Code style). Input is fixed for the turn;
		// output grows as the orchestra/agent produces text.
		budget := a.apiContextBudget()
		// conversationCtx already embeds systemPrompt (prepended above) — don't
		// add it again or the input count is inflated ~2x.
		inputTokens := estimateContentTokens(conversationCtx)
		emitUsage := func(outputTokens int) {
			payload, err := json.Marshal(map[string]int{
				"input":  inputTokens,
				"output": outputTokens,
				"budget": budget,
			})
			if err != nil {
				return
			}
			trySend(ctx, outCh, api.StreamChunk{Content: string(payload), FinishReason: "usage"})
		}
		emitUsage(0)

		// Resolved once, up front, so every task's specialist executes real
		// tool calls through the same agent (provider/model/sandbox) this
		// chat is actually configured with — see AgentTaskRunner's and
		// RunAgentTasks's doc comments for why tasks need this instead of a
		// plain ChatCompletion.
		agentRouter, modelName, effortLevel, err := a.resolveAgentProviderForContext(ctx)
		if err != nil {
			// Combined mode: an Orchestra-configured user often has no separate
			// "active provider" set, so the agent half would otherwise fail here.
			// Fall back to the Orchestra chief's provider so the two systems stay
			// connected.
			ocfg := a.orchestraConductor.Config()
			if r, m, el, ferr := a.agentRouterFromProviderName(ocfg.ChiefType, ocfg.ChiefModel); ferr == nil {
				agentRouter, modelName, effortLevel = r, m, el
			} else {
				a.recordStreamError(ctx, userMsg, "⚠️ "+err.Error(), sessionID)
				trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ " + err.Error(), Done: true})
				return
			}
		}
		sm := a.getSessionManager()
		projectPath := ""
		if sessionID != "" && sm != nil {
			projectPath = sm.GetWorkingDir(sessionID)
		}

		pMsgs := make([]provider.Message, len(messages))
		for i, m := range messages {
			pMsgs[i] = provider.Message{Role: m.Role, Content: m.Content}
		}

		var agentEventsMu sync.Mutex
		var agentEvents []interface{}

		// agentRunner gives each task's specialist real tool access (file,
		// command, web) via the same pipeline a direct agent chat uses —
		// sandboxed and permission-gated, so a live permission dialog still
		// appears exactly like it would outside Orchestra. taskPrompt
		// becomes one more user turn on top of the real conversation
		// history (pMsgs), never a fabricated assistant claim about what
		// happened — that's what caused the self-fulfilling "I don't have
		// tool access" failures this replaces (see RunAgentTasks).
		// The task runs on the model its role was given, whatever the chat uses.
		agentRunner := func(taskCtx context.Context, task orchestra.OrchestraTask, taskPrompt string, onEvent func(string)) (string, error) {
			router, model, effort, rerr := a.orchestraTaskRouter(task)
			if rerr != nil {
				return "", rerr
			}
			if router == nil {
				router, model, effort = agentRouter, modelName, effortLevel
			}
			taskMsgs := append(append([]provider.Message{}, pMsgs...), provider.Message{Role: "user", Content: taskPrompt})
			streamCh, err := a.agentExecutor.RunStreamWithRouter(taskCtx, router, sessionID, model, effort, taskMsgs, func(ev agent.AgentEvent) {
				agentEventsMu.Lock()
				agentEvents = append(agentEvents, ev)
				agentEventsMu.Unlock()
				if chunkData, merr := json.Marshal(ev); merr == nil {
					onEvent(string(chunkData))
				}
			}, projectPath)
			if err != nil {
				return "", err
			}
			var sb strings.Builder
			for chunk := range streamCh {
				if chunk.Error != "" {
					return sb.String(), fmt.Errorf("%s", chunk.Error)
				}
				sb.WriteString(chunk.Content)
				if chunk.Done {
					break
				}
			}
			return sb.String(), nil
		}

		turnCtx, cancelTurn := a.withTurnBudget(ctx)
		defer cancelTurn()
		orchestraResult, _, err := a.orchestraConductor.RunAgentTasks(turnCtx, conversationCtx, func(up orchestra.ProgressUpdate) {
			select {
			case <-ctx.Done():
				return
			default:
			}
			switch up.Type {
			case orchestra.ProgressPlan:
				// Process only — the working animation + activity panel cover it.
			case orchestra.ProgressPlanReady:
				// Seed the activity panel with the full plan (all pending).
				// Nothing goes to the conversation — only the chief speaks.
				for i, t := range up.Tasks {
					desc := t.Context
					if desc == "" {
						desc = t.Prompt
					}
					emitActivity(map[string]interface{}{
						"id":       fmt.Sprintf("task-%d", i),
						"kind":     "task",
						"title":    string(t.Role),
						"subtitle": desc,
						"status":   "pending",
					})
				}
			case orchestra.ProgressTaskStart:
				emitActivity(map[string]interface{}{
					"id":     fmt.Sprintf("task-%d", up.Index),
					"kind":   "task",
					"title":  string(up.Role),
					"status": "running",
				})
			case orchestra.ProgressTaskChunk:
				// agentRunner forwards each real agent.AgentEvent here as raw
				// JSON — pass it straight through as a normal agent_event
				// chunk so permission dialogs and tool-activity render live,
				// exactly like a non-Orchestra agent chat turn.
				if up.Content != "" {
					trySend(ctx, outCh, api.StreamChunk{Content: up.Content, FinishReason: "agent_event"})
				}
			case orchestra.ProgressTaskDone:
				if up.Error != "" {
					emitActivity(map[string]interface{}{
						"id":     fmt.Sprintf("task-%d", up.Index),
						"kind":   "task",
						"title":  string(up.Role),
						"status": "error",
						"detail": up.Error,
					})
				} else {
					emitActivity(map[string]interface{}{
						"id":          fmt.Sprintf("task-%d", up.Index),
						"kind":        "task",
						"title":       string(up.Role),
						"status":      "done",
						"duration_ms": up.DurationMs,
					})
					// Count the specialist's output toward the token meter without
					// ever showing its raw text in the conversation.
					fullBufMu.Lock()
					outAccum += estimateContentTokens(up.Content)
					out := outAccum
					fullBufMu.Unlock()
					emitUsage(out)
				}
			case orchestra.ProgressSynthChunk:
				fullBufMu.Lock()
				fullBuf.WriteString(up.Content)
				fullBufMu.Unlock()
				trySend(ctx, outCh, api.StreamChunk{Content: up.Content})
			}
		}, agentRunner)
		if err != nil {
			fullBufMu.Lock()
			partial := fullBuf.String()
			fullBufMu.Unlock()
			agentEventsMu.Lock()
			events := append([]interface{}(nil), agentEvents...)
			agentEventsMu.Unlock()
			if turnCtx.Err() != nil {
				meta := usageMeta{Provider: a.turnProviderLabel(ctx), Model: modelName, Category: categoryAgent, PromptTokens: inputTokens}
				a.endInterruptedTurn(turnCtx, outCh, start, 0, partial, partial != "", userMsg, sessionID, &meta, events)
				return
			}
			a.recordStreamError(ctx, userMsg, a.t("⚠️ Orchestra hatası: ", "⚠️ Orchestra error: ")+a.orchestraErrText(err), sessionID, events)
			trySend(ctx, outCh, api.StreamChunk{Error: a.t("⚠️ Orchestra hatası: ", "⚠️ Orchestra error: ") + a.orchestraErrText(err), Done: true})
			return
		}

		fullBufMu.Lock()
		finalContent := fullBuf.String()
		fullBufMu.Unlock()
		if finalContent == "" {
			finalContent = orchestraResult
		}

		fullBufMu.Lock()
		outAccum += estimateContentTokens(finalContent)
		fullBufMu.Unlock()
		emitUsage(outAccum)

		usageMetaVal := usageMeta{Provider: a.turnProviderLabel(ctx), Model: modelName, Category: categoryAgent, PromptTokens: inputTokens}
		agentEventsMu.Lock()
		finalEvents := agentEvents
		agentEventsMu.Unlock()
		st := a.finishStream(ctx, start, 0, "stop", finalContent, userMsg, sessionID, &usageMetaVal, finalEvents)
		trySend(ctx, outCh, api.StreamChunk{Done: true, FinishReason: "stop", Stats: st})
	}()

	return outCh
}

func (a *App) callLLMStream(ctx context.Context, messages []api.Message, userMsg, imagePath, filePath, sessionID string) <-chan api.StreamChunk {
	outCh := make(chan api.StreamChunk, 128)
	// Every plain (non-agent) chat turn goes through this one function
	// regardless of branch (Orchestra/external provider/local llama.cpp)
	// — the desktop mascot's activity signal for ordinary conversation
	// (agent tool calls are covered separately, at agent.Executor's own
	// choke point). "thinking" until the first content/thinking chunk
	// arrives, "generating" while it streams (re-armed every few seconds
	// so a long response doesn't auto-idle mid-stream), idle on Done.
	setActivity(models.ActivityThinking, "")

	// Orchestra mode takes priority
	a.providerMu.RLock()
	orchEnabled := a.orchestraConductor != nil && a.orchestraConductor.Config().Enabled
	a.providerMu.RUnlock()
	if orchEnabled && subscriptionTextRouteFromCtx(ctx) == nil {
		a.providerMu.RLock()
		if a.activeProviderName != "" {
			logx.Printf("ORCHESTRA: overriding active provider '%s' - orchestra mode uses its own provider configuration", a.activeProviderName)
		}
		a.providerMu.RUnlock()

		go func() {
			defer close(outCh)
			defer recoverStreamPanic(ctx, outCh, "callLLMStream/orchestra")

			var userPrompt string
			var systemPrompt string
			for i := len(messages) - 1; i >= 0; i-- {
				if messages[i].Role == "user" {
					if text := messages[i].GetTextContent(); text != "" {
						userPrompt = text
						break
					}
				}
			}
			for _, msg := range messages {
				if msg.Role == "system" {
					if text, ok := msg.Content.(string); ok {
						systemPrompt = text
					}
					break
				}
			}
			if userPrompt == "" {
				trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ No user message found", Done: true})
				return
			}

			conversationCtx := buildConversationContext(messages, userPrompt)
			if systemPrompt != "" {
				conversationCtx = "System instructions: " + systemPrompt + "\n\n---\n\n" + conversationCtx
			}

			start := time.Now()
			ocfg := a.orchestraConductor.Config()
			usageMetaVal := usageMeta{Provider: "orchestra", Model: ocfg.ChiefModel, Category: categoryChat, PromptTokens: estimateContentTokens(conversationCtx)}

			trySend(ctx, outCh, api.StreamChunk{Content: "🎵 **Orchestra Mode Active**\n"})
			trySend(ctx, outCh, api.StreamChunk{Content: fmt.Sprintf(a.t("🧙 Şef: %s/%s\n\n", "🧙 Chief: %s/%s\n\n"), ocfg.ChiefType, ocfg.ChiefModel)})

			var fullBuf strings.Builder
			var fullBufMu sync.Mutex

			finalResponse, _, err := a.orchestraConductor.RunWithProgress(ctx, conversationCtx, func(up orchestra.ProgressUpdate) {
				select {
				case <-ctx.Done():
					return
				default:
				}
				switch up.Type {
				case orchestra.ProgressPlan:
					trySend(ctx, outCh, api.StreamChunk{Content: a.t("🧠 **Şef planlıyor...**\n\n", "🧠 **Chief is planning...**\n\n")})
				case orchestra.ProgressPlanChunk:
					fullBufMu.Lock()
					fullBuf.WriteString(up.Content)
					fullBufMu.Unlock()
					trySend(ctx, outCh, api.StreamChunk{Content: up.Content})
				case orchestra.ProgressTaskStart:
					trySend(ctx, outCh, api.StreamChunk{Content: up.Content})
				case orchestra.ProgressTaskChunk:
					// Live display only — full content is buffered once on TaskDone.
					trySend(ctx, outCh, api.StreamChunk{Content: up.Content})
				case orchestra.ProgressTaskDone:
					if up.Error != "" {
						chunk := fmt.Sprintf("\n❌ **%s** | %s ⚠️ %s\n\n", up.Role, up.ModelType, up.Error)
						trySend(ctx, outCh, api.StreamChunk{Content: chunk})
					} else {
						if up.Content != "" {
							fullBufMu.Lock()
							fullBuf.WriteString(up.Content)
							fullBufMu.Unlock()
						}
						tokEst := estimateContentTokens(up.Content)
						chunk := fmt.Sprintf("\n✅ **%s** | %s (%dms, ~%d token)\n", up.Role, up.ModelType, up.DurationMs, tokEst)
						trySend(ctx, outCh, api.StreamChunk{Content: chunk})
					}
				case orchestra.ProgressSynthChunk:
					fullBufMu.Lock()
					fullBuf.WriteString(up.Content)
					fullBufMu.Unlock()
					trySend(ctx, outCh, api.StreamChunk{Content: up.Content})
				}
			})
			fullBufMu.Lock()
			fullBufStr := fullBuf.String()
			fullBufMu.Unlock()
			if err != nil && ctx.Err() != nil {
				a.endInterruptedTurn(ctx, outCh, start, 0, fullBufStr, fullBufStr != "", userPrompt, sessionID, &usageMetaVal, nil)
				return
			}
			if err != nil {
				// O1: this used to call finishStream with fullBufStr (often
				// empty — the chief/specialist chain can fail before any
				// content streams) and finishReason "error", which persists
				// whatever that string is as the assistant's saved reply —
				// never the actual error. The live SSE chunk below shows the
				// error to whoever is watching right now, but reloading or
				// scrolling back showed an empty assistant bubble with zero
				// indication anything went wrong. Every sibling error branch
				// in this file (including the agent+orchestra path just
				// above) uses recordStreamError instead, which persists the
				// error text itself; do the same here, keeping any partial
				// content that did stream before the failure.
				errMsg := "⚠️ " + a.orchestraErrText(err)
				saved := errMsg
				if fullBufStr != "" {
					saved = fullBufStr + "\n\n" + errMsg
				}
				a.recordStreamError(ctx, userPrompt, saved, sessionID)
				trySend(ctx, outCh, api.StreamChunk{Error: errMsg, Done: true})
				return
			}

			finalContent := fullBufStr
			if finalContent == "" {
				finalContent = finalResponse
			}

			tokenCount := estimateContentTokens(finalContent)

			st := a.finishStream(ctx, start, tokenCount, "stop", finalContent, userPrompt, sessionID, &usageMetaVal)
			trySend(ctx, outCh, api.StreamChunk{Done: true, FinishReason: "stop", Stats: st})
		}()
		return outCh
	}

	// Use external provider only if user explicitly selected one.
	// ensureProviderRouter (not a bare field read) so a router left nil by
	// a partial restore/manual config edit gets the same lazy-rebuild
	// resolveAgentProvider already relies on for agent mode — see its doc
	// comment for the confusing-error-message this used to produce here.
	providerRouter, activeName, _ := a.ensureProviderRouter()
	if route := subscriptionTextRouteFromCtx(ctx); route != nil {
		providerRouter, activeName = route.router, routeProvider(route)
	}
	if activeName != "" && providerRouter != nil {
		go func() {
			defer close(outCh)
			defer recoverStreamPanic(ctx, outCh, "callLLMStream/external-provider")

			// An image-output-only model can't answer /chat/completions at
			// all (see imagegen.go) — route the turn to the images endpoint
			// instead of letting the whole fallback chain 404.
			if gen, imgModel, ok := a.imageRoute(ctx, providerRouter); ok {
				a.streamImageGeneration(ctx, gen, imgModel, userMsg, userMsg, sessionID, imageInputsFromMessages(messages), outCh)
				return
			}

			providerCtx, touch, stopWatch := streamWatchdogCtx(ctx)
			defer stopWatch()

			pMsgs := make([]provider.Message, len(messages))
			for i, m := range messages {
				pMsgs[i] = provider.Message{Role: m.Role, Content: m.Content}
			}

			a.cfgMu.RLock()
			req := provider.ChatRequest{
				Messages:    pMsgs,
				Temperature: a.cfg.Llama.Temperature,
				TopP:        a.cfg.Llama.TopP,
				MaxTokens:   a.cfg.Llama.MaxTokens,
				Stream:      true,
				EffortLevel: a.activeProviderEffortLevel(activeName),
			}
			a.cfgMu.RUnlock()
			if route := subscriptionTextRouteFromCtx(ctx); route != nil {
				req.EffortLevel = routeEffort(route)
			}

			ch, err := providerRouter.ChatCompletionStream(providerCtx, req)
			if err != nil && ctx.Err() != nil { // stopped before the first word
				a.recordStoppedTurn(ctx, userMsg, sessionID, nil)
				trySend(ctx, outCh, api.StreamChunk{Error: a.stopMarker(), Done: true})
				return
			}
			if err != nil {
				logx.Printf("Provider stream error: %v", err)
				if providerCtx.Err() == nil { // not our own cancel or watchdog
					errModel := a.activeProviderModel(activeName)
					if route := subscriptionTextRouteFromCtx(ctx); route != nil {
						errModel = routeModel(route)
					}
					a.noteProviderFailure(activeName, errModel, err.Error())
				}
				var errMsg string
				if tm := a.streamTimeoutMsg(ctx, providerCtx); tm != "" {
					errMsg = tm
				} else if subscriptionTextRouteFromCtx(ctx) == nil && a.providerSwapped(providerRouter) {
					errMsg = a.modelSwappedMidStreamMsg()
				} else {
					errMsg = "⚠️ " + err.Error()
					if hint := a.localModelHint(); hint != "" {
						errMsg += "\n\n" + hint
					}
				}
				a.recordStreamError(ctx, userMsg, errMsg, sessionID)
				trySend(providerCtx, outCh, api.StreamChunk{Error: errMsg, Done: true})
				return
			}

			start := time.Now()
			usageMetaVal := usageMeta{Provider: activeName, Model: a.activeProviderModel(activeName), Category: categoryChat, PromptTokens: estimateMessagesTokens(messages)}
			if route := subscriptionTextRouteFromCtx(ctx); route != nil {
				usageMetaVal.Model = routeModel(route)
			}
			// providerCompletionTokens holds the provider's own completion
			// count when it reported one. Kept separate from tokenCount (which
			// counts received SSE content chunks, not tokens) so the
			// tokens/second figure and the stats row use the real number when
			// it exists and the chunk count only as a fallback.
			providerCompletionTokens := 0
			// Providers now report real usage on the streaming path too
			// (OpenAI-compatible via stream_options.include_usage, Anthropic
			// from message_start + message_delta, Gemini from usageMetadata),
			// so this branch no longer has to settle for the len/3 estimate it
			// seeds above — and the estimate could never carry a prompt-cache
			// split, which is the whole point. Same overwrite discipline as
			// drainAgentStream's applyUsage: the cache figures move together
			// with PromptTokens so a later report can't leave a stale split
			// attached.
			applyUsage := func(u *provider.Usage) {
				if u == nil {
					return
				}
				if u.PromptTokens > 0 {
					usageMetaVal.PromptTokens = u.PromptTokens
					usageMetaVal.PromptReal = true
					usageMetaVal.Cache = usageCacheTokens(u)
				}
				if u.CompletionTokens > 0 {
					providerCompletionTokens = u.CompletionTokens
				}
			}
			var fullReply strings.Builder
			var fullThinking strings.Builder
			var firstGenAt time.Time
			tokenCount := 0
			firstTokenLogged := false

			for {
				chunk, ok, ctxDone := recvChunk(providerCtx, ch)
				if ctxDone {
					if tm := a.streamTimeoutMsg(ctx, providerCtx); tm != "" {
						a.recordFailedTurn(ctx, userMsg, fullReply.String(), tm, sessionID)
						trySend(ctx, outCh, api.StreamChunk{Error: tm, Done: true})
						return
					}
					a.persistInterruptedTurn(withThinking(ctx, fullThinking.String()), start, completionCount(providerCompletionTokens, tokenCount), fullReply.String(), userMsg, sessionID, &usageMetaVal)
					trySend(providerCtx, outCh, api.StreamChunk{Error: a.stopMarker(), Done: true})
					return
				}
				if !ok {
					break
				}
				touch()

				// Before the error check, for the same reason claude.go
				// attaches usage to its error chunk: a turn that failed
				// mid-stream still consumed the input it was billed for.
				applyUsage(chunk.Usage)

				if chunk.Error != "" && ctx.Err() != nil {
					// The stop surfaced as a read error of the provider's stream.
					a.persistInterruptedTurn(withThinking(ctx, fullThinking.String()), start, completionCount(providerCompletionTokens, tokenCount), fullReply.String(), userMsg, sessionID, &usageMetaVal)
					trySend(ctx, outCh, api.StreamChunk{Error: a.stopMarker(), Done: true})
					return
				}
				if chunk.Error != "" {
					var errMsg string
					if tm := a.streamTimeoutMsg(ctx, providerCtx); tm != "" {
						errMsg = tm // the watchdog's cancel surfaced as a read error
					} else if subscriptionTextRouteFromCtx(ctx) == nil && a.providerSwapped(providerRouter) {
						errMsg = a.modelSwappedMidStreamMsg()
					} else {
						a.noteProviderFailure(usageMetaVal.Provider, usageMetaVal.Model, chunk.Error)
						errMsg = "⚠️ " + chunk.Error
						if hint := a.localModelHint(); hint != "" {
							errMsg += "\n\n" + hint
						}
					}
					a.recordFailedTurn(ctx, userMsg, fullReply.String(), errMsg, sessionID)
					trySend(providerCtx, outCh, api.StreamChunk{Error: errMsg, Done: true})
					return
				}

				// BUG-THINK1: Claude's thinking_delta chunks used to have
				// nowhere to go on this path — chunk.Thinking was never
				// read here, so a selected effort level spent real thinking
				// tokens the user could never see.
				if chunk.Thinking != "" {
					if firstGenAt.IsZero() {
						firstGenAt = time.Now()
					}
					fullThinking.WriteString(chunk.Thinking)
					if chunk.Content == "" {
						tokenCount++
					}
					trySend(providerCtx, outCh, api.StreamChunk{Thinking: chunk.Thinking})
				}

				if chunk.Content != "" {
					if firstGenAt.IsZero() {
						firstGenAt = time.Now()
					}
					if !firstTokenLogged {
						firstTokenLogged = true
						usageMetaVal.TTFTMs = int(time.Since(start).Milliseconds())
						logx.Printf("LATENCY provider.first_token ms=%d", time.Since(start).Milliseconds())
					}
					fullReply.WriteString(chunk.Content)
					tokenCount++
					trySend(providerCtx, outCh, api.StreamChunk{Content: chunk.Content})
				}

				if chunk.Done {
					// A clean finish with no text and no thinking used to be
					// saved as an empty assistant bubble with no explanation
					// (found live). Same notice the stream-closed-empty branch
					// below already gives.
					if fullReply.Len() == 0 && fullThinking.Len() == 0 {
						a.recordStreamError(ctx, userMsg, a.emptyReplyMsg(), sessionID)
						trySend(providerCtx, outCh, api.StreamChunk{Error: a.emptyReplyMsg(), Done: true})
						return
					}
					st := a.finishStream(withEvalStart(withThinking(ctx, fullThinking.String()), firstGenAt), start, completionCount(providerCompletionTokens, tokenCount), chunk.FinishReason, fullReply.String(), userMsg, sessionID, &usageMetaVal)
					trySend(providerCtx, outCh, api.StreamChunk{Done: true, FinishReason: chunk.FinishReason, Stats: st})
					return
				}
			}

			// The watchdog's cancel can also end the provider's stream by just
			// closing it (no error chunk) — never let that pass as a complete
			// reply.
			if tm := a.streamTimeoutMsg(ctx, providerCtx); tm != "" {
				a.recordFailedTurn(ctx, userMsg, fullReply.String(), tm, sessionID)
				trySend(ctx, outCh, api.StreamChunk{Error: tm, Done: true})
				return
			}
			if fullReply.Len() > 0 {
				st := a.finishStream(withEvalStart(withThinking(ctx, fullThinking.String()), firstGenAt), start, completionCount(providerCompletionTokens, tokenCount), "stop", fullReply.String(), userMsg, sessionID, &usageMetaVal)
				trySend(providerCtx, outCh, api.StreamChunk{Done: true, FinishReason: "stop", Stats: st})
			} else {
				errMsg := "⚠️ Provider returned empty response"
				if hint := a.localModelHint(); hint != "" {
					errMsg += "\n\n" + hint
				}
				a.recordStreamError(ctx, userMsg, errMsg, sessionID)
				trySend(providerCtx, outCh, api.StreamChunk{Error: errMsg, Done: true})
			}
		}()
		return outCh
	}

	// Fallback to local model
	a.clientMu.RLock()
	streamClient := a.client
	a.clientMu.RUnlock()

	if streamClient == nil {
		if isPrivateTurn(ctx) {
			a.endIncognitoTurn(ctx, "")
		}
		// Use direct send (not trySend) so the error is guaranteed to reach
		// the wrapper goroutine even if the parent ctx is already cancelled.
		// Must close outCh here — the wrapper goroutine in sendMessageStreamInner
		// does `for chunk := range innerCh` and would leak + deadlock streamMu
		// on a never-closed channel.
		select {
		case outCh <- api.StreamChunk{Error: a.t("⚠️ Yerel model yüklenmemiş. Lütfen bir model başlatın veya API sağlayıcı seçin.", "⚠️ Local model not loaded. Start a model or select an API provider."), Done: true}:
		default:
		}
		close(outCh)
		return outCh
	}

	// A real chat message is about to hit the local model, which runs with a
	// single inference slot — preempt any background call (auto fact
	// extraction) still occupying it instead of queueing behind it (BUG_REPORT
	// TD-2).
	a.preemptBackgroundLLM()

	go func() {
		defer close(outCh)
		defer recoverStreamPanic(ctx, outCh, "callLLMStream/local-model")

		streamCtx, touch, stopWatch := streamWatchdogCtx(ctx)
		defer stopWatch()

		requestStart := time.Now()
		a.cfgMu.RLock()
		temperature, topP, maxTokens, effortLevel := a.cfg.Llama.Temperature, a.cfg.Llama.TopP, a.cfg.Llama.MaxTokens, a.cfg.Llama.EffortLevel
		a.cfgMu.RUnlock()
		ch, err := streamClient.ChatCompletionStream(api.WithReasoningEffort(streamCtx, effortLevel), messages, temperature, topP, maxTokens)
		if err != nil && ctx.Err() != nil { // stopped before the first word
			a.recordStoppedTurn(ctx, userMsg, sessionID, nil)
			trySend(ctx, outCh, api.StreamChunk{Error: a.stopMarker(), Done: true})
			return
		}
		if err != nil {
			logx.Printf("LATENCY llm.stream_error total_ms=%d messages=%d", time.Since(requestStart).Milliseconds(), len(messages))
			logx.Printf("LLM stream error: %v", err)
			errMsg := "⚠️ " + err.Error()
			if a.clientSwapped(streamClient) {
				errMsg = a.modelSwappedMidStreamMsg()
			}
			a.recordStreamError(ctx, userMsg, errMsg, sessionID)
			trySend(streamCtx, outCh, api.StreamChunk{Error: errMsg, Done: true})
			return
		}
		logx.Printf("LATENCY llm.stream_ready total_ms=%d messages=%d", time.Since(requestStart).Milliseconds(), len(messages))

		start := time.Now()
		usageMetaVal := usageMeta{Provider: "local", Model: a.localModelName(), Category: categoryChat, PromptTokens: estimateMessagesTokens(messages)}
		var fullReply strings.Builder
		var fullThinking strings.Builder
		tokenCount := 0
		firstTokenLogged := false
		var firstGenAt time.Time

		for {
			chunk, ok, ctxDone := recvChunk(streamCtx, ch)
			if ctxDone {
				if tm := a.streamTimeoutMsg(ctx, streamCtx); tm != "" {
					a.recordFailedTurn(ctx, userMsg, fullReply.String(), tm, sessionID)
					trySend(ctx, outCh, api.StreamChunk{Error: tm, Done: true})
					return
				}
				a.persistInterruptedTurn(withThinking(ctx, fullThinking.String()), start, tokenCount, fullReply.String(), userMsg, sessionID, &usageMetaVal)
				trySend(streamCtx, outCh, api.StreamChunk{Error: a.stopMarker(), Done: true})
				return
			}
			if !ok {
				break
			}
			touch()

			if chunk.Error != "" && ctx.Err() != nil {
				// The stop surfaced as a read error of the model's stream.
				a.persistInterruptedTurn(withThinking(ctx, fullThinking.String()), start, tokenCount, fullReply.String(), userMsg, sessionID, &usageMetaVal)
				trySend(ctx, outCh, api.StreamChunk{Error: a.stopMarker(), Done: true})
				return
			}
			if chunk.Error != "" {
				logx.Printf("LATENCY llm.stream_chunk_error total_ms=%d generation_ms=%d tokens=%d", time.Since(requestStart).Milliseconds(), time.Since(start).Milliseconds(), tokenCount)
				logx.Printf("Stream chunk error: %s", chunk.Error)
				errMsg := "⚠️ " + chunk.Error
				if tm := a.streamTimeoutMsg(ctx, streamCtx); tm != "" {
					errMsg = tm
				} else if a.clientSwapped(streamClient) {
					errMsg = a.modelSwappedMidStreamMsg()
				}
				a.recordFailedTurn(ctx, userMsg, fullReply.String(), errMsg, sessionID)
				trySend(streamCtx, outCh, api.StreamChunk{Error: errMsg, Done: true})
				return
			}

			// BUG-THINK1: a local reasoning model's <think> tags arrive as
			// their own Thinking-only chunks (Content == ""). The forward
			// below is gated on chunk.Content, so without this a
			// thinking-only chunk never reached the SSE stream at all —
			// send it here instead, once, so the Content branch below
			// doesn't end up double-sending a chunk that carries both.
			if chunk.Thinking != "" {
				if firstGenAt.IsZero() {
					firstGenAt = time.Now()
				}
				fullThinking.WriteString(chunk.Thinking)
				if chunk.Content == "" {
					tokenCount++
					trySend(streamCtx, outCh, chunk)
				}
			}

			if chunk.Content != "" {
				if firstGenAt.IsZero() {
					firstGenAt = time.Now()
				}
				if !firstTokenLogged {
					firstTokenLogged = true
					usageMetaVal.TTFTMs = int(time.Since(requestStart).Milliseconds())
					logx.Printf("LATENCY llm.first_token total_ms=%d after_stream_ready_ms=%d messages=%d", time.Since(requestStart).Milliseconds(), time.Since(start).Milliseconds(), len(messages))
				}
				fullReply.WriteString(chunk.Content)
				tokenCount++
				trySend(streamCtx, outCh, chunk)
			}

			if chunk.Done {
				logx.Printf("LATENCY llm.stream_done total_ms=%d generation_ms=%d tokens=%d finish=%s", time.Since(requestStart).Milliseconds(), time.Since(start).Milliseconds(), tokenCount, chunk.FinishReason)
				if fullReply.Len() == 0 && fullThinking.Len() == 0 {
					a.recordStreamError(ctx, userMsg, a.emptyReplyMsg(), sessionID)
					trySend(streamCtx, outCh, api.StreamChunk{Error: a.emptyReplyMsg(), Done: true})
					return
				}
				st := a.finishStream(withEvalStart(withThinking(ctx, fullThinking.String()), firstGenAt), start, tokenCount, chunk.FinishReason, fullReply.String(), userMsg, sessionID, &usageMetaVal)
				chunk.Stats = st
				trySend(streamCtx, outCh, chunk)
				return
			}
		}

		if tm := a.streamTimeoutMsg(ctx, streamCtx); tm != "" {
			a.recordFailedTurn(ctx, userMsg, fullReply.String(), tm, sessionID)
			trySend(ctx, outCh, api.StreamChunk{Error: tm, Done: true})
			return
		}
		if fullReply.Len() > 0 {
			logx.Printf("LATENCY llm.stream_closed total_ms=%d generation_ms=%d tokens=%d", time.Since(requestStart).Milliseconds(), time.Since(start).Milliseconds(), tokenCount)
			st := a.finishStream(withEvalStart(withThinking(ctx, fullThinking.String()), firstGenAt), start, tokenCount, "stop", fullReply.String(), userMsg, sessionID, &usageMetaVal)
			trySend(streamCtx, outCh, api.StreamChunk{Done: true, FinishReason: "stop", Stats: st})
		} else {
			logx.Printf("LATENCY llm.stream_empty total_ms=%d generation_ms=%d", time.Since(requestStart).Milliseconds(), time.Since(start).Milliseconds())
			a.recordStreamError(ctx, userMsg, a.emptyReplyMsg(), sessionID)
			trySend(streamCtx, outCh, api.StreamChunk{Error: a.emptyReplyMsg(), Done: true})
		}
	}()

	return outCh
}

// activityRelay wraps a plain-chat stream so the desktop mascot's activity
// signal tracks it. Deliberately applied at callLLMStream's two call sites
// (chat.go) rather than inside callLLMStream itself: that function has
// several early `return outCh` statements, one per branch (Orchestra/
// external provider/local llama.cpp/...), so wrapping only its very last
// return silently missed whichever branch actually handled the request —
// confirmed live, with a temporary debug log inside this function that
// never printed a single line despite a real chat reply streaming back
// successfully. Wrapping at the call site instead covers every branch
// unconditionally, no matter which one produced the channel. See
// setActivity calls in callLLMStream's own body for what "thinking" means
// here; this half handles "generating" (once content starts, re-armed
// periodically so a long response doesn't auto-idle mid-stream) and "done"
// (once the branch signals Done — a brief "completed" pulse that reverts
// to idle on its own shortly after, see activityDoneTimeout).
func activityRelay(in <-chan api.StreamChunk) <-chan api.StreamChunk {
	out := make(chan api.StreamChunk, cap(in))
	go func() {
		defer close(out)
		var lastGenerating time.Time
		for chunk := range in {
			if chunk.Content != "" && time.Since(lastGenerating) > 3*time.Second {
				setActivity(models.ActivityGenerating, "")
				lastGenerating = time.Now()
			}
			if chunk.Done {
				setActivity(models.ActivityDone, "")
			}
			out <- chunk
		}
	}()
	return out
}

// trySend delivers chunk to outCh, preferring the send over ctx cancellation.
// A plain `select { case outCh <- chunk: case <-ctx.Done(): }` lets Go's
// random tie-breaking between simultaneously-ready cases silently drop the
// chunk — including the final Done:true one — if ctx happens to become Done
// at the exact moment outCh's reader is also ready to receive. The reader
// (handleSendStream) then sees the channel close via the *next* call's
// `close(outCh)` with no final chunk ever written to the SSE response, so
// the client never learns the stream finished and its "sending" UI state
// is stuck forever. outCh is always created with a generous buffer (128) in
// every caller, so the non-blocking attempt below succeeds immediately in
// the overwhelming majority of real cases, sidestepping the race entirely;
// the ctx-aware fallback only matters once that buffer is genuinely full,
// which itself means the reader already stopped consuming.
func trySend(ctx context.Context, outCh chan<- api.StreamChunk, chunk api.StreamChunk) {
	select {
	case outCh <- chunk:
		return
	default:
	}
	select {
	case outCh <- chunk:
	case <-ctx.Done():
	}
}

// recvChunk receives the next chunk from ch, preferring an already-ready
// value over ctx cancellation — the receive-side counterpart to trySend
// above (see its doc comment for the full race explanation). Used by every
// agentLoop/providerLoop/localLoop-style for-select in this file: a plain
// `select { case <-ctx.Done(): return; case chunk, ok := <-ch: ... }` can
// otherwise pick the ctx.Done() branch even when the *final* chunk (the one
// carrying Done:true) is simultaneously ready, discarding it and reporting
// "⏹️ Cevap durduruldu" for a response that had actually already finished
// successfully. Generic because this file streams two different chunk
// types depending on the path: api.StreamChunk (local model,
// streamClient.ChatCompletionStream) and provider.StreamChunk (external
// provider and agent-pipeline paths, providerRouter/agentExecutor).
//
// ok mirrors the standard "receive from a channel" convention: false means
// ch is closed with nothing left to read. ctxDone mirrors ctx.Done(): true
// means neither a value nor a close was immediately available and ctx was
// cancelled first — the only case callers should treat as a genuine
// cancellation.
func recvChunk[T any](ctx context.Context, ch <-chan T) (chunk T, ok bool, ctxDone bool) {
	select {
	case chunk, ok = <-ch:
		return chunk, ok, false
	default:
	}
	select {
	case chunk, ok = <-ch:
		return chunk, ok, false
	case <-ctx.Done():
		var zero T
		return zero, false, true
	}
}

// recoverStreamPanic must be deferred *after* `defer close(outCh)` in every
// streaming goroutine below (defers run LIFO, so this one fires first) — a
// panic anywhere in the LLM/agent/orchestra call stack must not take down
// the whole backend (every other active chat, WhatsApp bridge, calendar
// reminders) along with it, the same reasoning taskloop/engine.go's run()
// already applies to task-list goroutines. Sends a user-visible error chunk
// before outCh is closed, instead of just losing the response silently.
func recoverStreamPanic(ctx context.Context, outCh chan<- api.StreamChunk, label string) {
	if r := recover(); r != nil {
		stack := debug.Stack()
		logx.Printf("PANIC in %s: %v\n%s", label, r, string(stack))
		logx.NotifyPanic(r, stack)
		trySend(ctx, outCh, api.StreamChunk{Error: "⚠️ internal error", Done: true})
	}
}

// recordStreamError saves an error reply to the session to prevent dangling user
// messages. Called on all stream error paths where finishStream is not invoked.
//
// events are the tool calls the turn had already made, if any: what an agent
// did to the person's files must not vanish because its last step failed. The
// reasoning carried by ctx (withThinking) is kept for the same reason.
func (a *App) recordStreamError(ctx context.Context, userMsg, errReply, sessionID string, events ...[]interface{}) {
	if isPrivateTurn(ctx) {
		a.endIncognitoTurn(ctx, "")
		return
	}
	// A provider failure is saved in words the user can act on (see
	// FriendlyError); a reply that starts with partial answer text is not one.
	if strings.HasPrefix(errReply, "⚠️") {
		errReply = a.friendlyErrorOf(taskProvider(ctx), errReply)
	}
	sm := a.getSessionManager()
	if sm == nil {
		return
	}
	events = withSkillEvents(ctx, events)
	if sessionID == "" {
		sm.AddMessage("assistant", errReply, "", "", events...)
		return
	}
	sm.AddMessageToSession(sessionID, "assistant", errReply, "", "", events...)
	if thinking, _ := ctx.Value(thinkingCtxKey{}).(string); thinking != "" {
		sm.SetLastMessageThinking(sessionID, thinking)
	}
}

// recordFailedTurn persists a turn whose stream failed after part of the
// answer had already reached the user: the partial text is kept, with the
// error appended, instead of being replaced by the bare error. Before this,
// a stream cut mid-answer (upstream crash, network drop, a provider error
// event) showed the user the text as it arrived and then saved only
// "⚠️ unexpected EOF" — so the part they had read vanished on the next
// reload. Found live against a fake provider that drops the connection
// mid-stream. With nothing received it is exactly recordStreamError.
//
// Deliberately not finishStream: a failed turn should not feed memory/fact
// extraction or mood with a truncated answer plus an error line.
func (a *App) recordFailedTurn(ctx context.Context, userMsg, partial, errMsg, sessionID string, events ...[]interface{}) {
	if isPrivateTurn(ctx) {
		a.endIncognitoTurn(ctx, partial)
		return
	}
	errMsg = a.friendlyErrorOf(taskProvider(ctx), errMsg)
	if strings.TrimSpace(partial) != "" {
		errMsg = partial + "\n\n" + errMsg
	}
	a.recordStreamError(ctx, userMsg, errMsg, sessionID, events...)
}

// emptyReplyMsg is the notice recorded when a provider finished a turn
// normally but sent no text at all.
func (a *App) emptyReplyMsg() string {
	return a.t("⚠️ Model boş yanıt döndürdü", "⚠️ Model returned an empty response")
}

// stopMarker is the notice appended to a turn the user stopped mid-generation.
func (a *App) stopMarker() string {
	return a.t("⏹️ Cevap durduruldu.", "⏹️ Response stopped.")
}

// persistInterruptedTurn saves a turn the user cancelled while it was still
// streaming. Any assistant text that already arrived is kept (with a trailing
// stop marker) and flows through the normal finishStream persistence path,
// instead of being thrown away and replaced by the bare "stopped" notice as
// every ctxDone branch used to do — a partial answer is still useful and the
// user explicitly chose to keep what they had. With nothing generated yet it
// falls back to recording just the marker.
func (a *App) persistInterruptedTurn(ctx context.Context, start time.Time, tokenCount int, partial, userMsg, sessionID string, meta *usageMeta, agentEvents ...[]interface{}) {
	if strings.TrimSpace(partial) == "" {
		var events []interface{}
		for _, e := range agentEvents {
			events = append(events, e...)
		}
		a.recordStoppedTurn(ctx, userMsg, sessionID, events)
		return
	}
	a.finishStream(ctx, start, tokenCount, "stop", partial+"\n\n"+a.stopMarker(), userMsg, sessionID, meta, agentEvents...)
}

// recordStoppedTurn saves a turn the user stopped before any reply text
// existed. The stop marker alone used to be all that survived — but an agent
// turn stopped mid-run has already shown tool calls and narration, and a
// thinking model has already shown its reasoning; wiping those and leaving a
// bare "stopped" line is exactly what the user saw. They are kept on the
// saved message, so the stopped turn reads the way it looked on screen.
func (a *App) recordStoppedTurn(ctx context.Context, userMsg, sessionID string, events []interface{}) {
	a.recordStreamError(ctx, userMsg, a.stopMarker(), sessionID, events)
}

// endInterruptedTurn saves and closes a turn that was cut from outside. Either
// the person pressed stop, or the turn used up its time (withTurnBudget) — then
// it says so instead of claiming to have been stopped. shown reports whether
// partial already reached the client as reply text.
func (a *App) endInterruptedTurn(ctx context.Context, outCh chan<- api.StreamChunk, start time.Time, tokenCount int, partial string, shown bool, userMsg, sessionID string, meta *usageMeta, events []interface{}) {
	notice := a.turnBudgetNotice(ctx)
	if notice == "" {
		a.persistInterruptedTurn(ctx, start, tokenCount, partial, userMsg, sessionID, meta, events)
		trySend(ctx, outCh, api.StreamChunk{Error: a.stopMarker(), Done: true})
		return
	}
	reply, rest := notice, notice
	if strings.TrimSpace(partial) != "" {
		reply = partial + "\n\n" + notice
		rest = reply
		if shown {
			rest = "\n\n" + notice
		}
	}
	st := a.finishStream(ctx, start, tokenCount, "stop", reply, userMsg, sessionID, meta, events)
	// ctx is over, but the client is still there: send on the turn's own context.
	sendCtx := turnBudgetParent(ctx)
	trySend(sendCtx, outCh, api.StreamChunk{Content: rest})
	trySend(sendCtx, outCh, api.StreamChunk{Done: true, FinishReason: "stop", Stats: st})
}

// recordUsageEvent persists one completed turn to the usage-stats store.
// Fire-and-forget (called via `go`) — a slow or failing write must never
// hold up or break the chat response it's describing.
func (a *App) recordUsageEvent(meta usageMeta, completionTokens int, durationSecs, tokensPerSecond float64) {
	if a.statsStore == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A Minimal Mode turn stays in the person's own usage stats but is marked
	// private so the optional telemetry summary never counts it. Incognito never
	// gets here: finishStream and recordCallLLMUsage skip it entirely.
	private := a.identity != nil && a.identity.GetMinimalMode()
	a.noteFirstMessage(meta)
	if err := a.statsStore.RecordEvent(ctx, stats.Event{
		Provider:           meta.Provider,
		Model:              meta.Model,
		Category:           meta.Category,
		PromptTokens:       meta.PromptTokens,
		CachedPromptTokens: meta.Cache.Read,
		CacheWriteTokens:   meta.Cache.Write,
		CompletionTokens:   completionTokens,
		DurationSecs:       durationSecs,
		TokensPerSecond:    tokensPerSecond,
		Private:            private,
		TTFTMs:             meta.TTFTMs,
	}); err != nil {
		logx.Printf("WARN: record usage event: %v", err)
	}
}

// memoryUsedCtxKey carries the memories ([]memory.MemoryResult)
// buildMessagesForSession gave the current turn from where they're produced
// (sendMessageStreamCore, chat.go) to where it's consumed (finishStream,
// below) — riding along on the ctx that already flows unchanged through
// routeStream/callLLMStream/callAgentStream rather than adding a parameter
// to each of them for a value only the two endpoints care about.
type memoryUsedCtxKey struct{}

// thinkingCtxKey carries a stream's accumulated extended-thinking text
// (BUG-THINK1) from wherever a provider chunk supplied it to finishStream,
// the same way memoryUsedCtxKey above does for the retrieved memories —
// both are only known at the two call sites that produce them, not by
// finishStream's other callers, so a ctx value avoids widening finishStream's
// own signature (and every one of its 9 call sites) for a value most of them
// never have.
type thinkingCtxKey struct{}

// withThinking attaches thinking to ctx for finishStream to pick up, or
// returns ctx unchanged when there's nothing to attach — every call site
// below can pass this straight into finishStream's ctx argument without an
// extra "if it's non-empty" branch of its own.
func withThinking(ctx context.Context, thinking string) context.Context {
	if thinking == "" {
		return ctx
	}
	return context.WithValue(ctx, thinkingCtxKey{}, thinking)
}

type evalStartCtxKey struct{}

// withEvalStart records the timestamp of the first generated token so
// finishStream can compute decode speed (t/s) excluding prompt-eval / TTFT,
// matching llama.cpp's eval time = (n_eval - 1) / (end - first_token).
func withEvalStart(ctx context.Context, t time.Time) context.Context {
	if t.IsZero() {
		return ctx
	}
	return context.WithValue(ctx, evalStartCtxKey{}, t)
}

func evalStartFromCtx(ctx context.Context) time.Time {
	t, _ := ctx.Value(evalStartCtxKey{}).(time.Time)
	return t
}

func (a *App) finishStream(ctx context.Context, start time.Time, tokenCount int, finishReason, reply, userMsg, sessionID string, meta *usageMeta, agentEvents ...[]interface{}) *api.MessageStats {
	if r := subscriptionTextRouteFromCtx(ctx); r != nil && r.auto && meta != nil {
		meta.Provider, meta.Model = routeProvider(r), routeModel(r)
		a.ctxState.mu.Lock()
		snap := a.ctxState.snaps[sessionID]
		snap.provider = meta.Provider
		snap.model = meta.Model
		snap.window = routeWindow(r)
		if a.ctxState.snaps != nil {
			a.ctxState.snaps[sessionID] = snap
		}
		a.ctxState.mu.Unlock()
	}
	duration := time.Since(start).Seconds()
	completionTokens := tokenCount
	if completionTokens == 0 {
		completionTokens = estimateContentTokens(reply)
	}
	tps := 0.0
	evalStart := evalStartFromCtx(ctx)
	if evalDur := time.Since(evalStart).Seconds(); !evalStart.IsZero() && completionTokens > 1 && evalDur > 0.01 {
		tps = float64(completionTokens-1) / evalDur
	} else if duration > 0 && completionTokens > 0 {
		tps = float64(completionTokens) / duration
	}
	// The skills this turn called go on the saved message too.
	agentEvents = withSkillEvents(ctx, agentEvents)
	if id, ok := ctx.Value(subAgentCompletionKey{}).(uint64); ok && ctx.Err() == nil {
		var events []interface{}
		if len(agentEvents) > 0 {
			events = append(events, agentEvents[0]...)
		}
		events = append(events, map[string]interface{}{"type": "subagent_completion", "completion_id": id})
		agentEvents = [][]interface{}{events}
	}

	stats := &api.MessageStats{
		TokensPerSecond:  tps,
		CompletionTokens: completionTokens,
		TotalDuration:    duration,
		StopReason:       finishReason,
	}
	a.emitEvent("chat:done", api.StreamChunk{
		Done:  true,
		Stats: stats,
	})

	// What this turn cost in context, for the gauge — in memory only, so it is
	// recorded in Incognito too (nothing about it reaches disk).
	gaugeChat := sessionID
	if gaugeChat == "" {
		if sm := a.getSessionManager(); sm != nil {
			gaugeChat = sm.GetActiveID()
		}
	}
	gaugeCompletion := tokenCount
	if gaugeCompletion == 0 {
		gaugeCompletion = estimateContentTokens(reply)
	}
	a.noteTurnUsage(gaugeChat, meta, gaugeCompletion)

	incog := isPrivateTurn(ctx)
	// Code Mode and Minimal Mode both suppress every Memo-initiated follow-up
	// LLM call: title generation, mood update, personal-memory save + fact
	// extraction (already gated on memory enabled / !code), and ambient-nudge
	// checks. The reply itself is still persisted.
	code := codeModeActive(ctx)
	named := staysWithItsProvider(ctx) // a task list that names its provider: no such calls either
	minimal := named || a.identity != nil && a.identity.GetMinimalMode()
	// Non-empty only on an image-generation turn (see imagegen.go) — every
	// chat path leaves it empty and persists no image, exactly as before.
	genImage := generatedImageFromContext(ctx)
	if !incog {
		sm := a.getSessionManager()
		if sm != nil {
			if sessionID != "" {
				sm.SaveOnce(sessionID, func() {
					sm.AddMessageToSession(sessionID, "assistant", reply, genImage, "", agentEvents...)
					if r := subscriptionTextRouteFromCtx(ctx); r != nil && r.auto && genImage == "" {
						sm.SetLastMessageModelRoute(sessionID, routeProvider(r), routeModel(r))
					}
					if target, ok := ctx.Value(autoImageRouteKey{}).(imageTarget); ok {
						sm.SetLastMessageModelRoute(sessionID, target.Provider, target.Model)
					}
					if memUsed, ok := ctx.Value(memoryUsedCtxKey{}).([]memory.MemoryResult); ok {
						sm.SetLastMessageMemories(sessionID, usedMemories(memUsed))
					}
					if thinking, ok := ctx.Value(thinkingCtxKey{}).(string); ok && thinking != "" {
						sm.SetLastMessageThinking(sessionID, thinking)
					}
					sm.SetLastMessageStats(sessionID, completionTokens, duration, tps)
				})
				if !code && !minimal && len(sm.GetActiveMessagesForSession(sessionID)) == 2 && !sm.KeepsTitle(sessionID) {
					a.goBackground("generateChatTitleForSession", func() { a.generateChatTitleForSession(sessionID) })
				} else if (code || minimal) && len(sm.GetActiveMessagesForSession(sessionID)) == 2 {
					a.nameCodeChat(sessionID) // no LLM call: see nameCodeChat
				}
			} else {
				sm.AddMessage("assistant", reply, genImage, "", agentEvents...)
				sm.SetLastMessageStats("", completionTokens, duration, tps)
				if !code && !minimal && len(sm.GetActiveMessages()) == 2 {
					a.goBackground("GenerateChatTitle", func() { a.GenerateChatTitle() })
				}
			}
		}
		// A Self-Driving step with "task memory" off neither reads (helpers.go) nor
		// writes memory.
		// A picture was asked for and none was drawn: the text model's answer is a
		// guess ("here is your picture 🐶" with no picture, or "I can't draw"), and
		// remembering it makes later turns repeat it as established fact.
		if sc, ok := a.memoryScopeForChat(gaugeChat); ok && !taskMemoryDisabled(ctx) && a.memoryAllowedFor(sc, code) &&
			tools.MemoryAllowed(ctx) && // what a chat may not read it does not fill either
			!pictureAskedButNotDrawn(ctx, userMsg, genImage) &&
			// "Remember …" is saved already, "forget …" must not be remembered.
			memoryNoteFromCtx(ctx) == "" {
			a.saveMemoryAsync(sc.InChat(gaugeChat), userMsg, reply)
		}
		// Mood is shaped by the person's own conversations; a project chat and an
		// account without the memory neither read nor feed it.
		if !code && !minimal && a.mood != nil && a.mood.Enabled() && !a.isProjectChat(gaugeChat) && tools.MemoryAllowed(ctx) {
			goRecover("updateMoodAsync", func() { a.updateMoodAsync(userMsg) })
		}
		if meta != nil {
			goRecover("recordUsageEvent", func() { a.recordUsageEvent(*meta, completionTokens, duration, tps) })
		}
		// Captured synchronously here, not inside the goroutine — see
		// takeNudgedPattern's doc comment for why that ordering matters.
		if nudged := a.takeNudgedPattern(); !code && !named && nudged != nil {
			goRecover("checkAmbientNudgeSurfaced", func() { a.checkAmbientNudgeSurfaced(nudged, reply) })
		}
	} else {
		if reply == "" && genImage != "" {
			reply = "[a picture was drawn here]"
		}
		a.endIncognitoTurn(ctx, reply)
	}
	return stats
}

// callLLM is the shared single-completion helper behind every background/
// utility LLM call in this codebase (chat titles, Dream, fact extraction,
// mood, learning, routines, proactive checks, memory import/consolidation —
// see the category* constants above). category tags the resulting usage
// event so the Stats tab's category breakdown can show which of these is
// actually spending tokens — required, not defaulted, so a new call site
// can't silently land as miscategorized or unrecorded.
func (a *App) callLLM(ctx context.Context, messages []api.Message, category string) string {
	start := time.Now()

	// Orchestra mode takes priority
	a.providerMu.RLock()
	orchEnabled := a.orchestraConductor != nil && a.orchestraConductor.Config().Enabled
	a.providerMu.RUnlock()
	if orchEnabled && subscriptionTextRouteFromCtx(ctx) == nil {
		var userPrompt string
		var systemPrompt string
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == "user" {
				if text := messages[i].GetTextContent(); text != "" {
					userPrompt = text
					break
				}
			}
		}
		for _, msg := range messages {
			if msg.Role == "system" {
				if text, ok := msg.Content.(string); ok {
					systemPrompt = text
				}
				break
			}
		}
		if userPrompt == "" {
			return "⚠️ No user message found"
		}
		if chief := a.orchestraConductor.Config().ChiefType; category != categoryChat && a.providerNameIsOptInOnly(chief) {
			logx.Printf("LLM: skipping %s call — the Orchestra chief is a web chat, which only answers your own messages", category)
			return ""
		}
		// callLLM is a single-completion helper (chat titles, routine
		// parsing, memory summaries, proactive checks — see its callers) —
		// it must not go through Run/RunWithProgress, which forces the
		// chief into the plan→execute→synthesize workflow and its
		// {"tasks":[...]} contract. See RunSingle's doc comment for the two
		// live-reproduced failures that caused (a routine request failing
		// with "chief returned no tasks", and a plain chat title taking 3+
		// minutes because it silently ran the full pipeline).
		octx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		finalResponse, err := a.orchestraConductor.RunSingle(octx, systemPrompt, userPrompt)
		if err != nil {
			return "⚠️ " + a.orchestraErrText(err)
		}
		// Orchestra's RunSingle exposes no usage info — estimate both sides
		// the same way the orchestra branch of callLLMStream already does.
		// Orchestra's own multi-model fan-out reports no per-call usage at
		// this layer, so there is nothing to split — estimate only.
		a.recordCallLLMUsage(ctx, start, "orchestra", "", category, estimateContentTokens(systemPrompt+" "+userPrompt), estimateContentTokens(finalResponse), cacheTokens{})
		return finalResponse
	}

	// Use external provider only if user explicitly selected one.
	// ensureProviderRouter (not a bare field read) so a router left nil by
	// a partial restore/manual config edit gets the same lazy-rebuild
	// resolveAgentProvider already relies on for agent mode — see its doc
	// comment for the confusing-error-message this used to produce here.
	providerRouter, activeName, _ := a.ensureProviderRouter()
	if route := subscriptionTextRouteFromCtx(ctx); route != nil {
		providerRouter, activeName = route.router, routeProvider(route)
	}
	if activeName != "" && providerRouter != nil {
		// Every caller of callLLM wants *text* (chat titles, fact
		// extraction, mood, proactive checks — see the category constants).
		// When the active model only emits images there is no text model to
		// ask, and sending anyway produced a steady background drip of
		// "status 404: ... is an image generation model" in the log, one per
		// utility call, with each caller then reporting its own downstream
		// failure. Skipping is the honest answer; every caller already
		// treats an empty result as "nothing came back".
		// A web chat answers only the person's own messages: each call would
		// open a real conversation in their account, spend its allowance and
		// risk the account. Helper calls are skipped, exactly like the
		// image-only case below — every caller treats "" as "nothing came back".
		// categoryChat is the exception: it is the person's own message (the
		// incognito chat path), not a background helper.
		if category != categoryChat && a.providerNameIsOptInOnly(activeName) {
			logx.Printf("LLM: skipping %s call — the active provider is a web chat, which only answers your own messages", category)
			return ""
		}
		if _, imgModel, ok := a.imageRoute(ctx, providerRouter); ok {
			logx.Printf("LLM: skipping %s call — active model %q generates images only, no text model available", category, imgModel)
			return ""
		}

		pctx, cancel := context.WithTimeout(ctx, 300*time.Second)
		defer cancel()

		pMsgs := make([]provider.Message, len(messages))
		for i, m := range messages {
			pMsgs[i] = provider.Message{Role: m.Role, Content: m.Content}
		}

		a.cfgMu.RLock()
		req := provider.ChatRequest{
			Messages:    pMsgs,
			Temperature: a.cfg.Llama.Temperature,
			TopP:        a.cfg.Llama.TopP,
			MaxTokens:   a.cfg.Llama.MaxTokens,
			EffortLevel: a.activeProviderEffortLevel(activeName),
		}
		a.cfgMu.RUnlock()

		if route := subscriptionTextRouteFromCtx(ctx); route != nil {
			req.EffortLevel = routeEffort(route)
		}
		resp, err := providerRouter.ChatCompletion(pctx, req)
		if err != nil {
			logx.Printf("Provider error: %v", err)
			if pctx.Err() == nil {
				errModel := a.activeProviderModel(activeName)
				if route := subscriptionTextRouteFromCtx(ctx); route != nil {
					errModel = routeModel(route)
				}
				a.noteSubscriptionError(activeName, errModel, err.Error())
			}
			if subscriptionTextRouteFromCtx(ctx) == nil && a.providerSwapped(providerRouter) {
				return a.modelSwappedMidStreamMsg()
			}
			errMsg := "⚠️ " + err.Error()
			if hint := a.localModelHint(); hint != "" {
				errMsg += "\n\n" + hint
			}
			return errMsg
		}
		model := resp.Model
		if model == "" {
			model = a.activeProviderModel(activeName)
		}
		promptTokens, completionTokens := estimateMessagesTokens(messages), estimateContentTokens(resp.Content)
		if resp.Usage != nil {
			promptTokens, completionTokens = resp.Usage.PromptTokens, resp.Usage.CompletionTokens
		}
		a.recordCallLLMUsage(ctx, start, activeName, model, category, promptTokens, completionTokens, usageCacheTokens(resp.Usage))
		return resp.Content
	}

	// Fallback to local model
	lctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	a.clientMu.RLock()
	llmClient := a.client
	a.clientMu.RUnlock()

	if llmClient == nil {
		return a.t("⚠️ Yerel model yüklenmemiş. Lütfen bir model başlatın veya API sağlayıcı seçin.", "⚠️ Local model not loaded. Start a model or select an API provider.")
	}

	a.cfgMu.RLock()
	temperature, topP, maxTokens := a.cfg.Llama.Temperature, a.cfg.Llama.TopP, a.cfg.Llama.MaxTokens
	a.cfgMu.RUnlock()
	resp, err := llmClient.ChatCompletion(lctx, messages, temperature, topP, maxTokens)
	if err != nil {
		logx.Printf("LATENCY llm.complete total_ms=%d status=error messages=%d", time.Since(start).Milliseconds(), len(messages))
		logx.Printf("LLM error: %v", err)
		if a.clientSwapped(llmClient) {
			return a.modelSwappedMidStreamMsg()
		}
		return "⚠️ " + err.Error()
	}
	if len(resp.Choices) == 0 {
		logx.Printf("LATENCY llm.complete total_ms=%d status=empty messages=%d", time.Since(start).Milliseconds(), len(messages))
		return "⚠️ Empty response"
	}

	reply := resp.Choices[0].Message.GetTextContent()
	logx.Printf("LATENCY llm.complete total_ms=%d status=ok messages=%d reply_chars=%d", time.Since(start).Milliseconds(), len(messages), len(reply))
	logx.Printf("<< Reply: %d chars", len(reply))
	promptTokens, completionTokens := estimateMessagesTokens(messages), estimateContentTokens(reply)
	if resp.Usage.PromptTokens > 0 || resp.Usage.CompletionTokens > 0 {
		promptTokens, completionTokens = resp.Usage.PromptTokens, resp.Usage.CompletionTokens
	}
	// The local llama-server reuses its KV cache aggressively (see
	// internal/llama/llama.go's --cache-reuse) but reports nothing about it in
	// the OpenAI usage shape, so there is no split to record here.
	a.recordCallLLMUsage(ctx, start, "local", a.localModelName(), category, promptTokens, completionTokens, cacheTokens{})
	return reply
}

// recordCallLLMUsage is callLLM's shared recording tail for all three
// branches — fired in its own goroutine (matching finishStream's own
// recordUsageEvent call) so a slow/failing stats write never adds latency
// to the already-synchronous callLLM return path. Skips incognito sessions
// entirely, same privacy invariant finishStream applies to the streaming
// path — token *counts* are still session content in aggregate, not just
// message text.
func (a *App) recordCallLLMUsage(ctx context.Context, start time.Time, provider, model, category string, promptTokens, completionTokens int, cache cacheTokens) {
	if isPrivateTurn(ctx) {
		return
	}
	duration := time.Since(start).Seconds()
	tps := 0.0
	if duration > 0 && completionTokens > 0 {
		tps = float64(completionTokens) / duration
	}
	goRecover("recordUsageEvent", func() {
		a.recordUsageEvent(usageMeta{Provider: provider, Model: model, Category: category, PromptTokens: promptTokens, Cache: cache}, completionTokens, duration, tps)
	})
}

// modelSwappedMidStreamMsg replaces a confusing low-level transport error
// (typically "connection refused") with a clear explanation when a request
// fails specifically because the client/provider it started with was
// swapped out from under it — see clientSwapped/providerSwapped.
func (a *App) modelSwappedMidStreamMsg() string {
	return a.t("⚠️ Model veya sağlayıcı bu mesaj akarken değiştirildi, bu yüzden tamamlanamadı. Lütfen tekrar deneyin.", "⚠️ The model or provider changed while this message was streaming, so it could not finish. Please try again.")
}

// clientSwapped reports whether a.client has changed since streamClient was
// captured under clientMu at the start of a call — i.e. the local model was
// stopped/restarted (StopLocalModel/StartLocalModel) while that call was
// still in flight, so any error it now returns (typically "connection
// refused" against the now-dead server) has an obvious, known cause rather
// than being a genuine, unexplained failure. clientMu/providerMu already
// correctly guard every read/write of a.client/a.providerRouter (verified,
// not a data race — see AGENTS.md's "Data Races" note); this only narrows
// what a stream reports about an error it hits *after* its own copy has
// gone stale.
func (a *App) clientSwapped(streamClient *api.Client) bool {
	a.clientMu.RLock()
	defer a.clientMu.RUnlock()
	return a.client != streamClient
}

// providerSwapped is clientSwapped's counterpart for a.providerRouter (the
// active external API provider changed mid-call).
func (a *App) providerSwapped(router *provider.Router) bool {
	a.providerMu.RLock()
	defer a.providerMu.RUnlock()
	return a.providerRouter != router
}

// beginBackgroundLLMCall derives a cancellable context for a background
// (non-chat) LLM call — currently only auto fact extraction — and registers
// its cancel func so a subsequent real chat turn can preempt it via
// preemptBackgroundLLM. Callers must invoke the returned cleanup func (via
// defer) once the call finishes, successfully or not.
func (a *App) beginBackgroundLLMCall(ctx context.Context) (context.Context, func()) {
	bgCtx, cancel := context.WithCancel(ctx)
	a.bgLLMMu.Lock()
	a.bgLLMCtx = bgCtx
	a.bgLLMCancel = cancel
	a.bgLLMMu.Unlock()
	return bgCtx, func() {
		a.bgLLMMu.Lock()
		// Only clear the registered call if it's still this one — a newer
		// background call may have already replaced it, and this cleanup
		// running late (this call's own goroutine finishing after another
		// one started) must not cancel or clear that newer call's slot.
		if a.bgLLMCtx == bgCtx {
			a.bgLLMCtx = nil
			a.bgLLMCancel = nil
		}
		a.bgLLMMu.Unlock()
		cancel()
	}
}

// preemptBackgroundLLM cancels whatever background LLM call is currently in
// flight (see beginBackgroundLLMCall), so a real user chat message is never
// left queued behind one on llama-server's single local-model inference
// slot (BUG_REPORT TD-2). Cancelling the Go-side context closes the HTTP
// request to llama-server, aborting that generation rather than letting it
// run to completion first. Safe to call unconditionally — a no-op if
// nothing is in flight.
func (a *App) preemptBackgroundLLM() {
	a.bgLLMMu.Lock()
	cancel := a.bgLLMCancel
	a.bgLLMMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// localModelHint returns a user-facing suggestion if a local model is running
// but the active provider failed. Empty string if no hint is applicable.
func (a *App) localModelHint() string {
	if a.llamaServer == nil || !a.llamaServer.IsRunning() {
		return ""
	}
	status := a.llamaServer.GetStatus()
	modelName := status.ModelName
	if modelName == "" {
		modelName = "local"
	}
	return fmt.Sprintf(a.t("💡 Yerel modeliniz (%s) çalışıyor. API sağlayıcı yerine yerel modeli kullanmak için /model yazıp Local'i seçin.", "💡 Your local model (%s) is running. To use the local model instead of an API provider, type /model and select Local."), modelName)
}
