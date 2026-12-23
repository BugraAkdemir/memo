package app

import (
	"os"
	"path/filepath"
	"testing"

	"memo/internal/provider"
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

func TestResolveRoleModels_Priority(t *testing.T) {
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

	rm := a.resolveRoleModels(tl.ID)
	if rm.Coder != "local" {
		t.Fatalf("Coder = %q, want local (Task.md header wins)", rm.Coder)
	}
	if rm.Planner != "claude" {
		t.Fatalf("Planner = %q, want claude (AGENTS.md directive)", rm.Planner)
	}
	if rm.Verifier != "gemini" {
		t.Fatalf("Verifier = %q, want gemini (AGENTS.md beats Settings)", rm.Verifier)
	}
}

// TestResolveOneRoleProvider_Routing covers the v4.6.0 Faz B role-string ->
// router resolution: a role that names an enabled provider (bare, or
// "provider/model") gets its own private single-provider router; anything
// else stays router-nil so the caller falls back to the global provider.
func TestResolveOneRoleProvider_Routing(t *testing.T) {
	a, _ := newSelfDrivingTaskApp(t)
	cfgMgr := provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), make([]byte, 32))
	cfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderCustom, Name: "kilo", BaseURL: "http://x", Model: "kilo-default", Enabled: true,
	})
	a.providerCfgMgr = cfgMgr

	if got := a.resolveOneRoleProvider(""); got.router != nil || got.model != "" {
		t.Fatalf("empty role: got %+v, want zero", got)
	}

	// Bare provider name -> router + that provider's configured model.
	if got := a.resolveOneRoleProvider("kilo"); got.router == nil || got.model != "kilo-default" {
		t.Fatalf("bare provider name: got %+v, want router + kilo-default", got)
	}

	// "provider/model" -> router + the model override.
	if got := a.resolveOneRoleProvider("kilo/kilo-pro"); got.router == nil || got.model != "kilo-pro" {
		t.Fatalf("provider/model: got %+v, want router + kilo-pro", got)
	}

	// Unknown bare token -> just a model name, no router (caller uses global).
	if got := a.resolveOneRoleProvider("some-random-model"); got.router != nil || got.model != "some-random-model" {
		t.Fatalf("unknown token: got %+v, want {model: some-random-model}", got)
	}

	// "local" with no llama server running -> an error, so that the caller does
	// not go on with the global provider.
	for _, role := range []string{"local", "Local", "local/qwen"} {
		if got := a.resolveOneRoleProvider(role); got.router != nil || got.err == nil {
			t.Fatalf("%q without a server: got %+v, want an error", role, got)
		}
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

func TestResolveRoleModels_ConfigFallback(t *testing.T) {
	a, sm := newSelfDrivingTaskApp(t)
	dir := t.TempDir()
	chat := sm.NewAgentChat(dir)
	md := filepath.Join(dir, "Task.md")
	os.WriteFile(md, []byte("- [ ] a\n"), 0o644)
	tl, _ := a.CreateTaskListFromTaskMd(chat, "", md)

	a.cfg.TaskLoop.PlannerModel = "cfg-planner"
	rm := a.resolveRoleModels(tl.ID)
	if rm.Planner != "cfg-planner" {
		t.Fatalf("Planner = %q, want cfg-planner", rm.Planner)
	}
	if rm.Coder != "" || rm.Verifier != "" {
		t.Fatalf("unset roles should stay empty, got %+v", rm)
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
