// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"fmt"

	"memo/internal/config"
	"memo/internal/logx"
)

// A room is reached over the local network, so creating one opens Memo to it.
// The functions here put that back when the room is gone, unless the person has
// decided something about remote access in between.

// openSwarmLAN opens the network for a room and remembers whether it was closed.
func (a *App) openSwarmLAN(port int) error {
	// Not by RemoteAccess.Enabled: 5.2 and --lan leave that on while nothing is open.
	closed := a.networkClosed()
	a.cfgMu.RLock()
	hadDevices := len(a.cfg.RemoteAccess.Devices) > 0
	a.cfgMu.RUnlock()

	if err := a.OpenNetwork(port); err != nil {
		return err
	}
	if !closed {
		return nil
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.Swarm.OpenedLAN = true
		cfg.Swarm.OpenedLANDevice = ""
		if !hadDevices && len(cfg.RemoteAccess.Devices) == 1 {
			cfg.Swarm.OpenedLANDevice = cfg.RemoteAccess.Devices[0].ID
		}
	}); err != nil {
		logx.Printf("swarm: remember the opened network: %v", err)
	}
	return nil
}

// roomOpenedLAN reports whether the network is open only because of a room.
func (a *App) roomOpenedLAN() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg != nil && a.cfg.Swarm.OpenedLAN
}

// roomIsOpen reports whether this computer has a room open right now.
func (a *App) roomIsOpen() bool {
	a.swarmMu.Lock()
	defer a.swarmMu.Unlock()
	return a.swarmCoordinator != nil && a.swarmCoordinator.RoomCode() != ""
}

// forgetSwarmLAN: from now on the network is as the person set it.
func (a *App) forgetSwarmLAN() {
	if !a.roomOpenedLAN() {
		return
	}
	if err := a.updateConfig(clearSwarmLAN); err != nil {
		logx.Printf("swarm: forget the opened network: %v", err)
	}
}

func clearSwarmLAN(cfg *config.AppConfig) {
	cfg.Swarm.OpenedLAN = false
	cfg.Swarm.OpenedLANDevice = ""
}

// closeSwarmLAN closes the network again if a room opened it. Like opening, it
// rebinds the web server: do not hold swarmMu.
func (a *App) closeSwarmLAN() error {
	a.cfgMu.RLock()
	if a.cfg == nil || !a.cfg.Swarm.OpenedLAN {
		a.cfgMu.RUnlock()
		return nil
	}
	device, port := a.cfg.Swarm.OpenedLANDevice, a.cfg.RemoteAccess.Port
	a.cfgMu.RUnlock()

	if ws := a.getWebServer(); ws != nil && ws.GetPort() > 0 {
		port = ws.GetPort()
	}
	if err := a.SetRemoteAccess(false, port); err != nil {
		return fmt.Errorf(a.t("Oda kapandı ama ağ erişimi kapatılamadı. Ayarlar > Uzaktan Erişim'den kapat: ", "The room is closed, but network access could not be closed. Close it in Settings > Remote Access: ")+"%w", err)
	}
	a.dropUnusedDevice(device)
	logx.Printf("swarm: room closed, web server is local again")
	return nil
}

// closeSwarmLANWithoutRoom cleans up after a room that did not come about.
func (a *App) closeSwarmLANWithoutRoom() {
	if a.roomIsOpen() {
		return // another request was faster
	}
	if err := a.closeSwarmLAN(); err != nil {
		logx.Printf("swarm: %v", err)
	}
}

// dropUnusedDevice removes the device key that came with the room if nobody ever
// used it. Its text was shown once at most, and as long as it is there no new
// first key is made when the person turns remote access on.
func (a *App) dropUnusedDevice(id string) {
	if id == "" {
		return
	}
	unused := false
	a.remoteDevicesMu.Lock()
	for _, d := range a.cfg.RemoteAccess.Devices {
		unused = unused || (d.ID == id && d.LastSeenAt.IsZero())
	}
	if unused {
		a.pendingDeviceToken = ""
	}
	a.remoteDevicesMu.Unlock()
	if !unused {
		return
	}
	if err := a.RevokeRemoteDevice(id); err != nil {
		logx.Printf("swarm: remove unused device key: %v", err)
	}
}

// closeLeftSwarmLAN runs at the start, before the web server: Memo ended while a
// room was open, and rooms do not come back.
func (a *App) closeLeftSwarmLAN() {
	a.cfgMu.RLock()
	left := a.cfg != nil && a.cfg.Swarm.OpenedLAN
	device := ""
	if left {
		device = a.cfg.Swarm.OpenedLANDevice
	}
	a.cfgMu.RUnlock()
	if !left {
		return
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Enabled = false
		clearSwarmLAN(cfg)
	}); err != nil {
		logx.Printf("swarm: close the network left open: %v", err)
	}
	a.dropUnusedDevice(device)
}
