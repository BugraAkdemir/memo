package webserver

import (
	"encoding/json"
	"net/http"
)

// PauseBridge is implemented by *app.App (asserted there).
type PauseBridge interface {
	EverythingPaused() bool
	SetEverythingPaused(paused bool) error
}

// handlePause implements GET and PUT /api/pause: the switch that stops
// everything Memo does without being asked.
func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(PauseBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var req struct {
			Paused *bool `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Paused == nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := bridge.SetEverythingPaused(*req.Paused); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]bool{"paused": bridge.EverythingPaused()})
}
