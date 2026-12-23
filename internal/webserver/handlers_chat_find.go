package webserver

import (
	"encoding/json"
	"net/http"

	"memo/internal/sessions"
)

// ChatFinderBridge is how the chat list finds an old chat again. *app.App
// implements it (asserted there).
type ChatFinderBridge interface {
	SetChatPinned(id string, pinned bool) error
	SearchChats(query string) []sessions.SearchHit
}

// handlePinChat implements POST /api/chats/pin {"id", "pinned"}. Same access as
// renaming a chat.
func (s *Server) handlePinChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(ChatFinderBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	var req struct {
		ID     string `json:"id"`
		Pinned bool   `json:"pinned"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := b.SetChatPinned(req.ID, req.Pinned); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]bool{"pinned": req.Pinned})
}

// handleSearchChats implements GET /api/chats/search?q=… — the chats with a
// message that contains q. Read-only, with the same access as listing the chats
// and reading their messages.
func (s *Server) handleSearchChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(ChatFinderBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	writeJSON(w, b.SearchChats(r.URL.Query().Get("q")))
}
