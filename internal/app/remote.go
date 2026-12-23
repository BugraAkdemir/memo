package app

import (
	"fmt"
	"memo/internal/logx"

	"memo/internal/config"
	"memo/internal/ngrok"
)

// RemoteAccessStatus holds the current remote access configuration and state.
type RemoteAccessStatus struct {
	Enabled   bool     `json:"enabled"`
	Port      int      `json:"port"`
	Running   bool     `json:"running"`
	Addresses []string `json:"addresses"`
	// Token is populated only immediately after a brand new device token
	// was minted by this exact call (see SetRemoteAccess's auto-provision
	// of a first device, and pendingDeviceToken) — empty on every other
	// GET. This is the caller's one and only chance to learn a freshly
	// generated plaintext token; only a hash is ever persisted afterward.
	Token    string `json:"token"`
	AuthMode string `json:"auth_mode"`
	Username string `json:"username"`
	// AuthWarning is non-empty exactly when AuthMode is "none" and remote
	// access is enabled — see the assignment at the bottom of
	// GetRemoteAccessStatus for why this is computed once here rather than
	// left to every caller to re-derive.
	AuthWarning string `json:"auth_warning,omitempty"`
	// TransportWarning is non-empty exactly when remote access is enabled —
	// see GetRemoteAccessStatus's assignment. SetRemoteAccess always binds
	// the web server to 0.0.0.0 whenever Enabled (never behind TLS: no
	// caller of internal/webserver's StartHTTPWithAddr ever sets a
	// TLSConfig), so passwords, device tokens, and every request/response
	// body cross the LAN in plain HTTP regardless of AuthMode or whether
	// ngrok/Tailscale is also configured — a tunnel only encrypts the leg
	// between the tunnel provider and a remote client, not the LAN segment
	// itself, so this is a distinct, independent warning from AuthWarning
	// above (a strong password doesn't stop LAN packet sniffing).
	TransportWarning string `json:"transport_warning,omitempty"`
	NgrokMode   bool   `json:"ngrok_mode"`
	NgrokToken  string `json:"ngrok_token"`
	NgrokURL    string `json:"ngrok_url"`
	NgrokError  string `json:"ngrok_error"`

	TunnelMode        string `json:"tunnel_mode"`
	TailscaleHostname string `json:"tailscale_hostname"`
	TailscaleFunnel   bool   `json:"tailscale_funnel"`
	TailscaleURL      string `json:"tailscale_url"`
	TailscaleIP       string `json:"tailscale_ip"`
	TailscaleError    string `json:"tailscale_error"`
	TailscaleRunning  bool   `json:"tailscale_running"`
	TailscaleAuthURL  string `json:"tailscale_auth_url"` // set while an interactive login awaits browser approval

	Beta bool `json:"beta"`
}

// GetRemoteAccessStatus returns the current state of the remote access
// server, handing over (and clearing) a freshly minted device token if one
// is pending — see RemoteAccessStatus.Token.
func (a *App) GetRemoteAccessStatus() interface{} {
	return a.remoteAccessStatus(true)
}

// PeekRemoteAccessStatus is GetRemoteAccessStatus without taking the pending
// device token: for callers that must not be given it (a non-admin account)
// and must not make it vanish before the admin who asked for it reads it.
func (a *App) PeekRemoteAccessStatus() interface{} {
	return a.remoteAccessStatus(false)
}

func (a *App) remoteAccessStatus(takePending bool) RemoteAccessStatus {
	var pendingToken string
	if takePending {
		a.remoteDevicesMu.Lock()
		pendingToken = a.pendingDeviceToken
		a.pendingDeviceToken = ""
		a.remoteDevicesMu.Unlock()
	}

	status := RemoteAccessStatus{
		Enabled:           a.cfg.RemoteAccess.Enabled,
		Port:              a.cfg.RemoteAccess.Port,
		Token:             pendingToken,
		AuthMode:          a.cfg.RemoteAccess.AuthMode,
		Username:          a.cfg.RemoteAccess.Username,
		NgrokMode:         a.cfg.RemoteAccess.NgrokMode,
		NgrokToken:        a.cfg.RemoteAccess.NgrokToken,
		TunnelMode:        a.cfg.RemoteAccess.TunnelMode,
		TailscaleHostname: a.cfg.RemoteAccess.TailscaleHostname,
		TailscaleFunnel:   a.cfg.RemoteAccess.TailscaleFunnel,
		Beta:              a.cfg.Beta,
	}
	if ws := a.getWebServer(); ws != nil {
		status.Running = ws.IsRunning()
		status.Addresses = ws.GetAddresses()
	}
	if a.ngrokServer != nil {
		if a.ngrokServer.IsRunning() {
			if url := a.ngrokServer.PublicURL(); url != "" {
				status.NgrokURL = url
				status.Addresses = append(status.Addresses, url)
			}
		}
		if err := a.ngrokServer.LastError(); err != "" {
			status.NgrokError = err
		}
	}
	if a.tailscaleTunnel != nil {
		status.TailscaleRunning = a.tailscaleTunnel.IsRunning()
		if url := a.tailscaleTunnel.PublicURL(); url != "" {
			status.TailscaleURL = url
			status.Addresses = append(status.Addresses, url)
		}
		if ip := a.tailscaleTunnel.IPURL(); ip != "" {
			status.TailscaleIP = ip
			status.Addresses = append(status.Addresses, ip)
		}
		if err := a.tailscaleTunnel.LastError(); err != "" {
			status.TailscaleError = err
		}
		status.TailscaleAuthURL = a.tailscaleTunnel.AuthURL()
	}
	if status.Enabled && status.AuthMode == "none" {
		// Surfaced here (not just the --lan CLI startup log) so any
		// client polling this status — Settings' Remote Access tab in
		// particular — can render an impossible-to-miss warning without
		// each one having to duplicate "AuthMode == none" as its own
		// trigger condition.
		status.AuthWarning = "AUTH DISABLED — this server accepts requests from this network/tunnel with no credential at all."
	}
	if status.Enabled {
		// See TransportWarning's doc comment — this is unconditional on
		// Enabled (not gated on tunnel mode), since the underlying LAN bind
		// is plain HTTP either way.
		status.TransportWarning = "UNENCRYPTED — this connection is plain HTTP, not HTTPS."
	}
	return status
}

// SetRemoteAccess enables or disables remote access and restarts the web server.
func (a *App) SetRemoteAccess(enabled bool, port int) error {
	ws := a.getWebServer()
	if ws == nil {
		return fmt.Errorf("server not initialized")
	}
	// Whoever calls this decides about the network; openSwarmLAN notes afterwards
	// that it was only for a room.
	a.forgetSwarmLAN()

	// Skip no-op only when listen state already matches the request. If remote
	// is "enabled" but still bound to 127.0.0.1 (failed rebind, race with
	// Shutdown), fall through and try again — Swarm LAN join depends on this.
	if enabled == a.remoteAccessEnabled && ws.GetPort() == port && a.cfg.RemoteAccess.NgrokMode == (a.ngrokServer != nil) {
		if !enabled || ws.GetListenAddr() == "0.0.0.0" {
			return nil
		}
	}

	a.remoteAccessEnabled = enabled
	a.cfgMu.Lock()
	a.cfg.RemoteAccess.Enabled = enabled
	a.cfg.RemoteAccess.Port = port
	a.cfgMu.Unlock()

	// Auto-provision a first device the same way the old single shared
	// token used to be generated on first enable — but only when the
	// configured mode actually checks device tokens; auto-minting one
	// under "password" mode (where it's never even checked) would be
	// misleading. CreateRemoteDevice persists its own save; the plaintext
	// is stashed for GetRemoteAccessStatus's next call to surface exactly
	// once (see RemoteAccessStatus.Token's doc comment), matching the
	// pre-Faz-2 "PUT is the caller's one chance to learn the token" flow.
	mode := a.cfg.RemoteAccess.AuthMode
	if enabled && len(a.cfg.RemoteAccess.Devices) == 0 && (mode == "token" || mode == "token_password") {
		if tok, err := a.CreateRemoteDevice("Varsayılan"); err != nil {
			logx.Printf("remote_auth: failed to auto-provision default device: %v", err)
		} else {
			a.remoteDevicesMu.Lock()
			a.pendingDeviceToken = tok
			a.remoteDevicesMu.Unlock()
		}
	}

	if enabled && a.cfg.RemoteAccess.NgrokMode && a.cfg.RemoteAccess.NgrokToken != "" {
		if a.ngrokServer != nil {
			a.ngrokServer.Stop()
		}
		binPath, err := ngrok.Install(config.DataDir())
		if err != nil {
			logx.Printf("[ngrok] Install error: %v", err)
		} else {
			mgr := ngrok.NewManager(binPath)
			if err := mgr.Start(port, a.cfg.RemoteAccess.NgrokToken); err != nil {
				logx.Printf("[ngrok] Start error: %v", err)
			} else {
				a.ngrokServer = mgr
			}
		}
	} else if !enabled && a.ngrokServer != nil {
		a.ngrokServer.Stop()
		a.ngrokServer = nil
	}

	if err := a.saveConfig(); err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	if err := ws.Stop(); err != nil {
		logx.Printf("Error stopping server: %v", err)
	}
	addr := "127.0.0.1"
	if enabled {
		addr = "0.0.0.0"
	}
	return ws.StartHTTPWithAddr(port, addr)
}

// SetNgrokMode configures ngrok tunnelling and optionally restarts remote access.
func (a *App) SetNgrokMode(enabled bool, port int, ngrokToken string) error {
	a.cfgMu.Lock()
	a.cfg.RemoteAccess.NgrokMode = enabled
	if ngrokToken != "" {
		a.cfg.RemoteAccess.NgrokToken = ngrokToken
	}
	a.cfgMu.Unlock()

	if !enabled && a.ngrokServer != nil {
		a.ngrokServer.Stop()
		a.ngrokServer = nil
	}

	return a.SetRemoteAccess(enabled, port)
}

// GetListenAddr returns the current listen address of the web server.
func (a *App) GetListenAddr() string {
	if ws := a.getWebServer(); ws != nil {
		return ws.GetListenAddr()
	}
	return "127.0.0.1"
}

// SetListenAddr changes the listen address of the web server.
func (a *App) SetListenAddr(addr string) {
	if ws := a.getWebServer(); ws != nil {
		ws.SetListenAddr(addr)
	}
}

// SetNgrokAutoStart sets whether ngrok should start automatically on app launch.
func (a *App) SetNgrokAutoStart(autoStart bool) {
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.NgrokAutoStart = autoStart
	}); err != nil {
		logx.Printf("WARN: save config: %v", err)
	}
}

