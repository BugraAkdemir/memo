package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/livemode"
	"memo/internal/livemode/google"
	"memo/internal/livemode/openai_realtime"
	"memo/internal/localonly"
	"memo/internal/logx"
	"memo/internal/memory"
)

// NewLiveModeSession builds the livemode.Session for whatever engine is
// currently active — the single place that decides between a real
// google.Client/openai_realtime.Client and the livemode.EchoSession
// fallback, and (Phase 10) wires each real client's delegate_to_main_model/
// standalone tool list, tool-call handling, and session-start system
// prompt. See docs/plans/PLAN_live_mode_v2.md §4/§4b/§5.1.
//
// Falls back to EchoSession whenever a real session can't be built —
// unconfigured/misconfigured native engine, or "local"/"elevenlabs"/
// "custom" (which never reach this at all in practice, per the locked-in
// design: their voice loop is the discrete SynthesizeSpeech/TranscribeAudio
// path, not this WS session) — so a session always opens rather than
// failing outright, the same contract handleLiveModeSession's callers
// (Phase 6-8) already expect.
func (a *App) NewLiveModeSession(ctx context.Context) livemode.Session {
	cfg := a.GetLiveModeConfig()
	engineType := livemode.EngineType(cfg.ActiveEngine)
	if engineType != livemode.EngineGoogleLive && engineType != livemode.EngineOpenAIRealtime {
		reason := fmt.Errorf(a.t(
			"Sesli Mod'un gerçek bir motoru (Google Live / OpenAI Realtime) seçili değil (%q) — sadece kendi sesin geri çalınıyor, model yanıt vermiyor. Ayarlar > Sesli Mod'dan bir motor seç.",
			"Live Mode has no real engine selected (%q) — you'll only hear your own voice echoed back, the model isn't responding. Pick an engine in Settings > Live Mode.",
		), cfg.ActiveEngine)
		logx.Printf("livemode: active engine %q is not a native realtime engine, using EchoSession", cfg.ActiveEngine)
		return livemode.NewEchoSessionWithReason(reason)
	}

	if localonly.On() {
		logx.Printf("livemode: only this computer is on, using EchoSession")
		return livemode.NewEchoSessionWithReason(a.onlyThisComputerError(string(engineType)))
	}

	if a.GetIncognito() {
		logx.Printf("livemode: Incognito is on, using EchoSession")
		return livemode.NewEchoSessionWithReason(a.liveVoiceIncognitoError())
	}

	engineCfg, ok := a.findLiveModeEngineConfig(engineType)
	if !ok || engineCfg.APIKey == "" || engineCfg.Model == "" {
		reason := fmt.Errorf(a.t(
			"%s motoru yapılandırılmamış (API anahtarı/model eksik) — sadece kendi sesin geri çalınıyor, model yanıt vermiyor. Ayarlar > Sesli Mod'dan tamamla.",
			"The %s engine isn't fully configured (missing API key/model) — you'll only hear your own voice echoed back, the model isn't responding. Finish setting it up in Settings > Live Mode.",
		), engineType)
		logx.Printf("livemode: engine %q not configured (found=%v, apiKey set=%v, model set=%v), using EchoSession", engineType, ok, engineCfg.APIKey != "", engineCfg.Model != "")
		return livemode.NewEchoSessionWithReason(reason)
	}

	sessionID, err := a.getOrCreateLiveModeChat()
	if err != nil {
		reason := fmt.Errorf(a.t(
			"Sesli Mod için sohbet oturumu açılamadı: %v — sadece kendi sesin geri çalınıyor, model yanıt vermiyor.",
			"Live Mode's background chat session failed to open: %v — you'll only hear your own voice echoed back, the model isn't responding.",
		), err)
		logx.Printf("livemode: getOrCreateLiveModeChat failed: %v, using EchoSession", err)
		return livemode.NewEchoSessionWithReason(reason)
	}

	// injectFn is set below, once the real client exists. The tool-call
	// handler (built now, since NewClient needs it) must be able to call
	// InjectContext for voice-based permission questions, but the client
	// that owns InjectContext doesn't exist yet — a chicken-and-egg cycle.
	// This forward-reference closure breaks it safely: injectContext is
	// only ever invoked from a tool call the live model itself makes, which
	// can't happen until well after Start() returns and injectFn is set
	// below.
	var injectFn func(string) error
	injectContext := func(text string) error {
		if injectFn == nil {
			return fmt.Errorf("live mode: session not ready yet")
		}
		return injectFn(text)
	}

	tools := a.buildLiveModeToolList(cfg.WorkMode, sessionID)
	handler := a.buildLiveModeToolCallHandler(cfg.WorkMode, sessionID, injectContext)
	systemPrompt := a.buildLiveModeSystemPrompt(ctx, cfg.WorkMode)

	var session livemode.Session
	switch engineType {
	case livemode.EngineGoogleLive:
		// factory is called again by ReconnectingSession on every redial —
		// each Client instance is one-shot (Start() can't be called
		// twice), and a fresh websocket needs the setup message re-sent
		// regardless, so a brand-new client per attempt is correct here,
		// not wasteful.
		reconn := livemode.NewReconnectingSession(func() livemode.Session {
			client := google.NewClient(engineCfg.APIKey, engineCfg.Model, systemPrompt, tools, handler, engineCfg.Voice)
			client.SetBargeInSensitivity(cfg.BargeInSensitivity)
			return client
		})
		injectFn = reconn.InjectContext
		session = reconn
	case livemode.EngineOpenAIRealtime:
		reconn := livemode.NewReconnectingSession(func() livemode.Session {
			return openai_realtime.NewClient(engineCfg.APIKey, engineCfg.Model, systemPrompt, tools, handler, engineCfg.Voice)
		})
		injectFn = reconn.InjectContext
		session = reconn
	default:
		// Unreachable in practice — engineType was already checked against
		// exactly these two values above — but kept fail-safe rather than a
		// panic if a third EngineType is ever added here without updating
		// this switch.
		return livemode.NewEchoSessionWithReason(fmt.Errorf(a.t(
			"Beklenmeyen Sesli Mod motor tipi (%q) — sadece kendi sesin geri çalınıyor.",
			"Unexpected Live Mode engine type (%q) — you'll only hear your own voice echoed back.",
		), engineType))
	}
	logx.Printf("livemode: built a real %s session (model=%q, workMode=%q, tools=%d)", engineType, engineCfg.Model, cfg.WorkMode, len(tools))

	// Wraps the real session so a spoken transcript can also resolve a
	// pending voice_prompt permission question, in addition to reaching the
	// Flutter client for normal display — see livemode_session_wrapper.go.
	return a.wrapLiveModeSessionForPermissionRouting(session)
}

// liveVoiceIncognitoError says why live voice and Incognito do not go together.
// A live conversation is given the memories and the last messages, and what it
// hands to Memo is saved and learned from like any other message.
func (a *App) liveVoiceIncognitoError() error {
	return errors.New(a.t(
		"Canlı sesli sohbet Gizli Mod'da çalışmaz, çünkü konuşulanlar kaydedilir. Önce Gizli Mod'u kapat.",
		"Live voice chat does not work in Incognito, because what is said in it is saved. Turn Incognito off first."))
}

// refreshLiveModeMemory is the mid-session memory refresh
// docs/plans/PLAN_live_mode_v2.md's Phase 11 deliberately deferred (it
// needed live API confirmation that InjectContext actually works — Phase
// 12's voice-permission feature confirmed that afterward, so this closes
// the other of the two consumers that plan left open). buildLiveModeSystemPrompt
// only ever gets a one-time, session-start memory snapshot; a long
// conversation can easily wander onto a topic that snapshot knows nothing
// about. Called from the session wrapper's event pump for every real
// EventTranscript with Role == RoleUser (livemode_session_wrapper.go) — one
// full utterance per call, never a partial chunk, since both google.Client
// and openai_realtime.Client already accumulate and flush exactly one
// EventTranscript per turn. Runs in its own goroutine (see the pump's call
// site) so a slow embedding/vector search never delays forwarding other
// session events (audio, transcripts) to the Flutter client.
//
// Silent no-op when memory is off, the transcript is empty, or the search
// finds nothing relevant — an empty "nothing found" injection would just be
// noise the model has to read past, the same reasoning
// injectDelegateOutcome already applies to a delegated task's own result.
// Nothing either while Incognito is on.
func (a *App) refreshLiveModeMemory(session livemode.Session, userText string) {
	defer logx.Recover("livemode mid-session memory refresh")
	if !a.GetMemoryEnabled() || a.GetIncognito() {
		return
	}
	text := strings.TrimSpace(userText)
	if text == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	results := a.retrieveMemory(ctx, memory.AllProjects, text)
	block := memory.FormatMemoriesForPrompt(results)
	if block == "" {
		return
	}
	msg := a.t(
		"(İç bağlam güncellemesi — az önce söylenenden tetiklendi. Bunu SESLENDİRME, kullanıcıya bundan bahsetme; sadece şu an konuşulanla gerçekten ilgiliyse sessizce kullan, ilgisizse yok say.)\n",
		"(Internal context update — triggered by what was just said. Do NOT voice this or mention it to the user; use it silently only if it's actually relevant to what's being discussed right now, otherwise ignore it.)\n",
	) + block
	_ = session.InjectContext(msg)
}

func (a *App) findLiveModeEngineConfig(t livemode.EngineType) (livemode.EngineConfig, bool) {
	a.liveModeMu.RLock()
	cfgMgr := a.liveModeEngineCfgMgr
	a.liveModeMu.RUnlock()
	if cfgMgr == nil {
		return livemode.EngineConfig{}, false
	}
	return cfgMgr.Get(t)
}

// buildLiveModeToolList returns the tool declarations a live session
// advertises: WorkMode "standalone" gets the same full tool registry
// agent mode's own ChatCompletion loop uses (translated from
// agent.ToolRegistry.ToOpenAITools' provider.ToolDefinition shape into
// livemode.ToolSpec — both are already name/description/JSON-schema, no
// real translation needed); every other WorkMode (including the
// unconfigured/empty default, which config.DefaultConfig seeds as
// "delegate") gets exactly one: delegate_to_main_model.
func (a *App) buildLiveModeToolList(workMode, sessionID string) []livemode.ToolSpec {
	if workMode != "standalone" {
		return []livemode.ToolSpec{livemode.DelegateToolSpec()}
	}
	if a.agentExecutor == nil {
		return nil
	}
	defs := a.agentExecutor.Registry().ToOpenAITools(a.activeSkillSet(sessionID))
	specs := make([]livemode.ToolSpec, 0, len(defs)+1)
	for _, d := range defs {
		specs = append(specs, livemode.ToolSpec{Name: d.Function.Name, Description: d.Function.Description, Parameters: d.Function.Parameters})
	}
	// Standalone runs tools itself, but none of the agent registry's tools
	// touch long-term (RAG) memory, and the session's memory context is only
	// a one-time snapshot from session start. delegate_to_main_model is the
	// one way to reach a real per-turn memory search (the main model does it
	// itself) — so standalone carries it too, not just delegate WorkMode.
	specs = append(specs, livemode.DelegateToolSpec())
	return specs
}

// buildLiveModeToolCallHandler returns the livemode.ToolCallHandler a
// client's runToolCall invokes for every tool call the live model itself
// decides to make — routing to SendLiveDelegatedMessageStream/
// drainLiveDelegatedReply for "delegate", or straight to
// agent.Executor.ExecuteToolCall for "standalone". sessionID (the Live
// Mode background chat) is used for standalone's audit-log entries, the
// same sessionID RunStream would pass for a normal agent-mode turn.
// injectContext is the (possibly not-yet-ready, see NewLiveModeSession's
// forward-reference closure) session InjectContext used to ask a
// voice_prompt permission question out loud.
//
// While Incognito is on every call is refused. The app ends its conversation
// when it is switched on; this is for one that goes on on another device.
func (a *App) buildLiveModeToolCallHandler(workMode, sessionID string, injectContext func(string) error) livemode.ToolCallHandler {
	autoApprove := a.GetLiveModeConfig().AgentPermissionPolicy == "auto_allow_once"
	buildQuestion, sendQuestion, awaitAnswer := a.liveModeVoicePermissionCallbacks(injectContext)

	// runDelegate is the "hand this off to the main model" path — shared by
	// delegate WorkMode (its only tool) and standalone WorkMode (which also
	// carries delegate_to_main_model alongside its full tool registry, so it
	// has a way to reach real per-turn memory recall: standalone's own tools
	// never touch the vector store, and its system-prompt memory context is
	// just a one-time session-start snapshot).
	runDelegate := func(ctx context.Context, args json.RawMessage) (string, error) {
		var parsed struct {
			Instruction string `json:"instruction"`
		}
		if err := json.Unmarshal(args, &parsed); err != nil || parsed.Instruction == "" {
			return "", fmt.Errorf("delegate_to_main_model: missing instruction")
		}
		// Reported live: without this, the model kept trying to generate
		// more speech while the delegated task was still running (a real
		// task can take real seconds) — it has no natural sense of "I'm
		// waiting on something", producing choppy/repeatedly-interrupted-
		// sounding audio. Tell it explicitly, mirroring the filler-audio
		// trick VoiceModeNotifier already uses for the discrete engines
		// (_playFillerBestEffort, voice_mode_provider.dart) but as a text
		// instruction rather than a pre-recorded clip, since this model
		// generates its own voice rather than playing ours. Best-effort:
		// injectContext can still be unready this early (see
		// NewLiveModeSession's forward-reference closure) without blocking
		// delegation itself.
		if injectContext != nil {
			_ = injectContext(a.t(
				"Az önce delegate_to_main_model'i çağırdın, sonucu bekleniyor. Şimdi TEK kısa bir şey söyle (\"bir saniye, hallediyorum\" gibi) ve gerçek sonuç gelene kadar tekrar konuşmaya çalışma — sessizce bekle.",
				"You just called delegate_to_main_model and the result is pending. Say ONE short acknowledgment now (\"one sec, working on it\") and then stay quiet — don't try to speak again until the real result comes back.",
			))
		}
		ch := a.SendLiveDelegatedMessageStream(ctx, parsed.Instruction, liveDelegateTimeout)
		reply, slow := a.drainLiveDelegatedReplyUntilMarker(ch, autoApprove, buildQuestion, sendQuestion, awaitAnswer)

		// The agent turn outran liveDelegateTimeout but is still running.
		// Don't kill it and don't keep the live model waiting: hand back a
		// stall now, finish draining the real result in the background, and
		// inject it into the open session when it lands so the model speaks
		// it a few seconds late instead of the work being thrown away. The
		// "one sec, wait quietly" hint went out at delegation start; this
		// tells it the wait is longer than that and a separate delivery is
		// coming.
		if slow {
			restCh := ch
			textSoFar := reply
			go func() {
				defer logx.Recover("livemode delegate background inject")
				rest := a.drainLiveDelegatedReply(restCh, autoApprove, buildQuestion, sendQuestion, awaitAnswer)
				if !a.injectDelegateOutcome(injectContext, strings.TrimSpace(textSoFar+rest)) {
					logx.Printf("livemode delegate: background result ready but no injectContext, dropped")
				}
			}()
			return a.t(
				"Devrettiğin iş beklenenden uzun sürüyor ama İPTAL OLMADI, arka planda devam ediyor. Kullanıcıya kısa bir şey söyle (\"biraz daha sürüyor, araştırmaya devam ediyorum\" gibi) — sonucu 'yaptım/bulamadım' deme, hazır olunca sana ayrıca iletilecek.",
				"The delegated task is taking longer than expected but was NOT cancelled — it's still running in the background. Say one short thing to the user (\"taking a bit longer, still digging into it\") — do NOT say you did it or couldn't find it; the result will be delivered to you separately when it's ready.",
			), nil
		}

		// Fast path — the delegated turn finished within liveDelegateTimeout.
		// Deliver the result via injectContext, NOT by returning it as the
		// tool response: Gemini Live silently does not verbalize a tool
		// response that lands after it already ended its turn (said "one sec"
		// and stopped), which is exactly when a ~6s delegation's result
		// arrives — observed repeatedly as "DONE logged, folder/file actually
		// created, then 10-30s of dead air until the user gives up".
		// realtimeInput.text (injectContext) starts a fresh turn and IS
		// spoken. The tool response then only needs to be a silent ack.
		if a.injectDelegateOutcome(injectContext, reply) {
			return a.t(
				"(İç durum: sonuç injectContext ile canlı oturuma iletildi — bu satırı seslendirme, tekrar etme.)",
				"(Internal: the result was delivered to the live session via injectContext — do not voice this line, do not repeat it.)",
			), nil
		}

		// injectContext not ready yet (session still starting). Fall back to
		// returning the outcome as the tool response and hope it's spoken.
		// The live model has been observed fabricating a plausible answer
		// when a delegation comes back empty or as an llm.go "⚠️" error, so
		// wrap those in an explicit "relay the truth, don't fabricate".
		if reply == "" {
			return a.t(
				"DELEGASYON SONUÇSUZ: ana model boş yanıt döndürdü. Kullanıcıya bu isteği şu an yapamadığını söyle — kesinlikle bir cevap UYDURMA (dosya adı, liste, uzantı vs. sallama).",
				"DELEGATION RETURNED NOTHING: the main model gave an empty reply. Tell the user you couldn't do this right now — absolutely do NOT fabricate an answer (no made-up file names, lists, or extensions).",
			), nil
		}
		if isLLMErrorReply(reply) {
			return a.t(
				"DELEGASYON BAŞARISIZ. Bu hatayı kullanıcıya olduğu gibi, kısaca aktar — kendin bir cevap uydurma: ",
				"DELEGATION FAILED. Relay this error to the user as-is, briefly — do not fabricate an answer: ",
			) + reply, nil
		}
		return reply, nil
	}

	if workMode == "standalone" {
		return func(ctx context.Context, name string, args json.RawMessage) (string, error) {
			if a.GetIncognito() {
				return "", a.liveVoiceIncognitoError()
			}
			if name == livemode.DelegateToolName {
				return runDelegate(ctx, args)
			}
			if a.agentExecutor == nil {
				return "", fmt.Errorf("agent executor not initialized")
			}
			onEvent := func(ev agent.AgentEvent) {
				if ev.Type != agent.EventPermissionRequest {
					return
				}
				// Must run in its own goroutine, never resolved inline
				// here: ExecuteToolCall calls onEvent synchronously,
				// strictly before it registers this request in
				// e.pendingPerms (its very next statement) — resolving on
				// this same goroutine would either lose an immediate
				// autoApprove answer to that ordering, or (for
				// voice_prompt, which blocks for seconds asking and
				// awaiting a spoken answer) deadlock the registration
				// entirely. See resolveLivePermission's doc comment.
				go a.resolveLivePermission(ev, autoApprove, buildQuestion, sendQuestion, awaitAnswer)
			}
			// Reads back whatever change_directory may have persisted on an
			// earlier standalone tool call in this same Live Mode session —
			// mirrors llm.go's identical sm.GetProjectPath(sessionID) read
			// before every RunStream call. Without this, ExecuteToolCall's
			// own effectiveBase always resets to a.agentExecutor's original
			// basePath on every single call (see ExecuteToolCall's doc
			// comment on its projectPath parameter) — a directory switch
			// would persist to the session but never actually get read
			// back, so the very next tool call would silently act on the
			// old directory again.
			projectPath := ""
			if sm := a.getSessionManager(); sm != nil {
				projectPath = sm.GetWorkingDir(sessionID)
			}
			return a.agentExecutor.ExecuteToolCall(ctx, sessionID, name, args, onEvent, projectPath)
		}
	}

	return func(ctx context.Context, name string, args json.RawMessage) (string, error) {
		if a.GetIncognito() {
			return "", a.liveVoiceIncognitoError()
		}
		if name != livemode.DelegateToolName {
			return "", fmt.Errorf("unknown tool: %s", name)
		}
		return runDelegate(ctx, args)
	}
}

// injectDelegateOutcome pushes a finished delegation's outcome into the
// live session as an out-of-turn text aside (injectContext /
// realtimeInput.text), wrapped in a "relay this now" instruction. This is
// the only reliable way to get Gemini Live to actually speak a delegated
// result: a plain tool response that lands after the model already ended
// its turn ("bir saniye" then turnComplete) is silently never verbalized —
// which is exactly when a normal ~6s delegation's result arrives, seen
// repeatedly as "DONE logged, the folder/file really created, then dead
// air". An out-of-turn text starts a fresh turn and is spoken. An empty
// reply or an llm.go "⚠️" error string becomes an honest "couldn't do it"
// rather than a fabricated answer. Returns false when there is no
// injectContext yet (session still starting) so the caller can fall back to
// returning the outcome as the tool response. Shared by runDelegate's fast
// path and its slow-path background goroutine.
func (a *App) injectDelegateOutcome(injectContext func(string) error, reply string) bool {
	if injectContext == nil {
		return false
	}
	var msg string
	switch {
	case strings.TrimSpace(reply) == "":
		msg = a.t(
			"Az önce devrettiğin iş sonuçsuz döndü. Kullanıcıya şu an yapamadığını söyle — kesinlikle bir cevap UYDURMA.",
			"The task you delegated a moment ago returned nothing. Tell the user you couldn't do it right now — absolutely do NOT fabricate an answer.",
		)
	case isLLMErrorReply(reply):
		msg = a.t(
			"Az önce devrettiğin iş hata verdi. Hatayı kullanıcıya kısaca aktar, kendin bir cevap uydurma: ",
			"The task you delegated a moment ago errored. Relay the error to the user briefly; do not fabricate an answer: ",
		) + reply
	default:
		msg = a.t(
			"Az önce devrettiğin işin sonucu geldi. Kullanıcıya şimdi kendi cümlelerinle, doğal bir şekilde anlat:\n\n",
			"The task you delegated a moment ago has finished. Relay it to the user now, naturally, in your own words:\n\n",
		) + reply
	}
	_ = injectContext(msg)
	return true
}

// resolveLivePermission resolves one EventPermissionRequest — shared by
// standalone mode's onEvent (see buildLiveModeToolCallHandler; always
// called in its own goroutine there, for the ordering reason documented at
// that call site). autoApprove mirrors "auto_allow_once": resolved directly
// via HandleAgentPermission rather than touching the shared
// a.agentExecutor.bypassPermissions/autoPermission fields (see
// SendLiveDelegatedMessageStream's doc comment for why that shared state
// must never be touched here). The short retry loop closes the residual
// race between "this goroutine got scheduled" and "ExecuteToolCall's own
// goroutine finished registering the request" — the same shape of race the
// WhatsApp/Telegram self-chat path already tolerates via its SSE-channel
// handoff (selfchat_permission.go), made explicit here since standalone
// mode has no channel handoff to lean on for the same natural delay.
// Otherwise (voice_prompt, the default), mirrors resolveSelfChatPermission
// exactly: ask out loud via sendQuestion, wait up to 45s for a transcribed
// answer, resolve Allow/Deny by isAffirmativeAnswer.
func (a *App) resolveLivePermission(
	ev agent.AgentEvent,
	autoApprove bool,
	buildQuestion func(ev agent.AgentEvent) string,
	sendQuestion func(text string) error,
	awaitAnswer func(ctx context.Context) (string, bool),
) {
	if autoApprove {
		policy, reason := agent.AllowOnce, ""
		if ev.Risk == tools.RiskOutside {
			policy, reason = agent.DenyOnce, autoApproveStaysInside
		}
		for i := 0; i < 20; i++ {
			if err := a.AnswerAgentPermission(ev.RequestID, string(policy), reason); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		return
	}

	if err := sendQuestion(buildQuestion(ev)); err != nil {
		logx.Printf("live mode permission: send question error: %v", err)
		_ = a.HandleAgentPermission(ev.RequestID, string(agent.DenyOnce))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	answer, ok := awaitAnswer(ctx)
	if !ok {
		return
	}

	policy := agent.DenyOnce
	if isAffirmativeAnswer(answer) {
		policy = agent.AllowOnce
	}
	_ = a.HandleAgentPermission(ev.RequestID, string(policy))
}

// liveModeVoicePermissionCallbacks are the buildQuestion/sendQuestion/
// awaitAnswer callbacks drainLiveDelegatedReply/resolveLivePermission use
// when AgentPermissionPolicy is "voice_prompt" (the default) rather than
// "auto_allow_once": ask out loud by injecting the question as a text aside
// into the open realtime session (injectContext — see NewLiveModeSession's
// forward-reference closure, which is what makes this safe to call even
// though the client that ultimately serves it doesn't exist yet at the
// point this function is called), then block on awaitLivePermissionAnswer
// for whatever transcript arrives next (routed there by
// routeLiveTranscriptToPermissionAnswer — see livemode_session_wrapper.go).
// If injectContext is still unready (session genuinely never started, or
// this is called before Start() completes), sendQuestion fails, which
// drainSelfChatReply/resolveLivePermission already treat as "deny safely,
// do not hang waiting for an answer that has no way to arrive" — the same
// fail-safe behavior TestDrainSelfChatReply_SendQuestionFailure documents.
func (a *App) liveModeVoicePermissionCallbacks(injectContext func(text string) error) (
	buildQuestion func(ev agent.AgentEvent) string,
	sendQuestion func(text string) error,
	awaitAnswer func(ctx context.Context) (string, bool),
) {
	buildQuestion = func(ev agent.AgentEvent) string {
		// The first line of the preview is the command, or the file with the
		// number of changed lines: short enough to say out loud.
		what, _, _ := strings.Cut(a.permissionPreview(ev), "\n")
		if r := []rune(what); len(r) > 200 {
			what = string(r[:200]) + "…"
		}
		return a.t(
			fmt.Sprintf("İzin gerekiyor: %q aracını çalıştırmak istiyorum (%s). Onaylıyor musun?", ev.ToolName, what),
			fmt.Sprintf("Permission needed: I'd like to run the %q tool (%s). Do you approve?", ev.ToolName, what),
		)
	}
	sendQuestion = func(text string) error {
		if injectContext == nil {
			return fmt.Errorf("live mode: no active session to ask permission through")
		}
		return injectContext(text)
	}
	awaitAnswer = a.awaitLivePermissionAnswer
	return
}

// awaitLivePermissionAnswer blocks until routeLiveTranscriptToPermissionAnswer
// delivers the next transcript, or ctx is done. See livePermMu/
// livePendingPermAnswerCh's doc comment (app.go) and
// awaitWhatsAppPermissionAnswer, which this mirrors minus the chatJID match
// (Live Mode only ever has one active session at a time).
func (a *App) awaitLivePermissionAnswer(ctx context.Context) (string, bool) {
	answerCh := make(chan string, 1)
	a.livePermMu.Lock()
	a.livePendingPermAnswerCh = answerCh
	a.livePermMu.Unlock()
	defer func() {
		a.livePermMu.Lock()
		if a.livePendingPermAnswerCh == answerCh {
			a.livePendingPermAnswerCh = nil
		}
		a.livePermMu.Unlock()
	}()

	select {
	case ans := <-answerCh:
		return ans, true
	case <-ctx.Done():
		return "", false
	}
}

// routeLiveTranscriptToPermissionAnswer delivers text to an outstanding
// voice_prompt permission question, if one is currently pending — called
// from the session wrapper's event pump for every EventTranscript (see
// livemode_session_wrapper.go). Reports whether a question was pending, for
// symmetry with routeWhatsAppPermissionAnswer's contract; the wrapper
// forwards the transcript event to the outward channel either way; the
// caller's boolean return isn't currently used to suppress display.
func (a *App) routeLiveTranscriptToPermissionAnswer(text string) bool {
	a.livePermMu.Lock()
	answerCh := a.livePendingPermAnswerCh
	a.livePermMu.Unlock()
	if answerCh == nil {
		return false
	}
	select {
	case answerCh <- strings.TrimSpace(text):
	default:
	}
	return true
}

// buildLiveModeSystemPrompt builds a native realtime session's one-time,
// session-start system instruction — see docs/plans/PLAN_live_mode_v2.md
// §5.1. Reuses identity.BuildSystemPrompt (the same persona/mood/memory
// logic every normal chat turn's system prompt goes through) rather than
// duplicating it, then appends a live-mode-specific capability paragraph
// describing this session's *actual* tools honestly: standalone has full
// tool access (file/command + web_search/fetch_page), delegate has exactly
// one (delegate_to_main_model, which reaches everything the main model can
// do). Memory retrieval uses a broad, recency-biased query rather than a
// specific user message — there isn't one yet at session start, the same
// gap a fresh chat's very first turn has to tolerate.
//
// BuildSystemPrompt is called with agentEnabled=true/webSearchEnabled=true
// on purpose: its only use of those params is buildCapabilitiesBlock, which
// injects a "that feature is OFF, tell the user to flip the chat-toolbar
// toggle" nag for anything not passed as true. In a live session that nag
// is simply false — a standalone session is holding read_file/run_command/
// web_search right now, and a delegate session can reach them through
// delegate_to_main_model — and it was making the live model refuse tool
// and web requests ("agent mode is off, turn it on...") even though the
// capability was right there. The live-mode paragraph below is the
// authoritative capability description for this session.
func (a *App) buildLiveModeSystemPrompt(ctx context.Context, workMode string) string {
	if a.identity == nil {
		return ""
	}
	var memories []memory.MemoryResult
	if a.GetMemoryEnabled() {
		memories = a.retrieveMemory(ctx, memory.AllProjects, a.t("güncel bağlam", "current context"))
	}
	base := a.identity.BuildLimitedSystemPrompt(withheldFrom(ctx), false, memories, false, true, true, a.whatsappReachable(), a.telegramReachable())

	// Recent conversation from the chat the user is looking at, folded in as
	// text. A native realtime session has no history of its own — reported
	// live: toggling Live Mode off and back on inside the same chat made the
	// model behave as if the conversation had just started ("sıfırdan
	// başlıyor"). The realtime engines take a one-shot system instruction
	// only, so this is where continuity has to come from.
	if hist := a.buildLiveModeHistoryBlock(); hist != "" {
		base += "\n\n" + hist
	}

	var capability string
	if workMode == "standalone" {
		capability = a.t(
			"Sesli canlı sohbet modundasın. Elindeki araçları doğrudan kendin kullanabilirsin: dosya okuma/yazma, komut çalıştırma, ve web araması (web_search) / sayfa getirme (fetch_page). Kullanıcı güncel/canlı bir bilgi ya da bir dosya/komut işi istediğinde \"yapamam / bu özellik kapalı\" DEME — araçların şu an açık, kullan. Yukarıdaki bağlam sadece oturum başında alınmış tek seferlik bir hafıza özeti — kullanıcı geçmişte konuştuğunuz bir şeyi, bir tercihi, bir hatırlatmayı sorduğunda ve cevabı yukarıda yoksa kafandan uydurma; delegate_to_main_model aracıyla ana modele devret (gerçek hafıza aramasını o yapar), sonucu doğal şekilde anlat.",
			"You are in live voice mode. You can use your tools directly, yourself: reading/writing files, running commands, and web search (web_search) / page fetch (fetch_page). When the user wants current/live information or a file/command task, do NOT say \"I can't / that feature is off\" — your tools are on right now, use them. The context above is only a one-time memory snapshot from session start — when the user asks about something you discussed before, a preference, or a reminder and the answer isn't above, don't make it up; hand it to the main model via delegate_to_main_model (it runs a real memory search), then narrate the result naturally.",
		)
	} else {
		// Broadened after real-world testing showed the live model doing
		// nothing — not even recalling something from the user's memory —
		// when the original wording only mentioned coding/file/command
		// access as delegation triggers. The memory context above is still
		// only a one-time snapshot from session start; the model is
		// deliberately NOT told about refreshLiveModeMemory's mid-session
		// injection (livemode_session_wrapper.go's pump — closes
		// docs/plans/PLAN_live_mode_v2.md's Phase 11 deferred consumer) —
		// it's a silent "use it if it happens to be there" background
		// signal, not a capability the model should ever plan around or
		// wait for, so delegation stays the one dependable way to get a
		// real, on-demand recall.
		capability = a.t(
			"Sesli canlı sohbet modundasın. Kendin dosya/komut çalıştıramaz, web'de arama yapamazsın — ama bunların HEPSİNE delegate_to_main_model aracıyla ulaşırsın (ana model senin adına dosya işi yapar, komut çalıştırır, web'de arar, gerçek hafıza araması yapar). Kullanıcı böyle bir şey istediğinde \"yapamam / bu özellik kapalı / agent modunu aç\" DEME — bunun yerine delegate_to_main_model'i çağır, sonucu doğal bir şekilde anlat. Yukarıdaki bağlam sadece oturum başında alınmış tek seferlik bir hafıza özeti; kullanıcı sana özel bir şey (geçmişte konuştuğunuz bir konu, bir tercih, bir hatırlatma, bir dosya/kod, bir komut, güncel bir bilgi) sorduğunda ve yukarıdaki bağlamda gerçek cevabı yoksa kafandan uydurma — devret. Sadece sohbet/görüş sorularında (hava nasıl, nasılsın gibi) kendi başına cevap ver. ÇOK ÖNEMLİ: bir işi 'yaptım', 'hallettim', 'tamamladım' gibi ifadelerle asla söyleme — bunu ancak delegate_to_main_model aracını GERÇEKTEN çağırıp gerçek bir sonuç aldıktan SONRA söyleyebilirsin. Aracı çağırmadan başarı iddia etmek bir yalandır, asla yapma.",
			"You are in live voice mode. You can't run files/commands or search the web yourself — but you reach ALL of that through the delegate_to_main_model tool (the main model does file work, runs commands, searches the web, and runs a real memory search on your behalf). When the user asks for any of that, do NOT say \"I can't / that feature is off / turn on agent mode\" — call delegate_to_main_model instead, then narrate the result naturally. The context above is only a one-time memory snapshot taken at session start; when the user asks about something specific (something you discussed before, a preference, a reminder, a file/code, a command, some current info) and the answer isn't actually in that context, don't make it up — delegate. Only answer directly for genuinely casual/conversational questions (how's the weather, how are you, etc.). CRITICAL: never say you 'did it', 'took care of it', or 'finished' unless you actually called delegate_to_main_model and got a real result back first. Claiming success without actually calling the tool is a lie — never do it.",
		)
	}
	return base + "\n\n" + capability
}

// buildLiveModeHistoryBlock formats the tail of the currently-active chat's
// message history as a plain-text transcript, so a realtime session that
// starts (or restarts) mid-conversation picks up where things left off
// instead of behaving like a fresh chat. Bounded to the last few exchanges
// and a token cap — the whole system instruction is sent once at session
// start and shouldn't balloon. Returns "" when there's nothing to carry
// over (no session manager, no active chat, empty history).
func (a *App) buildLiveModeHistoryBlock() string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	msgs := sm.GetActiveMessages()
	if len(msgs) == 0 {
		return ""
	}
	const maxMsgs = 24
	if len(msgs) > maxMsgs {
		msgs = msgs[len(msgs)-maxMsgs:]
	}

	userLabel := "User"
	assistantLabel := "Memo"
	if a.identity != nil {
		// GetProfile, not a.identity.UserName/.AssistantName directly — see
		// Identity.identityMu's doc comment: those are mutated concurrently
		// by UpdateIdentity/SetSystemPrompt, and a direct field read here
		// (outside the identity package, so it can't take the lock itself)
		// used to be a genuine unguarded data race.
		userName, assistantName, _, _ := a.identity.GetProfile()
		if userName != "" {
			userLabel = userName
		}
		if assistantName != "" {
			assistantLabel = assistantName
		}
	}

	var sb strings.Builder
	for _, m := range msgs {
		c := strings.TrimSpace(m.Content)
		if c == "" || m.Role == "system" {
			continue
		}
		label := userLabel
		if m.Role == "assistant" {
			label = assistantLabel
		}
		fmt.Fprintf(&sb, "%s: %s\n", label, c)
	}
	body := strings.TrimSpace(sb.String())
	if body == "" {
		return ""
	}
	// ~1.5k tokens of history is plenty for continuity without crowding the
	// rest of the instruction — keep the most recent TAIL, not the oldest
	// messages. truncate.Text (like every one of its 400+ other callers,
	// which genuinely want the head — a log preview, an error snippet)
	// keeps the FIRST n runes; calling it here kept the oldest of the last
	// 24 messages and threw away the most recent ones once the 6000-rune
	// cap was hit — exactly backwards for "pick up where it left off,
	// don't act like it's a fresh start" below. truncateTail instead.
	body = truncateTail(body, 6000)

	return a.t(
		"Bu sohbette şu ana kadar geçen konuşma (devamlılık için — kaldığın yerden devam et, baştan başlıyormuş gibi davranma):\n",
		"The conversation so far in this chat (for continuity — pick up where it left off, don't act like it's a fresh start):\n",
	) + body
}

// truncateTail keeps the last n runes of s (prefixed with "..." if
// anything was cut) — the mirror of truncate.Text, which keeps the first
// n. Kept local to this file rather than promoted into the shared
// truncate package: every one of truncate.Text's many other callers in
// this codebase genuinely wants the head (a log preview, an error
// snippet), so this file is the one deliberate exception, not a second
// general-purpose primitive to keep in sync with the first.
func truncateTail(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return "..." + string(runes[len(runes)-n:])
}
