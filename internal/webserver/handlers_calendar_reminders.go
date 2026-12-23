// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"memo/internal/calendar"
)

// CalendarReminderBridge serves the reminders a client shows on its own screen.
// *app.App implements it (asserted there).
type CalendarReminderBridge interface {
	CalendarReminders() ([]calendar.DueReminder, error)
	// AnswerCalendarReminder dismisses the reminder, or hides it for snooze.
	AnswerCalendarReminder(eventID string, start time.Time, snooze time.Duration) error
}

const (
	defaultSnoozeMinutes = 10
	maxSnoozeMinutes     = 24 * 60
)

// handleCalendarReminders implements GET /api/calendar/reminders and
// POST /api/calendar/reminders/{event id}
// {"action": "dismiss|snooze", "start_time": as the GET returned it, "minutes"}.
func (s *Server) handleCalendarReminders(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarReminderBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}
	path := strings.Replace(r.URL.Path, "/api/v1/", "/api/", 1)
	id := strings.TrimPrefix(strings.TrimPrefix(path, "/api/calendar/reminders"), "/")
	switch {
	case r.Method == http.MethodGet && id == "":
		due, err := bridge.CalendarReminders()
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if due == nil {
			due = []calendar.DueReminder{}
		}
		writeJSON(w, due)
	case r.Method == http.MethodPost && id != "":
		var body struct {
			Action    string `json:"action"`
			StartTime string `json:"start_time"`
			Minutes   int    `json:"minutes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		start, err := time.Parse(time.RFC3339, body.StartTime)
		if err != nil {
			jsonError(w, "invalid start_time: use RFC3339", http.StatusBadRequest)
			return
		}
		var snooze time.Duration
		switch body.Action {
		case "dismiss":
		case "snooze":
			minutes := body.Minutes
			if minutes <= 0 {
				minutes = defaultSnoozeMinutes
			}
			snooze = time.Duration(min(minutes, maxSnoozeMinutes)) * time.Minute
		default:
			jsonError(w, "action must be dismiss or snooze", http.StatusBadRequest)
			return
		}
		if err := bridge.AnswerCalendarReminder(id, start, snooze); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
