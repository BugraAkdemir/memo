package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type noticeBridge struct {
	*swarmStubBridge
	dismissed string
}

func (b *noticeBridge) Notices() []Notice {
	return []Notice{
		{ID: "chats:1:a", Kind: "chats_damaged", Count: 1},
		{ID: "mcp_general_memory", Kind: "mcp_general_memory", Names: []string{"Claude Code"}, AdminOnly: true},
	}
}
func (b *noticeBridge) DismissNotice(id string) error {
	b.dismissed = id
	return nil
}

func TestNotices_ListAndDismiss(t *testing.T) {
	b := &noticeBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}

	w := httptest.NewRecorder()
	s.handleNotices(w, httptest.NewRequest(http.MethodGet, "/api/notices", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"kind":"chats_damaged"`) {
		t.Fatalf("GET /api/notices = %d %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	s.handleDismissNotice(w, httptest.NewRequest(http.MethodPost, "/api/notices/dismiss", strings.NewReader(`{"id":"chats:1:a"}`)))
	if w.Code != http.StatusOK || b.dismissed != "chats:1:a" {
		t.Errorf("dismiss = %d, id %q", w.Code, b.dismissed)
	}

	w = httptest.NewRecorder()
	s.handleDismissNotice(w, httptest.NewRequest(http.MethodPost, "/api/notices/dismiss", strings.NewReader(`{}`)))
	if w.Code != http.StatusBadRequest {
		t.Errorf("dismiss without an id = %d, want 400", w.Code)
	}
}

// Which agents are connected is the admin's business, and nobody else could
// change what they may do.
func TestNotices_AgentsAreNamedToAdminsOnly(t *testing.T) {
	s := &Server{fullBridge: &noticeBridge{swarmStubBridge: restrictedBridge().swarmStubBridge}}
	list := func(token string) string {
		r := httptest.NewRequest(http.MethodGet, "/api/notices", nil)
		r.Header.Set("X-Memo-Token", token)
		w := httptest.NewRecorder()
		s.handleNotices(w, r)
		return w.Body.String()
	}
	if got := list("admin-session"); !strings.Contains(got, `"names":["Claude Code"]`) || !strings.Contains(got, "chats_damaged") {
		t.Errorf("admin: %s", got)
	}
	if got := list("user-session"); strings.Contains(got, "Claude Code") || !strings.Contains(got, "chats_damaged") {
		t.Errorf("account without admin rights: %s", got)
	}
}
