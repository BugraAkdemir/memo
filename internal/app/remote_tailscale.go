// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"errors"
	"fmt"
	"memo/internal/logx"
	"time"

	"memo/internal/config"
	"memo/internal/tunnel"
	"memo/internal/webchat"
)

// remoteTunnel is what App needs from the embedded Tailscale tunnel
// (*tunnel.Tailscale); an interface so a test can stand in for a live tunnel.
type remoteTunnel interface {
	Start(cfg tunnel.TailscaleConfig) error
	Stop()
	IsRunning() bool
	PublicURL() string
	IPURL() string
	LastError() string
	AuthURL() string
}

// currentTailscale returns the tunnel, or nil when none was ever started.
func (a *App) currentTailscale() remoteTunnel {
	a.tunnelMu.Lock()
	defer a.tunnelMu.Unlock()
	return a.tailscaleTunnel
}

// tailscaleWanted reports whether the settings still ask for the tunnel. A
// login that waits for the browser and the retries at start-up both run in
// the background for minutes, and remote access can be turned off meanwhile.
func (a *App) tailscaleWanted() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg != nil && a.cfg.RemoteAccess.Enabled && a.cfg.RemoteAccess.TunnelMode == "tailscale"
}

var errTailscaleTurnedOff = errors.New("tailscale tunnel was turned off")

// startTailscale brings up the embedded Tailscale tunnel that reverse-proxies to
// the local web server. The web server must already be running on the given
// port. rc.TailscaleKey may be empty — Start() then triggers interactive
// browser login instead of failing. interactive must be true only when this
// call is a direct response to the user clicking "Tailscale ile Bağlan" —
// see TailscaleConfig.Interactive's doc comment for why the boot-time
// auto-start path (startupTailscale) must always pass false.
func (a *App) startTailscale(port int, interactive bool) error {
	if !a.tailscaleWanted() {
		return errTailscaleTurnedOff
	}
	a.cfgMu.RLock()
	rc := a.cfg.RemoteAccess
	a.cfgMu.RUnlock()
	a.tunnelMu.Lock()
	if a.tailscaleTunnel == nil {
		a.tailscaleTunnel = tunnel.NewTailscale()
	}
	ts := a.tailscaleTunnel
	a.tunnelMu.Unlock()
	if ts.IsRunning() {
		ts.Stop()
	}

	hostname := rc.TailscaleHostname
	if hostname == "" {
		hostname = "memo"
	}

	// Proxy to the port the web server is actually listening on, not the
	// (possibly stale) value passed from the UI.
	target := port
	if ws := a.getWebServer(); ws != nil && ws.IsRunning() {
		if p := ws.GetPort(); p > 0 {
			target = p
		}
	}

	if err := ts.Start(tunnel.TailscaleConfig{
		Hostname:    hostname,
		AuthKey:     rc.TailscaleKey,
		Funnel:      rc.TailscaleFunnel,
		LocalPort:   target,
		StateDir:    config.DataPath("tailscale"),
		Interactive: interactive,
	}); err != nil {
		return err
	}
	if !a.tailscaleWanted() {
		ts.Stop()
		return errTailscaleTurnedOff
	}
	return nil
}

// stopTailscale tears the tunnel down if running.
func (a *App) stopTailscale() {
	if ts := a.currentTailscale(); ts != nil {
		ts.Stop()
	}
}

// ensureTailscaleWebServerBind makes sure the local web server the
// Tailscale tunnel reverse-proxies to is actually bound to 0.0.0.0,
// restarting it if necessary. This must run before the tunnel is (re)started
// whenever Tailscale is being enabled: tsnet forwards every inbound tailnet
// (and, with Funnel on, public-internet) request to this same local port, and
// remoteAuthOK (server.go) once skipped its auth check entirely whenever the
// listener wasn't bound to 0.0.0.0. It now checks forwarded requests on every
// listener, so this is the second lock on the same door. A nil web server is
// tolerated as a no-op, matching the callers' pre-existing nil handling.
func (a *App) ensureTailscaleWebServerBind(port int) error {
	ws := a.getWebServer()
	if ws == nil {
		return nil
	}
	if ws.IsRunning() && ws.GetListenAddr() == "0.0.0.0" {
		return nil
	}
	if ws.IsRunning() {
		if err := ws.Stop(); err != nil {
			logx.Printf("[tailscale] error stopping server for rebind: %v", err)
		}
	}
	a.setTunnelOpenedLAN(true)
	return ws.StartHTTPWithAddr(port, "0.0.0.0")
}

// SetTailscaleMode configures and (re)starts the Tailscale tunnel. Passing an
// empty authKey keeps the previously stored key. No longer Beta-gated — see
// SetBeta's doc comment for why Tailscale and Beta were decoupled. Turning it
// off also closes the network listener that was opened for it.
func (a *App) SetTailscaleMode(enabled bool, authKey, hostname string, funnel bool, port int) error {
	if enabled {
		if err := a.requireLoginForTunnel(); err != nil {
			return err
		}
	}
	if ws := a.getWebServer(); port <= 0 && ws != nil {
		port = ws.GetPort()
	}
	fromRoom := a.roomOpenedLAN()
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		if authKey != "" {
			cfg.RemoteAccess.TailscaleKey = authKey
		}
		if hostname != "" {
			cfg.RemoteAccess.TailscaleHostname = hostname
		}
		if enabled {
			cfg.RemoteAccess.TailscaleFunnel = funnel
			cfg.RemoteAccess.TunnelMode = "tailscale"
			cfg.RemoteAccess.Enabled = true
			clearSwarmLAN(cfg) // the tunnel closes it from now on, also after the room
		} else if cfg.RemoteAccess.TunnelMode == "tailscale" {
			cfg.RemoteAccess.TunnelMode = "lan"
		}
	}); err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	if enabled {
		if fromRoom {
			a.setTunnelOpenedLAN(true)
		}
		// Must be bound to 0.0.0.0 before the tunnel goes up — see
		// ensureTailscaleWebServerBind's doc comment for why.
		if err := a.ensureTailscaleWebServerBind(port); err != nil {
			return fmt.Errorf("start web server: %w", err)
		}
	} else if ws := a.getWebServer(); ws != nil && !ws.IsRunning() {
		// Ensure the local web server is up (loopback bind) — unchanged from
		// before, only reachable on disable.
		if err := ws.StartHTTPWithAddr(port, "127.0.0.1"); err != nil {
			return fmt.Errorf("start web server: %w", err)
		}
	}

	if enabled {
		// Set synchronously, matching cfg.RemoteAccess.Enabled above — this
		// reflects "remote access is turned on" (the user's intent), not
		// "the tunnel is currently connected" (that's Tailscale.IsRunning(),
		// the actual status GetRemoteAccessStatus already reports). Setting
		// it eagerly means the interactive-login goroutine below never
		// touches it, avoiding an unguarded write racing against
		// remote.go's SetRemoteAccess (which reads/writes the same field on
		// whatever goroutine an unrelated, concurrently-handled HTTP request
		// lands on) up to interactiveLoginTimeout later.
		a.remoteAccessEnabled = true
		if a.cfg.RemoteAccess.TailscaleKey == "" {
			// Interactive login: startTailscale blocks (up to
			// interactiveLoginTimeout) waiting for the user to approve the
			// browser prompt tsnet just opened. Running it inline would hang
			// this request for minutes, so it goes to the background —
			// progress is polled via GetRemoteAccessStatus's
			// tailscale_running/tailscale_auth_url/tailscale_error fields.
			go func() {
				if err := a.startTailscale(port, true); err != nil {
					logx.Printf("[tailscale] interactive login failed: %v", err)
					return
				}
				if err := a.updateConfig(func(cfg *config.AppConfig) {
					cfg.RemoteAccess.TailscaleConnectedOnce = true
				}); err != nil {
					logx.Printf("WARN: save config: %v", err)
				}
				logx.Printf("[tailscale] tunnel started: %s", a.currentTailscale().PublicURL())
			}()
		} else {
			if err := a.startTailscale(port, true); err != nil {
				return fmt.Errorf("start tailscale: %w", err)
			}
			if err := a.updateConfig(func(cfg *config.AppConfig) {
				cfg.RemoteAccess.TailscaleConnectedOnce = true
			}); err != nil {
				logx.Printf("WARN: save config: %v", err)
			}
			logx.Printf("[tailscale] tunnel started: %s", a.currentTailscale().PublicURL())
		}
	} else {
		return a.closeAfterTunnel(a.stopTailscale, port)
	}
	return nil
}

// SetBeta toggles experimental features. Tailscale graduated out of Beta and
// is no longer affected by this — it has its own on/off toggle
// (SetTailscaleMode) and keeps running across a Beta flip. Turning beta off
// still immediately stops Swarm, which remains genuinely experimental.
func (a *App) SetBeta(enabled bool) error {
	if a.cfg == nil {
		return fmt.Errorf("config not loaded")
	}
	a.cfgMu.Lock()
	a.cfg.Beta = enabled
	a.cfgMu.Unlock()
	if !enabled {
		// Beta-off must not leave experimental processes (swarm coordinator
		// / rpc-server) running in the background.
		a.stopSwarmForBetaOff()
		// The browser panel is a beta feature too: its Chromium session is a
		// live OS process the user can no longer see or close from the UI.
		if err := a.CloseBrowserSession(); err != nil {
			logx.Printf("beta off: closing the browser session: %v", err)
		}
		// The web chats (ChatGPT / claude.ai) are beta too; close their windows.
		webchat.CloseAll()
	}
	if err := a.saveConfig(); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// GetBeta reports whether beta features are enabled.
func (a *App) GetBeta() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg != nil && a.cfg.Beta
}

// startupTailscaleRetries/-Delay bound the boot-time retry below. Once
// startTailscale succeeds, the tunnel package's own reconnectLoop takes over
// for any *later* drop — this is only for the network not being up yet at
// the exact moment Memo launches (e.g. right after a machine reboot).
const (
	startupTailscaleRetries = 4
	startupTailscaleDelay   = 15 * time.Second
)

// startupTailscale auto-starts the tunnel on launch when configured.
func (a *App) startupTailscale() {
	if a.cfg == nil {
		return
	}
	a.cfgMu.RLock()
	rc := a.cfg.RemoteAccess
	a.cfgMu.RUnlock()
	if rc.TunnelMode != "tailscale" || !rc.Enabled {
		return
	}
	if rc.TailscaleKey == "" && !rc.TailscaleConnectedOnce {
		// Never actually connected (interactive login never completed, or a
		// keyed setup that's never once succeeded) — auto-starting now would
		// either silently no-op or, for the key-free case, pop an
		// interactive browser login at boot with no human necessarily
		// present to approve it. Once TailscaleConnectedOnce is true, tsnet
		// usually reconnects from its persisted node identity in StateDir
		// without needing a fresh login, so this only gates the
		// never-connected case. If the persisted session has since gone
		// stale (revoked node, expired key) and a fresh login turns out to
		// be needed anyway, startTailscale's interactive=false below is the
		// actual safety net — it can't fully rule that out in advance.
		return
	}
	port := rc.Port
	// Must be bound to 0.0.0.0 before the tunnel comes up on launch, exactly
	// like the runtime-toggle path in SetTailscaleMode — a boot-time
	// auto-start that left the listener on 127.0.0.1 exposed every request
	// arriving through Tailscale/Funnel with no auth check from the moment
	// the app started.
	if err := a.ensureTailscaleWebServerBind(port); err != nil {
		logx.Printf("[tailscale] web server start: %v", err)
		return
	}

	var err error
	for attempt := 1; attempt <= startupTailscaleRetries; attempt++ {
		if err = a.startTailscale(port, false); err == nil || errors.Is(err, errTailscaleTurnedOff) {
			return
		}
		logx.Printf("[tailscale] auto-start attempt %d/%d failed: %v", attempt, startupTailscaleRetries, err)
		if attempt < startupTailscaleRetries {
			time.Sleep(startupTailscaleDelay)
		}
	}
	logx.Printf("[tailscale] auto-start gave up after %d attempts: %v", startupTailscaleRetries, err)
}
