// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/localkey"
	"memo/internal/remoteauth"
)

const testKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

// withLocalKey starts a server that asks for testKey and returns it with its address.
func withLocalKey(t *testing.T, b *keyBridge) (*Server, string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	s := New(b)
	s.RequireLocalKey(testKey)
	if err := s.StartHTTPWithAddr(port, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	return s, s.GetAddresses()[0]
}

type keyBridge struct {
	swarmStubBridge
	gateway string
	agent   string
}

func (b *keyBridge) GetDevGatewayToken() string    { return b.gateway }
func (b *keyBridge) MCPTokenValid(tok string) bool { return b.agent != "" && tok == b.agent }

func (s *Server) answer(method, target string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:8090"+target, strings.NewReader("{}"))
	r.RemoteAddr = "127.0.0.1:54321"
	for k, v := range header {
		if k == "Host" {
			r.Host = v
		} else if k == "From" {
			r.RemoteAddr = v
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	s.srv.Handler.ServeHTTP(w, r)
	return w
}

// Everything the server answers to is asked, by each kind of program that has the
// network of this computer and nothing else.
func TestLocalKey_NothingAnswersWithoutIt(t *testing.T) {
	s, _ := withLocalKey(t, &keyBridge{swarmStubBridge: swarmStubBridge{authMode: "none", token: "memo-real-token"}, gateway: "gw", agent: "mcp"})
	if len(s.patterns) < 400 {
		t.Fatalf("only %d addresses found; is everything registered through recordingMux?", len(s.patterns))
	}
	earlier := strings.Repeat("ab", 32)
	callers := map[string]map[string]string{
		"nothing":                  {},
		"a guess":                  {"Authorization": "Bearer guess"},
		"the key of another start": {"Authorization": "Bearer " + earlier, localkey.Header: earlier},
		"half of the key":          {"Authorization": "Bearer " + testKey[:63]},
		"the key as a device":      {"X-Memo-Token": testKey},
		"a paired device's token":  {"X-Memo-Token": "memo-real-token"},
		"a page of this computer":  {"Origin": "http://localhost:3000"},
		"Memo's own address":       {"Origin": "http://127.0.0.1:8090"},
		"a rebound name":           {"Host": "login:8090", "Origin": "http://login:8090"},
		"as if relayed":            {"X-Forwarded-For": "203.0.113.7"},
		"as if through the tunnel": {remoteauth.TunnelHeader: "1", "X-Memo-Token": "memo-real-token"},
	}
	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
	for _, pattern := range append(s.patterns, "/index.html", "/no/such/page", "/v1/unknown", "/api/unknown") {
		for name, header := range callers {
			for _, method := range methods {
				w := s.answer(method, pattern, header)
				if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Body.String(), "unauthorized: Memo answers the programs") {
					t.Errorf("%s %s with %s: status %d, %.80q", method, pattern, name, w.Code, w.Body)
				}
				if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
					t.Errorf("%s %s with %s: pages of %s may read the answer", method, pattern, name, got)
				}
			}
		}
	}
}

func TestLocalKey_OpensMemo(t *testing.T) {
	s, base := withLocalKey(t, &keyBridge{})
	for name, header := range map[string]map[string]string{
		"as the key":                {"Authorization": "Bearer " + testKey},
		"beside an account's token": {localkey.Header: testKey, "Authorization": "Bearer somebody's session"},
		"from Memo's own page":      {"Authorization": "Bearer " + testKey, "Origin": "http://127.0.0.1:8090"},
	} {
		for _, path := range []string{"/api/version", "/api/v1/version", "/"} {
			if w := s.answer(http.MethodGet, path, header); w.Code != http.StatusOK {
				t.Errorf("%s %s: status %d %.80q", name, path, w.Code, w.Body)
			}
		}
	}
	// With the key, but asked by a page of some other program here.
	w := s.answer(http.MethodPost, "/api/chats/new", map[string]string{"Authorization": "Bearer " + testKey, "Origin": "http://localhost:3000"})
	if w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("a foreign page: status %d, %v", w.Code, w.Header())
	}

	// The same over a real connection.
	for key, want := range map[string]int{"": http.StatusUnauthorized, testKey: http.StatusOK} {
		req, _ := http.NewRequest(http.MethodGet, base+"/api/version", nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("key %q: status %d, want %d", key, res.StatusCode, want)
		}
	}
}

// The person makes a key for the gateway and one for each connected agent. They open
// what they were made for.
func TestLocalKey_GatewayAndAgentsHaveTheirOwn(t *testing.T) {
	s, _ := withLocalKey(t, &keyBridge{gateway: "gw-token", agent: "mcp-token"})
	for _, c := range []struct {
		path   string
		header map[string]string
		in     bool
	}{
		{"/v1/models", map[string]string{"x-api-key": "gw-token"}, true},
		{"/v1/models", map[string]string{"Authorization": "Bearer gw-token"}, true},
		{"/v1/models", map[string]string{"Authorization": "Bearer mcp-token"}, false},
		{"/v1/models", map[string]string{"x-api-key": ""}, false},
		{"/mcp", map[string]string{"Authorization": "Bearer mcp-token"}, true},
		{"/mcp", map[string]string{"Authorization": "Bearer gw-token"}, false},
		{"/mcp/", map[string]string{"Authorization": "Bearer mcp-token"}, false},
		{"/api/status", map[string]string{"x-api-key": "gw-token", "Authorization": "Bearer mcp-token"}, false},
	} {
		if w := s.answer(http.MethodGet, c.path, c.header); (w.Code != http.StatusUnauthorized) != c.in {
			t.Errorf("%s with %v: status %d", c.path, c.header, w.Code)
		}
	}
	none, _ := withLocalKey(t, &keyBridge{})
	for _, header := range []map[string]string{{}, {"x-api-key": ""}, {"Authorization": "Bearer "}} {
		for _, path := range []string{"/v1/models", "/mcp"} {
			if w := none.answer(http.MethodGet, path, header); w.Code != http.StatusUnauthorized {
				t.Errorf("no gateway and no agent, %s with %v: status %d", path, header, w.Code)
			}
		}
	}
}

// For other devices nothing changes: they pair and bring their own token.
func TestLocalKey_OtherDevicesStayAsTheyWere(t *testing.T) {
	const phone = "192.168.1.30:5000"
	for _, c := range []struct {
		name, listen, mode string
		tunnel             bool
		header             map[string]string
		path               string
		want               int
	}{
		{"a paired phone", "0.0.0.0", "token", false, map[string]string{"From": phone, "X-Memo-Token": "memo-real-token"}, "/api/version", 200},
		{"a phone that is not paired", "0.0.0.0", "token", false, map[string]string{"From": phone}, "/api/version", 401},
		{"the page to pair on", "0.0.0.0", "token", false, map[string]string{"From": phone}, "/", 200},
		{"the person's own proxy", "0.0.0.0", "token", false, map[string]string{"X-Forwarded-For": "203.0.113.7", "X-Memo-Token": "memo-real-token"}, "/api/version", 200},
		{"through the tunnel", "127.0.0.1", "token", true, map[string]string{remoteauth.TunnelHeader: "1", "X-Memo-Token": "memo-real-token"}, "/api/version", 200},
		{"through the tunnel, not paired", "127.0.0.1", "none", true, map[string]string{remoteauth.TunnelHeader: "1"}, "/api/version", 401},
		{"a program here, network open", "0.0.0.0", "none", false, map[string]string{}, "/api/version", 401},
		{"a program here, tunnel open", "127.0.0.1", "none", true, map[string]string{}, "/api/version", 401},
	} {
		s, _ := withLocalKey(t, &keyBridge{swarmStubBridge: swarmStubBridge{token: "memo-real-token", authMode: c.mode, tunnelUp: c.tunnel}})
		s.SetListenAddr(c.listen)
		if w := s.answer(http.MethodGet, c.path, c.header); w.Code != c.want {
			t.Errorf("%s: status %d, want %d (%.80q)", c.name, w.Code, c.want, w.Body)
		}
	}
}

// What a request may do does not follow from its address any more, wherever that is asked.
func TestLocalKey_NoRightsForAnAddress(t *testing.T) {
	s := New(&keyBridge{swarmStubBridge: swarmStubBridge{authMode: "none"}})
	asked := func(from, credential string, shown bool) (admin, permission, decides bool) {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8090/api/send/stream", nil)
		r.RemoteAddr = from
		if credential != "" {
			r.Header.Set("X-Memo-Token", credential)
		}
		check := func(_ http.ResponseWriter, r *http.Request) {
			admin, permission, decides = s.callerIsAdmin(r), s.callerHasPermission(r, hasAgentPerm), s.mayDecideForItself(r)
		}
		if shown {
			r.Header.Set("Authorization", "Bearer "+testKey)
			s.localKeyMiddleware(http.HandlerFunc(check)).ServeHTTP(httptest.NewRecorder(), r)
		} else {
			check(nil, r)
		}
		return admin, permission, decides
	}
	if admin, permission, decides := asked("127.0.0.1:54321", "", false); !admin || !permission || !decides {
		t.Error("a Memo without a key trusts this computer, as before")
	}
	s.RequireLocalKey(testKey)
	for _, c := range []struct {
		name, from, credential string
		shown                  bool
		rights, decides        bool
	}{
		{"a program without the key", "127.0.0.1:54321", "", false, false, false},
		{"with something else", "127.0.0.1:54321", "memo-x", false, false, false},
		{"with the key", "127.0.0.1:54321", "", true, true, true},
		{"a visitor where the login is off", "192.168.1.30:5000", "", false, true, false},
		{"a paired phone", "192.168.1.30:5000", "memo-real-token", false, true, true},
	} {
		if admin, permission, decides := asked(c.from, c.credential, c.shown); admin != c.rights || permission != c.rights || decides != c.decides {
			t.Errorf("%s: administrator %v, permission %v, may decide for itself %v", c.name, admin, permission, decides)
		}
	}
}
