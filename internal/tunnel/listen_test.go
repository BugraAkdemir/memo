// SPDX-License-Identifier: AGPL-3.0-or-later

package tunnel

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// The private address has to be one the phone app can open as it is shown: the
// app adds :8090 to an http address without a port, while Memo listened on 80.
func TestTailscaleURLs(t *testing.T) {
	for _, c := range []struct {
		funnel       bool
		ip           string
		byName, byIP string
	}{
		{false, "100.64.0.7", "http://memo.example.ts.net:8090", "http://100.64.0.7:8090"},
		{true, "100.64.0.7", "https://memo.example.ts.net", "http://100.64.0.7:8090"},
		{false, "", "http://memo.example.ts.net:8090", ""},
	} {
		byName, byIP := tailscaleURLs("memo.example.ts.net", c.ip, c.funnel)
		if byName != c.byName || byIP != c.byIP {
			t.Errorf("funnel=%v: got %q and %q, want %q and %q", c.funnel, byName, byIP, c.byName, c.byIP)
		}
	}
}

func listenLocal(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func TestJoinListeners_ServesEveryDoor(t *testing.T) {
	a, b := listenLocal(t), listenLocal(t)
	joined := joinListeners(a, b)
	served := make(chan error, 1)
	go func() {
		served <- http.Serve(joined, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, "memo")
		}))
	}()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for _, ln := range []net.Listener{a, b, a} {
		resp, err := client.Get(fmt.Sprintf("http://%s/", ln.Addr()))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "memo" {
			t.Errorf("%s answered %q", ln.Addr(), body)
		}
	}

	// One broken door ends the whole thing, which is what starts a reconnect.
	b.Close()
	select {
	case err := <-served:
		if err == nil {
			t.Error("serving ended without an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a closed listener did not end the serve loop")
	}
	if c, err := net.DialTimeout("tcp", a.Addr().String(), time.Second); err == nil {
		c.Close()
		t.Error("the other door stayed open")
	}
	if _, err := joined.Accept(); err == nil {
		t.Error("a closed listener still accepts")
	}
}

func TestJoinListeners_Close(t *testing.T) {
	joined := joinListeners(listenLocal(t), listenLocal(t))
	if err := joined.Close(); err != nil {
		t.Fatal(err)
	}
	joined.Close() // twice is fine
	if _, err := joined.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close: %v", err)
	}
}
