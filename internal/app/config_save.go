package app

import (
	"memo/internal/config"
	"memo/internal/localonly"
)

// updateConfig changes the live settings and writes them to disk as one step.
//
// config.Save validates and marshals the WHOLE AppConfig, so it reads every
// field — including the ones another request is changing at that very moment.
// Changing a field under cfgMu and calling config.Save after the unlock is
// therefore still a data race (a string or slice being replaced while it is
// being marshalled), and so is changing a field with no lock at all. Every
// setter goes through here, so a change and its save cannot be interleaved
// with somebody else's change.
//
// Rules for callers:
//   - do NOT hold cfgMu: it is not re-entrant, this would deadlock. The locks
//     that guard one list inside the config (remoteDevicesMu, remoteAccountsMu,
//     swarmMu, syncMu) may be held; they are always taken before cfgMu.
//   - change is only for assignments. Nothing that reads the config through a
//     getter (GetUILanguage, a.t, ...) and nothing slow belongs in it.
func (a *App) updateConfig(change func(cfg *config.AppConfig)) error {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.cfg == nil {
		return nil
	}
	change(a.cfg)
	localonly.Set(a.cfg.OnlyThisComputer)
	return config.Save(a.cfg)
}

// saveConfig writes the live settings to disk, for callers that already made
// their change under cfgMu and had to release it before saving. The same rule
// applies: cfgMu must not be held.
func (a *App) saveConfig() error {
	return a.updateConfig(func(*config.AppConfig) {})
}
