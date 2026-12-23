package webserver

import (
	"encoding/json"
	"fmt"
	"net/http"

	"memo/internal/models"
)

// activityWatcher is the optional bridge method behind ?stream=1 (App has it).
type activityWatcher interface {
	WatchActivity() (models.ActivityStatus, <-chan struct{})
}

// GET /api/mascot/activity — coarse app-wide "what is Memo doing right
// now" signal, polled by the standalone desktop mascot window, which has
// no chat context of its own to read a per-chat SSE stream from. See
// models.ActivityStatus's doc comment for what it does and doesn't cover.
//
// With ?stream=1 the answer is an event stream instead: the status at once and
// again whenever it changes, so that a desktop that always shows it does not
// have to ask all day long.
func (s *Server) handleMascotActivity(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	watcher, canWatch := s.fullBridge.(activityWatcher)
	flusher, canFlush := w.(http.Flusher)
	if r.URL.Query().Get("stream") != "1" || !canWatch || !canFlush {
		writeJSON(w, s.fullBridge.GetActivityStatus())
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	for {
		status, changed := watcher.WatchActivity()
		data, err := json.Marshal(status)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		flusher.Flush()
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
	}
}
