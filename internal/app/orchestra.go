package app

import (
	"errors"
	"fmt"
	"memo/internal/logx"

	"memo/internal/config"
	"memo/internal/localonly"
	"memo/internal/orchestra"
	"memo/internal/provider"
)

// GetOrchestraConfig returns the current orchestra configuration.
func (a *App) GetOrchestraConfig() orchestra.OrchestraConfig {
	if a.orchestraConductor == nil {
		return orchestra.DefaultConfig()
	}
	return a.orchestraConductor.Config()
}

// orchestraErrText words an Orchestra failure for the person. The two things
// they can put right themselves (no usable provider, local model not running)
// come out as one sentence, without the technical wrapping around them.
func (a *App) orchestraErrText(err error) string {
	var off *localModelOffError
	if errors.As(err, &off) {
		return off.msg
	}
	var missing *orchestra.NoModelError
	if errors.As(err, &missing) {
		if missing.Wanted == "" {
			return a.t(
				"Orchestra'da bir rol için model seçilmemiş. Orchestra ayarlarından bir model seç.",
				"No model is chosen for a role in Orchestra. Choose one in the Orchestra settings.")
		}
		return fmt.Sprintf(a.t(
			"Orchestra'da seçili sağlayıcı (%s) Memo'da ekli değil ya da kapalı. Orchestra ayarlarından başka bir model seç ya da bu sağlayıcıyı ekle.",
			"The provider chosen in Orchestra (%s) is not set up in Memo or is switched off. Choose another model in the Orchestra settings or add this provider."), missing.Wanted)
	}
	if to, ok := localonly.Blocked(err.Error()); ok {
		return a.onlyThisComputerText(to)
	}
	return a.FriendlyError(err.Error())
}

// orchestraTaskRouter returns where one task of an agent chat runs: on the model
// its role was given, or on another one of this Orchestra when that provider is
// gone. A nil router means the chat's own model: a CLI agent or a web chat is a
// program of its own that cannot use Memo's tools.
func (a *App) orchestraTaskRouter(task orchestra.OrchestraTask) (router *provider.Router, model, effort string, err error) {
	if orchestra.IsLocal(task.ModelType) {
		return a.localLlamaAgentRouter()
	}
	_, used, err := a.orchestraConductor.CreateProviderForType(task.ModelType, task.ModelName)
	if err != nil {
		return nil, "", "", err
	}
	if !provider.AllowedAsFallback(used.Type) {
		return nil, "", "", nil
	}
	// The saved window and list belong to the provider's own model.
	if saved := a.orchestraConductor.FindProviderConfig(task.ModelType); saved != nil && saved.Model != used.Model {
		used.ContextTokens = 0
	}
	used.Models = nil
	if used.Name == subsProviderName {
		used.EffortLevel = supportedSubscriptionEffort(used.Model, used.EffortLevel)
	}
	return provider.NewRouter([]provider.ProviderConfig{used}), used.Model, used.EffortLevel, nil
}

// orchestraProvider makes the provider for one Orchestra call. The router's own
// instance is used for a configured one; "local" is the model running on this
// computer.
func (a *App) orchestraProvider(cfg provider.ProviderConfig) (provider.Provider, error) {
	if err := provider.Allowed(cfg, ""); err != nil {
		return nil, err
	}
	var router *provider.Router
	name := cfg.Name
	if cfg.Type == provider.ProviderLlamaCPP && orchestra.IsLocal(cfg.Name) {
		local, _, _, err := a.localLlamaAgentRouter()
		if err != nil {
			return nil, err
		}
		selected, _ := local.SelectedConfig()
		router, name = local, selected.Name
	} else {
		a.providerMu.RLock()
		router = a.providerRouter
		a.providerMu.RUnlock()
	}
	if router == nil {
		return nil, fmt.Errorf("provider router not initialized, cannot create %s/%s", cfg.Type, cfg.Model)
	}
	p, ok := router.GetProvider(name)
	if !ok {
		return nil, fmt.Errorf("provider %s not found in router (disabled or not configured), enable it in API Providers", name)
	}
	return p, nil
}

// UpdateOrchestraConfig saves an updated orchestra configuration.
func (a *App) UpdateOrchestraConfig(cfg orchestra.OrchestraConfig) error {
	if a.orchestraConductor == nil {
		return fmt.Errorf("orchestra system not initialized")
	}
	a.orchestraConductor.UpdateConfig(cfg)
	if err := orchestra.SaveConfig(config.DataPath("orchestra.json"), a.orchestraConductor.Config()); err != nil {
		logx.Printf("ORCHESTRA: config save error: %v", err)
		return err
	}
	logx.Printf("Orchestra config updated: enabled=%v, chief=%s/%s", cfg.Enabled, cfg.ChiefType, cfg.ChiefModel)
	return nil
}
