package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"memo/internal/agent"
	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/identity"
	"memo/internal/provider"
	"memo/internal/sessions"
	"memo/internal/truncate"
)

func TestIsCompactWindow(t *testing.T) {
	for _, c := range []struct {
		window int
		want   bool
	}{
		{0, false}, {-1, false}, {2048, true}, {4096, true}, {8192, true},
		{9999, true}, {10000, false}, {32768, false}, {1 << 20, false},
	} {
		if got := isCompactWindow(c.window); got != c.want {
			t.Errorf("isCompactWindow(%d) = %v, want %v", c.window, got, c.want)
		}
	}
}

// localRouteCtx is a turn the auto router sent to the local model with the
// given window. It reaches the same compact decision as a turn on a running
// local llama-server (which a unit test cannot start: IsRunning checks a real
// OS process), without needing one.
func localRouteCtx(window int) context.Context {
	return context.WithValue(context.Background(), subscriptionTextRouteKey{},
		&subscriptionTextRoute{provider: "local", window: window, auto: true})
}

func newCompactTestApp(t *testing.T) (*App, *sessions.Manager, string) {
	t.Helper()
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	a := &App{
		cfg: &config.AppConfig{
			Memory: config.MemoryConfig{MemoryEnabled: false},
			Llama:  config.LlamaConfig{CtxSize: 4096},
		},
		identity: identity.New("Buğra", "Memo", "casual", "", false),
		sessions: sm,
	}
	return a, sm, sm.GetActiveID()
}

func systemOf(t *testing.T, msgs []api.Message) string {
	t.Helper()
	for _, m := range msgs {
		if m.Role == "system" {
			s, _ := m.Content.(string)
			return s
		}
	}
	t.Fatal("no system message")
	return ""
}

func TestBuildMessagesForSession_CompactWindowGetsCompactPrompt(t *testing.T) {
	a, _, chatID := newCompactTestApp(t)

	sys := systemOf(t, a.buildMessagesForSession(localRouteCtx(4096), chatID, "merhaba naber", nil, nil))

	if want := a.identity.BuildCompactSystemPrompt(false); sys != want {
		t.Fatalf("system prompt on a 4k window =\n%q\nwant the compact prompt\n%q", sys, want)
	}
	if strings.Contains(sys, "Buğra") {
		t.Error("compact prompt carries the user's name; nothing personal may go in")
	}
	if n := truncate.EstimateTokens(sys); n > 150 {
		t.Errorf("compact prompt is ~%d tokens, want <= 150", n)
	}
}

func TestBuildMessagesForSession_LargeWindowKeepsFullPrompt(t *testing.T) {
	a, _, chatID := newCompactTestApp(t)

	sys := systemOf(t, a.buildMessagesForSession(localRouteCtx(32768), chatID, "merhaba naber", nil, nil))

	want := a.identity.BuildSystemPrompt(nil, true, false, false, false, false)
	if sys != want {
		t.Fatalf("a 32k window must keep today's full system prompt;\ngot  %q\nwant %q", truncate.Text(sys, 120), truncate.Text(want, 120))
	}
}

func TestBuildMessagesForSession_CompactWindowLeavesRoomForTheReply(t *testing.T) {
	a, sm, chatID := newCompactTestApp(t)
	long := strings.Repeat("Bu uzun bir geçmiş mesajıdır, pencereyi doldurmak için yazıldı. ", 8)
	for i := 0; i < 60; i++ {
		sm.AddMessageToSession(chatID, "user", long, "", "")
		sm.AddMessageToSession(chatID, "assistant", long, "", "")
	}

	for _, window := range []int{4096, 8192} {
		msgs := a.buildMessagesForSession(localRouteCtx(window), chatID, "son durum ne?", nil, nil)
		total := 0
		for _, m := range msgs {
			total += truncate.EstimateTokens(m.GetTextContent())
		}
		if limit := window - compactReplyReserve(window); total > limit {
			t.Errorf("window %d: prompt is ~%d tokens, want <= %d so the reply keeps its share", window, total, limit)
		}
		if last := msgs[len(msgs)-1].GetTextContent(); !strings.HasPrefix(last, "son durum ne?") {
			t.Errorf("window %d: the current message must be last, got %q", window, truncate.Text(last, 40))
		}
	}
}

func TestBuildMessagesForSession_CompactPromptIsByteStableAcrossTurns(t *testing.T) {
	a, sm, chatID := newCompactTestApp(t)

	first := systemOf(t, a.buildMessagesForSession(localRouteCtx(4096), chatID, "selam", nil, nil))
	sm.AddMessageToSession(chatID, "user", "selam", "", "")
	sm.AddMessageToSession(chatID, "assistant", "Selam! Nasıl yardımcı olabilirim?", "", "")
	second := systemOf(t, a.buildMessagesForSession(localRouteCtx(4096), chatID, "yarın hava nasıl olacak?", nil, nil))

	if first != second {
		t.Fatalf("compact system prompt changed between turns (breaks the KV cache):\n%q\n%q", first, second)
	}
}

func TestBuildCompactSystemPrompt_AgentRuleOnlyWithAgent(t *testing.T) {
	id := identity.New("Buğra", "Memo", "casual", "", false)
	if strings.Contains(id.BuildCompactSystemPrompt(false), identity.CompactAgentRule) {
		t.Error("agent rule present with agent mode off")
	}
	if !strings.Contains(id.BuildCompactSystemPrompt(true), identity.CompactAgentRule) {
		t.Error("agent rule missing with agent mode on")
	}
}

func TestBuildMessagesForSession_CompactAgentTurnBudgetsLoadToolsNotTheFullSchema(t *testing.T) {
	a, _, chatID := newCompactTestApp(t)
	a.agentEnabled = true
	a.agentExecutor = agent.NewExecutor(t.TempDir(), nil, nil, nil)
	full := a.agentToolTokens(chatID)

	msgs := a.buildMessagesForSession(localRouteCtx(4096), chatID, "dosyaları listele", nil, nil)

	a.ctxState.mu.Lock()
	snap := a.ctxState.snaps[chatID]
	a.ctxState.mu.Unlock()
	if !snap.compact {
		t.Error("the gauge snapshot does not say the turn was compact")
	}
	if snap.tools <= 0 || snap.tools > compactToolShare(4096) {
		t.Errorf("compact turn counted ~%d tool tokens; want load_tools only, within %d (full schema is ~%d)", snap.tools, compactToolShare(4096), full)
	}
	total := snap.tools
	for _, m := range msgs {
		total += truncate.EstimateTokens(m.GetTextContent())
	}
	if limit := 4096 - compactReplyReserve(4096); total > limit {
		t.Errorf("prompt + tools is ~%d tokens on a 4k window, want <= %d", total, limit)
	}
	if !strings.Contains(systemOf(t, msgs), identity.CompactAgentRule) {
		t.Error("agent turn on a compact window is missing the tool rule")
	}
}

func TestBuildMessagesForSession_LargeWindowAgentTurnUsesOnDemandWhenEnabledAndFullWhenOff(t *testing.T) {
	a, _, chatID := newCompactTestApp(t)
	a.cfg.AgentMode.OnDemandTools = true
	a.agentEnabled = true
	a.agentExecutor = agent.NewExecutor(t.TempDir(), nil, nil, nil)

	// Default (OnDemandTools = true): 32k keeps compact=false (full prompt,
	// full memory, no compact reply cap), yet sends only load_tools (~350 tok)
	// instead of the full multi-thousand-token registry.
	a.buildMessagesForSession(localRouteCtx(32768), chatID, "dosyaları listele", nil, nil)
	a.ctxState.mu.Lock()
	onDemandSnap := a.ctxState.snaps[chatID]
	a.ctxState.mu.Unlock()
	full := a.agentToolTokens(chatID)
	if onDemandSnap.compact {
		t.Errorf("32k window with OnDemandTools=true set compact=true, want false")
	}
	if onDemandSnap.tools <= 0 || onDemandSnap.tools >= full {
		t.Errorf("32k on-demand tools=%d, want >0 and strictly less than full %d", onDemandSnap.tools, full)
	}
	t.Logf("32k agent tool tokens: full_filtered=%d, on_demand=%d", full, onDemandSnap.tools)

	// When OnDemandTools is turned off, 32k sends the full filtered schema.
	a.cfg.AgentMode.OnDemandTools = false
	a.buildMessagesForSession(localRouteCtx(32768), chatID, "dosyaları listele", nil, nil)
	a.ctxState.mu.Lock()
	fullSnap := a.ctxState.snaps[chatID]
	a.ctxState.mu.Unlock()
	if fullSnap.compact || fullSnap.tools != full {
		t.Errorf("32k window with OnDemandTools=false: compact=%v tools=%d, want false and %d", fullSnap.compact, fullSnap.tools, full)
	}
}

// The assistant of the system has the tools for the computer at hand; a small window
// has no room for all of them and still loads them.
func TestCompactToolsFor_ToolsForTheComputerAreThereAtOnce(t *testing.T) {
	t.Setenv("KORTEKS_OS_MODE", "1")
	a, _, chatID := newCompactTestApp(t)
	a.cfg.AgentMode.OnDemandTools = true
	a.agentEnabled = true
	a.agentExecutor = agent.NewExecutor(t.TempDir(), nil, nil, nil)
	offered := func(window int) (names []string, load string) {
		ctx := localRouteCtx(window)
		defs := a.compactToolsFor(ctx, chatID).Filter(a.agentToolDefs(ctx, chatID), nil)
		for _, d := range defs {
			names = append(names, d.Function.Name)
		}
		t.Logf("window %d: %d tools, ~%d tokens", window, len(defs), agent.DefinitionTokens(defs))
		return names, defs[0].Function.Description
	}
	large, loadLarge := offered(32768)
	small, loadSmall := offered(8192)
	for _, tool := range agent.OSToolNames {
		if !slices.Contains(large, tool) {
			t.Errorf("%s has to be loaded first", tool)
		}
		if slices.Contains(small, tool) {
			t.Errorf("%s takes the room of a small window", tool)
		}
	}
	if strings.Contains(loadLarge, "os_apps") || !strings.Contains(loadSmall, "os_apps") {
		t.Errorf("load_tools says:\n%s\n%s", loadLarge, loadSmall)
	}
}

func TestExcludedAgentTools_HidesDisconnectedIntegrations(t *testing.T) {
	a, _, chatID := newCompactTestApp(t)
	a.agentEnabled = true
	a.agentExecutor = agent.NewExecutor(t.TempDir(), nil, nil, nil)

	defs := a.agentToolDefs(context.Background(), chatID)
	names := make(map[string]bool, len(defs))
	for _, d := range defs {
		names[d.Function.Name] = true
	}
	for _, disconnected := range []string{"mail_send", "mail_accounts", "whatsapp_send", "telegram_send", "twin_contacts"} {
		if names[disconnected] {
			t.Errorf("fresh app without connected services should exclude %q", disconnected)
		}
	}
	if !names["read_file"] {
		t.Errorf("core tool read_file should remain present in agentToolDefs")
	}
}

func TestBuildMessagesForSession_CustomProvider8kGetsCompactProfile(t *testing.T) {
	provider.ResetContextWindowCache()
	t.Cleanup(provider.ResetContextWindowCache)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Write([]byte(`{"data":[{"id":"qwen3.6-35b"}]}`))
		case "/props":
			w.Write([]byte(`{"default_generation_settings":{"n_ctx":8192}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pcm := provider.NewConfigManager(t.TempDir()+"/providers.json", nil)
	cfg := provider.ProviderConfig{
		Name:    "Özel (OpenAI uyumlu)",
		Type:    provider.ProviderCustom,
		BaseURL: srv.URL + "/v1",
		APIKey:  "k",
		Model:   "qwen3.6-35b",
		Enabled: true,
	}
	if err := pcm.Set(cfg); err != nil {
		t.Fatalf("pcm.Set: %v", err)
	}
	if n, src := provider.WarmContextWindow(context.Background(), cfg, cfg.Model); n != 8192 || src != "api" {
		t.Fatalf("WarmContextWindow = (%d, %q), want (8192, \"api\")", n, src)
	}

	a, _, chatID := newCompactTestApp(t)
	a.activeProviderName = cfg.Name
	a.providerCfgMgr = pcm
	a.agentEnabled = true
	a.agentExecutor = agent.NewExecutor(t.TempDir(), nil, nil, nil)

	if !a.localCompactActive() {
		t.Fatal("localCompactActive() = false, want true for 8k custom llama-server")
	}
	if got := a.compactTurnWindow(context.Background()); got != 8192 {
		t.Fatalf("compactTurnWindow = %d, want 8192", got)
	}

	msgs := a.buildMessagesForSession(context.Background(), chatID, "selam naber", nil, nil)
	sys := systemOf(t, msgs)
	if want := a.identity.BuildCompactSystemPrompt(true); sys != want {
		t.Fatalf("8k custom provider must get compact prompt;\ngot  %q\nwant %q", sys, want)
	}

	a.ctxState.mu.Lock()
	snap := a.ctxState.snaps[chatID]
	a.ctxState.mu.Unlock()
	if !snap.compact || snap.window != 8192 {
		t.Errorf("snap: compact=%v window=%d, want (true, 8192)", snap.compact, snap.window)
	}
	if snap.tools <= 0 || snap.tools > compactToolShare(8192) {
		t.Errorf("snap.tools = %d, want in (0, %d]", snap.tools, compactToolShare(8192))
	}
}
