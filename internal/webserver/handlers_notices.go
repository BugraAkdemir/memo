package webserver

import (
	"encoding/json"
	"net/http"
	"slices"
)

// NoticeBridge reports trouble with the person's own data that they would not see
// otherwise. *app.App implements it (asserted there).
type NoticeBridge interface {
	Notices() []Notice
	DismissNotice(id string) error
}

// Notice is one thing the app shows until it is dismissed or solved. The words
// belong to the client, which picks them by Kind.
type Notice struct {
	ID string `json:"id"`
	// Kind is config_reset (config.yaml was unreadable, every setting is back to
	// its default), config_partial (only the unreadable values are), chats_damaged
	// (Count chat files could not be read), chats_not_saved or mcp_general_memory
	// (the agents in Names reach the general memory, which they did not up to 5.2).
	Kind string `json:"kind"`
	// Path is where the original data was kept.
	Path string `json:"path,omitempty"`
	// Count is how many files a chats_damaged notice is about.
	Count int `json:"count,omitempty"`
	// Detail is the raw reason of a chats_not_saved notice.
	Detail string `json:"detail,omitempty"`
	// Names are the connected agents a mcp_general_memory notice is about.
	Names []string `json:"names,omitempty"`
	// AdminOnly keeps the notice from accounts that could not act on it.
	AdminOnly bool `json:"-"`
}

// handleNotices implements GET /api/notices. Read-only and shown to everybody who
// can chat: a chat that is not being saved concerns them all.
func (s *Server) handleNotices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(NoticeBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	notices := b.Notices()
	if !s.callerIsAdmin(r) {
		notices = slices.DeleteFunc(notices, func(n Notice) bool { return n.AdminOnly })
	}
	writeJSON(w, notices)
}

// handleDismissNotice implements POST /api/notices/dismiss {"id"}. It changes the
// settings of the whole install, so the route is admin-only.
func (s *Server) handleDismissNotice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	b, ok := s.fullBridge.(NoticeBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	if err := b.DismissNotice(req.ID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
