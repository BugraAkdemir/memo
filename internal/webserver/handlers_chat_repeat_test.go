package webserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type repeatBridge struct {
	*swarmStubBridge
	chatID string
	index  int
	err    error
}

func (b *repeatBridge) TruncateChat(chatID string, index int) (int, *RepeatAttachment, error) {
	b.chatID, b.index = chatID, index
	if b.err != nil {
		return 0, nil, b.err
	}
	return 2, &RepeatAttachment{Name: "kira.pdf", Data: []byte("Rent")}, nil
}

func (b *repeatBridge) AnswerMemories(chatID string, index int) ([]AnswerMemory, bool) {
	if chatID != "c1" || index != 1 {
		return nil, false
	}
	return []AnswerMemory{{ID: "m1", Kind: "fact", Text: "Likes tea", State: AnswerMemoryGone}}, true
}

func TestTruncateMessages(t *testing.T) {
	b := &repeatBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}
	call := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleTruncateMessages(w, httptest.NewRequest(method, "/api/messages/truncate", strings.NewReader(body)))
		return w
	}
	w := call(http.MethodPost, `{"chat_id":"c1","index":0}`)
	if w.Code != http.StatusOK || b.chatID != "c1" || !strings.Contains(w.Body.String(), `"removed":2`) ||
		!strings.Contains(w.Body.String(), `"data":"UmVudA=="`) {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
	// Without an index nothing may be removed: 0 would be the whole chat.
	b.chatID = ""
	for _, body := range []string{`{"chat_id":"c1"}`, `{"index":0}`, "nonsense"} {
		if w := call(http.MethodPost, body); w.Code != http.StatusBadRequest || b.chatID != "" {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if w := call(http.MethodGet, ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
	b.err = ErrChatBusy
	if w := call(http.MethodPost, `{"chat_id":"c1","index":0}`); w.Code != http.StatusConflict {
		t.Errorf("busy: %d", w.Code)
	}
	b.err = errors.New("not there")
	if w := call(http.MethodPost, `{"chat_id":"c1","index":0}`); w.Code != http.StatusBadRequest {
		t.Errorf("refused: %d", w.Code)
	}
}

func TestMessageMemories(t *testing.T) {
	s := &Server{fullBridge: &repeatBridge{swarmStubBridge: &swarmStubBridge{}}}
	for query, want := range map[string]int{
		"chat_id=c1&index=1": http.StatusOK,
		"chat_id=c1&index=7": http.StatusNotFound,
		"chat_id=c1":         http.StatusBadRequest,
	} {
		w := httptest.NewRecorder()
		s.handleMessageMemories(w, httptest.NewRequest(http.MethodGet, "/api/messages/memories?"+query, nil))
		if w.Code != want {
			t.Errorf("%s: %d, want %d", query, w.Code, want)
		}
		if want == http.StatusOK && !strings.Contains(w.Body.String(), `"state":"gone"`) {
			t.Errorf("%s", w.Body.String())
		}
	}
}

// What a memory says is memory content: an account without that permission may
// read the chat, not the memories behind its answers.
func TestMessageMemories_NeedTheMemoryPermission(t *testing.T) {
	base := startRestricted(t)
	if st, _ := do(t, "GET", base+"/api/messages/memories?chat_id=c1&index=1", "user-session", ""); st != http.StatusForbidden {
		t.Errorf("status %d, want 403", st)
	}
}
