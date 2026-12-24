// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"memo/internal/apierr"
)

// These tests stand on the side of a web page the person has open in the browser
// of the computer Memo runs on. What the browser sends for it comes from
// 127.0.0.1, exactly like the requests of the app.

func TestNamesThisComputer(t *testing.T) {
	cases := map[string]bool{
		"":                       true,
		"127.0.0.1:8090":         true,
		"[::1]:8090":             true,
		"[::1]":                  true,
		"localhost:8090":         true,
		"LOCALHOST.":             true,
		"192.0.2.7:8090":         false, // the address of another computer
		"0.0.0.0:8090":           false,
		"nas:8090":               false, // whoever runs the network can point it here
		"login":                  false,
		"foo.localhost:8090":     false,
		"evil.example:8090":      false,
		"evil.example.":          false,
		"localhost.evil.example": false,
		"127.0.0.1.evil.example": false,
	}
	if own, err := os.Hostname(); err == nil {
		cases[own+":8090"], cases[strings.ToUpper(own)] = true, true
		cases[own+"x"], cases["x"+own] = false, false
	}
	for _, ip := range lanIPs() {
		cases[ip+":8090"] = true
	}
	for host, want := range cases {
		if got := namesThisComputer(host); got != want {
			t.Errorf("namesThisComputer(%q) = %v, want %v", host, got, want)
		}
	}
}

// foreignPageServer counts what gets past the middleware.
func foreignPageServer(b *swarmStubBridge, listen string) (http.Handler, *int) {
	s := New(b)
	s.listenAddr = listen
	hits := 0
	return s.remoteAuthMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ })), &hits
}

// A form or a text/plain post needs no permission from Memo first, and the page
// need not see the answer: "run this without asking" would have been enough.
func TestForeignPage_CannotActAsTheApp(t *testing.T) {
	for _, mode := range []string{"token", "none"} {
		for _, listen := range []string{"127.0.0.1", "0.0.0.0"} {
			h, hits := foreignPageServer(&swarmStubBridge{authMode: mode}, listen)
			for _, origin := range []string{"https://evil.example", "http://localhost.evil.example:8090", "null"} {
				for _, path := range []string{
					"/api/send/stream", "/api/v1/wipe", "/api/auth/login", "/api/setup/create-admin",
					"/api/mcp/agents/codex", "/v1/chat/completions",
				} {
					r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8090"+path, strings.NewReader("{}"))
					r.RemoteAddr = "127.0.0.1:54321"
					r.Header.Set("Content-Type", "text/plain")
					r.Header.Set("Origin", origin)
					w := httptest.NewRecorder()
					h.ServeHTTP(w, r)
					if w.Code != http.StatusForbidden || *hits != 0 {
						t.Fatalf("%s from %s (mode %s, listening on %s): status %d, let in %d", path, origin, mode, listen, w.Code, *hits)
					}
				}
			}
		}
	}
}

func TestOwnPagesAndPrograms_StayOpen(t *testing.T) {
	for _, c := range []struct{ name, from, host, origin, token string }{
		{"the app", "127.0.0.1:54321", "127.0.0.1:8090", "", ""},
		{"the web app", "127.0.0.1:54321", "127.0.0.1:8090", "http://127.0.0.1:8090", ""},
		{"the web app under its other name", "127.0.0.1:54321", "127.0.0.1:8090", "http://localhost:8090", ""},
		{"the web app on a phone", "192.168.1.30:5000", "192.168.1.5:8090", "http://192.168.1.5:8090", "memo-real-token"},
		{"by the name of the server", "192.168.1.30:5000", "nas.lan:8090", "http://nas.lan:8090", "memo-real-token"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, hits := foreignPageServer(&swarmStubBridge{token: "memo-real-token"}, "0.0.0.0")
			r := httptest.NewRequest(http.MethodPost, "http://"+c.host+"/api/chats/new", strings.NewReader("{}"))
			r.RemoteAddr = c.from
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			if c.token != "" {
				r.Header.Set("X-Memo-Token", c.token)
			}
			w := httptest.NewRecorder()
			if h.ServeHTTP(w, r); *hits != 1 {
				t.Errorf("status %d: %s", w.Code, w.Body)
			}
		})
	}
}

// Behind a proxy that renames the host the page's own address looks foreign. The
// proxy says that it relays, so the login decides.
func TestOwnPageBehindAProxy_IsLeftToTheLogin(t *testing.T) {
	h, hits := foreignPageServer(&swarmStubBridge{token: "memo-real-token"}, "127.0.0.1")
	for _, want := range []int{0, 1} {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8090/api/chats/new", strings.NewReader("{}"))
		r.RemoteAddr = "127.0.0.1:54321"
		r.Header.Set("Origin", "https://memo.example.com")
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		if want == 1 {
			r.Header.Set("X-Memo-Token", "memo-real-token")
		}
		if h.ServeHTTP(httptest.NewRecorder(), r); *hits != want {
			t.Fatalf("let in %d, want %d", *hits, want)
		}
	}
}

// DNS rebinding: the page came from evil.example, which now points at 127.0.0.1.
// The browser takes it for Memo's own page; Host and Origin agree.
func TestReboundName_NeedsALogin(t *testing.T) {
	for _, listen := range []string{"127.0.0.1", "0.0.0.0"} {
		h, _ := foreignPageServer(&swarmStubBridge{token: "memo-real-token"}, listen)
		for token, want := range map[string]int{"": http.StatusUnauthorized, "a guess": http.StatusUnauthorized, "memo-real-token": http.StatusOK} {
			r := httptest.NewRequest(http.MethodGet, "http://evil.example:8090/api/chats", nil)
			r.RemoteAddr = "127.0.0.1:54321"
			r.Header.Set("Origin", "http://evil.example:8090")
			if token != "" {
				r.Header.Set("X-Memo-Token", token)
			}
			w := httptest.NewRecorder()
			if h.ServeHTTP(w, r); w.Code != want {
				t.Errorf("listening on %s, token %q: status %d, want %d", listen, token, w.Code, want)
			}
		}
	}

	gateway := httptest.NewRequest(http.MethodPost, "http://evil.example:8090/v1/chat/completions", nil)
	gateway.RemoteAddr = "127.0.0.1:54321"
	if !devGatewayRequireKey(gateway, false) {
		t.Error("the /v1 gateway asks for no key")
	}
}

func TestReboundName_CannotSetMemoUp(t *testing.T) {
	created := false
	s := New(&swarmStubBridge{
		needsSetup:         true,
		checkSetupCode:     func(string, string) error { return apierr.Newf(apierr.SetupCodeRequired, "a setup code is needed") },
		createAdminAccount: func(string, string) (string, error) { created = true; return "session", nil },
	})
	r := httptest.NewRequest(http.MethodPost, "http://evil.example:8090/api/setup/create-admin",
		strings.NewReader(`{"username":"mallory","password":"a-long-password"}`))
	r.RemoteAddr = "127.0.0.1:54321"
	w := httptest.NewRecorder()
	if s.handleSetupCreateAdmin(w, r); w.Code != http.StatusForbidden || created {
		t.Fatalf("status %d, account created: %v", w.Code, created)
	}
}
