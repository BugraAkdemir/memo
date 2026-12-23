// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"path/filepath"
	"testing"

	"memo/internal/config"
	"memo/internal/swarm"
	"memo/internal/webserver"
)

// newSwarmNetworkApp has a real web server on this computer only, a real config
// file and an open room.
func newSwarmNetworkApp(t *testing.T) *App {
	t.Helper()
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ResetForTests)
	cfg.Beta = true
	cfg.RemoteAccess.AuthMode = "token"
	a := &App{cfg: cfg, events: &eventRing{}, swarmCoordinator: &swarm.Coordinator{}}
	ws := webserver.New(a)
	if err := ws.StartHTTPWithAddr(0, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Stop() })
	a.setWebServer(ws)
	if err := a.ensureSwarmLANListen(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.swarmCoordinator.Init("lan", "10.0.0.1:8090"); err != nil {
		t.Fatal(err)
	}
	if !a.cfg.RemoteAccess.Enabled || ws.GetListenAddr() != "0.0.0.0" || len(a.cfg.RemoteAccess.Devices) != 1 {
		t.Fatalf("a room opens the network: %+v on %s", a.cfg.RemoteAccess, ws.GetListenAddr())
	}
	return a
}

func checkNetworkClosed(t *testing.T, a *App) {
	t.Helper()
	if ws := a.getWebServer(); a.cfg.RemoteAccess.Enabled || ws.GetListenAddr() != "127.0.0.1" || !ws.IsRunning() {
		t.Errorf("enabled = %v, listening on %s, running %v; want this computer only",
			a.cfg.RemoteAccess.Enabled, ws.GetListenAddr(), ws.IsRunning())
	}
	if n := len(a.cfg.RemoteAccess.Devices); n != 0 {
		t.Errorf("%d device keys left that nobody ever used", n)
	}
	if a.cfg.Swarm.OpenedLAN {
		t.Error("still noted as opened for a room")
	}
}

func TestHostSwarmClose_ClosesTheNetworkItOpened(t *testing.T) {
	a := newSwarmNetworkApp(t)
	if err := a.HostSwarmClose(); err != nil {
		t.Fatal(err)
	}
	checkNetworkClosed(t, a)
}

// The switch in the settings can be on while nothing is open: 5.2 left it on when
// Tailscale was turned off, and --lan does after its run. A room opened then left
// the network open when it was closed.
func TestHostSwarmClose_ALeftOverSwitchKeepsNothingOpen(t *testing.T) {
	a := newSwarmNetworkApp(t)
	if err := a.HostSwarmClose(); err != nil {
		t.Fatal(err)
	}
	a.cfg.RemoteAccess.Enabled = true
	if err := a.ensureSwarmLANListen(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.swarmCoordinator.Init("lan", "10.0.0.1:8090"); err != nil {
		t.Fatal(err)
	}
	if a.networkClosed() {
		t.Fatal("setup: the room did not open the network")
	}
	if err := a.HostSwarmClose(); err != nil {
		t.Fatal(err)
	}
	checkNetworkClosed(t, a)
}

func TestSwarmBetaOff_ClosesTheNetworkItOpened(t *testing.T) {
	a := newSwarmNetworkApp(t)
	a.stopSwarmForBetaOff()
	checkNetworkClosed(t, a)
}

func TestHostSwarmClose_LeavesANetworkThePersonChose(t *testing.T) {
	a := newSwarmNetworkApp(t)
	// Meanwhile the person switched remote access on themselves.
	if err := a.SetRemoteAccess(true, a.getWebServer().GetPort()); err != nil {
		t.Fatal(err)
	}
	if err := a.HostSwarmClose(); err != nil {
		t.Fatal(err)
	}
	if !a.cfg.RemoteAccess.Enabled || a.getWebServer().GetListenAddr() != "0.0.0.0" || len(a.cfg.RemoteAccess.Devices) != 1 {
		t.Errorf("closing the room took the person's own remote access away: %+v", a.cfg.RemoteAccess)
	}
}

// A tunnel switched on while a room is open: whichever ends last closes the
// network that nobody opened on purpose.
func TestRoomAndTunnel_TheLastOneClosesTheNetwork(t *testing.T) {
	listening := func(a *App) string { return a.getWebServer().GetListenAddr() }

	t.Run("room first", func(t *testing.T) {
		a := newSwarmNetworkApp(t)
		port := a.getWebServer().GetPort()
		if err := a.SetNgrokMode(true, port, ""); err != nil { // without a key no tunnel program starts
			t.Fatal(err)
		}
		if err := a.HostSwarmClose(); err != nil {
			t.Fatal(err)
		}
		if listening(a) != "0.0.0.0" {
			t.Fatal("closing the room took the network away from the tunnel")
		}
		if err := a.SetNgrokMode(false, port, ""); err != nil {
			t.Fatal(err)
		}
		if a.cfg.RemoteAccess.Enabled || listening(a) != "127.0.0.1" {
			t.Errorf("room and tunnel are gone, the network is still open on %s", listening(a))
		}
	})

	t.Run("tunnel first", func(t *testing.T) {
		a := newSwarmNetworkApp(t)
		port := a.getWebServer().GetPort()
		if err := a.SetNgrokMode(true, port, ""); err != nil {
			t.Fatal(err)
		}
		if err := a.SetNgrokMode(false, port, ""); err != nil {
			t.Fatal(err)
		}
		if listening(a) != "0.0.0.0" {
			t.Fatal("turning the tunnel off took the network away from the open room")
		}
		if err := a.HostSwarmClose(); err != nil {
			t.Fatal(err)
		}
		if a.cfg.RemoteAccess.Enabled || a.cfg.Swarm.OpenedLAN || listening(a) != "127.0.0.1" {
			t.Errorf("room and tunnel are gone, the network is still open on %s", listening(a))
		}
	})
}

func TestHostSwarmCreate_LeavesNothingOpenWhenItFails(t *testing.T) {
	a := newSwarmNetworkApp(t)
	a.swarmCoordinator.Close()
	a.closeSwarmLANWithoutRoom()
	checkNetworkClosed(t, a)
}

// Memo was closed while the room was open: the next start is local again.
func TestInitSwarm_ClosesTheNetworkOfAnOldRoom(t *testing.T) {
	a := newSwarmNetworkApp(t)
	a.initSwarm()
	if a.cfg.RemoteAccess.Enabled || a.cfg.Swarm.OpenedLAN || len(a.cfg.RemoteAccess.Devices) != 0 {
		t.Errorf("after the start: remote access %+v", a.cfg.RemoteAccess)
	}
}
