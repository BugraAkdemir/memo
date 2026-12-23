// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"memo/internal/memory"
	"memo/internal/memory/memcmd"
)

// memoryCommandAllowed reports whether r's caller may send message: /remember,
// /forget and /unforget read and change memory through the chat endpoints, so
// they need the same permission as the memory endpoints.
func (s *Server) memoryCommandAllowed(r *http.Request, message string) bool {
	_, isCommand := memcmd.Parse(message)
	return !isCommand || s.callerHasPermission(r, hasMemoryPerm)
}

// handleMemoryForgetSearch lists what /forget would delete: GET ?q&chat_id
// (&chats=1 for old chat messages instead of saved facts)&limit → {results,
// total}. Whole words only, no wildcards; it deletes nothing.
func (s *Server) handleMemoryForgetSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	results, total, err := s.fullBridge.SearchMemoriesToForget(q.Get("chat_id"), q.Get("q"), q.Get("chats") == "1", limit)
	if errors.Is(err, memory.ErrNoWords) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if results == nil {
		results = []memory.MemoryResult{}
	}
	writeJSON(w, map[string]any{"results": results, "total": total})
}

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

// handleMemoryDreamRuns lists what Dream and the daily duplicate pass merged
// in the last 30 days: GET → [{id, at, reason, changes: [{from, into}]}].
func (s *Server) handleMemoryDreamRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	runs, err := s.fullBridge.ListMemoryTidyRuns()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if runs == nil {
		runs = []memory.TidyRun{}
	}
	writeJSON(w, runs)
}

// handleMemoryDreamUndo undoes one run as a whole: POST {id} → {restored}.
func (s *Server) handleMemoryDreamUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	n, err := s.fullBridge.UndoMemoryTidyRun(body.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int{"restored": n})
}

// saveMemoryInChat answers a /remember typed in a chat: {ok, project} says
// which memory it went into ("" = general), {ok: false, reason} why nothing was
// saved ("memory_off", "no_project").
func (s *Server) saveMemoryInChat(w http.ResponseWriter, chatID, content, tags string) {
	project, err := s.fullBridge.SaveExplicitMemoryInChat(chatID, content, tags)
	switch {
	case errors.Is(err, memory.ErrMemoryOff):
		writeJSON(w, map[string]any{"ok": false, "reason": "memory_off"})
	case errors.Is(err, memory.ErrNoProject):
		writeJSON(w, map[string]any{"ok": false, "reason": "no_project"})
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, map[string]any{"ok": true, "project": project})
	}
}

// handleMemoryFromChat says what Memo keeps of a chat, for the question "also
// forget it?" when the chat is deleted: GET ?chat_id → {facts, messages}.
func (s *Server) handleMemoryFromChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	facts, messages, err := s.fullBridge.CountChatMemories(r.URL.Query().Get("chat_id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int{"facts": facts, "messages": messages})
}

// forgetChatMemories is the forget_memories part of deleting a chat. It has
// answered the request when it returns false.
func (s *Server) forgetChatMemories(w http.ResponseWriter, r *http.Request, chatID string) bool {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return false
	}
	if !s.callerHasPermission(r, hasMemoryPerm) {
		http.Error(w, "forbidden: missing permission", http.StatusForbidden)
		return false
	}
	if _, err := s.fullBridge.ForgetChatMemories(chatID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	return true
}

// handleMemoryLearned lists the facts Memo learned by itself, newest first:
// GET ?limit → [{id, content, timestamp, session_id, …}].
func (s *Server) handleMemoryLearned(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	facts, err := s.fullBridge.ListLearnedFacts(limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if facts == nil {
		facts = []memory.MemoryResult{}
	}
	writeJSON(w, facts)
}

// handleMemoryLearnedUndo takes back a fact Memo learned by itself: POST {id}
// → {undone}. false: it is gone already or a person has edited it.
func (s *Server) handleMemoryLearnedUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	ok, err := s.fullBridge.UndoLearnedFact(body.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"undone": ok})
}
