// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/remoteauth"
)

// These tests stand on the visitor's side of a tunnel. A tunnel connects to
// the web server from 127.0.0.1, so its requests look local by address; only
// the headers the relay adds tell them apart. What must never happen: someone
// from the internet is taken for the person at the computer.

// tunnelRequest is a request as the web server sees it from a relay.
func tunnelRequest(method, path string, headers map[string]string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	r.RemoteAddr = "127.0.0.1:54321"
	r.Host = "127.0.0.1:8090"
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

var relayHeaders = map[string]map[string]string{
	"plain proxy or ngrok":    {"X-Forwarded-For": "203.0.113.7"},
	"empty forwarded value":   {"X-Forwarded-For": ""},
	"forwarded host only":     {"X-Forwarded-Host": "memo.example.ts.net"},
	"cloudflare tunnel":       {"Cf-Connecting-Ip": "203.0.113.7"},
	"tailscale serve":         {"Tailscale-User-Login": "someone@example.com"},
	"tailscale funnel":        {"Tailscale-Funnel-Request": "?1"},
	"Memo's own tunnel label": {remoteauth.TunnelHeader: "tailscale"},
}

// TestRemoteAuthMiddleware_RelayedRequestOnLoopbackListener is the hole this
// guards: remote access was switched off, the listener went back to 127.0.0.1,
// the tunnel kept forwarding, and every visitor was let in without a token.
func TestRemoteAuthMiddleware_RelayedRequestOnLoopbackListener(t *testing.T) {
	for _, listen := range []string{"127.0.0.1", "0.0.0.0", "192.168.1.5", ""} {
		for name, headers := range relayHeaders {
			t.Run(listen+"/"+name, func(t *testing.T) {
				stub := &swarmStubBridge{token: "memo-real-token"}
				s := New(stub)
				s.listenAddr = listen
				hit := false
				mw := s.remoteAuthMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))

				for _, path := range []string{"/api/chats", "/api/wipe", "/api/v1/export"} {
					w := httptest.NewRecorder()
					mw.ServeHTTP(w, tunnelRequest(http.MethodPost, path, headers))
					if hit || w.Code != http.StatusUnauthorized {
						t.Fatalf("%s without a token: status %d, reached the handler: %v; want 401", path, w.Code, hit)
					}
				}

				r := tunnelRequest(http.MethodGet, "/api/chats", headers)
				r.Header.Set("X-Memo-Token", "memo-real-token")
				mw.ServeHTTP(httptest.NewRecorder(), r)
				if !hit {
					t.Fatal("a valid device token must still get in through the tunnel")
				}
			})
		}
	}
}

func TestRemoteAuthMiddleware_LocalAppStaysOpen(t *testing.T) {
	for _, listen := range []string{"127.0.0.1", "0.0.0.0"} {
		s := New(&swarmStubBridge{token: "memo-real-token", tunnelUp: true})
		s.listenAddr = listen
		hit := false
		mw := s.remoteAuthMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
		mw.ServeHTTP(httptest.NewRecorder(), tunnelRequest(http.MethodGet, "/api/chats", nil))
		if !hit {
			t.Errorf("listen %s: the app on this computer was asked for a credential", listen)
		}
	}
}

// TestRemoteAuthOK_InterfaceAddressIsNotLocal: a listener on one network
// interface is as reachable as 0.0.0.0.
func TestRemoteAuthOK_InterfaceAddressIsNotLocal(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/chats", nil)
	r.RemoteAddr = "192.168.1.50:54321"
	if remoteAuthOK("192.168.1.5", "token", r, neverPasses, neverPasses) {
		t.Fatal("a listener on a LAN address let a request in without a credential")
	}
}

// TestRemoteAuthMiddleware_NoneModeStopsAtTheTunnel: "no login" is a choice
// for a home network (or behind the person's own proxy), not for a public
// address Memo publishes itself.
func TestRemoteAuthMiddleware_NoneModeStopsAtTheTunnel(t *testing.T) {
	cases := []struct {
		name     string
		tunnelUp bool
		headers  map[string]string
		want     bool
	}{
		{"own proxy, no Memo tunnel", false, map[string]string{"X-Forwarded-For": "10.0.0.2"}, true},
		{"ngrok up", true, map[string]string{"X-Forwarded-For": "203.0.113.7"}, false},
		{"Memo's tailscale tunnel", false, map[string]string{remoteauth.TunnelHeader: "tailscale"}, false},
		{"this computer while a tunnel is up", true, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := New(&swarmStubBridge{authMode: "none", tunnelUp: c.tunnelUp})
			s.listenAddr = "0.0.0.0"
			hit := false
			mw := s.remoteAuthMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
			mw.ServeHTTP(httptest.NewRecorder(), tunnelRequest(http.MethodGet, "/api/chats", c.headers))
			if hit != c.want {
				t.Fatalf("let in = %v, want %v", hit, c.want)
			}
		})
	}
}

// TestSetup_NotThroughTheTunnel: the first-run endpoints need no credential,
// so on a public address the first scanner would become the admin.
func TestSetup_NotThroughTheTunnel(t *testing.T) {
	created := false
	stub := &swarmStubBridge{
		needsSetup:         true,
		createAdminAccount: func(string, string) (string, error) { created = true; return "session", nil },
		bootstrapTokenAuth: func(string) (string, error) { created = true; return "device", nil },
	}
	s := New(stub)
	label := map[string]string{remoteauth.TunnelHeader: "tailscale"}

	w := httptest.NewRecorder()
	s.handleSetupCreateAdmin(w, tunnelRequest(http.MethodPost, "/api/setup/create-admin", label))
	if w.Code != http.StatusForbidden || created {
		t.Errorf("create-admin through the tunnel: status %d, created %v; want 403", w.Code, created)
	}
	w = httptest.NewRecorder()
	s.handleSetupCreateDevice(w, tunnelRequest(http.MethodPost, "/api/setup/create-device", label))
	if w.Code != http.StatusForbidden || created {
		t.Errorf("create-device through the tunnel: status %d, created %v; want 403", w.Code, created)
	}
	w = httptest.NewRecorder()
	s.handleSetupStatus(w, tunnelRequest(http.MethodGet, "/api/setup/status", label))
	if !strings.Contains(w.Body.String(), `"needs_setup":false`) {
		t.Errorf("a tunnel visitor is offered the setup screen: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	s.handleSetupStatus(w, tunnelRequest(http.MethodGet, "/api/setup/status", nil))
	if !strings.Contains(w.Body.String(), `"needs_setup":true`) {
		t.Errorf("setup is no longer offered on this computer: %s", w.Body.String())
	}
}
