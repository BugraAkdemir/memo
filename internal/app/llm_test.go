package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memo/internal/agent"
	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/identity"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/sessions"
	"memo/internal/stats"
	"memo/internal/truncate"
)

// TestEstimateContentTokens_MatchesBudgeter locks the Phase 0 estimator
// unification: the usage-stats fallback estimate and the context-budget math
// in buildMessagesForSession / the pipeline's truncation must speak the same
// units. estimateContentTokens used to be words*1.3 while the budgeter is
// len/3; they now must agree.
func TestEstimateContentTokens_MatchesBudgeter(t *testing.T) {
	for _, s := range []string{"", "kısa", "a somewhat longer sentence with code_ident := 42", strings.Repeat("x ", 500)} {
		if got, want := estimateContentTokens(s), truncate.EstimateTokens(s); got != want {
			t.Errorf("estimateContentTokens(%q) = %d, want %d (truncate.EstimateTokens)", s, got, want)
		}
	}
}

// TestRecordUsageEvent_ThreadsCategoryThrough is a regression test for the
// usage-stats category breakdown: recordUsageEvent must forward
// usageMeta.Category into the persisted stats.Event, not just
// Provider/Model, or every call site's categoryChat/categoryAgent/... tag
// would be silently dropped and the Stats tab's category breakdown would
// only ever show "chat" (RecordEvent's own empty-category fallback).
func TestRecordUsageEvent_ThreadsCategoryThrough(t *testing.T) {
	store, err := stats.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("stats.NewStore() error = %v", err)
	}
	defer store.Close()

	a := &App{statsStore: store}
	a.recordUsageEvent(usageMeta{Provider: "local", Model: "test-model", Category: categoryDream, PromptTokens: 100}, 20, 1.0, 20.0)

	sum, err := store.Summary(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Summary() error = %v", err)
	}
	if len(sum.CategoryBreakdown) != 1 || sum.CategoryBreakdown[0].Category != categoryDream {
		t.Fatalf("CategoryBreakdown = %+v, want a single %q entry", sum.CategoryBreakdown, categoryDream)
	}
}

// TestClientSwapped is a regression test for BUG-L4: callLLMStream/callLLM
// capture a.client into a local var under clientMu at the start of a call,
// then hold it for the call's whole duration (which can be seconds for a
// stream). If the local model is stopped/restarted in the meantime, the
// call keeps talking to the now-dead client and fails with a confusing raw
// transport error ("connection refused") instead of an explanation.
// clientSwapped lets the caller detect that specific situation.
func TestClientSwapped(t *testing.T) {
	original := api.NewClient("http://127.0.0.1:8081", 30)
	a := &App{client: original}

	if a.clientSwapped(original) {
		t.Error("clientSwapped(original) = true, want false — a.client hasn't changed")
	}

	replacement := api.NewClient("http://127.0.0.1:8081", 30)
	a.client = replacement

	if !a.clientSwapped(original) {
		t.Error("clientSwapped(original) = false, want true — a.client was reassigned to a different *api.Client")
	}
	if a.clientSwapped(replacement) {
		t.Error("clientSwapped(replacement) = true, want false — replacement is a.client's current value")
	}
}

// TestProviderSwapped is providerSwapped's counterpart — a.providerRouter
// changed (the active external API provider was switched) mid-call.
func TestProviderSwapped(t *testing.T) {
	original := provider.NewRouter(nil)
	a := &App{providerRouter: original}

	if a.providerSwapped(original) {
		t.Error("providerSwapped(original) = true, want false — a.providerRouter hasn't changed")
	}

	replacement := provider.NewRouter(nil)
	a.providerRouter = replacement

	if !a.providerSwapped(original) {
		t.Error("providerSwapped(original) = false, want true — a.providerRouter was reassigned")
	}
	if a.providerSwapped(replacement) {
		t.Error("providerSwapped(replacement) = true, want false — replacement is a.providerRouter's current value")
	}
}

// TestPreemptBackgroundLLM_CancelsRegisteredCall is a regression test for
// BUG_REPORT TD-2: a background call (auto fact extraction) must be
// cancellable so a real chat message never queues behind it on the local
// model's single inference slot.
func TestPreemptBackgroundLLM_CancelsRegisteredCall(t *testing.T) {
	a := &App{}

	bgCtx, done := a.beginBackgroundLLMCall(context.Background())
	defer done()

	select {
	case <-bgCtx.Done():
		t.Fatal("bgCtx already cancelled before preemptBackgroundLLM was called")
	default:
	}

	a.preemptBackgroundLLM()

	select {
	case <-bgCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("preemptBackgroundLLM did not cancel the registered background context")
	}
}

// TestPreemptBackgroundLLM_NoopWhenNothingRegistered ensures the real chat
// paths can call preemptBackgroundLLM unconditionally, even when no
// background call is in flight.
func TestPreemptBackgroundLLM_NoopWhenNothingRegistered(t *testing.T) {
	a := &App{}
	a.preemptBackgroundLLM() // must not panic
}

// TestBeginBackgroundLLMCall_StaleCleanupDoesNotClobberNewerCall covers the
// exact race beginBackgroundLLMCall's cleanup guards against: an older
// background call's deferred cleanup running after a newer one has already
// registered must not cancel or clear the newer call's slot.
func TestBeginBackgroundLLMCall_StaleCleanupDoesNotClobberNewerCall(t *testing.T) {
	a := &App{}

	_, done1 := a.beginBackgroundLLMCall(context.Background())
	bgCtx2, done2 := a.beginBackgroundLLMCall(context.Background())
	defer done2()

	// Simulate call 1 finishing after call 2 has already taken the slot.
	done1()

	select {
	case <-bgCtx2.Done():
		t.Fatal("stale done() from an older background call cancelled the newer, still-active one")
	default:
	}

	a.bgLLMMu.Lock()
	registered := a.bgLLMCtx
	a.bgLLMMu.Unlock()
	if registered != bgCtx2 {
		t.Fatal("stale done() from an older background call cleared the newer, still-registered one")
	}

	// The newer call is still preemptible.
	a.preemptBackgroundLLM()
	select {
	case <-bgCtx2.Done():
	case <-time.After(time.Second):
		t.Fatal("preemptBackgroundLLM did not cancel the still-registered newer call")
	}
}

// naiveSendOrCancel reproduces the exact pre-fix body of trySend: a single
// select racing the send against ctx.Done(). This is what every streaming
// producer in llm.go/chat.go used before this fix.
func naiveSendOrCancel(ctx context.Context, outCh chan<- api.StreamChunk, chunk api.StreamChunk) {
	select {
	case outCh <- chunk:
	case <-ctx.Done():
	}
}

// TestNaiveSendOrCancel_DropsFinalChunkUnderCancelledContext demonstrates the
// GUI stop-button-stuck bug's root cause in isolation: when ctx is already
// Done at the exact moment outCh also has buffer room, Go's random
// tie-breaking between the two simultaneously-ready select cases means the
// naive pattern silently drops the value a meaningful fraction of the time.
// This is exactly what happened to the final Done:true chunk — the frontend
// never saw it, so its "sending" UI state (the stop-button icon) never
// reverted. 2000 trials makes a false pass (zero drops) astronomically
// unlikely (~0.5^2000) if the race is present, so this test reliably fails
// against the old naiveSendOrCancel-shaped code and documents why trySend
// (below) exists.
func TestNaiveSendOrCancel_DropsFinalChunkUnderCancelledContext(t *testing.T) {
	drops := 0
	const trials = 2000
	for i := 0; i < trials; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		outCh := make(chan api.StreamChunk, 1)
		naiveSendOrCancel(ctx, outCh, api.StreamChunk{Done: true, Content: "final"})
		select {
		case <-outCh:
		default:
			drops++
		}
	}
	if drops == 0 {
		t.Fatalf("expected the naive select-race pattern to drop the final chunk at least once in %d trials, got 0 — the race this test documents may no longer be reproducible", trials)
	}
	t.Logf("naive pattern dropped the final chunk in %d/%d trials", drops, trials)
}

// TestTrySend_NeverDropsReadyChunkUnderCancelledContext is the regression
// test for the fix: trySend must always deliver a chunk when outCh has
// buffer room, even if ctx is simultaneously (or already) cancelled. Same
// setup as TestNaiveSendOrCancel_DropsFinalChunkUnderCancelledContext above,
// but exercising the real, fixed trySend — it must show zero drops across
// every trial.
func TestTrySend_NeverDropsReadyChunkUnderCancelledContext(t *testing.T) {
	const trials = 2000
	for i := 0; i < trials; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		outCh := make(chan api.StreamChunk, 1)
		trySend(ctx, outCh, api.StreamChunk{Done: true, Content: "final"})
		select {
		case v := <-outCh:
			if !v.Done {
				t.Fatalf("trial %d: got wrong chunk %+v", i, v)
			}
		default:
			t.Fatalf("trial %d: trySend dropped the final chunk despite outCh having buffer room", i)
		}
	}
}

// TestRecvChunk_NeverDropsReadyChunkUnderCancelledContext is recvChunk's
// counterpart to TestTrySend_NeverDropsReadyChunkUnderCancelledContext: when
// ch already has a value ready AND ctx is already Done, recvChunk must
// return that value (ctxDone=false, ok=true) rather than reporting a
// cancellation and losing it — this is what agentLoop/providerLoop/localLoop
// in llm.go rely on to not report "⏹️ Cevap durduruldu" for a turn that had
// actually already finished successfully.
func TestRecvChunk_NeverDropsReadyChunkUnderCancelledContext(t *testing.T) {
	const trials = 2000
	for i := 0; i < trials; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		ch := make(chan api.StreamChunk, 1)
		ch <- api.StreamChunk{Done: true, Content: "final"}
		chunk, ok, ctxDone := recvChunk(ctx, ch)
		if ctxDone {
			t.Fatalf("trial %d: recvChunk reported ctxDone despite a value being ready on ch", i)
		}
		if !ok || !chunk.Done {
			t.Fatalf("trial %d: recvChunk returned ok=%v chunk=%+v, want the ready final chunk", i, ok, chunk)
		}
	}
}

// TestCallLLMStream_ExternalProvider_CtxDoneSendsTerminalChunk is a
// regression test: when a genuine ctxDone fires mid-stream (300s generation
// budget elapsed, or the client disconnected — not the "value was ready
// anyway" case recvChunk already protects above), the external-provider loop
// in callLLMStream used to record "⏹️ Cevap durduruldu." to the session and
// return WITHOUT ever sending a terminal chunk to outCh, unlike every other
// return path in this file. outCh's close was the only signal the SSE
// pipeline forwarded, so the live client never learned a response had been
// cut off — it just silently stopped, indistinguishable from a hung
// connection. Same gap existed in callAgentStream and the local-model loop.
func TestCallLLMStream_ExternalProvider_CtxDoneSendsTerminalChunk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		// Simulate a generation that's still running when the client gives
		// up (timeout or disconnect) — never sends [DONE] or a finish_reason,
		// just holds the connection open until the request context ends.
		<-r.Context().Done()
	}))
	defer srv.Close()

	router := provider.NewRouter([]provider.ProviderConfig{{
		Type:    provider.ProviderCustom,
		Name:    "test",
		BaseURL: srv.URL,
		Model:   "test-model",
		Enabled: true,
	}})

	a := &App{providerRouter: router, activeProviderName: "test", cfg: &config.AppConfig{}}

	ctx, cancel := context.WithCancel(context.Background())
	outCh := a.callLLMStream(ctx, []api.Message{api.NewTextMessage("user", "hi")}, "hi", "", "", "")

	// Let the partial chunk arrive, then cut the stream — exercises
	// recvChunk's real ctxDone branch (nothing else is ready on the channel).
	time.Sleep(100 * time.Millisecond)
	cancel()

	gotTerminal := false
	timeout := time.After(2 * time.Second)
loop:
	for {
		select {
		case chunk, ok := <-outCh:
			if !ok {
				break loop
			}
			if chunk.Done {
				gotTerminal = true
				if chunk.Error == "" {
					t.Errorf("terminal chunk after ctx cancellation has no Error set: %+v", chunk)
				}
			}
		case <-timeout:
			t.Fatal("timed out waiting for outCh to close")
		}
	}

	if !gotTerminal {
		t.Fatal("outCh closed without ever sending a terminal (Done) chunk after ctx was cancelled mid-stream — the frontend never learns the turn ended, leaving its UI state stuck with no explanation")
	}
}

// TestCallLLMStream_ExternalProvider_PersistsThinking is the end-to-end
// BUG-THINK1 regression: a Claude turn's thinking_delta chunks must both
// reach the live SSE output AND survive into the persisted session message
// — internal/provider/claude_test.go already covers the wire-format parsing
// in isolation; this covers callLLMStream actually reading chunk.Thinking
// (it never did before) and finishStream persisting it via the new
// thinkingCtxKey/SetLastMessageThinking path.
func TestCallLLMStream_ExternalProvider_PersistsThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		lines := []string{
			`data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"let me think... "}}`,
			`data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"2+2=4."}}`,
			`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"4"}}`,
			`data: {"type":"message_stop"}`,
		}
		for _, l := range lines {
			fmt.Fprint(w, l+"\n\n")
			flusher.Flush()
		}
	}))
	defer srv.Close()

	router := provider.NewRouter([]provider.ProviderConfig{{
		Type:    provider.ProviderClaude,
		Name:    "test-claude",
		BaseURL: srv.URL,
		Model:   "claude-3-5-sonnet-20241022",
		Enabled: true,
	}})

	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager() error = %v", err)
	}
	sessionID := sm.NewChat()

	a := &App{
		providerRouter:     router,
		activeProviderName: "test-claude",
		cfg:                &config.AppConfig{},
		sessions:           sm,
	}

	outCh := a.callLLMStream(context.Background(), []api.Message{api.NewTextMessage("user", "what's 2+2")}, "what's 2+2", "", "", sessionID)

	var gotThinking, gotContent strings.Builder
	timeout := time.After(2 * time.Second)
drain:
	for {
		select {
		case chunk, ok := <-outCh:
			if !ok {
				break drain
			}
			gotThinking.WriteString(chunk.Thinking)
			gotContent.WriteString(chunk.Content)
		case <-timeout:
			t.Fatal("timed out draining outCh")
		}
	}

	if gotThinking.String() != "let me think... 2+2=4." {
		t.Errorf("live SSE thinking = %q, want the streamed thinking to reach the client", gotThinking.String())
	}
	if gotContent.String() != "4" {
		t.Errorf("live SSE content = %q, want %q", gotContent.String(), "4")
	}

	// callLLMStream's loop calls finishStream synchronously before sending
	// the terminal chunk and returning (which is what closes outCh above),
	// so the persisted message is already there — no polling needed.
	msgs := sm.GetActiveMessagesForSession(sessionID)
	if len(msgs) == 0 {
		t.Fatal("no message persisted to the session")
	}
	last := msgs[len(msgs)-1]
	if last.Thinking != "let me think... 2+2=4." {
		t.Errorf("persisted message Thinking = %q, want the accumulated thinking text", last.Thinking)
	}
	if last.Content != "4" {
		t.Errorf("persisted message Content = %q, want %q", last.Content, "4")
	}
}

// TestDrainAgentStream_EmptyChannelSendsTerminalChunk is the regression test
// for BUG_REPORT.md's SF-5: callAgentStream's tail (now extracted as
// drainAgentStream) used to reach `if fullReply.Len() > 0 {...} else {
// recordStreamError(...) }` when streamCh closed without ever sending a
// Done chunk and with no content received — and that else branch only
// persisted the error to session history, never to outCh. A client waiting
// on the stream saw it just close with nothing, the same stuck-UI symptom
// as the ctx-cancellation chunk-race bug this file already fixed once
// (BUG-H1/H2) — except with no explanation at all, not even a late one.
func TestDrainAgentStream_EmptyChannelSendsTerminalChunk(t *testing.T) {
	a := &App{}
	streamCh := make(chan provider.StreamChunk)
	close(streamCh) // closes immediately with nothing sent — the exact shape this bug needed

	outCh := make(chan api.StreamChunk, 4)
	a.drainAgentStream(context.Background(), streamCh, outCh, time.Now(), "hi", "", &usageMeta{}, nil)
	close(outCh)

	var chunks []api.StreamChunk
	for c := range outCh {
		chunks = append(chunks, c)
	}
	if len(chunks) != 1 {
		t.Fatalf("expected exactly one terminal chunk, got %d: %+v", len(chunks), chunks)
	}
	if !chunks[0].Done {
		t.Errorf("expected the terminal chunk to have Done=true, got %+v", chunks[0])
	}
	if chunks[0].Error == "" {
		t.Errorf("expected the terminal chunk to carry an error explaining the empty response, got %+v", chunks[0])
	}
}

// TestDrainAgentStream_CtxDone_KeepsPartialReply is the Faz G regression test:
// when the user stops a turn mid-generation, whatever the agent already
// streamed must survive in session history (with a trailing stop marker)
// instead of being discarded and replaced by the bare "stopped" notice, which
// is what every ctxDone branch did before.
func TestDrainAgentStream_CtxDone_KeepsPartialReply(t *testing.T) {
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager: %v", err)
	}
	chatID := sm.NewChat()

	a := &App{
		cfg:      &config.AppConfig{Memory: config.MemoryConfig{MemoryEnabled: false}},
		identity: identity.New("Test", "Memo", "casual", "", false),
		sessions: sm,
		events:   &eventRing{},
	}

	streamCh := make(chan provider.StreamChunk, 1)
	streamCh <- provider.StreamChunk{Content: "kismen yazilmis cevap"}

	ctx, cancel := context.WithCancel(context.Background())
	// Cancel once the partial chunk has been consumed and drainAgentStream is
	// blocked waiting for the next one — exercises the real ctxDone branch.
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	outCh := make(chan api.StreamChunk, 8)
	a.drainAgentStream(ctx, streamCh, outCh, time.Now(), "soru", chatID, &usageMeta{}, &agentEventLog{})
	close(outCh)

	var terminal api.StreamChunk
	sawContent := false
	for c := range outCh {
		if c.Content != "" {
			sawContent = true
		}
		if c.Done {
			terminal = c
		}
	}
	if !sawContent {
		t.Error("expected the partial content chunk to be forwarded before the cancel")
	}
	if !terminal.Done || terminal.Error == "" {
		t.Fatalf("expected a Done terminal chunk with an Error set, got %+v", terminal)
	}

	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 1 || msgs[0].Role != "assistant" {
		t.Fatalf("expected exactly one persisted assistant message, got %+v", msgs)
	}
	if !strings.Contains(msgs[0].Content, "kismen yazilmis cevap") {
		t.Errorf("persisted turn dropped the partial reply: %q", msgs[0].Content)
	}
	if !strings.Contains(msgs[0].Content, "stopped") {
		t.Errorf("persisted turn missing the stop marker: %q", msgs[0].Content)
	}
}

// TestCallLLM_ExternalProvider_RecordsCategoryAndRealUsage is a regression
// test for callLLM's new recording behavior: before this, callLLM recorded
// no usage stats at all (only the streaming path did), so every background
// call — Dream, fact extraction, mood, title generation, ... — was
// completely invisible in the Stats tab. This checks two things at once:
// the caller-supplied category reaches the persisted event, and when the
// provider's response includes a real usage block, that's used instead of
// the len/word-count estimate.
func TestCallLLM_ExternalProvider_RecordsCategoryAndRealUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"a merged fact"}}],"usage":{"prompt_tokens":321,"completion_tokens":42}}`)
	}))
	defer srv.Close()

	router := provider.NewRouter([]provider.ProviderConfig{{
		Type:    provider.ProviderCustom,
		Name:    "test",
		BaseURL: srv.URL,
		Model:   "test-model",
		Enabled: true,
	}})

	store, err := stats.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("stats.NewStore() error = %v", err)
	}
	defer store.Close()

	a := &App{providerRouter: router, activeProviderName: "test", cfg: &config.AppConfig{}, statsStore: store}

	reply := a.callLLM(context.Background(), []api.Message{api.NewTextMessage("user", "merge these")}, categoryDream)
	if reply != "a merged fact" {
		t.Fatalf("reply = %q, want %q", reply, "a merged fact")
	}

	// recordCallLLMUsage fires the actual write in its own goroutine
	// (goRecover) — give it a moment to land before asserting.
	deadline := time.Now().Add(2 * time.Second)
	var sum stats.Summary
	for time.Now().Before(deadline) {
		sum, err = store.Summary(context.Background(), time.Time{})
		if err != nil {
			t.Fatalf("Summary() error = %v", err)
		}
		if sum.TotalRequests > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if sum.TotalRequests != 1 {
		t.Fatalf("TotalRequests = %d, want 1", sum.TotalRequests)
	}
	if len(sum.CategoryBreakdown) != 1 || sum.CategoryBreakdown[0].Category != categoryDream {
		t.Fatalf("CategoryBreakdown = %+v, want a single %q entry", sum.CategoryBreakdown, categoryDream)
	}
	if sum.TotalPromptTokens != 321 || sum.TotalCompletionTokens != 42 {
		t.Fatalf("prompt/completion tokens = %d/%d, want 321/42 (the response's real usage block, not an estimate)", sum.TotalPromptTokens, sum.TotalCompletionTokens)
	}
}

// TestCallLLM_Incognito_DoesNotRecordUsage covers the same privacy
// invariant finishStream already applies to the streaming path — token
// *counts* are still session content in aggregate, even with no message
// text attached, so an incognito call must not show up in the Stats tab
// at all.
func TestCallLLM_Incognito_DoesNotRecordUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"a reply"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer srv.Close()

	router := provider.NewRouter([]provider.ProviderConfig{{
		Type:    provider.ProviderCustom,
		Name:    "test",
		BaseURL: srv.URL,
		Model:   "test-model",
		Enabled: true,
	}})

	store, err := stats.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("stats.NewStore() error = %v", err)
	}
	defer store.Close()

	a := &App{providerRouter: router, activeProviderName: "test", cfg: &config.AppConfig{}, statsStore: store, isIncognito: true}

	reply := a.callLLM(a.withPrivacyDecided(context.Background()), []api.Message{api.NewTextMessage("user", "hi")}, categoryChat)
	if reply != "a reply" {
		t.Fatalf("reply = %q, want %q", reply, "a reply")
	}

	time.Sleep(100 * time.Millisecond) // let any (incorrectly fired) recordUsageEvent goroutine land
	sum, err := store.Summary(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Summary() error = %v", err)
	}
	if sum.TotalRequests != 0 {
		t.Fatalf("TotalRequests = %d, want 0 (incognito calls must not be recorded)", sum.TotalRequests)
	}
}

// TestResolveAgentProvider_LazyRouterStartsHealthCheck guards Y5: every
// other place that builds a.providerRouter (UpdateProvider, DeleteProvider,
// the config-reload path in providers.go) starts a HealthCheck goroutine
// alongside it, but resolveAgentProvider's own lazy nil->router branch
// (taken the first time Agent mode is used after startup, before any
// Settings edit has gone through UpdateProvider) did not. Router.recordFailure
// permanently disables a provider entry after 3 consecutive failures; with
// no health check ever probing a disabled entry back, a transient blip
// (rate limit, brief network outage) disabled the provider for the rest of
// the process's life. healthCheckCancel being set after the call is the
// observable proxy for "a HealthCheck goroutine is now running against a
// cancellable context", the same thing the other three call sites arrange.
func TestResolveAgentProvider_LazyRouterStartsHealthCheck(t *testing.T) {
	cfgMgr := provider.NewConfigManager(t.TempDir()+"/providers.json", nil)
	cfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderCustom, Name: "test", BaseURL: "http://127.0.0.1:1",
		Model: "test-model", Enabled: true,
	})

	a := &App{
		cfg:                &config.AppConfig{},
		providerCfgMgr:     cfgMgr,
		activeProviderName: "test",
	}
	a.lifecycleCtx, a.lifecycleCancel = context.WithCancel(context.Background())
	t.Cleanup(a.lifecycleCancel)

	if a.healthCheckCancel != nil {
		t.Fatal("test setup invariant broken: healthCheckCancel should start nil")
	}

	router, _, _, err := a.resolveAgentProvider()
	if err != nil {
		t.Fatalf("resolveAgentProvider() error = %v", err)
	}
	if router == nil {
		t.Fatal("expected a non-nil router")
	}
	if a.healthCheckCancel == nil {
		t.Fatal("resolveAgentProvider's lazy router-creation branch did not start a HealthCheck goroutine (healthCheckCancel still nil) — Y5")
	}
	a.healthCheckCancel()
}

// TestSendMessage_PlainChatSelfHealsNilProviderRouter is the regression
// test for the P2 finding that callLLMStream's plain-chat (non-agent)
// path read a.providerRouter directly instead of self-healing it the way
// resolveAgentProvider already did for agent mode (now both share
// ensureProviderRouter). A partial restore or manual providers.json edit
// that left activeProviderName set but providerRouter nil made plain chat
// silently fall through to the local-model branch — a confusing "local
// model not loaded" error telling the user to do something they'd already
// done — instead of rebuilding the router from providerCfgMgr the way
// agent mode already recovered.
func TestSendMessage_PlainChatSelfHealsNilProviderRouter(t *testing.T) {
	reqs := &capturedRequests{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reqs.add(string(body))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"healed reply\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	cfgMgr := provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), make([]byte, 32))
	cfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderCustom, Name: "test", BaseURL: srv.URL, Model: "test-model", Enabled: true,
	})

	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager: %v", err)
	}

	a := &App{
		cfg:                &config.AppConfig{Memory: config.MemoryConfig{MemoryEnabled: false}},
		identity:           identity.New("Test", "Memo", "casual", "", false),
		sessions:           sm,
		providerRouter:     nil, // deliberately nil, e.g. after a partial restore
		providerCfgMgr:     cfgMgr,
		activeProviderName: "test",
		events:             &eventRing{},
	}
	a.lifecycleCtx, a.lifecycleCancel = context.WithCancel(context.Background())
	t.Cleanup(a.lifecycleCancel)
	drainBackground(t, a)

	reply := a.SendMessage("naber")
	if reply != "healed reply" {
		t.Fatalf("SendMessage() = %q, want %q — plain chat should have self-healed the nil providerRouter and used the external provider, not fallen through to local model", reply, "healed reply")
	}
	if a.providerRouter == nil {
		t.Error("a.providerRouter is still nil after SendMessage — self-heal did not persist the rebuilt router")
	}
	if !reqs.containsAny("naber") {
		t.Errorf("outbound request never reached the fake provider server: requests=%s", reqs)
	}
}

// TestCallLLMStream_OrchestraPlainChatError_PersistsErrorNotEmptyReply guards
// O1: the plain-chat (non-agent) Orchestra branch of callLLMStream used to
// call finishStream with fullBuf's content (often empty — the chief can fail
// before any content streams) and finishReason "error" on a RunWithProgress
// failure, instead of recordStreamError like every sibling error branch in
// this file. The live SSE chunk shows the real error to whoever is watching
// at that moment, but the session history ends up with an empty assistant
// turn — reloading the chat or scrolling back shows a blank bubble with zero
// indication anything went wrong. The chief here is wired to a
// ProviderFactory that can never succeed (and an empty provider-config list,
// so it fails during provider lookup, before ever touching the network),
// forcing RunWithProgress to fail deterministically and fast.
func TestCallLLMStream_OrchestraPlainChatError_PersistsErrorNotEmptyReply(t *testing.T) {
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager() error = %v", err)
	}
	chatID := sm.NewChat()

	conductor := orchestra.NewConductor(
		orchestra.OrchestraConfig{Enabled: true, ChiefType: "custom", ChiefModel: "m"},
		func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return nil, fmt.Errorf("boom: no real provider in this test")
		},
		func() []provider.ProviderConfig { return nil },
	)

	a := &App{
		cfg:                &config.AppConfig{},
		sessions:           sm,
		orchestraConductor: conductor,
	}

	msgs := []api.Message{api.NewTextMessage("user", "hello")}
	ch := a.callLLMStream(context.Background(), msgs, "hello", "", "", chatID)
	var gotError bool
	for c := range ch {
		if c.Error != "" {
			gotError = true
		}
	}
	if !gotError {
		t.Fatal("expected an error chunk on the live stream")
	}

	saved := sm.GetActiveMessagesForSession(chatID)
	if len(saved) == 0 {
		t.Fatal("expected an assistant message to be persisted after the orchestra error")
	}
	last := saved[len(saved)-1]
	if last.Role != "assistant" {
		t.Fatalf("last message role = %q, want assistant", last.Role)
	}
	if strings.TrimSpace(last.Content) == "" {
		t.Fatal("O1: persisted assistant reply is empty — the error was shown live but never saved, so reloading/scrolling back shows a blank bubble")
	}
	if !strings.Contains(last.Content, "⚠️") {
		t.Errorf("persisted reply = %q, want it to contain the error text", last.Content)
	}
}

func TestDrainAgentStreamPersistsAndForwardsThinking(t *testing.T) {
	for _, explicitDone := range []bool{true, false} {
		t.Run(fmt.Sprint(explicitDone), func(t *testing.T) {
			sm, err := sessions.NewManager(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			id := sm.NewChat()
			a := &App{cfg: &config.AppConfig{}, sessions: sm, identity: identity.New("Test", "Memo", "casual", "", true)}
			ch := make(chan provider.StreamChunk, 4)
			ch <- provider.StreamChunk{Thinking: "first "}
			ch <- provider.StreamChunk{Thinking: "second"}
			ch <- provider.StreamChunk{Content: "answer"}
			if explicitDone {
				ch <- provider.StreamChunk{Done: true, FinishReason: "stop"}
			}
			close(ch)
			out := make(chan api.StreamChunk, 8)
			_, chainable, _ := a.drainAgentStream(context.Background(), ch, out, time.Now(), "question", id, &usageMeta{}, nil)
			close(out)
			var thinking, reply string
			for c := range out {
				thinking += c.Thinking
				reply += c.Content
			}
			if !chainable || thinking != "first second" || reply != "answer" {
				t.Fatalf("thinking=%q reply=%q", thinking, reply)
			}
			msgs := sm.GetActiveMessagesForSession(id)
			if len(msgs) != 1 || msgs[0].Thinking != thinking || msgs[0].Content != reply {
				t.Fatalf("persistence mismatch: %+v", msgs)
			}
		})
	}
}

// TestDrainAgentStream_CtxDone_KeepsWhatWasOnScreen guards the stop button on
// an agent turn. The model wrote some text next to a tool call and was still
// mid-step when the user stopped; none of it was reply text yet, so the saved
// message used to be the bare stop marker — narration, tool badges and
// reasoning all vanished the moment the turn ended.
func TestDrainAgentStream_CtxDone_KeepsWhatWasOnScreen(t *testing.T) {
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager: %v", err)
	}
	chatID := sm.NewChat()
	a := &App{
		cfg:      &config.AppConfig{},
		identity: identity.New("Test", "Memo", "casual", "", false),
		sessions: sm,
		events:   &eventRing{},
	}

	log := &agentEventLog{}
	log.add(agent.AgentEvent{Type: agent.EventNarration, Content: "Önce config'e bakıyorum."})
	log.add(agent.AgentEvent{Type: agent.EventToolResult, ToolName: "read_file", Result: "ok"})
	log.noteDelta("Şimdi testleri ")
	log.noteDelta("çalıştırıyorum")

	streamCh := make(chan provider.StreamChunk, 1)
	streamCh <- provider.StreamChunk{Thinking: "önce düşünüyorum"}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	outCh := make(chan api.StreamChunk, 8)
	a.drainAgentStream(ctx, streamCh, outCh, time.Now(), "soru", chatID, &usageMeta{}, log)
	close(outCh)

	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 1 || msgs[0].Role != "assistant" {
		t.Fatalf("expected exactly one persisted assistant message, got %+v", msgs)
	}
	m := msgs[0]
	if !strings.Contains(m.Content, "Şimdi testleri çalıştırıyorum") {
		t.Errorf("the step that was being written is gone: %q", m.Content)
	}
	if !strings.Contains(m.Content, "stopped") {
		t.Errorf("missing the stop marker: %q", m.Content)
	}
	if len(m.AgentEvents) != 2 {
		t.Errorf("tool/narration events were dropped: %d kept, want 2: %+v", len(m.AgentEvents), m.AgentEvents)
	}
	if m.Thinking != "önce düşünüyorum" {
		t.Errorf("reasoning was dropped: %q", m.Thinking)
	}
}

// With nothing but tool activity so far there is no text to keep: the saved
// message is the marker, but the tool calls that already ran stay on it.
func TestRecordStoppedTurn_KeepsToolEventsWithoutText(t *testing.T) {
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager: %v", err)
	}
	chatID := sm.NewChat()
	a := &App{cfg: &config.AppConfig{}, sessions: sm}

	a.recordStoppedTurn(context.Background(), "q", chatID, []interface{}{agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "bash"}})
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 1 || len(msgs[0].AgentEvents) != 1 || !strings.Contains(msgs[0].Content, "stopped") {
		t.Fatalf("stopped turn lost its tool events or marker: %+v", msgs)
	}

	// Nothing at all: exactly the old behaviour, the bare marker.
	other := sm.NewChat()
	a.recordStoppedTurn(context.Background(), "q", other, nil)
	got := sm.GetActiveMessagesForSession(other)
	if len(got) != 1 || len(got[0].AgentEvents) != 0 || !strings.Contains(got[0].Content, "stopped") {
		t.Fatalf("bare stop changed: %+v", got)
	}
}

func TestFinishStream_TokensPerSecondExcludesPromptEval(t *testing.T) {
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager: %v", err)
	}
	a := &App{
		cfg:      &config.AppConfig{},
		identity: identity.New("Test", "Memo", "casual", "", false),
		sessions: sm,
		events:   &eventRing{},
	}

	t.Run("uses evalStart when set and more than 1 token", func(t *testing.T) {
		chatID := sm.NewChat()
		start := time.Now().Add(-2 * time.Second)
		evalStart := time.Now().Add(-500 * time.Millisecond)
		ctx := withEvalStart(context.Background(), evalStart)
		st := a.finishStream(ctx, start, 11, "stop", "hello world", "hi", chatID, &usageMeta{})
		if st.TokensPerSecond < 15.0 || st.TokensPerSecond > 25.0 {
			t.Fatalf("TokensPerSecond = %.2f, want ~20.0 (excluding 1.5s prompt eval)", st.TokensPerSecond)
		}
		if st.TotalDuration < 1.9 {
			t.Fatalf("TotalDuration = %.2f, want >= 1.9", st.TotalDuration)
		}
	})

	t.Run("falls back to total duration without evalStart", func(t *testing.T) {
		chatID := sm.NewChat()
		start := time.Now().Add(-1 * time.Second)
		st := a.finishStream(context.Background(), start, 10, "stop", "hello world", "hi", chatID, &usageMeta{})
		if st.TokensPerSecond < 7.0 || st.TokensPerSecond > 13.0 {
			t.Fatalf("TokensPerSecond = %.2f, want ~10.0", st.TokensPerSecond)
		}
	})

	t.Run("single token falls back to total duration", func(t *testing.T) {
		chatID := sm.NewChat()
		start := time.Now().Add(-1 * time.Second)
		evalStart := time.Now().Add(-200 * time.Millisecond)
		ctx := withEvalStart(context.Background(), evalStart)
		st := a.finishStream(ctx, start, 1, "stop", "ok", "hi", chatID, &usageMeta{})
		if st.TokensPerSecond < 0.7 || st.TokensPerSecond > 1.5 {
			t.Fatalf("TokensPerSecond = %.2f, want ~1.0", st.TokensPerSecond)
		}
	})
}
