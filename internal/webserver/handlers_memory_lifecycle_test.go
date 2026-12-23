// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/config"
)

// TestMemoryCommandsInChatNeedTheMemoryPermission: /forget lists what is in
// memory, so an account without that permission must not reach it through the
// chat endpoint either; ordinary messages still pass.
func TestMemoryCommandsInChatNeedTheMemoryPermission(t *testing.T) {
	s := New(&swarmStubBridge{
		sessionPermissions: func(token string) (config.AccountPermissions, bool) {
			return config.AccountPermissions{Memory: false}, true
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/send/stream", strings.NewReader(`{"message":"/forget ali"}`))
	req.Header.Set("X-Memo-Token", "user-session")
	w := httptest.NewRecorder()
	s.handleSendStream(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	if !s.memoryCommandAllowed(req, "forget about it") {
		t.Fatal("an ordinary message was refused")
	}
}
