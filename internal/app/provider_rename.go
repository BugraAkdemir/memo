package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/orchestra"
	"memo/internal/provider"
)

// RenameProvider saves cfg in place of the provider called oldName. The name is
// what everything else refers to a provider by, so whatever uses the old one
// moves along: saving the new name alone left a second copy behind, and the
// chats went on with the old one.
func (a *App) RenameProvider(oldName string, cfg provider.ProviderConfig) error {
	cfg.Name = strings.TrimSpace(cfg.Name)
	if oldName == "" || oldName == cfg.Name {
		return a.UpdateProvider(cfg)
	}
	if cfg.Name == "" {
		return errors.New(a.t("Sağlayıcının bir adı olmalı.", "The provider needs a name."))
	}
	// Subscriptions is recognised by its name, and these names mean something
	// else wherever a provider can be chosen.
	if oldName == subsProviderName || cfg.Name == subsProviderName || cfg.Name == AutoRouteProvider || orchestra.IsLocal(cfg.Name) {
		return errors.New(a.t("Bu ad Memo'nun kendi kullandığı bir ad, başka bir ad seç.", "Memo uses this name itself, choose another one."))
	}
	if err := a.saveProvider(oldName, cfg); err != nil {
		if errors.Is(err, provider.ErrNameTaken) {
			return errors.New(a.t("Bu adda başka bir sağlayıcı var.", "Another provider already has this name."))
		}
		return err
	}
	a.moveProviderReferences(oldName, cfg.Name)
	return nil
}

// moveProviderReferences points every saved setting that names oldName to
// newName. The provider itself is renamed already, so a setting that cannot be
// saved is only logged. Project files (Task.md, AGENTS.md) are the person's own
// and stay as they are.
func (a *App) moveProviderReferences(oldName, newName string) {
	move := func(name *string) {
		if *name == oldName {
			*name = newName
		}
	}
	// "provider/model", or the provider alone.
	moveRole := func(role *string) {
		if head, model, ok := strings.Cut(*role, "/"); head == oldName {
			*role = newName
			if ok {
				*role += "/" + model
			}
		}
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		move(&cfg.ActiveProvider)
		move(&cfg.Image.DefaultProvider)
		move(&cfg.Learning.DecisionProvider)
		moveRole(&cfg.TaskLoop.PlannerModel)
		moveRole(&cfg.TaskLoop.CoderModel)
		moveRole(&cfg.TaskLoop.VerifierModel)
	}); err != nil {
		logx.Printf("WARN: provider rename: settings not saved: %v", err)
	}

	if a.orchestraConductor != nil {
		orch := a.orchestraConductor.Config()
		changed := orch.ChiefType == oldName
		move(&orch.ChiefType)
		for i := range orch.Roles {
			changed = changed || orch.Roles[i].ModelType == oldName
			move(&orch.Roles[i].ModelType)
		}
		if changed {
			if err := a.UpdateOrchestraConfig(orch); err != nil {
				logx.Printf("WARN: provider rename: Orchestra not saved: %v", err)
			}
		}
	}

	a.twinMu.RLock()
	defer a.twinMu.RUnlock()
	if a.twinStore == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.twinStore.RenameProvider(ctx, oldName, newName); err != nil {
		logx.Printf("WARN: provider rename: mail and briefing models not saved: %v", err)
	}
}
