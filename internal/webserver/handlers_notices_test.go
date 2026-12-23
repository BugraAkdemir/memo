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
	return []Notice{{ID: "chats:1:a", Kind: "chats_damaged", Count: 1}}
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
