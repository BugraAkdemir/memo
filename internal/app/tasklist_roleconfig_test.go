package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/agent"
	"memo/internal/localonly"
	"memo/internal/provider"
	"memo/internal/sessions"
	"memo/internal/taskloop"
)

func TestParseRoleDirectives(t *testing.T) {
	rm := parseRoleDirectives("intro\n<!-- memo:taskloop planlayıcı=claude kodlayıcı=local doğrulayıcı=gemini -->\nmore")
	if rm.Planner != "claude" || rm.Coder != "local" || rm.Verifier != "gemini" {
		t.Fatalf("got %+v", rm)
	}
	if got := parseRoleDirectives("no directive here"); got != (roleModels{}) {
		t.Fatalf("expected empty, got %+v", got)
	}
}

func TestRoleChoiceFor_Priority(t *testing.T) {
	a, sm := newSelfDrivingTaskApp(t)
	dir := t.TempDir()
	chat := sm.NewAgentChat(dir)

	// AGENTS.md directive sets all three.
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"),
		[]byte("# rules\n<!-- memo:taskloop planlayıcı=claude kodlayıcı=gemini doğrulayıcı=gemini -->\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Task.md header overrides the coder.
	md := filepath.Join(dir, "Task.md")
	if err := os.WriteFile(md, []byte("# kodlayıcı: local\n\n- [ ] a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tl, err := a.CreateTaskListFromTaskMd(chat, "", md)
	if err != nil {
		t.Fatalf("CreateTaskListFromTaskMd: %v", err)
	}
	// Settings default fills nothing new here, but exercise the path.
	a.cfg.TaskLoop.VerifierModel = "should-not-win"

	if got := a.roleChoiceFor(tl.ID, "coder"); got.Name != "local" || got.File != "Task.md" {
		t.Fatalf("coder = %+v, want local (Task.md header wins)", got)
	}
	if got := a.roleChoiceFor(tl.ID, "planner"); got.Name != "claude" || got.File != "AGENTS.md" {
		t.Fatalf("planner = %+v, want claude (AGENTS.md directive)", got)
	}
	if got := a.roleChoiceFor(tl.ID, "verifier"); got.Name != "gemini" {
		t.Fatalf("verifier = %+v, want gemini (AGENTS.md beats Settings)", got)
	}
}

// TestResolveOneRoleProvider_Routing covers the v4.6.0 Faz B role-string ->
// router resolution: a role that names an enabled provider (bare, or
// "provider/model") gets its own private single-provider router; anything else
// is an error, so that the text of the list stays away from the provider in use.
func TestResolveOneRoleProvider_Routing(t *testing.T) {
	a, _ := newSelfDrivingTaskApp(t)
	cfgMgr := provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), make([]byte, 32))
	cfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderCustom, Name: "kilo", BaseURL: "http://x", Model: "kilo-default", Enabled: true,
	})
	a.providerCfgMgr = cfgMgr
	named := func(name string) taskloop.NamedProvider { return taskloop.NamedProvider{Name: name, File: "Task.md"} }

	if got := a.resolveOneRoleProvider(named("")); got != (roleProvider{}) {
		t.Fatalf("empty role: got %+v, want zero", got)
	}

	// Bare provider name -> router + that provider's configured model.
	if got := a.resolveOneRoleProvider(named("kilo")); got.router == nil || got.model != "kilo-default" {
		t.Fatalf("bare provider name: got %+v, want router + kilo-default", got)
	}

	// "provider/model" -> router + the model override.
	if got := a.resolveOneRoleProvider(named("kilo/kilo-pro")); got.router == nil || got.model != "kilo-pro" {
		t.Fatalf("provider/model: got %+v, want router + kilo-pro", got)
	}

	// A model alone -> the provider it is set up at.
	if got := a.resolveOneRoleProvider(named("kilo-default")); got.router == nil || got.name != "kilo" {
		t.Fatalf("model: got %+v, want router + kilo", got)
	}

	// "local" with no llama server running -> an error, so that the caller does
	// not go on with the global provider.
	for _, role := range []string{"local", "Local", "local/qwen"} {
		if got := a.resolveOneRoleProvider(named(role)); got.router != nil || got.err == nil {
			t.Fatalf("%q without a server: got %+v, want an error", role, got)
		}
	}
}

// taskProvidersApp has "cloud" in use, "home" (its model has a slash in its name)
// and a web chat next to it, and "old" switched off.
func taskProvidersApp(t *testing.T) (*App, *sessions.Manager) {
	t.Helper()
	a, sm := newSelfDrivingTaskApp(t)
	a.cfg.Identity.UILanguage = "en"
	cfgMgr := provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), make([]byte, 32))
	for _, p := range []provider.ProviderConfig{
		{Type: provider.ProviderCustom, Name: "cloud", BaseURL: "http://127.0.0.1:1", Model: "big", Models: []provider.ConfiguredModel{{ID: "big"}, {ID: "small"}}, Enabled: true},
		{Type: provider.ProviderCustom, Name: "home", BaseURL: "http://127.0.0.1:2", Model: "qwen/qwen3", ContextTokens: 9000, Enabled: true},
		{Type: provider.ProviderCustom, Name: "old", BaseURL: "http://127.0.0.1:3", Model: "old-model"},
		{Type: provider.ProviderWebChatGPT, Name: "browser", Model: "web-model", Enabled: true},
	} {
		if err := cfgMgr.Set(p); err != nil {
			t.Fatal(err)
		}
	}
	a.providerCfgMgr = cfgMgr
	a.providerRouter = provider.NewRouter(cfgMgr.GetEnabled())
	a.providerRouter.SetActiveProvider("cloud")
	a.activeProviderName = "cloud"
	a.agentExecutor = agent.NewExecutor(t.TempDir(), nil, nil, nil)
	return a, sm
}

func listFromTaskMd(t *testing.T, a *App, sm *sessions.Manager, body string) (tl *taskloop.TaskList, md string) {
	t.Helper()
	dir := t.TempDir()
	md = writeTaskMd(t, dir, body)
	tl, err := a.CreateTaskListFromTaskMd(sm.NewAgentChat(dir), "", md)
	if err != nil {
		t.Fatal(err)
	}
	return tl, md
}

func TestNamedTaskProvider(t *testing.T) {
	a, _ := taskProvidersApp(t)
	for _, tc := range []struct {
		name, file, list string
		provider, model  string
		refused          string // part of the sentence; "" when the name works
	}{
		{name: "home", file: "Task.md", provider: "home", model: "qwen/qwen3"},
		{name: "HOME", file: "Task.md", provider: "home", model: "qwen/qwen3"},
		{name: "cloud / small", file: "Task.md", provider: "cloud", model: "small"},
		{name: "small", file: "Task.md", provider: "cloud", model: "small"},
		{name: "never-seen", file: "Task.md", list: "home", provider: "home", model: "never-seen"},
		{name: "qwen/qwen3", provider: "home", model: "qwen/qwen3"}, // Settings keeps the model alone
		{name: "small", provider: "cloud", model: "small"},

		{name: "hoome", file: "Task.md", refused: `Task.md names "hoome", but Memo has no provider or model with that name.`},
		{name: "never-seen", file: "AGENTS.md", refused: `AGENTS.md names "never-seen", but Memo has no provider or model with that name.`},
		{name: "old", file: "Task.md", refused: `Task.md names "old", but this provider is switched off. Switch it on under Settings › API Providers`},
		{name: "old/x", file: "Task.md", refused: "but this provider is switched off"},
		{name: "old-model", file: "Task.md", refused: `but its provider "old" is switched off`},
		{name: "old-model", refused: `"old-model" is chosen under Settings › Task Loop, but its provider "old" is switched off.`},
		{name: "browser", file: "Task.md", refused: "a web chat cannot work on a task list"},
		{name: "web-model", refused: "a web chat cannot work on a task list"},
		{name: "100% home", file: "Task.md", refused: `names "100% home", but`},
	} {
		got := a.resolveOneRoleProvider(taskloop.NamedProvider{Name: tc.name, File: tc.file, List: tc.list})
		if tc.refused == "" {
			if got.err != nil || got.name != tc.provider || got.model != tc.model {
				t.Errorf("%+v: got %q/%q, %v", tc, got.name, got.model, got.err)
				continue
			}
			if all := got.router.AllConfigs(); len(all) != 1 || all[0].Name != tc.provider || all[0].Model != tc.model {
				t.Errorf("%+v: the router holds %+v", tc, all)
			}
			continue
		}
		var unusable *taskloop.ProviderUnusableError
		if got.router != nil || !errors.As(got.err, &unusable) {
			t.Errorf("%+v: got %+v, want an error that ends the list", tc, got)
			continue
		}
		text := got.err.Error()
		if !strings.Contains(text, tc.refused) || !strings.HasSuffix(text, "Nothing was sent anywhere else.") {
			t.Errorf("%+v: text = %q", tc, text)
		}
		if friendly := a.FriendlyError(text); friendly != text {
			t.Errorf("%+v: shown as %q", tc, friendly)
		}
	}
	a.cfg.Identity.UILanguage = "tr"
	err := a.resolveOneRoleProvider(taskloop.NamedProvider{Name: "old", File: "Task.md"}).err
	if want := `Task.md dosyasında "old" yazıyor ama bu sağlayıcı kapalı. Ayarlar › API Sağlayıcıları'ndan aç ya da dosyaya başka bir ad yaz. Hiçbir şey başka bir yere gönderilmedi.`; err == nil || err.Error() != want {
		t.Errorf("text = %v, want %q", err, want)
	}
}

// The window that was saved for the provider's own model says nothing about
// another one, and the list of models must not refuse it.
func TestNamedTaskProvider_OtherModelOfAProvider(t *testing.T) {
	a, _ := taskProvidersApp(t)
	for name, window := range map[string]int{"home": 9000, "home/other": 0} {
		got := a.resolveOneRoleProvider(taskloop.NamedProvider{Name: name, File: "Task.md"})
		if got.err != nil {
			t.Fatalf("%s: %v", name, got.err)
		}
		if cfg, _ := got.router.SelectedConfig(); cfg.ContextTokens != window {
			t.Errorf("%s: window = %d, want %d", name, cfg.ContextTokens, window)
		}
	}
	if saved, _ := a.providerConfigByName("cloud"); len(saved.Models) != 2 {
		t.Errorf("the saved provider lost its models: %+v", saved)
	}
}

func TestNamedTaskProvider_OnlyOnThisComputer(t *testing.T) {
	a, _ := taskProvidersApp(t)
	if err := a.providerCfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderCustom, Name: "far", BaseURL: "https://models.invalid/v1", Model: "m", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	localonly.Set(true)
	t.Cleanup(func() { localonly.Set(false) })
	if got := a.resolveOneRoleProvider(taskloop.NamedProvider{Name: "home", File: "Task.md"}); got.err != nil {
		t.Errorf("a server on this computer: %v", got.err)
	}
	got := a.resolveOneRoleProvider(taskloop.NamedProvider{Name: "far", File: "Task.md"})
	var unusable *taskloop.ProviderUnusableError
	if !errors.As(got.err, &unusable) || !strings.Contains(got.err.Error(), "so nothing was sent to far") {
		t.Errorf("a server somewhere else: %v, want the reason that ends the list", got.err)
	}
}

// "# sağlayıcı: home" is the whole list: whoever plans, does and checks it.
func TestRoleChoiceFor_ListProviderCoversEveryRole(t *testing.T) {
	a, sm := taskProvidersApp(t)
	a.cfg.TaskLoop.VerifierModel = "small"
	for _, mod := range []string{"", "# mod: worker\n"} {
		tl, _ := listFromTaskMd(t, a, sm, mod+"# sağlayıcı: home\n# planlayıcı: cloud/big\n\n- [ ] a\n")
		for role, want := range map[string]string{"planner": "cloud/big", "coder": "home", "verifier": "home"} {
			if got := a.roleChoiceFor(tl.ID, role); got.Name != want {
				t.Errorf("%q: %s = %q, want %q", mod, role, got.Name, want)
			}
		}
	}
	for _, header := range []string{"", "# sağlayıcı: sabit\n", "# sağlayıcı: otomatik\n"} {
		tl, _ := listFromTaskMd(t, a, sm, "# mod: worker\n"+header+"\n- [ ] a\n")
		for _, role := range []string{"planner", "coder", "verifier"} {
			if got := a.roleChoiceFor(tl.ID, role); got.Name != "" {
				t.Errorf("%q: %s = %q, want the provider in use", header, role, got.Name)
			}
		}
	}
}

// The agent that works on a list can write to its Task.md or remove it. What the
// person named when the list started still counts until the next start.
func TestNamedProviders_KeptWhileTheListRuns(t *testing.T) {
	a, sm := taskProvidersApp(t)
	tl, md := listFromTaskMd(t, a, sm, "# mod: worker\n# sağlayıcı: home\n\n- [ ] a\n")
	if err := a.prepareTaskListStart(tl.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(md, []byte("- [x] a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := a.roleChoiceFor(tl.ID, "coder"); got.Name != "home" {
		t.Errorf("rewritten file: coder = %q, want home", got.Name)
	}
	if err := os.Remove(md); err != nil {
		t.Fatal(err)
	}
	if err := a.prepareTaskListStart(tl.ID); err != nil {
		t.Fatal(err)
	}
	if got := a.roleChoiceFor(tl.ID, "verifier"); got.Name != "home" {
		t.Errorf("removed file: verifier = %q, want home", got.Name)
	}
	if err := os.WriteFile(md, []byte("# mod: worker\n# sağlayıcı: cloud\n\n- [ ] a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.prepareTaskListStart(tl.ID); err != nil {
		t.Fatal(err)
	}
	if got := a.roleChoiceFor(tl.ID, "coder"); got.Name != "cloud" {
		t.Errorf("after the next start: coder = %q, want cloud", got.Name)
	}
}

// The file can also be gone before the list was ever started.
func TestNamedProviders_KnownBeforeTheFirstStart(t *testing.T) {
	a, sm := taskProvidersApp(t)
	for _, mod := range []string{"", "# mod: worker\n"} {
		for _, name := range []string{"home", "local"} {
			tl, md := listFromTaskMd(t, a, sm, mod+"# sağlayıcı: "+name+"\n\n- [ ] a\n")
			if err := os.Remove(md); err != nil {
				t.Fatal(err)
			}
			if err := a.prepareTaskListStart(tl.ID); err != nil {
				t.Fatal(err)
			}
			for _, role := range []string{"planner", "coder", "verifier"} {
				if got := a.roleChoiceFor(tl.ID, role); got.Name != name {
					t.Errorf("%q: %s = %q, want %q", mod, role, got.Name, name)
				}
			}
		}
	}
}

// A list that names somebody who cannot be used does not start, and the reason is
// on the list and in its chat, once.
func TestStartTaskList_RefusedWhenANamedProviderCannotBeUsed(t *testing.T) {
	a, sm := taskProvidersApp(t)
	tl, md := listFromTaskMd(t, a, sm, "# mod: worker\n# sağlayıcı: old\n\n- [ ] a\n")
	for i := 0; i < 2; i++ {
		if err := a.StartTaskList(context.Background(), tl.ID); err == nil || !strings.Contains(err.Error(), `"old"`) {
			t.Fatalf("start = %v, want the reason", err)
		}
	}
	got, err := a.taskloopStore.Get(tl.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != tl.Status || !strings.HasPrefix(got.Note, `Task.md names "old"`) {
		t.Errorf("status = %q, note = %q", got.Status, got.Note)
	}
	msgs := sm.GetActiveMessagesForSession(tl.ChatID)
	if len(msgs) != 1 || !strings.HasPrefix(msgs[0].Content, `⛔ Task not started: Task.md names "old"`) {
		t.Errorf("chat = %+v, want one message with the reason", msgs)
	}

	// A plan is made by one role and carried out by the others: each of them counts.
	for _, header := range []string{"planlayıcı", "kodlayıcı", "doğrulayıcı"} {
		tl, _ := listFromTaskMd(t, a, sm, "# "+header+": hoome\n\n- [ ] a\n")
		if err := a.StartTaskList(context.Background(), tl.ID); err == nil || !strings.Contains(err.Error(), `"hoome"`) {
			t.Errorf("%s: start = %v, want the reason", header, err)
		}
	}

	if err := os.WriteFile(md, []byte("# mod: worker\n# sağlayıcı: home\n\n- [ ] a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.StartTaskList(context.Background(), tl.ID); err != nil {
		t.Errorf("start after the file was corrected: %v", err)
	}
}

// A role set to the local model, or a whole list pinned to it, must not end up
// on the provider the chats use when no local model runs.
func TestLocalTaskRole_DoesNotUseTheActiveProvider(t *testing.T) {
	for _, header := range []string{
		"# planlayıcı: local\n# kodlayıcı: local\n# doğrulayıcı: local\n",
		"# sağlayıcı: local\n",
	} {
		a, sm := newSelfDrivingTaskApp(t)
		cfgMgr := provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), make([]byte, 32))
		if err := cfgMgr.Set(provider.ProviderConfig{
			Type: provider.ProviderCustom, Name: "cloud", BaseURL: "http://127.0.0.1:1", Model: "m", Enabled: true,
		}); err != nil {
			t.Fatal(err)
		}
		a.providerCfgMgr = cfgMgr
		a.providerRouter = provider.NewRouter(cfgMgr.GetEnabled())
		a.providerRouter.SetActiveProvider("cloud")
		a.activeProviderName = "cloud"

		dir := t.TempDir()
		md := filepath.Join(dir, "Task.md")
		if err := os.WriteFile(md, []byte(header+"\n- [ ] a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		tl, err := a.CreateTaskListFromTaskMd(sm.NewAgentChat(dir), "", md)
		if err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"planner", "coder", "verifier"} {
			if router, _, _, err := a.planexecRouting(tl.ID, role); err == nil || router != nil {
				t.Errorf("%q: %s runs on %v, want an error", header, role, router)
			}
		}
		if router, err := a.planexecRoleRouter(tl.ID, "verifier"); err == nil || router != nil {
			t.Errorf("%q: the verifier's router = %v, %v; want an error", header, router, err)
		}
	}
}

func TestRoleChoiceFor_ConfigFallback(t *testing.T) {
	a, sm := newSelfDrivingTaskApp(t)
	tl, _ := listFromTaskMd(t, a, sm, "- [ ] a\n")

	a.cfg.TaskLoop.PlannerModel = "cfg-planner"
	if got := a.roleChoiceFor(tl.ID, "planner"); got.Name != "cfg-planner" || got.File != "" {
		t.Fatalf("planner = %+v, want cfg-planner", got)
	}
	for _, role := range []string{"coder", "verifier"} {
		if got := a.roleChoiceFor(tl.ID, role); got.Name != "" {
			t.Fatalf("unset role %s = %+v, want none", role, got)
		}
	}
	// The page says so: a list without a plan does not use these models.
	worker, _ := listFromTaskMd(t, a, sm, "# mod: worker\n\n- [ ] a\n")
	a.cfg.TaskLoop.CoderModel = "cfg-coder"
	if got := a.roleChoiceFor(worker.ID, "coder"); got.Name != "" {
		t.Errorf("list without a plan: coder = %+v, want none", got)
	}
}

func TestPersistRoleChoiceToRules_CreatesAndUpdates(t *testing.T) {
	a, _ := newSelfDrivingTaskApp(t)
	dir := t.TempDir()

	if err := a.persistRoleChoiceToRules(dir, "kodlayıcı", "local"); err != nil {
		t.Fatalf("persist coder: %v", err)
	}
	if err := a.persistRoleChoiceToRules(dir, "planlayıcı", "claude"); err != nil {
		t.Fatalf("persist planner: %v", err)
	}
	// Update the coder choice — the single directive line must be rewritten,
	// not duplicated.
	if err := a.persistRoleChoiceToRules(dir, "kodlayıcı", "gemini"); err != nil {
		t.Fatalf("update coder: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	got := parseRoleDirectives(string(data))
	if got.Coder != "gemini" || got.Planner != "claude" {
		t.Fatalf("after updates: %+v\nfile:\n%s", got, data)
	}
	// Exactly one directive line.
	if n := roleDirectiveRe.FindAllStringIndex(string(data), -1); len(n) != 1 {
		t.Fatalf("want 1 directive line, found %d", len(n))
	}
}
