package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/agent"
)

type changesBridge struct {
	*swarmStubBridge
	asked []string
}

func (b *changesBridge) AgentTurnChanges(chatID, turnID string) ([]agent.FileDiff, error) {
	b.asked = []string{chatID, turnID}
	if turnID != "t1" {
		return nil, agent.ErrNothingToUndo
	}
	return []agent.FileDiff{{FileChange: agent.FileChange{Name: "a.go", Added: 3}, Diff: "+x"}}, nil
}

func (b *changesBridge) UndoAgentTurn(chatID, turnID, name string) (agent.TurnUndo, error) {
	b.asked = []string{chatID, turnID, name}
	return agent.TurnUndo{Restored: []string{name}, Kept: []string{}}, nil
}

func TestHandleAgentChanges(t *testing.T) {
	b := &changesBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}
	call := func(method, target, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleAgentChanges(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		return w
	}

	w := call(http.MethodGet, "/api/agent/changes?chat_id=c1&turn_id=t1", "")
	for _, want := range []string{`"name":"a.go"`, `"added":3`, `"diff":"+x"`} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Errorf("GET: %d %s, want %s", w.Code, w.Body, want)
		}
	}
	if w := call(http.MethodGet, "/api/agent/changes?chat_id=c1&turn_id=old", ""); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("unknown turn: %d %s", w.Code, w.Body)
	}
	if w := call(http.MethodPost, "/api/agent/changes", `{"chat_id":"c1","turn_id":"t1","name":"a.go"}`); w.Code != http.StatusOK || strings.Join(b.asked, " ") != "c1 t1 a.go" {
		t.Errorf("POST: %d %s asked %v", w.Code, w.Body, b.asked)
	}
	if w := call(http.MethodDelete, "/api/agent/changes", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE: %d", w.Code)
	}
}
