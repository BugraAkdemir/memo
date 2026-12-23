package app

import (
	"errors"
	"testing"

	"memo/internal/orchestra"
	"memo/internal/provider"
)

func orchestraTestApp(t *testing.T) *App {
	t.Helper()
	a := newSelfHealApp(t, "chat", "team")
	for _, cfg := range []provider.ProviderConfig{
		{Type: provider.ProviderCustom, Name: "team", BaseURL: "http://127.0.0.1:1", Model: "team-model", Enabled: true, ContextTokens: 9000,
			Models: []provider.ConfiguredModel{{ID: "team-model"}}},
		{Type: provider.ProviderClaudeCodeCLI, Name: "agent", Model: "claude-code", Enabled: true},
	} {
		if err := a.providerCfgMgr.Set(cfg); err != nil {
			t.Fatal(err)
		}
	}
	useProvider(a, "chat")
	a.orchestraConductor = orchestra.NewConductor(orchestra.OrchestraConfig{
		Enabled: true, ChiefType: "chat", ChiefModel: "chat-model",
	}, a.orchestraProvider, a.enabledProviderConfigs)
	return a
}

// In an agent chat every task ran on the chat's own model, whatever model its
// role had been given.
func TestOrchestraTaskRouter_UsesTheModelOfTheRole(t *testing.T) {
	a := orchestraTestApp(t)
	router, model, _, err := a.orchestraTaskRouter(orchestra.OrchestraTask{ModelType: "team", ModelName: "another-model"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, ok := router.SelectedConfig()
	if !ok || cfg.Name != "team" || cfg.Model != "another-model" || model != "another-model" {
		t.Errorf("task runs on %q %q (%v), want the model of its role", cfg.Name, cfg.Model, ok)
	}
	if cfg.ContextTokens != 0 {
		t.Errorf("another model was given the window of the provider's own one (%d)", cfg.ContextTokens)
	}

	router, _, _, err = a.orchestraTaskRouter(orchestra.OrchestraTask{ModelType: "team", ModelName: "team-model"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _ := router.SelectedConfig(); cfg.ContextTokens != 9000 {
		t.Errorf("window = %d, want the saved one", cfg.ContextTokens)
	}
}

func TestOrchestraTaskRouter_MissingLocalAndAgents(t *testing.T) {
	a := orchestraTestApp(t)
	// A provider that is gone: another one of this Orchestra, here the chief's.
	router, _, _, err := a.orchestraTaskRouter(orchestra.OrchestraTask{ModelType: "gone", ModelName: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _ := router.SelectedConfig(); cfg.Name != "chat" || cfg.Model != "chat-model" {
		t.Errorf("task runs on %q %q, want the chief's", cfg.Name, cfg.Model)
	}
	// Local stays local.
	var off *localModelOffError
	if _, _, _, err := a.orchestraTaskRouter(orchestra.OrchestraTask{ModelType: "local"}); !errors.As(err, &off) {
		t.Errorf("local role: %v, want the error that no local model runs", err)
	}
	// A CLI agent cannot use Memo's tools: the chat's own model does the task.
	if router, _, _, err := a.orchestraTaskRouter(orchestra.OrchestraTask{ModelType: "agent", ModelName: "claude-code"}); err != nil || router != nil {
		t.Errorf("CLI role: router %v, error %v", router, err)
	}
}

func TestAgentRouterFromProviderName_KeepsTheModelWhenNoneIsNamed(t *testing.T) {
	a := orchestraTestApp(t)
	router, model, _, err := a.agentRouterFromProviderName("team", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg, ok := router.SelectedConfig(); !ok || cfg.Model != "team-model" || model != "team-model" {
		t.Errorf("model = %q, config %q (%v), want the provider's own", model, cfg.Model, ok)
	}
}
