// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"

	"memo/internal/config"
	"memo/internal/tunnel"
	"memo/internal/webserver"
)

// fakeTunnel stands in for a live Tailscale node.
type fakeTunnel struct {
	mu      sync.Mutex
	running bool
	starts  int
	url     string // "" = a public (Funnel) address
	onStart func()
}

func (f *fakeTunnel) Start(tunnel.TailscaleConfig) error {
	f.mu.Lock()
	f.running = true
	f.starts++
	f.mu.Unlock()
	if f.onStart != nil {
		f.onStart()
	}
	return nil
}

func (f *fakeTunnel) Stop() {
	f.mu.Lock()
	f.running = false
	f.mu.Unlock()
}

func (f *fakeTunnel) IsRunning() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

func (f *fakeTunnel) PublicURL() string {
	if !f.IsRunning() {
		return ""
	}
	if f.url != "" {
		return f.url
	}
	return "https://memo.example.ts.net"
}
func (f *fakeTunnel) IPURL() string     { return "" }
func (f *fakeTunnel) LastError() string { return "" }
func (f *fakeTunnel) AuthURL() string   { return "" }

// newRemoteSwitchTestApp is an App with a real config file and a real web
// server on this computer only, and a stand-in for the tunnel.
func newRemoteSwitchTestApp(t *testing.T) (*App, *fakeTunnel) {
	t.Helper()
	t.Setenv("MEMO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.RemoteAccess.TailscaleKey = "tskey-auth-test" // no browser login
	ft := &fakeTunnel{}
	a := &App{cfg: cfg, events: &eventRing{}, tailscaleTunnel: ft}
	ws := webserver.New(a)
	a.setWebServer(ws)
	if err := ws.StartHTTPWithAddr(0, "127.0.0.1"); err != nil {
		t.Fatalf("StartHTTPWithAddr: %v", err)
	}
	t.Cleanup(func() { _ = ws.Stop() })
	return a, ft
}

// startAgain is Memo after a restart: a new App with the saved settings.
func startAgain(t *testing.T, a *App) *App {
	t.Helper()
	a.stopNgrok()
	_ = a.getWebServer().Stop()
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	next := &App{cfg: cfg, events: &eventRing{}, tailscaleTunnel: &fakeTunnel{}}
	next.initSwarm()
	next.resumeRemoteAccess()
	t.Cleanup(next.stopNgrok)
	if err := next.StartWebServerHTTP(0); err != nil {
		t.Fatalf("StartWebServerHTTP: %v", err)
	}
	t.Cleanup(func() { _ = next.getWebServer().Stop() })
	return next
}

// fakeNgrok puts a program that only waits in the place of ngrok.
func fakeNgrok(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	bin := config.DataPath("binaries", runtime.GOOS, "ngrok")
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" != http ] || exec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// What opens and closes the network, for the tables below.
type netStep func(a *App) error

func byPerson(on bool) netStep { return func(a *App) error { return a.SetRemoteAccess(on, 0) } }

// Without a key no tunnel program starts, the network is opened all the same.
func byNgrok(on bool) netStep { return func(a *App) error { return a.SetNgrokMode(on, 0, "") } }

func byTailscale(on bool) netStep {
	return func(a *App) error { return a.SetTailscaleMode(on, "", "", false, 0) }
}

func byRoom(a *App) error { return a.openSwarmLAN(a.getWebServer().GetPort()) }

// TestRestart_OnlyThePersonsChoiceStaysOpen: a paired phone used to lose Memo at
// every restart, although nobody had turned remote access off.
func TestRestart_OnlyThePersonsChoiceStaysOpen(t *testing.T) {
	const closed, open = "127.0.0.1", "0.0.0.0"
	flag := func(a *App) error { return a.OpenNetwork(0) } // --lan
	left := func(a *App) error {
		return a.updateConfig(func(cfg *config.AppConfig) { cfg.RemoteAccess.Enabled = true })
	}

	for _, c := range []struct {
		name  string
		steps []netStep
		now   string
		after string
	}{
		{"the person opened it", []netStep{byPerson(true)}, open, open},
		{"the person turned it off again", []netStep{byPerson(true), byPerson(false)}, closed, closed},
		{"ngrok on and off, the person's network stays", []netStep{byPerson(true), byNgrok(true), byNgrok(false)}, open, open},
		{"Tailscale on and off, the person's network stays", []netStep{byPerson(true), byTailscale(true), byTailscale(false)}, open, open},
		{"a room beside the person's network", []netStep{byPerson(true), byRoom, (*App).closeSwarmLAN}, open, open},
		{"--lan for one run", []netStep{flag}, open, closed},
		{"a room", []netStep{byRoom}, open, closed},
		{"ngrok without a key", []netStep{byNgrok(true)}, open, closed},
		{"everything off closes the person's network too", []netStep{byPerson(true), byNgrok(true), byPerson(false)}, closed, closed},
		{"turned off, and later a tunnel", []netStep{byPerson(true), byPerson(false), byNgrok(true)}, open, closed},
		{"5.2 left it on after Tailscale was turned off", []netStep{left}, closed, closed},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newRemoteSwitchTestApp(t)
			for i, do := range c.steps {
				if err := do(a); err != nil {
					t.Fatalf("step %d: %v", i+1, err)
				}
			}
			if got := a.getWebServer().GetListenAddr(); got != c.now {
				t.Fatalf("before the restart: listening on %s, want %s", got, c.now)
			}
			next := startAgain(t, a)
			if got := next.getWebServer().GetListenAddr(); got != c.after {
				t.Errorf("after the restart: listening on %s, want %s; settings %+v", got, c.after, next.cfg.RemoteAccess)
			}
		})
	}
}

// TestSetRemoteAccess_OpenAlready: a phone is paired while a tunnel or a room has
// the network open. It must stay open for the phone when that ends, and nobody
// who is connected may notice the change.
func TestSetRemoteAccess_OpenAlready(t *testing.T) {
	for _, c := range []struct {
		name        string
		open, close netStep
	}{
		{"Tailscale", byTailscale(true), byTailscale(false)},
		{"Tailscale since the start", func(a *App) error {
			defer a.startupTailscale()
			return a.updateConfig(func(cfg *config.AppConfig) {
				cfg.RemoteAccess.Enabled, cfg.RemoteAccess.TunnelMode = true, "tailscale"
			})
		}, byTailscale(false)},
		{"a room", byRoom, (*App).closeSwarmLAN},
		{"ngrok that is not running", byNgrok(true), byNgrok(false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newRemoteSwitchTestApp(t)
			if err := c.open(a); err != nil {
				t.Fatal(err)
			}
			ws := a.getWebServer()
			if got := ws.GetListenAddr(); got != "0.0.0.0" {
				t.Fatalf("setup: listening on %s", got)
			}
			conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(ws.GetPort()))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			answers := bufio.NewReader(conn)
			ask := func() error {
				if _, err := conn.Write([]byte("GET /api/health HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")); err != nil {
					return err
				}
				resp, err := http.ReadResponse(answers, nil)
				if err != nil {
					return err
				}
				_, err = io.Copy(io.Discard, resp.Body)
				return err
			}
			if err := ask(); err != nil {
				t.Fatal(err)
			}

			if err := a.SetRemoteAccess(true, 0); err != nil {
				t.Fatal(err)
			}
			if err := ask(); err != nil {
				t.Errorf("the connection was lost: %v", err)
			}
			if err := c.close(a); err != nil {
				t.Fatal(err)
			}
			if got := ws.GetListenAddr(); got != "0.0.0.0" || !a.cfg.RemoteAccess.KeepOpen {
				t.Errorf("listening on %s, kept open %v: the phone is locked out", got, a.cfg.RemoteAccess.KeepOpen)
			}
		})
	}
}

// TestRestart_NgrokTurnedOffAfterwards: ngrok comes back after a restart. When it
// is turned off then, only a network that the person opened stays open.
func TestRestart_NgrokTurnedOffAfterwards(t *testing.T) {
	for _, c := range []struct {
		name string
		own  bool
		want string
	}{{"opened for ngrok", false, "127.0.0.1"}, {"the person's own network", true, "0.0.0.0"}} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newRemoteSwitchTestApp(t)
			fakeNgrok(t)
			if c.own {
				if err := a.SetRemoteAccess(true, 0); err != nil {
					t.Fatal(err)
				}
			}
			if err := a.SetNgrokMode(true, 0, "token"); err != nil {
				t.Fatal(err)
			}
			a = startAgain(t, a)
			if got := a.getWebServer().GetListenAddr(); !a.TunnelUp() || got != "0.0.0.0" {
				t.Fatalf("after the restart: tunnel up %v, listening on %s", a.TunnelUp(), got)
			}
			if err := a.SetNgrokMode(false, 0, ""); err != nil {
				t.Fatal(err)
			}
			if got := a.getWebServer().GetListenAddr(); a.TunnelUp() || got != c.want {
				t.Errorf("tunnel up %v, listening on %s, want %s", a.TunnelUp(), got, c.want)
			}
		})
	}
}

// TestOpenNetwork_BringsNoOldTunnelBack: 5.2 left the tunnels switched on in the
// settings when remote access was turned off. Somebody who pairs a phone later is
// told that Memo is not reachable from the internet.
func TestOpenNetwork_BringsNoOldTunnelBack(t *testing.T) {
	a, _ := newRemoteSwitchTestApp(t)
	fakeNgrok(t)
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		ra := &cfg.RemoteAccess
		ra.NgrokMode, ra.NgrokToken = true, "token"
		ra.TunnelMode, ra.TailscaleFunnel, ra.TailscaleConnectedOnce = "tailscale", true, true
	}); err != nil {
		t.Fatal(err)
	}
	a = startAgain(t, a)
	if err := a.SetRemoteAccess(true, 0); err != nil {
		t.Fatal(err)
	}
	if a.TunnelUp() {
		t.Error("opening the network started a tunnel")
	}
	a = startAgain(t, a)
	if a.TunnelUp() || a.tailscaleWanted() {
		t.Errorf("after the restart: tunnel up %v, Tailscale wanted %v", a.TunnelUp(), a.tailscaleWanted())
	}
	if got := a.getWebServer().GetListenAddr(); got != "0.0.0.0" {
		t.Errorf("after the restart: listening on %s, want the network", got)
	}
}

// TestTurnOff_StopsTheTunnelFirst: pressing "turn off" once left the public
// Tailscale address running, now without any login.
func TestTurnOff_StopsTheTunnelFirst(t *testing.T) {
	a, ft := newRemoteSwitchTestApp(t)
	ws := a.getWebServer()
	if err := a.SetTailscaleMode(true, "", "", true, ws.GetPort()); err != nil {
		t.Fatalf("SetTailscaleMode(true): %v", err)
	}
	if !ft.IsRunning() || ws.GetListenAddr() != "0.0.0.0" {
		t.Fatalf("setup: tunnel running %v, listening on %s", ft.IsRunning(), ws.GetListenAddr())
	}

	if err := a.SetRemoteAccess(false, 0); err != nil {
		t.Fatalf("SetRemoteAccess(false): %v", err)
	}
	if ft.IsRunning() {
		t.Error("the public tunnel is still running")
	}
	if got := ws.GetListenAddr(); got != "127.0.0.1" {
		t.Errorf("still listening on %s", got)
	}
	ra := a.cfg.RemoteAccess
	if ra.Enabled || ra.NgrokMode || ra.TunnelMode != "lan" {
		t.Errorf("settings still open something at the next start: %+v", ra)
	}

	// Opening to the network later must not bring the public address back.
	if err := a.SetRemoteAccess(true, 0); err != nil {
		t.Fatalf("SetRemoteAccess(true): %v", err)
	}
	if ft.starts != 1 {
		t.Errorf("the tunnel was started %d times, want 1", ft.starts)
	}
}

// TestTurnOff_AttackerStaysOut asks the running server, as a tunnel would.
func TestTurnOff_AttackerStaysOut(t *testing.T) {
	a, _ := newRemoteSwitchTestApp(t)
	ws := a.getWebServer()
	get := func(headers map[string]string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(ws.GetPort())+"/api/remote-access/devices", nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, h := range []string{"X-Forwarded-For", "Tailscale-User-Login", "X-Memo-Tunnel"} {
		if got := get(map[string]string{h: "100.64.0.9"}); got != http.StatusUnauthorized {
			t.Errorf("relayed with %s: status %d, want 401", h, got)
		}
	}
	if got := get(nil); got != http.StatusOK {
		t.Errorf("the app on this computer: status %d, want 200", got)
	}
}

func TestStopTailscale_ReturnsToWhatWasOpenBefore(t *testing.T) {
	for _, c := range []struct {
		name      string
		lanBefore bool
		want      string
	}{
		{"opened only for the tunnel", false, "127.0.0.1"},
		{"network access was the person's own choice", true, "0.0.0.0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, ft := newRemoteSwitchTestApp(t)
			ws := a.getWebServer()
			if c.lanBefore {
				if err := a.SetRemoteAccess(true, 0); err != nil {
					t.Fatalf("SetRemoteAccess(true): %v", err)
				}
			}
			if err := a.SetTailscaleMode(true, "", "", false, 0); err != nil {
				t.Fatalf("SetTailscaleMode(true): %v", err)
			}
			if err := a.SetTailscaleMode(false, "", "", false, 0); err != nil {
				t.Fatalf("SetTailscaleMode(false): %v", err)
			}
			if ft.IsRunning() {
				t.Error("tunnel still running")
			}
			if got := ws.GetListenAddr(); got != c.want {
				t.Errorf("listening on %s, want %s", got, c.want)
			}
			if got := a.cfg.RemoteAccess.Enabled; got != c.lanBefore {
				t.Errorf("remote access enabled = %v, want %v", got, c.lanBefore)
			}
		})
	}
}

// TestStartTailscale_TurnedOffMeanwhile: a login in the browser can take
// minutes. Remote access switched off during that time must stay off.
func TestStartTailscale_TurnedOffMeanwhile(t *testing.T) {
	a, ft := newRemoteSwitchTestApp(t)
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Enabled = true
		cfg.RemoteAccess.TunnelMode = "tailscale"
	}); err != nil {
		t.Fatal(err)
	}
	ft.onStart = func() {
		if err := a.SetRemoteAccess(false, 0); err != nil {
			t.Errorf("SetRemoteAccess(false): %v", err)
		}
		ft.mu.Lock() // the login completes after the switch was turned off
		ft.running = true
		ft.mu.Unlock()
	}
	if err := a.startTailscale(0, false); err == nil {
		t.Error("startTailscale reported success for a tunnel nobody wants any more")
	}
	if ft.IsRunning() {
		t.Error("the tunnel came up after remote access was turned off")
	}
}

func TestTunnel_NeedsALogin(t *testing.T) {
	a, ft := newRemoteSwitchTestApp(t)
	a.cfg.RemoteAccess.AuthMode = "none"
	if err := a.SetTailscaleMode(true, "", "", true, 0); err == nil {
		t.Error("Tailscale was opened with sign-in switched off")
	}
	if err := a.SetNgrokMode(true, 0, "token"); err == nil {
		t.Error("ngrok was opened with sign-in switched off")
	}
	if ft.starts != 0 || a.cfg.RemoteAccess.Enabled {
		t.Errorf("something was opened anyway: starts=%d enabled=%v", ft.starts, a.cfg.RemoteAccess.Enabled)
	}
}

// newTailscaleBindTestApp builds a minimal App wired to a real
// webserver.Server (real net.Listen, no mocking) without going through the
// full Startup() sequence — ensureTailscaleWebServerBind only touches the
// web server's bind state, so it doesn't need memory/providers/etc.
// initialized.
func newTailscaleBindTestApp(t *testing.T) *App {
	t.Helper()
	a := &App{cfg: &config.AppConfig{}}
	a.setWebServer(webserver.New(a))
	return a
}

// TestEnsureTailscaleWebServerBind_RebindsFromLoopback is the regression
// test for the P0 Tailscale/Funnel auth-bypass finding: before the fix,
// SetTailscaleMode/startupTailscale left (or put) the web server on
// 127.0.0.1 while a Tailscale tunnel reverse-proxied real tailnet/Funnel
// traffic to it — and remoteAuthOK (server.go) skips its auth check
// entirely whenever the listener isn't bound to 0.0.0.0, so every request
// arriving through the tunnel bypassed auth regardless of AuthMode.
func TestEnsureTailscaleWebServerBind_RebindsFromLoopback(t *testing.T) {
	a := newTailscaleBindTestApp(t)
	ws := a.getWebServer()
	if err := ws.StartHTTPWithAddr(0, "127.0.0.1"); err != nil {
		t.Fatalf("StartHTTPWithAddr(127.0.0.1): %v", err)
	}
	t.Cleanup(func() { _ = ws.Stop() })

	if got := ws.GetListenAddr(); got != "127.0.0.1" {
		t.Fatalf("sanity check failed: listen addr = %q, want 127.0.0.1", got)
	}

	if err := a.ensureTailscaleWebServerBind(ws.GetPort()); err != nil {
		t.Fatalf("ensureTailscaleWebServerBind: %v", err)
	}

	if got := ws.GetListenAddr(); got != "0.0.0.0" {
		t.Fatalf("listen addr after ensureTailscaleWebServerBind = %q, want 0.0.0.0 — "+
			"a Tailscale/Funnel tunnel reverse-proxying here would bypass auth entirely", got)
	}
	if !ws.IsRunning() {
		t.Fatal("web server not running after rebind")
	}
}

// TestEnsureTailscaleWebServerBind_NoOpWhenAlreadyCorrect confirms a server
// already bound to 0.0.0.0 is left alone (no unnecessary stop/restart, which
// would drop any in-flight connections).
func TestEnsureTailscaleWebServerBind_NoOpWhenAlreadyCorrect(t *testing.T) {
	a := newTailscaleBindTestApp(t)
	ws := a.getWebServer()
	if err := ws.StartHTTPWithAddr(0, "0.0.0.0"); err != nil {
		t.Fatalf("StartHTTPWithAddr(0.0.0.0): %v", err)
	}
	t.Cleanup(func() { _ = ws.Stop() })
	port := ws.GetPort()

	if err := a.ensureTailscaleWebServerBind(port); err != nil {
		t.Fatalf("ensureTailscaleWebServerBind: %v", err)
	}
	if got := ws.GetListenAddr(); got != "0.0.0.0" {
		t.Fatalf("listen addr = %q, want 0.0.0.0", got)
	}
	if got := ws.GetPort(); got != port {
		t.Fatalf("port changed from %d to %d — server was needlessly restarted", port, got)
	}
}

// TestEnsureTailscaleWebServerBind_StartsFromStopped covers the boot-time
// path (startupTailscale), where the web server may not be running yet at
// all.
func TestEnsureTailscaleWebServerBind_StartsFromStopped(t *testing.T) {
	a := newTailscaleBindTestApp(t)
	ws := a.getWebServer()
	t.Cleanup(func() { _ = ws.Stop() })

	if err := a.ensureTailscaleWebServerBind(0); err != nil {
		t.Fatalf("ensureTailscaleWebServerBind: %v", err)
	}
	if !ws.IsRunning() {
		t.Fatal("web server not started")
	}
	if got := ws.GetListenAddr(); got != "0.0.0.0" {
		t.Fatalf("listen addr = %q, want 0.0.0.0", got)
	}
}

// TestEnsureTailscaleWebServerBind_NilWebServerIsNoop matches the
// pre-existing nil tolerance the callers relied on before this fix.
func TestEnsureTailscaleWebServerBind_NilWebServerIsNoop(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	if err := a.ensureTailscaleWebServerBind(12345); err != nil {
		t.Fatalf("ensureTailscaleWebServerBind with nil web server: %v", err)
	}
}

// TestRemoteAccessStatus_Reach: the status used to read "active" on every
// installation, because it asked whether the web server runs.
func TestRemoteAccessStatus_Reach(t *testing.T) {
	a, ft := newRemoteSwitchTestApp(t)
	check := func(when, reach string, networkOpen, canSignIn bool) {
		t.Helper()
		s := a.PeekRemoteAccessStatus().(RemoteAccessStatus)
		if s.Reach != reach || s.NetworkOpen != networkOpen || s.CanSignIn != canSignIn {
			t.Errorf("%s: reach %q, network open %v, can sign in %v; want %q, %v, %v",
				when, s.Reach, s.NetworkOpen, s.CanSignIn, reach, networkOpen, canSignIn)
		}
	}
	check("fresh installation", "local", false, false)

	if err := a.SetTailscaleMode(true, "", "", true, 0); err != nil {
		t.Fatal(err)
	}
	check("public Tailscale address, nobody paired", "internet", true, false)
	ft.url = "http://memo.example.ts.net:8090"
	check("Tailscale without Funnel", "tailnet", true, false)
	if err := a.SetTailscaleMode(false, "", "", false, 0); err != nil {
		t.Fatal(err)
	}
	check("Tailscale stopped", "local", false, false)

	if err := a.SetRemoteAccess(true, 0); err != nil {
		t.Fatal(err)
	}
	check("network access", "network", true, true) // a first device was paired
	if err := a.SetRemoteAccess(false, 0); err != nil {
		t.Fatal(err)
	}
	check("turned off", "local", false, true)
}
