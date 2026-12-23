package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/agent"
	"memo/internal/api"
	"memo/internal/llama"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/taskloop"
)

func TestTaskRunConfigFromCtx_NilWhenAbsent(t *testing.T) {
	if got := taskRunConfigFromCtx(context.Background()); got != nil {
		t.Fatalf("taskRunConfigFromCtx on a bare context = %v, want nil", got)
	}
}

func TestTaskRunConfigCtx_RoundTrip(t *testing.T) {
	want := &taskRunConfig{providerName: "openai", model: "gpt-x", effortLevel: "high"}
	ctx := withTaskRunConfig(context.Background(), want)
	got := taskRunConfigFromCtx(ctx)
	if got != want {
		t.Fatalf("round-trip returned %v, want %v", got, want)
	}
	if got.model != "gpt-x" || got.providerName != "openai" {
		t.Fatalf("fields not preserved: %+v", got)
	}
}

func TestClearTaskRunConfig(t *testing.T) {
	a := &App{taskRunCfgs: map[string]*taskRunConfig{"L1": {model: "m"}}}
	a.clearTaskRunConfig("L1")
	a.taskRunMu.RLock()
	_, still := a.taskRunCfgs["L1"]
	a.taskRunMu.RUnlock()
	if still {
		t.Fatal("clearTaskRunConfig left the entry in place")
	}
}

// One question to a model in the middle of a turn, the summary of a long chat, goes
// where the turn goes when the list names its provider.
func TestCallLLMForReview_StaysWithTheNamedProvider(t *testing.T) {
	inUse, atHome := &capturedRequests{}, &capturedRequests{}
	a := newSendMessageTestApp(t, inUse)
	home := newSendMessageTestApp(t, atHome).providerRouter
	ask := func(ctx context.Context, text string) {
		a.callLLMForReview(ctx, []api.Message{api.NewTextMessage("user", text)}, categoryCompaction)
	}
	item := func(named bool) context.Context {
		return withTaskRunConfig(context.Background(), &taskRunConfig{named: named, exec: agent.NewTaskExecutor(a.agentExecutor, home)})
	}
	ask(item(true), "private item")
	ask(context.WithValue(context.Background(), subscriptionTextRouteKey{}, &subscriptionTextRoute{router: home, only: true}), "private message")
	if got := inUse.String(); got != "" {
		t.Errorf("went to the provider in use:\n%s", got)
	}
	if !atHome.containsAny("private item") || !atHome.containsAny("private message") {
		t.Errorf("the named provider was asked:\n%s", atHome)
	}
	ask(item(false), "nobody is named")
	if !inUse.containsAny("nobody is named") {
		t.Error("a list that names nobody does not use the provider in use any more")
	}
}

// The provider is looked up again for every item: one that was switched off in the
// meantime ends the list, one that is back works again.
func TestTaskRunConfigFor_LooksANamedProviderUpAgain(t *testing.T) {
	a, sm := taskProvidersApp(t)
	a.taskRunCfgs = map[string]*taskRunConfig{}
	tl, _ := listFromTaskMd(t, a, sm, "# mod: worker\n# sağlayıcı: home\n\n- [ ] a\n")
	if got := a.taskModelLabel(tl.ID); got != "home/qwen/qwen3" && got != "qwen/qwen3" {
		t.Errorf("label = %q", got)
	}
	home, _ := a.providerConfigByName("home")
	for _, enabled := range []bool{true, false, true} {
		home.Enabled = enabled
		if err := a.providerCfgMgr.Set(home); err != nil {
			t.Fatal(err)
		}
		trc := taskRunConfigFromCtx(a.taskRunConfigFor(context.Background(), tl.ID))
		if trc == nil || !trc.named || (trc.err == nil) != enabled || trc.exec.ActiveRouter().HasActiveProvider() != enabled {
			t.Fatalf("switched on = %v: %+v", enabled, trc)
		}
		if !enabled {
			if _, err := a.buildTaskLoopRunWorker()(withTaskRunConfig(context.Background(), trc), tl.ChatID, "private"); err != trc.err {
				t.Errorf("the item runs anyway: %v", err)
			}
			if got := a.taskModelLabel(tl.ID); got != "home" {
				t.Errorf("label = %q, want the one that is meant", got)
			}
		}
	}
	other, _ := listFromTaskMd(t, a, sm, "# mod: worker\n\n- [ ] a\n")
	first := taskRunConfigFromCtx(a.taskRunConfigFor(context.Background(), other.ID))
	if first == nil || first.named || first.providerName != "cloud" {
		t.Fatalf("a list that names nobody: %+v", first)
	}
	if again := taskRunConfigFromCtx(a.taskRunConfigFor(context.Background(), other.ID)); again != first {
		t.Error("its snapshot is not kept: what self-heal noted in it is lost")
	}
}

func TestWithListProvider(t *testing.T) {
	a, sm := taskProvidersApp(t)
	for header, want := range map[string]string{
		"": "", "# sağlayıcı: otomatik\n": "", "# sağlayıcı: home\n": "home", "# kodlayıcı: cloud/small\n": "cloud",
	} {
		tl, _ := listFromTaskMd(t, a, sm, "# mod: worker\n"+header+"\n- [ ] a\n")
		ctx, err := a.withListProvider(context.Background(), tl)
		if err != nil {
			t.Fatalf("%q: %v", header, err)
		}
		route := subscriptionTextRouteFromCtx(ctx)
		if want == "" {
			if route != nil || staysWithItsProvider(ctx) {
				t.Errorf("%q: route = %+v, want none", header, route)
			}
			continue
		}
		if route == nil || routeProvider(route) != want || !staysWithItsProvider(ctx) {
			t.Errorf("%q: route = %+v, want %s", header, route, want)
		}
	}
	for _, name := range []string{"old", "local"} {
		tl, _ := listFromTaskMd(t, a, sm, "# mod: worker\n# sağlayıcı: "+name+"\n\n- [ ] a\n")
		if _, err := a.withListProvider(context.Background(), tl); err == nil {
			t.Errorf("%s: a message goes to the provider in use", name)
		}
	}

	// "local" while the chats use the model on this computer too: the message goes
	// their way, but does not follow them when they change to a provider before the
	// model has started.
	a.llamaServer, a.activeProviderName = llama.NewServer(1, 2048), ""
	tl, _ := listFromTaskMd(t, a, sm, "# mod: worker\n# sağlayıcı: local\n\n- [ ] a\n")
	ctx, err := a.withListProvider(context.Background(), tl)
	if err != nil || !staysWithItsProvider(ctx) || subscriptionTextRouteFromCtx(ctx) != nil {
		t.Fatalf("local: err = %v, stays = %v", err, staysWithItsProvider(ctx))
	}
	a.activeProviderName = "cloud"
	if _, _, _, err := a.resolveAgentProviderForContext(ctx); err == nil || !strings.HasPrefix(err.Error(), "The local model is chosen here") {
		t.Errorf("the answer comes from the provider the chats use by now: %v", err)
	}
	if got := a.callLLMForReviewWith(ctx, []api.Message{api.NewTextMessage("user", "private")}, categoryCompaction, nil); !strings.HasPrefix(got, "⚠️ The local model is chosen here") {
		t.Errorf("the summary of its chat comes from there: %q", got)
	}
}

// What went wrong with a call for a list is told in the person's language and is
// about the provider that was asked, not the one the chats use. What was reported
// stays in the error: by it the loop tells a wrong key from an outage.
func TestTaskFailures_InThePersonsLanguage(t *testing.T) {
	type call func(a *App, ctx context.Context, listID string) error
	var review call = func(a *App, ctx context.Context, _ string) error {
		_, _, err := a.buildTaskLoopReviewChief()(ctx, "an item", "done")
		return err
	}
	var orchestraReview call = func(a *App, ctx context.Context, listID string) error {
		a.orchestraConductor = orchestra.NewConductor(orchestra.OrchestraConfig{Enabled: true, ChiefType: "home", ChiefModel: "qwen/qwen3"},
			a.orchestraProvider, a.enabledProviderConfigs)
		return review(a, context.Background(), listID)
	}
	var plan call = func(a *App, ctx context.Context, listID string) error {
		_, err := a.planTask(ctx, listID, "", t.TempDir(), "", []string{"an item"}, "")
		return err
	}
	var step call = func(a *App, ctx context.Context, listID string) error {
		_, err := a.runPlanStep(ctx, listID, taskloop.PlanStep{ID: "S1", Text: "write"}, "")
		return err
	}
	var subAgent call = func(a *App, ctx context.Context, _ string) error {
		_, err := (&appSubAgentRunner{a: a}).Run(ctx, taskloop.SubAgentSpec{Role: taskloop.SubRoleCoder, Model: "qwen/qwen3", Task: "write"}, true)
		return err
	}
	for _, tc := range []struct {
		name   string
		status int // how the provider refuses, 0: it gives the answer
		answer string
		call   call
		en, tr string
	}{
		{"review, refused", 401, "", review, "Settings › API Providers", "Ayarlar › API Sağlayıcıları"},
		{"review, no verdict", 0, "RAW_DETAIL looks fine", review, "gave no clear verdict. Try again", "anlaşılır bir karar vermedi. Yeniden dene"},
		{"Orchestra review, refused", 401, "", orchestraReview, "Settings › API Providers", "Ayarlar › API Sağlayıcıları"},
		{"Orchestra review, no verdict", 0, "RAW_DETAIL", orchestraReview, "gave no clear verdict. Try again", "anlaşılır bir karar vermedi. Yeniden dene"},
		{"plan, refused", 401, "", plan, "Settings › API Providers", "Ayarlar › API Sağlayıcıları"},
		{"plan, unreadable", 0, "RAW_DETAIL first", plan, "was no usable plan. Try again", "bir plan çıkmadı. Yeniden dene"},
		{"plan, for no item", 0, `{"steps":[{"id":"S1","item_id":"7","text":"RAW_DETAIL"}]}`, plan, "was no usable plan. Try again", "bir plan çıkmadı. Yeniden dene"},
		{"step, refused", 401, "", step, "Settings › API Providers", "Ayarlar › API Sağlayıcıları"},
		{"sub-agent, refused", 401, "", subAgent, "Settings › API Providers", "Ayarlar › API Sağlayıcıları"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqs := &capturedRequests{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				reqs.add(string(body))
				if tc.status != 0 {
					http.Error(w, "RAW_DETAIL", tc.status)
				} else if resp := respText("m", tc.answer, 1, 1); strings.Contains(string(body), `"stream":true`) {
					writeFakeSSE(w, resp)
				} else {
					json.NewEncoder(w).Encode(resp)
				}
			}))
			defer srv.Close()
			a, sm := taskProvidersApp(t)
			home, _ := a.providerConfigByName("home")
			home.BaseURL = srv.URL
			if err := a.providerCfgMgr.Set(home); err != nil {
				t.Fatal(err)
			}
			a.providerRouter = provider.NewRouter(a.providerCfgMgr.GetEnabled())
			a.taskRunCfgs = map[string]*taskRunConfig{}
			tl, _ := listFromTaskMd(t, a, sm, "# sağlayıcı: home\n\n- [ ] an item\n")
			ctx := a.taskRunConfigFor(context.Background(), tl.ID)
			a.activeProviderName = subsProviderName // the chats: its hint would be another one
			for lang, want := range map[string]string{"en": tc.en, "tr": tc.tr} {
				a.cfg.Identity.UILanguage = lang
				err := tc.call(a, ctx, tl.ID)
				if err == nil {
					t.Fatal("no error")
				}
				text := err.Error()
				var said *taskloop.ExplainedError
				if errors.As(err, &said) {
					text = said.Text
				}
				if !strings.Contains(text, want) || strings.Contains(text, "RAW_DETAIL") || strings.Contains(text, "⚠️") {
					t.Errorf("%s: %q, want %q", lang, text, want)
				}
				if tc.status != 0 && said != nil && !taskloop.IsAuthErr(err) {
					t.Errorf("the loop cannot tell a wrong key any more: %v", err)
				}
			}
			// What is missing in the work is the reason after the last round.
			if strings.Contains(tc.name, "review") && !(reqs.containsAny("İngilizce yaz") && reqs.containsAny("Türkçe yaz")) {
				t.Error("the reviewer is not told the person's language")
			}
		})
	}

	a, sm := taskProvidersApp(t)
	a.activeProviderName = ""
	var said *taskloop.ExplainedError
	if _, _, err := a.reviewChiefViaLocal(context.Background(), "an item", "done", nil); !errors.As(err, &said) || said.Text != "Local model not loaded. Start a model or select an API provider." {
		t.Errorf("no local model: %v", err)
	}
	silent := make(chan provider.StreamChunk)
	_, _, err := drainStreamIdleUsage(silent, func() { close(silent) }, time.Millisecond)
	if got := a.taskFailure("home", err).Text; !strings.Contains(got, "for 1 min") || !strings.Contains(got, "Try again") {
		t.Errorf("silence: %q", got)
	}
	if got := a.taskFailure(subsProviderName, errors.New("status 401")).Text; !strings.Contains(got, "Settings › Subscriptions") {
		t.Errorf("a list on the subscriptions: %q", got)
	}

	nobody := withTaskRunConfig(context.Background(), &taskRunConfig{exec: agent.NewTaskExecutor(a.agentExecutor, provider.NewRouter(nil))})
	for chunk := range a.callAgentStream(nobody, nil, "x", "") {
		if !strings.Contains(chunk.Error, "Settings › API Providers") {
			t.Errorf("no provider: %q", chunk.Error)
		}
	}

	// The chat of the list gives the same advice.
	a.activeProviderName = subsProviderName
	chatID := sm.NewChat()
	ctx := withTaskRunConfig(context.Background(), &taskRunConfig{providerName: "home"})
	a.recordStreamError(ctx, "x", "⚠️ status 401", chatID)
	a.recordFailedTurn(ctx, "x", "half an answer", "⚠️ status 401", chatID)
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 {
		t.Fatalf("messages = %v", msgs)
	}
	for _, m := range msgs {
		if !strings.Contains(m.Content, "Settings › API Providers") {
			t.Errorf("chat: %q", m.Content)
		}
	}
}
