// SPDX-License-Identifier: AGPL-3.0-or-later
package webserver

import (
	"encoding/json"
	"net/http"
)

// memoryNotesBridge is the optional slice of the app the memory notes
// endpoints need (internal/app/memory_notes.go); optional so FullBridge
// test fakes stay untouched. Results are typed any because this package
// cannot import app.
type memoryNotesBridge interface {
	MemoryNotesPools() any
	SyncMemoryNotesNow() (any, error)
	LinkMemoryNotesVault(vault string) (any, error)
}

func (s *Server) memoryNotes(w http.ResponseWriter) (memoryNotesBridge, bool) {
	mb, ok := s.bridge.(memoryNotesBridge)
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
	}
	return mb, ok
}

// handleMemoryNotes: GET lists the note folders.
func (s *Server) handleMemoryNotes(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.memoryNotes(w)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"pools": mb.MemoryNotesPools()})
}

// handleMemoryNotesSync: POST runs one sync now.
func (s *Server) handleMemoryNotesSync(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.memoryNotes(w)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rep, err := mb.SyncMemoryNotesNow()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, rep)
}

// handleMemoryNotesVault: POST {"vault": "/abs/path"} links the note
// folders into an Obsidian vault.
func (s *Server) handleMemoryNotesVault(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.memoryNotes(w)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Vault string `json:"vault"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil || body.Vault == "" {
		http.Error(w, "vault is required", http.StatusBadRequest)
		return
	}
	links, err := mb.LinkMemoryNotesVault(body.Vault)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"links": links})
}
