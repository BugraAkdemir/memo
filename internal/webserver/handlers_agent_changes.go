package webserver

import (
	"encoding/json"
	"errors"
	"net/http"

	"memo/internal/agent"
)

// handleAgentChanges: GET lists the files one agent turn changed, with the
// changed lines; POST takes them back, all or one by name.
func (s *Server) handleAgentChanges(w http.ResponseWriter, r *http.Request) {
	if (r.Method != http.MethodGet && r.Method != http.MethodPost) || s.fullBridge == nil {
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	var (
		answer any
		err    error
	)
	if r.Method == http.MethodGet {
		answer, err = s.fullBridge.AgentTurnChanges(r.URL.Query().Get("chat_id"), r.URL.Query().Get("turn_id"))
	} else {
		var req struct {
			ChatID string `json:"chat_id"`
			TurnID string `json:"turn_id"`
			Name   string `json:"name"`
		}
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		answer, err = s.fullBridge.UndoAgentTurn(req.ChatID, req.TurnID, req.Name)
	}
	switch {
	case errors.Is(err, agent.ErrNothingToUndo):
		jsonError(w, s.t("Bu değişikliklerin kaydı artık yok.", "There is no record of these changes any more."), http.StatusNotFound)
	case err != nil:
		jsonError(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, answer)
	}
}
