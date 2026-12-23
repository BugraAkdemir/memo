package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/intent"
	"memo/internal/provider"
)

func TestDecisionModelUsesSelectedProviderAndFailsOpen(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		status         int
		enabled, want  bool
	}{
		{"no", "NO", 200, true, false}, {"yes", "YES", 200, true, true},
		{"ambiguous", "NO because I think so", 200, true, true}, {"empty", "", 200, true, true},
		{"provider error", "", 500, true, true}, {"disabled", "NO", 200, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var req struct {
					Model     string `json:"model"`
					Tools     []any  `json:"tools"`
					MaxTokens int    `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				if req.Model != "tiny-decision" || len(req.Tools) != 0 {
					t.Errorf("wrong request: %+v", req)
				}
				if tc.status != 200 {
					http.Error(w, "unavailable", tc.status)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": tc.response}, "finish_reason": "stop"}}})
			}))
			defer server.Close()
			manager := provider.NewConfigManager(t.TempDir()+"/providers.json", make([]byte, 32))
			manager.Set(provider.ProviderConfig{Name: "cheap", Type: provider.ProviderCustom, BaseURL: server.URL, Model: "tiny-decision", Enabled: true, Models: []provider.ConfiguredModel{{ID: "tiny-decision", Kind: "decision"}}})
			router := provider.NewRouter([]provider.ProviderConfig{{Name: "cheap", Type: provider.ProviderCustom, BaseURL: server.URL, Model: "default", Enabled: true}})
			router.SetActiveProvider("different-chat-provider")
			a := &App{cfg: &config.AppConfig{Learning: config.LearningConfig{DecisionEnabled: tc.enabled, DecisionProvider: "cheap", DecisionModel: "tiny-decision"}}, providerRouter: router, providerCfgMgr: manager}
			if got := a.decisionAllows(context.Background(), agentDecisionPrompt, "Explain recursion"); got != tc.want {
				t.Fatalf("allows=%v want %v", got, tc.want)
			}
			if tc.enabled && calls != 1 {
				t.Errorf("calls=%d", calls)
			}
			if !tc.enabled && calls != 0 {
				t.Errorf("disabled called provider")
			}
		})
	}
}

func TestDecisionModelUnavailablePreservesBehavior(t *testing.T) {
	a := &App{cfg: &config.AppConfig{Learning: config.LearningConfig{DecisionEnabled: true, DecisionProvider: "missing", DecisionModel: "tiny"}}}
	if !a.decisionAllows(context.Background(), memoryDecisionPrompt, "My name is Ada") {
		t.Fatal("missing provider must preserve memory")
	}
}

func TestDecisionAgentRoutingPreservesExplicitAgentChats(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		agent, forced, tools bool
		decisions            int
	}{
		{"ordinary text skips optional tools", true, false, false, 1},
		{"disabled agent stays disabled", false, false, false, 0},
		{"explicit agent chat stays agent", false, true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqs := &capturedRequests{}
			a := newSendMessageTestApp(t, reqs)
			config.ResetForTests()
			t.Cleanup(config.ResetForTests)
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"NO"},"finish_reason":"stop"}]}`))
			}))
			t.Cleanup(srv.Close)
			a.providerCfgMgr.Set(provider.ProviderConfig{Name: "decision", Type: provider.ProviderCustom, BaseURL: srv.URL, Model: "tiny", Enabled: true, Models: []provider.ConfiguredModel{{ID: "tiny", Kind: "decision"}}})
			a.providerRouter = provider.NewRouter(a.providerCfgMgr.GetEnabled())
			a.providerRouter.SetActiveProvider("test")
			a.cfg.Learning = config.LearningConfig{DecisionEnabled: true, DecisionProvider: "decision", DecisionModel: "tiny"}
			a.agentEnabled = tc.agent
			if tc.forced {
				a.sessions.NewAgentChat(t.TempDir())
				drainBackground(t, a)
			}
			if got := a.SendMessage("Explain recursion"); got != "fake agent reply" {
				t.Fatalf("reply=%q", got)
			}
			a.waitBackground(time.Second)
			if got := reqs.containsAny(`"tools"`); got != tc.tools {
				t.Fatalf("tools=%v want=%v; requests=%s", got, tc.tools, reqs)
			}
			if calls != tc.decisions {
				t.Fatalf("decisions=%d want=%d", calls, tc.decisions)
			}
		})
	}
}

// jobTestApp has three providers: "test" is in use, "home" is asked at homeURL
// and "old" is switched off. Whatever the one in use gets lands in reqs.
func jobTestApp(t *testing.T, reqs *capturedRequests, homeURL string, chosen config.LearningConfig) *App {
	t.Helper()
	a := newSendMessageTestApp(t, reqs)
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	for _, p := range []provider.ProviderConfig{
		{Name: "home", BaseURL: homeURL, Model: "llama3", Enabled: true},
		{Name: "old", BaseURL: homeURL, Model: "old-model"},
	} {
		p.Type = provider.ProviderCustom
		if err := a.providerCfgMgr.Set(p); err != nil {
			t.Fatal(err)
		}
	}
	a.cfg.Learning = chosen
	a.cfg.Memory.AutoFactExtraction = true
	a.store = newExtractionTestStore(t)
	a.lifecycleCtx = context.Background()
	a.intentExtractor = intent.NewExtractor(a.buildLearningDecider())
	return a
}

// A friend's message went to the cloud provider in use whenever the model the
// person had chosen to read messages did not answer. The same holds for all that
// is given to a chosen model in the background.
func TestChosenModel_NothingElseReadsTheText(t *testing.T) {
	const said = "dinner with Ali tomorrow at 19:00"
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusInternalServerError)
	}))
	defer home.Close()

	type job struct {
		name string
		run  func(a *App)
	}
	plan := job{"a plan in a friend's message", func(a *App) {
		a.processIntent(intentMessage{Text: said, Source: intent.SourceWhatsApp, Contact: "Ali", At: time.Now()})
	}}
	suggestion := job{"a suggestion", func(a *App) {
		if reply, err := a.proactiveDecide(context.Background(), "decide", said); (err == nil) != (a.cfg.Learning == config.LearningConfig{}) {
			t.Errorf("proactiveDecide = %q, %v", reply, err)
		}
	}}
	facts := job{"facts about the person", func(a *App) {
		if !a.extractAndPinFacts(context.Background(), "", said, 1) {
			t.Error("the text would be read again, although no chat message got in the way")
		}
	}}
	for _, tc := range []struct {
		name   string
		chosen config.LearningConfig
		jobs   []job
		reads  bool // the provider in use gets the text
	}{
		{"the decision model does not answer",
			config.LearningConfig{DecisionEnabled: true, DecisionProvider: "home", DecisionModel: "llama3"}, []job{plan, suggestion, facts}, false},
		{"the provider of the decision model is switched off",
			config.LearningConfig{DecisionEnabled: true, DecisionProvider: "old", DecisionModel: "old-model"}, []job{plan, suggestion, facts}, false},
		{"the single model does not answer",
			config.LearningConfig{SingleModelEnabled: true, ModelID: "llama3"}, []job{plan, suggestion}, false},
		{"the provider of the single model is switched off",
			config.LearningConfig{SingleModelEnabled: true, ModelID: "old-model"}, []job{plan, suggestion}, false},
		{"nothing is chosen", config.LearningConfig{}, []job{plan, suggestion, facts}, true},
	} {
		for _, j := range tc.jobs {
			t.Run(tc.name+"/"+j.name, func(t *testing.T) {
				reqs := &capturedRequests{}
				j.run(jobTestApp(t, reqs, home.URL, tc.chosen))
				if got := reqs.containsAny(said); got != tc.reads {
					t.Errorf("the provider in use got the text = %v, want %v:\n%s", got, tc.reads, reqs)
				}
			})
		}
	}
}

// Nothing stands in for the chosen model, so a slow one gets the time it needs
// and a long mail is read from its beginning instead of not at all.
func TestAskDecisionModel_SlowModelAndLongText(t *testing.T) {
	limit := decisionCallTimeout
	decisionCallTimeout = 20 * time.Millisecond
	t.Cleanup(func() { decisionCallTimeout = limit })
	asked := &capturedRequests{}
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked.add(string(body))
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"User has a dog"},"finish_reason":"stop"}]}`))
	}))
	defer home.Close()
	reqs := &capturedRequests{}
	a := jobTestApp(t, reqs, home.URL, config.LearningConfig{DecisionEnabled: true, DecisionProvider: "home", DecisionModel: "llama3"})

	a.extractAndPinFacts(context.Background(), "", "I have a dog. "+strings.Repeat("ş", decisionInputMax)+" the end", 1)
	if facts := factTexts(t, a.store); len(facts) != 1 || !facts["User has a dog"] {
		t.Errorf("facts = %v, want the one of the chosen model", facts)
	}
	if !asked.containsAny("I have a dog. ş") || asked.containsAny("the end") {
		t.Errorf("the chosen model did not get the beginning of the text")
	}
	if reqs.containsAny("I have a dog") {
		t.Error("the provider in use got the text")
	}
}
