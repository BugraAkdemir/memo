// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"encoding/json"
	"net/http"
)

// onlyThisComputerBridge is the switch "Only on this computer" (Settings ›
// Privacy). Optional, like telemetryBridge.
type onlyThisComputerBridge interface {
	GetOnlyThisComputer() bool
	SetOnlyThisComputer(on bool) error
	LocalModelOnThisComputer() bool
}

// handleOnlyThisComputer reads (GET) or turns (PUT {"enabled": bool}) the switch.
// Everybody may read it, because the chat says where a message goes; turning it
// changes what every account of this Memo can use, so that is for admins (see
// the route).
func (s *Server) handleOnlyThisComputer(w http.ResponseWriter, r *http.Request) {
	b, ok := s.fullBridge.(onlyThisComputerBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil || req.Enabled == nil {
			http.Error(w, `body must be {"enabled": true} or {"enabled": false}`, http.StatusBadRequest)
			return
		}
		if err := b.SetOnlyThisComputer(*req.Enabled); err != nil {
			http.Error(w, "could not save the setting", http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "GET, PUT", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]bool{
		"enabled":                      b.GetOnlyThisComputer(),
		"local_model_on_this_computer": b.LocalModelOnThisComputer(),
	})
}
