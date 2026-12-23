package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The pairing code makes whoever sends it the owner of the bot, so an account
// without the Telegram permission must not be able to read it.
func TestTelegramPairingNeedsThePermission(t *testing.T) {
	base := startRestricted(t)
	for _, path := range []string{"/api/telegram/pair", "/api/telegram/unlink"} {
		if st, _ := do(t, "POST", base+path, "user-session", "{}"); st != http.StatusForbidden {
			t.Errorf("POST %s as a restricted user: status %d, want 403", path, st)
		}
		if st, body := do(t, "GET", base+path, "user-session", ""); st != http.StatusMethodNotAllowed || strings.Contains(body, "123456") {
			t.Errorf("GET %s: status %d (%s), want 405", path, st, body)
		}
	}
	w := httptest.NewRecorder()
	(&Server{fullBridge: &swarmStubBridge{}}).handleTelegramPair(w, httptest.NewRequest(http.MethodPost, "/api/telegram/pair", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "123456") {
		t.Errorf("pair: status %d (%s)", w.Code, w.Body.String())
	}
}
