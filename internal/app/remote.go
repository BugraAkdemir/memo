package app

import (
	"errors"
	"fmt"
	"memo/internal/logx"
	"strings"

	"memo/internal/apierr"
	"memo/internal/config"
	"memo/internal/ngrok"
	"memo/internal/webserver"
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
	NgrokMode        bool   `json:"ngrok_mode"`
	NgrokToken       string `json:"ngrok_token"`
	NgrokURL         string `json:"ngrok_url"`
	NgrokError       string `json:"ngrok_error"`

	TunnelMode        string `json:"tunnel_mode"`
	TailscaleHostname string `json:"tailscale_hostname"`
	TailscaleFunnel   bool   `json:"tailscale_funnel"`
	TailscaleURL      string `json:"tailscale_url"`
	TailscaleIP       string `json:"tailscale_ip"`
	TailscaleError    string `json:"tailscale_error"`
	TailscaleRunning  bool   `json:"tailscale_running"`
	TailscaleAuthURL  string `json:"tailscale_auth_url"` // set while an interactive login awaits browser approval

	Beta bool `json:"beta"`

	// Reach says who can reach Memo right now, from what is actually open and
	// not from the switches: "local" (only this computer), "network" (devices
	// on this network), "tailnet" (the person's Tailscale devices) or
	// "internet" (anyone who knows the address gets to the sign-in). A wider
	// one includes the narrower ones that NetworkOpen tells apart.
	Reach string `json:"reach"`
	// NetworkOpen reports whether the web server listens beyond this computer.
	NetworkOpen bool `json:"network_open"`
	// CanSignIn is false while nobody outside could get in: sign-in is asked
	// for, but there is no device token or password yet that would pass.
	CanSignIn bool `json:"can_sign_in"`
	// SetupCode is the code another device has to type to create the first
	// account (App.SetupCode); empty once there is one. Masked for a caller
	// that is not an admin (redactSecrets).
	SetupCode string `json:"setup_code,omitempty"`
}

// The values of RemoteAccessStatus.Reach.
const (
	reachLocal    = "local"
	reachNetwork  = "network"
	reachTailnet  = "tailnet"
	reachInternet = "internet"
)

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
	if mgr := a.currentNgrok(); mgr != nil {
		if mgr.IsRunning() {
			if url := mgr.PublicURL(); url != "" {
				status.NgrokURL = url
				status.Addresses = append(status.Addresses, url)
			}
		}
		if err := mgr.LastError(); err != "" {
			status.NgrokError = err
		}
	}
	if ts := a.currentTailscale(); ts != nil {
		status.TailscaleRunning = ts.IsRunning()
		if url := ts.PublicURL(); url != "" {
			status.TailscaleURL = url
			status.Addresses = append(status.Addresses, url)
		}
		if ip := ts.IPURL(); ip != "" {
			status.TailscaleIP = ip
			status.Addresses = append(status.Addresses, ip)
		}
		if err := ts.LastError(); err != "" {
			status.TailscaleError = err
		}
		status.TailscaleAuthURL = ts.AuthURL()
	}
	status.NetworkOpen = !a.networkClosed()
	switch {
	case status.NgrokURL != "" || (status.TailscaleRunning && strings.HasPrefix(status.TailscaleURL, "https://")):
		status.Reach = reachInternet
	case status.TailscaleRunning:
		status.Reach = reachTailnet
	case status.NetworkOpen:
		status.Reach = reachNetwork
	default:
		status.Reach = reachLocal
	}
	status.CanSignIn = a.canSignInRemotely()
	status.SetupCode = a.SetupCode()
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

// SetRemoteAccess does what a person asked for: it opens Memo to the network,
// and that also holds after a restart (KeepOpen), or closes it again. Closing
// means every way in: the tunnels go down first (a tunnel left running keeps its
// public address and forwards to whatever the web server listens on), then the
// web server goes back to this computer only.
func (a *App) SetRemoteAccess(enabled bool, port int) error {
	if enabled {
		if err := a.OpenNetwork(port); err != nil {
			return err
		}
		if err := a.updateConfig(func(cfg *config.AppConfig) {
			cfg.RemoteAccess.KeepOpen = cfg.RemoteAccess.Enabled // unless it was turned off meanwhile
		}); err != nil {
			return fmt.Errorf("save config: %w", err)
		}
		return nil
	}
	ws := a.getWebServer()
	if ws == nil {
		return fmt.Errorf("server not initialized")
	}
	if port <= 0 {
		port = ws.GetPort()
	}
	a.forgetSwarmLAN()
	return a.closeRemoteAccess(ws, port)
}

// OpenNetwork opens Memo to the network for this run: --lan or a Swarm room needs
// it. It does not note that the person wants it open; SetRemoteAccess does.
func (a *App) OpenNetwork(port int) error {
	// Whoever calls this decides about the network. A room that only needs it
	// notes afterwards that it opened it.
	a.forgetSwarmLAN()
	a.setTunnelOpenedLAN(false)
	return a.openNetwork(port, false)
}

// openNetwork makes the web server listen on the network, with the ngrok tunnel
// up first when that is what was switched on.
func (a *App) openNetwork(port int, withNgrok bool) error {
	ws := a.getWebServer()
	if ws == nil {
		return fmt.Errorf("server not initialized")
	}
	if port <= 0 {
		// A client that only wants the switch flipped need not know the port;
		// 0 would move the server to a random one.
		port = ws.GetPort()
	}

	// Open already, for whatever reason: a rebind would only cut connections.
	// What counts is the listen state. If remote is "enabled" but still bound to
	// 127.0.0.1 (failed rebind, race with Shutdown), fall through and try again —
	// Swarm LAN join depends on this.
	if ws.IsRunning() && ws.GetPort() == port && ws.GetListenAddr() == "0.0.0.0" &&
		(!withNgrok || a.currentNgrok() != nil) {
		a.logSetupCode() // --lan, and open since the start
		return nil
	}

	a.remoteAccessEnabled = true
	a.cfgMu.Lock()
	a.cfg.RemoteAccess.Enabled = true
	a.cfg.RemoteAccess.Port = port
	a.cfgMu.Unlock()

	a.provisionFirstDevice()

	if withNgrok && a.cfg.RemoteAccess.NgrokToken != "" {
		a.startNgrok(port, a.cfg.RemoteAccess.NgrokToken)
	}

	if err := a.saveConfig(); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	// Turned off while the settings were saved or ngrok was downloaded: whoever
	// did that found the network still closed and had nothing to close.
	if !a.networkWanted() || withNgrok && !a.ngrokWanted() {
		return nil
	}
	if err := rebindWebServer(ws, port, "0.0.0.0"); err != nil {
		return err
	}
	a.logSetupCode()
	return nil
}

// logSetupCode writes the setup code into the log: whoever has a server without a
// screen reads it there. The code of the run before is not valid any more.
func (a *App) logSetupCode() {
	if code := a.SetupCode(); code != "" {
		logx.Printf("remote_auth: no account yet. To create it from another device, open Memo there and type this setup code: %s", code)
	}
}

// closeRemoteAccess is SetRemoteAccess(false). A failed config save is
// reported, but only after the doors are shut.
func (a *App) closeRemoteAccess(ws *webserver.Server, port int) error {
	a.remoteAccessEnabled = false
	// Before the tunnels are stopped: one that is just coming up looks here
	// whether it is still wanted (ngrokWanted, tailscaleWanted).
	saveErr := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Enabled = false
		cfg.RemoteAccess.KeepOpen = false
		cfg.RemoteAccess.Port = port
		// Otherwise the next "open to my network" would silently bring a
		// public address back with it, now or at the next start.
		cfg.RemoteAccess.NgrokMode = false
		cfg.RemoteAccess.TunnelMode = "lan"
	})
	a.stopTailscale()
	a.stopNgrok()
	a.setTunnelOpenedLAN(false)
	ws.CloseOtherDevices()
	if !ws.IsRunning() || ws.GetPort() != port || ws.GetListenAddr() != "127.0.0.1" {
		if err := rebindWebServer(ws, port, "127.0.0.1"); err != nil {
			return err
		}
	}
	if saveErr != nil {
		return fmt.Errorf("save config: %w", saveErr)
	}
	return nil
}

func rebindWebServer(ws *webserver.Server, port int, addr string) error {
	if err := ws.Stop(); err != nil {
		logx.Printf("Error stopping server: %v", err)
	}
	return ws.StartHTTPWithAddr(port, addr)
}

// resumeRemoteAccess decides at launch what is open again: the network if the
// person opened it (KeepOpen), and the ngrok tunnel. The web server starts later
// and goes by remoteAccessEnabled; Tailscale follows it (startupTailscale).
// Enabled alone opens nothing, because 5.2 left it on after Tailscale was
// turned off.
func (a *App) resumeRemoteAccess() {
	settings := func() config.RemoteAccessConfig {
		a.cfgMu.RLock()
		defer a.cfgMu.RUnlock()
		return a.cfg.RemoteAccess
	}
	ra := settings()
	if !ra.Enabled {
		if ra.NgrokMode || ra.TunnelMode == "tailscale" {
			// 5.2 also left the tunnels noted as on when everything was turned
			// off. Opening the network must not bring a public address back.
			if err := a.updateConfig(func(cfg *config.AppConfig) {
				cfg.RemoteAccess.NgrokMode = false
				cfg.RemoteAccess.TunnelMode = "lan"
			}); err != nil {
				logx.Printf("WARN: save config: %v", err)
			}
		}
		return
	}
	if ra.NgrokMode && ra.NgrokToken != "" {
		a.setTunnelOpenedLAN(!ra.KeepOpen)
		a.startNgrok(ra.Port, ra.NgrokToken)
		ra = settings() // the download may have taken minutes
	}
	a.remoteAccessEnabled = ra.Enabled && (ra.KeepOpen || ra.NgrokMode && ra.NgrokToken != "")
}

// provisionFirstDevice creates a first device token when remote access opens
// and nobody could sign in otherwise — but only when the configured mode
// actually checks device tokens; minting one under "password" mode (where it
// is never even checked) would be misleading. CreateRemoteDevice persists its
// own save; the plaintext is stashed for GetRemoteAccessStatus's next call to
// surface exactly once (see RemoteAccessStatus.Token's doc comment).
func (a *App) provisionFirstDevice() {
	mode := a.cfg.RemoteAccess.AuthMode
	if len(a.cfg.RemoteAccess.Devices) > 0 || (mode != "token" && mode != "token_password") {
		return
	}
	tok, err := a.CreateRemoteDevice(a.t("İlk cihaz", "First device"))
	if err != nil {
		logx.Printf("remote_auth: failed to auto-provision default device: %v", err)
		return
	}
	a.remoteDevicesMu.Lock()
	a.pendingDeviceToken = tok
	a.remoteDevicesMu.Unlock()
}

// SetNgrokMode turns the ngrok tunnel on or off. Turning it off closes the
// network listener too, unless another tunnel or the person's own choice of
// network access still needs it.
func (a *App) SetNgrokMode(enabled bool, port int, ngrokToken string) error {
	if enabled {
		if err := a.requireLoginForTunnel(); err != nil {
			return err
		}
	}
	a.cfgMu.Lock()
	a.cfg.RemoteAccess.NgrokMode = enabled
	if ngrokToken != "" {
		a.cfg.RemoteAccess.NgrokToken = ngrokToken
	}
	a.cfgMu.Unlock()

	if !enabled {
		return a.closeAfterTunnel(a.stopNgrok, port)
	}
	// Noted before the download: ngrok can be turned off while that runs.
	a.setTunnelOpenedLAN(a.networkClosed() || a.isTunnelOpenedLAN() || a.roomOpenedLAN())
	a.forgetSwarmLAN() // the tunnel closes it from now on, also after the room
	return a.openNetwork(port, true)
}

// closeAfterTunnel stops one tunnel and returns the network listener to what
// it was before a tunnel was switched on.
func (a *App) closeAfterTunnel(stop func(), port int) error {
	stop()
	if a.isTunnelOpenedLAN() && !a.TunnelUp() {
		if !a.roomIsOpen() {
			return a.SetRemoteAccess(false, port)
		}
		// The room still needs the network; it is closed together with it.
		a.setTunnelOpenedLAN(false)
		if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.Swarm.OpenedLAN = true }); err != nil {
			return fmt.Errorf("save config: %w", err)
		}
		return nil
	}
	if err := a.saveConfig(); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// requireLoginForTunnel refuses to publish Memo while signing in is switched
// off. The web server would not honour that mode for tunnel visitors anyway
// (webserver.authModeFor); saying so here beats a public address on which
// nobody, the owner included, gets in.
func (a *App) requireLoginForTunnel() error {
	if a.GetRemoteAuthMode() != "none" {
		return nil
	}
	return apierr.New(apierr.LoginRequiredForTunnel, errors.New(a.t(
		"Memo internete şifresiz açılmaz. Önce Uzaktan Erişim'de giriş yöntemi olarak cihaz anahtarı veya şifre seç.",
		"Memo is not opened to the internet without a login. First choose device token or password as the sign-in method in Remote Access.",
	)))
}

// canSignInRemotely reports whether any credential exists that the configured
// auth mode accepts.
func (a *App) canSignInRemotely() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	ra := a.cfg.RemoteAccess
	device := len(ra.Devices) > 0
	password := len(ra.Accounts) > 0 || (ra.Username != "" && ra.PasswordHash != "")
	switch ra.AuthMode {
	case "none":
		return true
	case "token":
		return device
	case "password":
		return password
	default:
		return device || password
	}
}

// networkClosed reports whether the web server can only be reached from this
// computer right now.
func (a *App) networkClosed() bool {
	ws := a.getWebServer()
	return ws == nil || !ws.IsRunning() || ws.GetListenAddr() == "127.0.0.1"
}

func (a *App) setTunnelOpenedLAN(v bool) {
	a.tunnelMu.Lock()
	a.tunnelOpenedLAN = v
	a.tunnelMu.Unlock()
}

func (a *App) isTunnelOpenedLAN() bool {
	a.tunnelMu.Lock()
	defer a.tunnelMu.Unlock()
	return a.tunnelOpenedLAN
}

// networkWanted reports whether the settings still ask for an open network.
func (a *App) networkWanted() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.RemoteAccess.Enabled
}

// ngrokWanted reports whether the settings still ask for the ngrok tunnel. Its
// first start downloads the program, which can take minutes, and remote access
// can be turned off meanwhile.
func (a *App) ngrokWanted() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.RemoteAccess.Enabled && a.cfg.RemoteAccess.NgrokMode
}

var installNgrok = ngrok.Install // replaced in tests

// startNgrok replaces a running ngrok tunnel with a new one. Failures are
// logged; the status shows that no ngrok address exists.
func (a *App) startNgrok(port int, token string) {
	a.stopNgrok()
	binPath, err := installNgrok(config.DataDir())
	if err != nil {
		logx.Printf("[ngrok] Install error: %v", err)
		return
	}
	if !a.ngrokWanted() {
		return
	}
	mgr := ngrok.NewManager(binPath)
	if err := mgr.Start(port, token); err != nil {
		logx.Printf("[ngrok] Start error: %v", err)
		return
	}
	a.replaceNgrok(mgr)
	if !a.ngrokWanted() {
		a.stopNgrok()
	}
}

// stopNgrok tears the ngrok tunnel down if there is one.
func (a *App) stopNgrok() { a.replaceNgrok(nil) }

// replaceNgrok makes mgr the ngrok tunnel and stops the one there was. That can
// also be the one of a second start that was faster: forgotten, it would stay up
// after remote access is turned off.
func (a *App) replaceNgrok(mgr *ngrok.Manager) {
	a.tunnelMu.Lock()
	old := a.ngrokServer
	a.ngrokServer = mgr
	a.tunnelMu.Unlock()
	if old == nil {
		return
	}
	if err := old.Stop(); err != nil {
		logx.Printf("[ngrok] Stop error: %v", err)
	}
}

func (a *App) currentNgrok() *ngrok.Manager {
	a.tunnelMu.Lock()
	defer a.tunnelMu.Unlock()
	return a.ngrokServer
}

// TunnelUp reports whether Memo itself keeps a tunnel open right now. The web
// server asks it for every request that a proxy relayed (viaMemoTunnel).
func (a *App) TunnelUp() bool {
	if mgr := a.currentNgrok(); mgr != nil && mgr.IsRunning() {
		return true
	}
	ts := a.currentTailscale()
	return ts != nil && ts.IsRunning()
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
