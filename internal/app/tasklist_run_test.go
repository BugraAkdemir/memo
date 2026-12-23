package app

import (
	"context"
	"testing"

	"memo/internal/agent"
	"memo/internal/api"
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
}
