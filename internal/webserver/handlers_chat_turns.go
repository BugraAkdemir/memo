package webserver

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"memo/internal/agent"
	"memo/internal/api"
)

// ChatTurnBridge lets a turn outlive the request that started it, and be stopped
// by an explicit call. *app.App implements it (asserted there); a bridge that
// does not keeps its turns on the request.
type ChatTurnBridge interface {
	// BeginChatTurn returns the context to run a turn on and whether the turn is
	// private (Incognito). finish must be called once its stream has been read to
	// the end.
	BeginChatTurn(request context.Context, chatID string) (ctx context.Context, private bool, finish func())
	StopChatTurn(chatID string) bool
	ChatTurn(chatID string) ChatTurnStatus
}

// ChatTurnStatus is what a chat is doing right now.
type ChatTurnStatus struct {
	Running bool `json:"running"`
	// Permission is the question the turn is waiting on, if any.
	Permission *agent.AgentEvent `json:"permission,omitempty"`
}

// chatPermissionWait is how long a tool call of a streamed turn waits for an
// answer. The person may be looking at another chat, or have put the phone away
// for a moment; after that the answer is no.
const chatPermissionWait = 10 * time.Minute

func (s *Server) beginChatTurn(r *http.Request, chatID string) (ctx context.Context, private bool, finish func()) {
	if b, ok := s.fullBridge.(ChatTurnBridge); ok {
		return b.BeginChatTurn(r.Context(), chatID)
	}
	return r.Context(), s.fullBridge != nil && s.fullBridge.GetIncognito(), func() {}
}

// streamChatTurn sends a turn to the client that started it. When the client
// leaves, the turn goes on: the rest is read and thrown away, so that nothing in
// the turn waits for a reader and its answer is saved.
func (s *Server) streamChatTurn(w http.ResponseWriter, r *http.Request, flusher http.Flusher, ch <-chan api.StreamChunk, finish func()) {
	defer readToEnd(ch, finish)
	streamSSE(r.Context(), w, flusher, ch)
}

func readToEnd(ch <-chan api.StreamChunk, finish func()) {
	go func() {
		defer finish()
		for range ch {
		}
	}()
}

// handleStopChat implements POST /api/chats/stop {"chat_id"} — the stop button.
// Closing the connection no longer stops anything. Same access as sending a
// message. "stopped" is false when nothing was running.
func (s *Server) handleStopChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(ChatTurnBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	var req struct {
		ChatID string `json:"chat_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"stopped": b.StopChatTurn(req.ChatID)})
}

// handleChatTurn implements GET /api/chats/turn?chat_id=… — asked by a client
// that opens a chat, to show that its answer is still being worked on. Read-only,
// like /api/chats/streaming.
func (s *Server) handleChatTurn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(ChatTurnBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	chatID := r.URL.Query().Get("chat_id")
	if chatID == "" {
		http.Error(w, "chat_id required", http.StatusBadRequest)
		return
	}
	st := b.ChatTurn(chatID)
	if !s.callerHasPermission(r, hasAgentPerm) {
		st.Permission = nil // this account could not answer it
	}
	writeJSON(w, st)
}
