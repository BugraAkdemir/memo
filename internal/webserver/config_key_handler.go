package webserver

import (
	"encoding/json"
	"errors"
	"net/http"

	"memo/internal/config"
)

// handleConfigKey changes one setting by its config.yaml name, for
// `memo config set` against a running backend. Write only: the settings file
// holds keys and tokens, so there is no GET that would read them out over the
// network (the command reads the file itself). The remote_access section is
// refused in config.SetKey.
func (s *Server) handleConfigKey(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "PUT only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	stored, err := s.fullBridge.SetConfigKey(req.Key, req.Value)
	if err != nil {
		status := http.StatusInternalServerError
		var keyErr *config.KeyError
		if errors.As(err, &keyErr) {
			status = http.StatusBadRequest
		}
		writeAPIError(w, status, err)
		return
	}
	writeJSON(w, map[string]string{"key": req.Key, "value": stored})
}
