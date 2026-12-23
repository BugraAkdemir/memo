package webserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAccountPassword_WhoMaySetIt: the owner at the computer has no session,
// so changing a family member's password always failed there. Setting one
// without a session is for that computer only.
func TestAccountPassword_WhoMaySetIt(t *testing.T) {
	for _, c := range []struct {
		name       string
		remoteAddr string
		token      string
		headers    map[string]string
		wantSet    bool
		wantStatus int
	}{
		{"the app on this computer", "127.0.0.1:5000", "", nil, true, http.StatusOK},
		{"the app on this computer, device token saved", "127.0.0.1:5000", "memo-device", nil, true, http.StatusOK},
		{"a paired phone", "192.168.1.30:5000", "memo-device", nil, false, http.StatusUnauthorized},
		{"through a tunnel", "127.0.0.1:5000", "memo-device", map[string]string{"X-Forwarded-For": "203.0.113.7"}, false, http.StatusUnauthorized},
		{"another account signed in on this computer", "127.0.0.1:5000", "user-session", nil, false, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			stub := &swarmStubBridge{
				sessionRole: func(token string) (string, bool) { return "user", token == "user-session" },
				changeAccountPassword: func(token, _, _, _ string) error {
					if token == "user-session" {
						return errors.New("only admins can change another account's password")
					}
					return errors.New("valid session token is required")
				},
			}
			r := httptest.NewRequest(http.MethodPost, "/api/accounts/a-user/password", strings.NewReader(`{"new_password":"freshpw"}`))
			r.SetPathValue("id", "a-user")
			r.RemoteAddr, r.Host = c.remoteAddr, "127.0.0.1:8090"
			if c.token != "" {
				r.Header.Set("X-Memo-Token", c.token)
			}
			for k, v := range c.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			New(stub).handleAccountByID(w, r)
			if w.Code != c.wantStatus {
				t.Errorf("status %d, want %d (%s)", w.Code, c.wantStatus, w.Body.String())
			}
			set := len(stub.passwordsSet) == 1 && stub.passwordsSet[0] == "a-user=freshpw"
			if set != c.wantSet {
				t.Errorf("password set = %v (%v), want %v", set, stub.passwordsSet, c.wantSet)
			}
		})
	}
}
