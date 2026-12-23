// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"memo/internal/calendar"
)

// CalendarEditBridge is what the calendar screen needs beyond CalendarBridge:
// whole events, one or all of a series, quick add and .ics files. *app.App
// implements it (asserted there).
type CalendarEditBridge interface {
	CreateCalendarEvent(e calendar.Event) (calendar.Event, error)
	// UpdateCalendarEvent changes one event; all includes the rest of its series.
	UpdateCalendarEvent(id string, e calendar.Event, all bool) (calendar.Event, error)
	// DraftCalendarEvent reads an event from a sentence, for the person to confirm.
	DraftCalendarEvent(ctx context.Context, text string, now time.Time) calendar.Draft
	ExportCalendar(ctx context.Context) (string, error)
	ImportCalendar(ctx context.Context, data string) (calendar.ImportResult, error)
}

const maxQuickAddLength = 500

// readCalendarEvent reads the body of a POST or PUT of an event. It has answered
// the request itself when ok is false.
func readCalendarEvent(w http.ResponseWriter, r *http.Request) (e calendar.Event, ok bool) {
	var body struct {
		Title       string           `json:"title"`
		StartTime   string           `json:"start_time"`
		EndTime     string           `json:"end_time"`
		AllDay      bool             `json:"all_day"`
		Description string           `json:"description"`
		Repeat      *calendar.Repeat `json:"repeat"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return e, false
	}
	e.Title, e.Description = strings.TrimSpace(body.Title), body.Description
	e.AllDay, e.Repeat = body.AllDay, body.Repeat
	if e.Title == "" {
		// Whitespace-only used to pass and create an event with an
		// invisible title (found live).
		jsonError(w, "title is required", http.StatusBadRequest)
		return e, false
	}
	var err error
	if e.StartTime, err = time.Parse(time.RFC3339, body.StartTime); err != nil {
		jsonError(w, "invalid start_time: use RFC3339", http.StatusBadRequest)
		return e, false
	}
	if body.EndTime != "" {
		end, err := time.Parse(time.RFC3339, body.EndTime)
		if err != nil {
			jsonError(w, "invalid end_time: use RFC3339", http.StatusBadRequest)
			return e, false
		}
		if end.Before(e.StartTime) {
			jsonError(w, "end_time is before start_time", http.StatusBadRequest)
			return e, false
		}
		e.EndTime = &end
	}
	return e, true
}

// calendarError answers with the status that fits what went wrong.
func calendarError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, calendar.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, calendar.ErrInvalid), errors.Is(err, calendar.ErrNotICS):
		status = http.StatusBadRequest
	}
	jsonError(w, err.Error(), status)
}

// handleCalendarEventUpdate implements PUT /api/calendar/events/{id}. With the id
// of one event of a series, scope=all changes the whole series.
func (s *Server) handleCalendarEventUpdate(w http.ResponseWriter, r *http.Request, id string) {
	bridge, ok := s.bridge.(CalendarEditBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}
	e, ok := readCalendarEvent(w, r)
	if !ok {
		return
	}
	saved, err := bridge.UpdateCalendarEvent(id, e, r.URL.Query().Get("scope") == "all")
	if err != nil {
		calendarError(w, err)
		return
	}
	writeJSON(w, saved)
}

// handleCalendarDraft implements POST /api/calendar/draft {text, now}: what a
// sentence says, not saved. now is the person's clock, with its UTC offset.
func (s *Server) handleCalendarDraft(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarEditBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Text string `json:"text"`
		Now  string `json:"now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" || len(text) > 4*maxQuickAddLength {
		jsonError(w, "text is required, one sentence", http.StatusBadRequest)
		return
	}
	now := time.Now()
	if t, err := time.Parse(time.RFC3339, body.Now); err == nil {
		now = t
	}
	writeJSON(w, bridge.DraftCalendarEvent(r.Context(), text, now))
}

// handleCalendarExport implements GET /api/calendar/export.ics.
func (s *Server) handleCalendarExport(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarEditBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := bridge.ExportCalendar(r.Context())
	if err != nil {
		calendarError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="memo-calendar.ics"`)
	_, _ = w.Write([]byte(data))
}

// handleCalendarImport implements POST /api/calendar/import {ics}.
func (s *Server) handleCalendarImport(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarEditBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ICS string `json:"ics"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			jsonError(w, "the file is too large", http.StatusRequestEntityTooLarge)
			return
		}
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	result, err := bridge.ImportCalendar(r.Context(), body.ICS)
	if err != nil {
		calendarError(w, err)
		return
	}
	writeJSON(w, result)
}
