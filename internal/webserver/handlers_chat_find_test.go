package webserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/sessions"
)

type finderBridge struct {
	*swarmStubBridge
	pinned map[string]bool
}

func (b *finderBridge) SetChatPinned(id string, pinned bool) error {
	if id == "gone" {
		return errors.New("session not found: gone")
	}
	b.pinned[id] = pinned
	return nil
}

func (b *finderBridge) SearchChats(query string) []sessions.SearchHit {
	if query != "lentil soup" {
		return []sessions.SearchHit{}
	}
	return []sessions.SearchHit{{ChatID: "c1", Title: "Dinner", MessageIndex: 3, Snippet: "a lentil soup"}}
}

func TestPinChat(t *testing.T) {
	b := &finderBridge{swarmStubBridge: &swarmStubBridge{}, pinned: map[string]bool{}}
	s := &Server{fullBridge: b}
	for _, tc := range []struct {
		method, body string
		want         int
	}{
		{http.MethodPost, `{"id":"c1","pinned":true}`, http.StatusOK},
		{http.MethodPost, `{"id":"gone","pinned":true}`, http.StatusNotFound},
		{http.MethodPost, `nonsense`, http.StatusBadRequest},
		{http.MethodGet, "", http.StatusMethodNotAllowed},
	} {
		w := httptest.NewRecorder()
		s.handlePinChat(w, httptest.NewRequest(tc.method, "/api/chats/pin", strings.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Errorf("%s %s: %d, want %d", tc.method, tc.body, w.Code, tc.want)
		}
	}
	if !b.pinned["c1"] {
		t.Error("c1 was not pinned")
	}
}

func TestSearchChats(t *testing.T) {
	s := &Server{fullBridge: &finderBridge{swarmStubBridge: &swarmStubBridge{}}}
	w := httptest.NewRecorder()
	s.handleSearchChats(w, httptest.NewRequest(http.MethodGet, "/api/chats/search?q=lentil+soup", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"chat_id":"c1"`) {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.handleSearchChats(w, httptest.NewRequest(http.MethodGet, "/api/chats/search?q=x", nil))
	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Errorf("nothing found must be an empty list, not %q", got)
	}
	w = httptest.NewRecorder()
	s.handleSearchChats(w, httptest.NewRequest(http.MethodPost, "/api/chats/search?q=x", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
}
