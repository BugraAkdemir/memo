package app

import (
	"context"
	"errors"
	"fmt"
	"memo/internal/logx"
	"time"

	// Blank-imported for its init(), which registers claude-code-cli with
	// provider.RegisterConstructor — see internal/agentcli's package doc
	// for why it can't be imported by internal/provider directly.
	_ "memo/internal/agentcli"
	"memo/internal/config"
	"memo/internal/localonly"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/telemetry"
	// Blank-imported for its init(), which registers web-chatgpt / web-claude
	// the same way (Beta, text only).
	_ "memo/internal/webchat"
)

// GetProviders returns all configured providers with their connection status.
func (a *App) GetProviders() []provider.ProviderConfig {
	if a.providerCfgMgr == nil {
		return nil
	}
	configs := a.providerCfgMgr.GetAll()
	for i, cfg := range configs {
		configs[i].OnThisComputer = provider.OnThisComputer(cfg)
		// "Connected" is something that happened: the last message or test with
		// exactly this key and model went through. Nothing is claimed before.
		errText, known := provider.LastResult(cfg)
		if !cfg.Enabled || !known {
			continue
		}
		configs[i].Connected = errText == ""
		if errText != "" {
			_, configs[i].Error = a.ProviderProblem(errText)
		}
	}
	return configs
}

// UpdateProvider saves a provider config and rebuilds the router.
func (a *App) UpdateProvider(cfg provider.ProviderConfig) error {
	return a.saveProvider(cfg.Name, cfg)
}

// saveProvider saves cfg in place of the provider called oldName, or as a new
// one, and rebuilds the router.
func (a *App) saveProvider(oldName string, cfg provider.ProviderConfig) error {
	if a.providerCfgMgr == nil {
		return fmt.Errorf("provider system not initialized")
	}
	// A list the client sent replaces the saved one, so that a removed model is
	// gone; the model in use is always part of it. Older clients send only the
	// active model: preserve their earlier choices.
	if len(cfg.Models) > 0 {
		if cfg.Model != "" && cfg.ModelKind(cfg.Model) == "" {
			cfg.Models = append(cfg.Models, provider.ConfiguredModel{ID: cfg.Model})
		}
	} else {
		for _, old := range a.providerCfgMgr.GetAll() {
			if old.Name == oldName {
				if old.Type == cfg.Type && old.APIKey == "" && cfg.APIKey != "" && !old.Enabled && len(old.Models) == 0 {
					break // an empty template of an older installer, not a choice to keep
				}
				cfg.Models = append([]provider.ConfiguredModel(nil), old.Models...)
				if old.Model != "" && (len(cfg.Models) == 0 || cfg.ModelKind(old.Model) == "") {
					cfg.Models = append(cfg.Models, provider.ConfiguredModel{ID: old.Model})
				}
				if cfg.Model != "" && cfg.ModelKind(cfg.Model) == "" {
					cfg.Models = append(cfg.Models, provider.ConfiguredModel{ID: cfg.Model})
				}
				break
			}
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if oldName == cfg.Name {
		if err := a.providerCfgMgr.Set(cfg); err != nil {
			return err
		}
	} else if err := a.providerCfgMgr.Rename(oldName, cfg); err != nil {
		return err
	}
	telemetry.NoteMilestone("provider_added")
	configs := a.providerCfgMgr.GetEnabled()

	a.providerMu.Lock()
	if oldName != "" && a.activeProviderName == oldName {
		a.activeProviderName = cfg.Name
	}
	a.providerRouter = provider.NewRouter(configs)
	// Re-apply the active provider restriction: NewRouter starts with no active
	// provider, so without this the router would forget the user's selection after
	// any provider edit and silently fall back to routing across all enabled ones.
	if a.activeProviderName != "" {
		a.providerRouter.SetActiveProvider(a.activeProviderName)
	}
	// Cancel the previous health-check goroutine so we don't accumulate one per
	// UpdateProvider call; each call creates a fresh router and needs exactly one.
	if a.healthCheckCancel != nil {
		a.healthCheckCancel()
		a.healthCheckCancel = nil
	}
	var (
		rt      = a.providerRouter
		hctx    context.Context
		hcancel context.CancelFunc
	)
	if len(configs) > 0 {
		hctx, hcancel = context.WithCancel(a.lifecycleCtx)
		a.healthCheckCancel = hcancel
	}
	a.providerMu.Unlock()

	if hctx != nil {
		goRecover("providerRouter.HealthCheck", func() { rt.HealthCheck(hctx, 5*time.Minute) })
	}
	if cfg.Enabled && (a.GetActiveProvider() == "" || a.GetActiveProvider() == cfg.Name) {
		_, _ = provider.CachedContextWindow(cfg, cfg.Model)
	}
	return nil
}

// DeleteProvider removes a provider configuration and rebuilds the router.
// If the deleted provider was the active one, activeProviderName is cleared so
// the next chat request will not try to use a non-existent provider.
func (a *App) DeleteProvider(pt provider.ProviderType, name ...string) error {
	if a.providerCfgMgr == nil {
		return fmt.Errorf("provider config manager not initialized")
	}

	// Determine the name of the provider being deleted, so we can clear it if it
	// matches the current active provider.
	deletedName := ""
	if len(name) > 0 && name[0] != "" {
		deletedName = name[0]
	} else {
		for _, p := range a.providerCfgMgr.GetAll() {
			if p.Type == pt {
				deletedName = p.Name
				break
			}
		}
	}

	if err := a.providerCfgMgr.Delete(pt, name...); err != nil {
		return err
	}

	// Rebuild router so the deleted provider stops serving immediately.
	configs := a.providerCfgMgr.GetEnabled()

	a.providerMu.Lock()
	if a.healthCheckCancel != nil {
		a.healthCheckCancel()
		a.healthCheckCancel = nil
	}
	a.providerRouter = provider.NewRouter(configs)
	if deletedName != "" && a.activeProviderName == deletedName {
		a.activeProviderName = ""
	}
	if a.activeProviderName != "" {
		a.providerRouter.SetActiveProvider(a.activeProviderName)
	}
	var (
		hctx    context.Context
		hcancel context.CancelFunc
	)
	if len(configs) > 0 {
		hctx, hcancel = context.WithCancel(a.lifecycleCtx)
		a.healthCheckCancel = hcancel
	}
	a.providerMu.Unlock()

	if hctx != nil {
		router := a.providerRouter
		goRecover("providerRouter.HealthCheck", func() { router.HealthCheck(hctx, 5*time.Minute) })
	}
	return nil
}

// TestProviderConnection tests connectivity for the given provider config.
func (a *App) TestProviderConnection(cfg provider.ProviderConfig) error {
	if a.providerCfgMgr == nil {
		return fmt.Errorf("provider system not initialized")
	}
	err := a.providerCfgMgr.TestConnection(&cfg)
	var blocked *localonly.Error
	if !provider.IsOptInOnly(cfg.Type) && !errors.As(err, &blocked) { // else nothing was tried
		provider.NoteResult(cfg, err)
	}
	return err
}

// reinitProviderAndOrchestra reloads providers.json and orchestra.json from
// disk and rebuilds providerCfgMgr/providerRouter/orchestraConductor from
// them, restoring activeProviderName from a.cfg.ActiveProvider the same way
// Startup() does. Used after ImportData and cloud restore replace these
// files on disk — without it, the running app kept serving chats through
// the pre-import in-memory router/conductor (and any provider the import
// removed would still look "active") until the next full restart.
func (a *App) reinitProviderAndOrchestra() {
	newCfgMgr := provider.NewConfigManager(config.DataPath("providers.json"), nil)
	configs := newCfgMgr.GetEnabled()

	a.cfgMu.RLock()
	activeProviderName := a.cfg.ActiveProvider
	a.cfgMu.RUnlock()
	if activeProviderName != "" {
		configuredName := activeProviderName
		matchesName := false
		for _, p := range configs {
			if p.Name == activeProviderName {
				matchesName = true
				break
			}
		}
		if !matchesName && activeProviderName != AutoRouteProvider {
			matchedType := false
			for _, p := range configs {
				if string(p.Type) == activeProviderName {
					activeProviderName = p.Name
					matchedType = true
					break
				}
			}
			// A name that matches no enabled provider — a legacy gemini-sub /
			// claude-sub entry that was just dropped, or one the user deleted or
			// disabled — must not stay "active": the router would be pointed at
			// nothing and every chat would fail instead of using the local model.
			if !matchedType {
				logx.Printf("provider: active provider %q is not configured any more — falling back to the local model", activeProviderName)
				activeProviderName = ""
			}
		}
		// Session providers (Claude Code CLI / Codex CLI) are a per-session
		// tool, not a sticky default the way an external API provider is —
		// silently restoring one across an app restart routed every
		// subsequent chat, including a brand new one, through that
		// subprocess. Startup always treats a previously-active session
		// provider as unset; the user reselects it explicitly to keep working
		// that way. The Subscriptions provider is NOT one of them: the model
		// the user picked in the top-bar selector must still be the model
		// after a restart (it used to fall back to the local model).
		if isSessionProviderName(activeProviderName, configs) {
			activeProviderName = ""
		}
		if activeProviderName != configuredName {
			a.cfgMu.Lock()
			a.cfg.ActiveProvider = activeProviderName
			a.cfgMu.Unlock()
		}
	}

	a.providerMu.Lock()
	if a.healthCheckCancel != nil {
		a.healthCheckCancel()
		a.healthCheckCancel = nil
	}
	a.providerCfgMgr = newCfgMgr
	a.activeProviderName = activeProviderName
	var (
		newRouter *provider.Router
		hctx      context.Context
		hcancel   context.CancelFunc
	)
	if len(configs) > 0 {
		newRouter = provider.NewRouter(configs)
		if activeProviderName != "" {
			newRouter.SetActiveProvider(activeProviderName)
		}
		hctx, hcancel = context.WithCancel(a.lifecycleCtx)
		a.healthCheckCancel = hcancel
	}
	a.providerRouter = newRouter

	orchestraCfg := orchestra.LoadConfig(config.DataPath("orchestra.json"))
	a.orchestraConductor = orchestra.NewConductor(
		orchestraCfg,
		a.orchestraProvider,
		func() []provider.ProviderConfig {
			if a.providerCfgMgr == nil {
				return nil
			}
			return a.providerCfgMgr.GetAll()
		},
	)
	a.orchestraConductor.SetErrorText(a.orchestraErrText)
	a.orchestraConductor.SetTranslate(a.t)
	a.providerMu.Unlock()

	if hctx != nil {
		goRecover("providerRouter.HealthCheck", func() { newRouter.HealthCheck(hctx, 5*time.Minute) })
	}
	logx.Printf("provider/orchestra config reloaded (%d enabled provider(s), orchestra enabled=%v)", len(configs), orchestraCfg.Enabled)
}

// isSessionProviderName reports whether name (a provider Name, as stored in
// cfg.ActiveProvider) refers to a per-session provider that must not be
// auto-restored as the sticky global active provider on startup — the
// CLI-backed agents (Claude Code CLI, Codex CLI). Unknown names report false
// rather than erroring; callers only use this to decide whether to keep an
// active-provider selection, not to validate it.
func isSessionProviderName(name string, configs []provider.ProviderConfig) bool {
	for _, p := range configs {
		if p.Name == name {
			return p.Type == provider.ProviderClaudeCodeCLI ||
				p.Type == provider.ProviderCodexCLI
		}
	}
	return false
}

// providerNameIsOptInOnly reports whether name refers to a provider that must
// only ever answer the person's own messages — a web chat (ChatGPT / claude.ai
// through a browser window). Every message to one is a real conversation in
// the person's real account, so background helper calls (titles, fact
// extraction, mood, proactive checks…) must never be sent to it.
func (a *App) providerNameIsOptInOnly(name string) bool {
	if name == "" || a.providerCfgMgr == nil {
		return false
	}
	for _, p := range a.providerCfgMgr.GetAll() {
		if p.Name == name {
			return provider.IsOptInOnly(p.Type)
		}
	}
	return false
}

// SetActiveProvider selects which provider to use for chat (by provider Name).
func (a *App) SetActiveProvider(name string) {
	a.providerMu.Lock()
	a.activeProviderName = name
	if a.providerRouter != nil {
		a.providerRouter.SetActiveProvider(name)
	}
	a.providerMu.Unlock()

	a.cfgMu.Lock()
	a.cfg.ActiveProvider = name
	saveErr := config.Save(a.cfg)
	a.cfgMu.Unlock()
	if err := saveErr; err != nil {
		logx.Printf("WARN: failed to persist active provider: %v", err)
	}
	if name != "" && a.providerCfgMgr != nil {
		for _, p := range a.providerCfgMgr.GetEnabled() {
			if p.Name == name {
				_, _ = provider.CachedContextWindow(p, p.Model)
				break
			}
		}
	}
	logx.Printf("Active provider set to: %s", name)
}

// GetActiveProvider returns the currently active provider name.
func (a *App) GetActiveProvider() string {
	a.providerMu.RLock()
	defer a.providerMu.RUnlock()
	return a.activeProviderName
}
