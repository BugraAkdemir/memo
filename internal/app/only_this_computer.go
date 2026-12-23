package app

import (
	"errors"
	"fmt"

	"memo/internal/config"
	"memo/internal/localonly"
	"memo/internal/logx"
)

// The switch "Only on this computer" (Settings › Privacy). What it blocks is
// decided in internal/localonly and asked right before every request; this file
// only stores the switch and words a refusal.

// GetOnlyThisComputer reports whether the switch is on.
func (a *App) GetOnlyThisComputer() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg != nil && a.cfg.OnlyThisComputer
}

// SetOnlyThisComputer turns the switch. config.Save makes it count at once, also
// for a conversation that is already running. When it cannot be saved it stays as
// it was: the app says so and goes on showing the old state, which must be true.
func (a *App) SetOnlyThisComputer(on bool) error {
	if a.cfg == nil {
		return fmt.Errorf("config not loaded")
	}
	before := false
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		before = cfg.OnlyThisComputer
		cfg.OnlyThisComputer = on
	}); err != nil {
		a.cfgMu.Lock()
		a.cfg.OnlyThisComputer = before
		localonly.Set(before)
		a.cfgMu.Unlock()
		return fmt.Errorf("save config: %w", err)
	}
	if on {
		// A Swarm answers under an address of this computer, but the work is
		// done on the others.
		a.swarmMu.Lock()
		if a.swarmServer != nil && a.swarmServer.IsRunning() {
			if stopErr := a.hostSwarmStopLocked(); stopErr != nil {
				logx.Printf("only this computer: stopping the swarm: %v", stopErr)
			}
		}
		a.swarmMu.Unlock()
		// Claude Code and Codex were asked about the switch when their job began.
		// It goes on sending files of the project until it is done, for hours.
		for _, chatID := range a.GetRunningCLIChats() {
			a.StopChatTurn(chatID)
		}
	}
	return nil
}

// LocalModelOnThisComputer reports whether "Local model" really runs here:
// api.base_url can be set to a server on another computer.
func (a *App) LocalModelOnThisComputer() bool {
	a.clientMu.RLock()
	client := a.client
	a.clientMu.RUnlock()
	if client != nil && !localonly.IsHere(client.BaseURL()) {
		return false
	}
	a.swarmMu.Lock()
	defer a.swarmMu.Unlock()
	return a.swarmServer == nil || !a.swarmServer.IsRunning()
}

// onlyThisComputerError is the refusal as an error for a person.
func (a *App) onlyThisComputerError(to string) error {
	return errors.New(a.onlyThisComputerText(to))
}

// onlyThisComputerText says that the switch kept something from being sent to
// the service called to.
func (a *App) onlyThisComputerText(to string) string {
	if to == "" {
		to = a.t("başka bir bilgisayar", "another computer")
	}
	return fmt.Sprintf(a.t(
		"“Yalnızca bu bilgisayarda” açık, bu yüzden hiçbir şey gönderilmedi (%s). Bu bilgisayarda çalışan bir model seç ya da Ayarlar › Gizlilik'ten kapat.",
		"“Only on this computer” is on, so nothing was sent to %s. Choose a model that runs on this computer, or turn it off in Settings › Privacy."), to)
}
