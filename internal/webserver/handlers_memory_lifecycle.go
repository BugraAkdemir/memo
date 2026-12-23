// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"encoding/json"
	"net/http"
	"strconv"

	"memo/internal/memory"
)

// handleMemoryDeleted lists "Recently deleted": GET ?limit&offset →
// {results, total, keep_days}.
func (s *Server) handleMemoryDeleted(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	results, total, err := s.fullBridge.ListDeletedMemories(limit, max(offset, 0))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if results == nil {
		results = []memory.DeletedMemory{}
	}
	writeJSON(w, map[string]any{"results": results, "total": total, "keep_days": memory.DeletedKeepDays})
}

// handleMemoryRestore brings deleted memories back: POST {ids} → {restored}.
func (s *Server) handleMemoryRestore(w http.ResponseWriter, r *http.Request) {
	ids, ok := s.memoryIDs(w, r)
	if !ok {
		return
	}
	n, err := s.fullBridge.RestoreMemories(ids)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int{"restored": n})
}

// handleMemoryPurge removes already deleted memories for good: POST {ids} →
// {purged}. A memory that is not in "Recently deleted" is never touched.
func (s *Server) handleMemoryPurge(w http.ResponseWriter, r *http.Request) {
	ids, ok := s.memoryIDs(w, r)
	if !ok {
		return
	}
	n, err := s.fullBridge.PurgeDeletedMemories(ids)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int{"purged": n})
}

// memoryIDs reads the {ids: [...]} body the endpoints above share.
func (s *Server) memoryIDs(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return nil, false
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.IDs) == 0 {
		http.Error(w, "ids required", http.StatusBadRequest)
		return nil, false
	}
	return body.IDs, true
}
