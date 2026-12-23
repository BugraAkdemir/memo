package app

import (
	"memo/internal/agent/tools"
	"memo/internal/config"
	"memo/internal/llama"
)

// SetConfigKey changes one setting by its config.yaml name while Memo runs
// and returns the value that is now stored (config.Save corrects one that is
// out of range). This is what `memo config set` uses when a backend is up:
// editing the file behind its back did not last, because every save here
// writes the whole of a.cfg over it.
//
// Only the stored value changes. A model server that is already running, a
// timer that is already set and the like keep what they started with, so the
// command says that a restart may be needed.
func (a *App) SetConfigKey(key, value string) (string, error) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if err := config.SetKey(a.cfg, key, value); err != nil {
		return "", err
	}
	if err := config.Save(a.cfg); err != nil {
		return "", err
	}
	// The two packages that keep the language themselves, see SetUILanguage.
	tools.SetUILanguage(a.cfg.Identity.UILanguage)
	llama.SetUILanguage(a.cfg.Identity.UILanguage)
	return config.KeyValue(a.cfg, key)
}
