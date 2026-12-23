package webserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/api"
)

// turnBridge is a FullBridge whose turns can outlive their request.
type turnBridge struct {
	*swarmStubBridge
	finished chan struct{}
	stopped  string
	began    string
}

func (b *turnBridge) BeginChatTurn(request context.Context, chatID string) (context.Context, bool, func()) {
	b.began = chatID
	return context.WithoutCancel(request), false, func() { close(b.finished) }
}
func (b *turnBridge) StopChatTurn(chatID string) bool {
	b.stopped = chatID
	return chatID == "busy"
}
func (b *turnBridge) ChatTurn(chatID string) ChatTurnStatus {
	return ChatTurnStatus{Running: chatID == "busy"}
}

// The client leaves in the middle: the handler returns, and the rest of the turn
// is still read, so nothing in it waits for a reader.
func TestSendStream_ClientLeaves_TheTurnIsReadToItsEnd(t *testing.T) {
	produced := make(chan struct{})
	b := &turnBridge{finished: make(chan struct{})}
	b.swarmStubBridge = &swarmStubBridge{
		sendMessageStreamTo: func(ctx context.Context, _, _ string) <-chan api.StreamChunk {
			ch := make(chan api.StreamChunk) // unbuffered: blocks without a reader
			go func() {
				defer close(ch)
				for i := 0; i < 500; i++ {
					select {
					case ch <- api.StreamChunk{Content: "x"}:
					case <-ctx.Done():
						t.Error("the turn was cancelled together with its request")
						return
					}
				}
				close(produced)
			}()
			return ch
		},
	}
	s := &Server{fullBridge: b}
	ctx, leave := context.WithCancel(context.Background())
	leave()
	req := httptest.NewRequest(http.MethodPost, "/api/send/stream", strings.NewReader(`{"message":"hello","chat_id":"chat-A"}`)).WithContext(ctx)
	s.handleSendStream(httptest.NewRecorder(), req)

	for name, done := range map[string]chan struct{}{"produced": produced, "finished": b.finished} {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("the turn was never %s", name)
		}
	}
	if b.began != "chat-A" {
		t.Errorf("the turn was registered for chat %q", b.began)
	}
}

func TestStopChat(t *testing.T) {
	b := &turnBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}
	for chat, want := range map[string]string{"busy": `"stopped":true`, "idle": `"stopped":false`} {
		w := httptest.NewRecorder()
		s.handleStopChat(w, httptest.NewRequest(http.MethodPost, "/api/chats/stop", strings.NewReader(`{"chat_id":"`+chat+`"}`)))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) || b.stopped != chat {
			t.Errorf("%s: %d %s (stopped %q)", chat, w.Code, w.Body.String(), b.stopped)
		}
	}
	w := httptest.NewRecorder()
	s.handleStopChat(w, httptest.NewRequest(http.MethodGet, "/api/chats/stop", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
}

func TestChatTurnStatus(t *testing.T) {
	s := &Server{fullBridge: &turnBridge{swarmStubBridge: &swarmStubBridge{}}}
	w := httptest.NewRecorder()
	s.handleChatTurn(w, httptest.NewRequest(http.MethodGet, "/api/chats/turn?chat_id=busy", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"running":true`) {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.handleChatTurn(w, httptest.NewRequest(http.MethodGet, "/api/chats/turn", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("without chat_id: %d", w.Code)
	}
}
