package webserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/agent"
)

// undoBridge answers the undo and "seen" calls and records what it was asked.
type undoBridge struct {
	*swarmStubBridge
	err      error
	chatID   string
	id       string
	keepBoth bool
	visible  bool
	reason   string
}

func (b *undoBridge) PeekAgentUndo(chatID string) (agent.UndoInfo, error) {
	b.chatID = chatID
	return agent.UndoInfo{ID: "7", Name: "a.go"}, b.err
}

func (b *undoBridge) UndoAgentEdit(chatID, id string, keepBoth bool) (agent.UndoInfo, error) {
	b.chatID, b.id, b.keepBoth = chatID, id, keepBoth
	return agent.UndoInfo{ID: "7", Name: "a.go"}, b.err
}

func (b *undoBridge) AgentPermissionSeen(_ string, visible bool) (int, error) {
	b.visible = visible
	return 900, nil
}

func (b *undoBridge) AnswerAgentPermission(_, _, reason string) error {
	b.reason = reason
	return b.err
}

func TestAgentUndo_PerChatAndConflicts(t *testing.T) {
	b := &undoBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}
	call := func(method, target, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleAgentUndo(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		return w
	}

	if w := call(http.MethodGet, "/api/agent/undo?chat_id=c1", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"a.go"`) || b.chatID != "c1" {
		t.Errorf("GET: %d %s chat=%q", w.Code, w.Body, b.chatID)
	}
	if w := call(http.MethodPost, "/api/agent/undo", `{"chat_id":"c2","id":"7","keep_both":true}`); w.Code != http.StatusOK || b.chatID != "c2" || b.id != "7" || !b.keepBoth {
		t.Errorf("POST: %d %s %+v", w.Code, w.Body, b)
	}
	if w := call(http.MethodPost, "/api/agent/undo", ""); w.Code != http.StatusOK {
		t.Errorf("POST without a body (older client): %d %s", w.Code, w.Body)
	}
	b.err = agent.ErrUndoChanged
	// The app shows the sentence, so it has to arrive as JSON.
	if w := call(http.MethodPost, "/api/agent/undo", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("changed file: %d %s, want 409 with a reason", w.Code, w.Body)
	}
	b.err = agent.ErrNothingToUndo
	if w := call(http.MethodGet, "/api/agent/undo", ""); w.Code != http.StatusNotFound {
		t.Errorf("nothing to undo: %d, want 404", w.Code)
	}
}

func TestAgentPermission_SeenAndReason(t *testing.T) {
	b := &undoBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}

	w := httptest.NewRecorder()
	s.handleAgentPermissionSeen(w, httptest.NewRequest(http.MethodPost, "/api/agent/permission/seen", strings.NewReader(`{"request_id":"r","visible":true}`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"wait_secs":900`) || !b.visible {
		t.Errorf("seen: %d %s", w.Code, w.Body)
	}

	w = httptest.NewRecorder()
	s.handleAgentPermission(w, httptest.NewRequest(http.MethodPost, "/api/agent/permission", strings.NewReader(`{"request_id":"r","policy":"deny_once","reason":"use make"}`)))
	if w.Code != http.StatusOK || b.reason != "use make" {
		t.Errorf("answer: %d %s reason=%q", w.Code, w.Body, b.reason)
	}

	b.err = fmt.Errorf("permission request r: %w", agent.ErrPermissionClosed)
	w = httptest.NewRecorder()
	s.handleAgentPermission(w, httptest.NewRequest(http.MethodPost, "/api/agent/permission", strings.NewReader(`{"request_id":"r","policy":"allow_once"}`)))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("late answer: %d %s, want 409 with a reason", w.Code, w.Body)
	}
}
