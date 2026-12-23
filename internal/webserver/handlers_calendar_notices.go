package webserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"memo/internal/calendar"
)

// ErrCalendarNoticeAction: the answer does not fit the notice.
var ErrCalendarNoticeAction = errors.New("this answer does not fit the notice")

// CalendarNoticeBridge serves what messages did to the calendar, and what Memo
// asks before doing anything. *app.App implements it (asserted there).
type CalendarNoticeBridge interface {
	CalendarNotices() ([]calendar.Notice, error)
	AnswerCalendarNotice(id, action, eventID string) error
}

// handleCalendarNotices implements GET /api/calendar/notices and
// POST /api/calendar/notices/{id} {"action": "accept|undo|dismiss", "event_id"}.
func (s *Server) handleCalendarNotices(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarNoticeBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}
	path := strings.Replace(r.URL.Path, "/api/v1/", "/api/", 1)
	id := strings.TrimPrefix(strings.TrimPrefix(path, "/api/calendar/notices"), "/")
	switch {
	case r.Method == http.MethodGet && id == "":
		notices, err := bridge.CalendarNotices()
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if notices == nil {
			notices = []calendar.Notice{}
		}
		writeJSON(w, notices)
	case r.Method == http.MethodPost && id != "":
		var body struct {
			Action  string `json:"action"`
			EventID string `json:"event_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		switch err := bridge.AnswerCalendarNotice(id, body.Action, body.EventID); {
		case errors.Is(err, calendar.ErrNoticeNotFound):
			jsonError(w, err.Error(), http.StatusNotFound)
		case errors.Is(err, ErrCalendarNoticeAction):
			jsonError(w, err.Error(), http.StatusBadRequest)
		case err != nil:
			jsonError(w, err.Error(), http.StatusInternalServerError)
		default:
			writeJSON(w, map[string]bool{"ok": true})
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
