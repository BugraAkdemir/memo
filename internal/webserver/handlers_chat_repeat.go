package webserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

// ErrChatBusy is returned by TruncateChat while the chat is answering.
var ErrChatBusy = errors.New("this chat is answering right now")

// ChatRepeatBridge lets a question be asked again. *app.App implements it
// (asserted there).
type ChatRepeatBridge interface {
	TruncateChat(chatID string, index int) (removed int, attachment *RepeatAttachment, err error)
}

// RepeatAttachment is the picture or document of the removed question.
type RepeatAttachment struct {
	Name string `json:"name"`
	Data []byte `json:"data"` // base64 in JSON
}

// AnswerMemoryBridge says which memories went into an answer. *app.App
// implements it (asserted there).
type AnswerMemoryBridge interface {
	AnswerMemories(chatID string, index int) (list []AnswerMemory, ok bool)
}

// What became of a memory since the answer; "" when it is as it was.
const (
	AnswerMemoryChanged = "changed"
	AnswerMemoryGone    = "gone"    // deleted, or merged into another one
	AnswerMemoryUnknown = "unknown" // the memory cannot be read right now
)

// AnswerMemory is a memory that went into an answer, as it is now. Of one that is
// gone only the beginning of what it said is left, or nothing.
type AnswerMemory struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // "fact", "conversation" or "mail"
	Text  string `json:"text"`
	Date  string `json:"date,omitempty"`
	State string `json:"state,omitempty"`
}

// handleTruncateMessages implements POST /api/messages/truncate {"chat_id",
// "index"}: removes the person's message at index and everything after it, so
// that it can be sent again. Same access as deleting a message.
func (s *Server) handleTruncateMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(ChatRepeatBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	var req struct {
		ChatID string `json:"chat_id"`
		Index  *int   `json:"index"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ChatID == "" || req.Index == nil {
		http.Error(w, "chat_id and index required", http.StatusBadRequest)
		return
	}
	removed, attachment, err := b.TruncateChat(req.ChatID, *req.Index)
	if errors.Is(err, ErrChatBusy) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"removed": removed, "attachment": attachment})
}

// handleMessageMemories implements GET /api/messages/memories?chat_id=&index=:
// the memories that went into an answer. It shows memory content, so it needs
// the memory permission, unlike the messages themselves.
func (s *Server) handleMessageMemories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(AnswerMemoryBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	index, err := strconv.Atoi(r.URL.Query().Get("index"))
	if err != nil {
		http.Error(w, "index required", http.StatusBadRequest)
		return
	}
	list, found := b.AnswerMemories(r.URL.Query().Get("chat_id"), index)
	if !found {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	writeJSON(w, list)
}
