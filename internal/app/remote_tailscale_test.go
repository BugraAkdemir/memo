// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/ngrok"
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
	onStop  func()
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
	if do := f.onStop; do != nil {
		f.onStop = nil
		do()
	}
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

// fakeNgrok puts a program that only waits in the place of ngrok, at bin. running
// tells how many of them there are.
func fakeNgrok(t *testing.T) (bin string, running func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	bin = config.DataPath("binaries", runtime.GOOS, "ngrok")
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	// The first call only stores the key; it waits while there is a file ".wait".
	script := `#!/bin/sh
: > "$0.called"
if [ "$1" = http ]; then echo $$ >> "$0.pids"; exec sleep 60; fi
while [ -e "$0.wait" ]; do sleep 0.02; done
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, func() int {
		n := 0
		pids, _ := os.ReadFile(bin + ".pids")
		for _, line := range strings.Fields(string(pids)) {
			pid, _ := strconv.Atoi(line)
			if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.Signal(0)) == nil {
				n++
			}
		}
		return n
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
			if got := a.cfg.RemoteAccess.KeepOpen; got != (c.after == open) {
				t.Errorf("noted as the person's choice: %v", got)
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
				if _, err := conn.Write([]byte("GET /api/version HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")); err != nil {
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

// duringDownload runs do once while ngrok is downloaded.
func duringDownload(t *testing.T, do func()) {
	t.Helper()
	t.Cleanup(func() { installNgrok = ngrok.Install })
	installNgrok = func(dir string) (string, error) {
		installNgrok = ngrok.Install
		do()
		return ngrok.Install(dir)
	}
}

// TestNgrok_TurnedOffDuringTheDownload: the first start downloads ngrok, which
// can take minutes. What was turned off meanwhile must not come up at the end.
func TestNgrok_TurnedOffDuringTheDownload(t *testing.T) {
	const closed, open = "127.0.0.1", "0.0.0.0"
	for _, c := range []struct {
		name string
		own  bool // the person had opened the network before
		off  netStep
		want string
	}{
		{"remote access", false, byPerson(false), closed},
		{"only ngrok", false, byNgrok(false), closed},
		{"remote access, with the person's own network", true, byPerson(false), closed},
		{"only ngrok, with the person's own network", true, byNgrok(false), open},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newRemoteSwitchTestApp(t)
			bin, _ := fakeNgrok(t)
			t.Cleanup(a.stopNgrok)
			if c.own {
				if err := a.SetRemoteAccess(true, 0); err != nil {
					t.Fatal(err)
				}
			}
			duringDownload(t, func() {
				if err := c.off(a); err != nil {
					t.Errorf("turning off: %v", err)
				}
			})
			if err := a.SetNgrokMode(true, 0, "token"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(bin + ".called"); a.TunnelUp() || err == nil {
				t.Error("ngrok was started after it was turned off")
			}
			if got := a.getWebServer().GetListenAddr(); got != c.want {
				t.Errorf("listening on %s, want %s", got, c.want)
			}
			if ra := a.cfg.RemoteAccess; ra.Enabled != (c.want == open) || ra.NgrokMode {
				t.Errorf("settings: enabled %v, ngrok %v", ra.Enabled, ra.NgrokMode)
			}
		})
	}

	t.Run("at the start of Memo", func(t *testing.T) {
		a, _ := newRemoteSwitchTestApp(t)
		fakeNgrok(t)
		t.Cleanup(a.stopNgrok)
		set := func(on bool) {
			if err := a.updateConfig(func(cfg *config.AppConfig) {
				ra := &cfg.RemoteAccess
				ra.Enabled, ra.KeepOpen, ra.NgrokMode, ra.NgrokToken = on, on, on, "token"
			}); err != nil {
				t.Error(err)
			}
		}
		set(true)
		duringDownload(t, func() { set(false) })
		a.resumeRemoteAccess()
		if a.TunnelUp() || a.remoteAccessEnabled {
			t.Errorf("tunnel up %v, network opened %v", a.TunnelUp(), a.remoteAccessEnabled)
		}
	})
}

func TestNgrok_TurnedOffWhileItStarts(t *testing.T) {
	a, _ := newRemoteSwitchTestApp(t)
	bin, _ := fakeNgrok(t)
	t.Cleanup(a.stopNgrok)
	if err := os.WriteFile(bin+".wait", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.SetNgrokMode(true, 0, "token") }()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(bin + ".called"); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("ngrok was not started")
		}
	}
	if err := a.SetRemoteAccess(false, 0); err != nil {
		t.Error(err)
	}
	if err := os.Remove(bin + ".wait"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if got := a.getWebServer().GetListenAddr(); a.TunnelUp() || got != "127.0.0.1" {
		t.Errorf("tunnel up %v, listening on %s, want everything closed", a.TunnelUp(), got)
	}
}

// TestNgrok_TwoStartsAtOnce: the app gives up waiting after two minutes, and the
// person presses "start" again. Turning off must end both tunnels.
func TestNgrok_TwoStartsAtOnce(t *testing.T) {
	a, _ := newRemoteSwitchTestApp(t)
	_, running := fakeNgrok(t)
	t.Cleanup(a.stopNgrok)
	duringDownload(t, func() {
		if err := a.SetNgrokMode(true, 0, "token"); err != nil {
			t.Errorf("second start: %v", err)
		}
	})
	if err := a.SetNgrokMode(true, 0, "token"); err != nil {
		t.Fatal(err)
	}
	if !a.TunnelUp() {
		t.Fatal("setup: no tunnel")
	}
	if err := a.SetRemoteAccess(false, 0); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); running() > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d ngrok still running after remote access was turned off", running())
		}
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

// TestOpenNetwork_ShowsTheSetupCodeOfThisRun: a server with --lan is open already
// when it starts, once it was opened in the app too. Its log then had only the
// setup code of the run before, which is refused.
func TestOpenNetwork_ShowsTheSetupCodeOfThisRun(t *testing.T) {
	a, _ := newRemoteSwitchTestApp(t)
	if err := a.SetRemoteAccess(true, 0); err != nil {
		t.Fatal(err)
	}
	next := startAgain(t, a)
	if next.networkClosed() || next.setupCode != "" {
		t.Fatalf("setup: network closed %v, code %q", next.networkClosed(), next.setupCode)
	}
	if err := next.OpenNetwork(0); err != nil { // --lan
		t.Fatal(err)
	}
	if next.setupCode == "" { // it is made when it is shown for the first time
		t.Error("no setup code in the log")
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

// TestTurnOff_WhileTheNetworkOpens: whoever turns it off before it is open finds
// nothing to close. It opened all the same and stayed open until the restart.
func TestTurnOff_WhileTheNetworkOpens(t *testing.T) {
	a, _ := newRemoteSwitchTestApp(t)
	a.remoteDevicesMu.Lock() // opening waits here to make the first device key
	opened := make(chan error, 1)
	go func() { opened <- a.SetRemoteAccess(true, 0) }()
	for limit := time.Now().Add(5 * time.Second); !a.networkWanted(); time.Sleep(time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("setup: opening did not start")
		}
	}
	offErr := a.SetRemoteAccess(false, 0)
	a.remoteDevicesMu.Unlock()
	if err := <-opened; err != nil || offErr != nil {
		t.Fatalf("open: %v, turn off: %v", err, offErr)
	}
	if !a.networkClosed() {
		t.Error("the network is open although it was turned off")
	}
	if ra := a.cfg.RemoteAccess; ra.Enabled || ra.KeepOpen {
		t.Errorf("settings still open the network: enabled %v, keep open %v", ra.Enabled, ra.KeepOpen)
	}
}

// TestTurnOff_EndsWhatOtherDevicesHaveOpen: a phone kept receiving what it had
// opened before remote access was turned off. Somebody who does that from another
// device is still told that it worked.
func TestTurnOff_EndsWhatOtherDevicesHaveOpen(t *testing.T) {
	var phone atomic.Bool // whether a new connection counts as one of a phone
	real := webserver.ConnFromThisComputer
	webserver.ConnFromThisComputer = func(net.Conn) bool { return !phone.Load() }
	t.Cleanup(func() { webserver.ConnFromThisComputer = real })
	a, _ := newRemoteSwitchTestApp(t)
	if err := a.SetRemoteAccess(true, 0); err != nil {
		t.Fatal(err)
	}
	// A request that is running: the server waits for the end of its body.
	running := func(body string) (net.Conn, *bufio.Reader) {
		t.Helper()
		conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(a.getWebServer().GetPort()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		if _, err := fmt.Fprintf(conn, "PUT /api/remote-access HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: %d\r\nExpect: 100-continue\r\n\r\n", len(body)); err != nil {
			t.Fatal(err)
		}
		answers := bufio.NewReader(conn)
		if resp, err := http.ReadResponse(answers, nil); err != nil || resp.StatusCode != http.StatusContinue {
			t.Fatalf("setup: %v, %v", resp, err)
		}
		return conn, answers
	}
	const turnOff = `{"enabled":false}`
	phone.Store(true)
	onPhone, _ := running("{}")
	tablet, toTablet := running(turnOff)
	phone.Store(false)
	here, answers := running("{}")

	if _, err := tablet.Write([]byte(turnOff)); err != nil {
		t.Fatal(err)
	}
	// At once, and not only when the web server has been restarted.
	_ = onPhone.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := onPhone.Read(make([]byte, 1))
	if timeout, ok := err.(net.Error); err == nil || ok && timeout.Timeout() {
		t.Errorf("the connection of the phone is still open: %v", err)
	}
	if resp, err := http.ReadResponse(toTablet, nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("no answer for the device that turned it off: %v, %v", resp, err)
	} else if _, err := io.ReadAll(resp.Body); err != nil {
		t.Errorf("its answer broke off: %v", err)
	}
	if _, err := toTablet.ReadByte(); err != io.EOF {
		t.Errorf("its connection goes on after the answer: %v", err)
	}
	if a.getWebServer().GetListenAddr() != "127.0.0.1" {
		t.Error("the network is still open")
	}

	if _, err := here.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if resp, err := http.ReadResponse(answers, nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("a request of this computer was cut off: %v, %v", resp, err)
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

// TestTurnOff_AStartEndsAtThatMoment: the start of a tunnel runs in the
// background for minutes and can end while remote access is being turned off.
func TestTurnOff_AStartEndsAtThatMoment(t *testing.T) {
	a, ft := newRemoteSwitchTestApp(t)
	if err := a.SetTailscaleMode(true, "", "", false, 0); err != nil {
		t.Fatal(err)
	}
	ft.onStop = func() {
		if err := a.startTailscale(0, false); err == nil {
			t.Error("the tunnel was started again while it was being turned off")
		}
	}
	if err := a.SetRemoteAccess(false, 0); err != nil {
		t.Fatal(err)
	}
	if ft.IsRunning() {
		t.Error("the tunnel stayed up after remote access was turned off")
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
