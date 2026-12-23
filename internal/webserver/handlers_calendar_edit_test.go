// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/calendar"
	"memo/internal/config"
)

type calendarEditBridge struct {
	calendarMoodStubBridge
	created, updated calendar.Event
	updatedID        string
	all              bool
	draftNow         time.Time
	imported         string
}

func (b *calendarEditBridge) CreateCalendarEvent(e calendar.Event) (calendar.Event, error) {
	if e.Repeat != nil && e.Repeat.Freq == "sometimes" {
		return calendar.Event{}, fmt.Errorf("%w: unknown repeat", calendar.ErrInvalid)
	}
	b.created = e
	return e, nil
}

func (b *calendarEditBridge) UpdateCalendarEvent(id string, e calendar.Event, all bool) (calendar.Event, error) {
	if id == "gone" {
		return calendar.Event{}, calendar.ErrNotFound
	}
	b.updatedID, b.updated, b.all = id, e, all
	return e, nil
}

func (b *calendarEditBridge) DraftCalendarEvent(_ context.Context, text string, now time.Time) calendar.Draft {
	b.draftNow = now
	return calendar.Draft{Title: text}
}

func (b *calendarEditBridge) ExportCalendar(context.Context) (string, error) {
	return "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", nil
}

func (b *calendarEditBridge) ImportCalendar(_ context.Context, data string) (calendar.ImportResult, error) {
	if !strings.HasPrefix(data, "BEGIN:VCALENDAR") {
		return calendar.ImportResult{}, calendar.ErrNotICS
	}
	b.imported = data
	return calendar.ImportResult{Added: 2, Known: 1}, nil
}

func call(handler http.HandlerFunc, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestCalendarEvent_AddAndChangeEverything(t *testing.T) {
	b := &calendarEditBridge{}
	s := New(b)
	const event = `{"title":" Piano ","start_time":"2026-12-28T10:00:00+03:00","end_time":"2026-12-28T11:00:00+03:00",
		"description":"Bring the book","repeat":{"freq":"weekly","days":[1],"until":"2027-06-30"}}`

	if w := call(s.handleCalendarEvents, http.MethodPost, "/api/calendar/events", event); w.Code != http.StatusCreated {
		t.Fatalf("POST = %d %s", w.Code, w.Body.String())
	}
	if e := b.created; e.Title != "Piano" || e.EndTime == nil || e.Repeat == nil || e.Repeat.Until != "2027-06-30" || e.Description != "Bring the book" {
		t.Errorf("created %+v", e)
	}

	w := call(s.handleCalendarEvent, http.MethodPut, "/api/v1/calendar/events/s1@1798441200?scope=all", event)
	if w.Code != http.StatusOK || b.updatedID != "s1@1798441200" || !b.all || b.updated.Title != "Piano" {
		t.Errorf("PUT all = %d %s, id %q, all %v", w.Code, w.Body.String(), b.updatedID, b.all)
	}
	if w := call(s.handleCalendarEvent, http.MethodPut, "/api/calendar/events/s1@1798441200", event); w.Code != http.StatusOK || b.all {
		t.Errorf("PUT one = %d, all %v", w.Code, b.all)
	}

	for _, tc := range []struct {
		name, method, path, body string
		want                     int
	}{
		{"unknown event", http.MethodPut, "/api/calendar/events/gone", event, http.StatusNotFound},
		{"no title", http.MethodPut, "/api/calendar/events/e1", `{"title":" ","start_time":"2026-12-28T10:00:00Z"}`, http.StatusBadRequest},
		{"ends first", http.MethodPut, "/api/calendar/events/e1", `{"title":"x","start_time":"2026-12-28T10:00:00Z","end_time":"2026-12-28T09:00:00Z"}`, http.StatusBadRequest},
		{"no id", http.MethodPut, "/api/calendar/events/", event, http.StatusBadRequest},
	} {
		if w := call(s.handleCalendarEvent, tc.method, tc.path, tc.body); w.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", tc.name, w.Code, w.Body.String(), tc.want)
		}
	}
	bad := `{"title":"x","start_time":"2026-12-28T10:00:00Z","repeat":{"freq":"sometimes"}}`
	if w := call(s.handleCalendarEvents, http.MethodPost, "/api/calendar/events", bad); w.Code != http.StatusBadRequest {
		t.Errorf("a repeat nobody knows = %d", w.Code)
	}
}

func TestCalendarDraftAndFiles(t *testing.T) {
	b := &calendarEditBridge{}
	s := New(b)
	w := call(s.handleCalendarDraft, http.MethodPost, "/api/calendar/draft", `{"text":" dentist fri 3 ","now":"2026-12-23T14:00:00+03:00"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"title":"dentist fri 3"`) {
		t.Errorf("draft = %d %s", w.Code, w.Body.String())
	}
	if _, offset := b.draftNow.Zone(); offset != 3*3600 {
		t.Errorf("the person's clock was lost: %v", b.draftNow)
	}
	if w := call(s.handleCalendarDraft, http.MethodPost, "/api/calendar/draft", `{"text":" "}`); w.Code != http.StatusBadRequest {
		t.Errorf("empty draft = %d", w.Code)
	}

	w = call(s.handleCalendarExport, http.MethodGet, "/api/calendar/export.ics", "")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/calendar") {
		t.Errorf("export = %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	body, err := json.Marshal(map[string]string{"ics": w.Body.String()})
	if err != nil {
		t.Fatal(err)
	}
	w = call(s.handleCalendarImport, http.MethodPost, "/api/calendar/import", string(body))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"added":2`) || b.imported == "" {
		t.Errorf("import = %d %s", w.Code, w.Body.String())
	}
	if w := call(s.handleCalendarImport, http.MethodPost, "/api/calendar/import", `{"ics":"PNG"}`); w.Code != http.StatusBadRequest {
		t.Errorf("import of something else = %d", w.Code)
	}
}

func TestCalendarExport_NeedsTheCalendarPermission(t *testing.T) {
	s := New(&swarmStubBridge{sessionPermissions: func(string) (config.AccountPermissions, bool) {
		return config.AccountPermissions{Calendar: false}, true
	}})
	req := httptest.NewRequest(http.MethodGet, "/api/calendar/export.ics", nil)
	req.Header.Set("X-Memo-Token", "user-session")
	w := httptest.NewRecorder()
	s.requirePermissionStrict(s.handleCalendarExport, hasCalendarPerm)(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("export without permission = %d", w.Code)
	}
}
