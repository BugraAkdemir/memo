// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/calendar"
	"memo/internal/config"
)

type calendarReminderBridge struct {
	*swarmStubBridge
	due      []calendar.DueReminder
	answered []string
	snoozed  []time.Duration
}

func (b *calendarReminderBridge) CalendarReminders() ([]calendar.DueReminder, error) {
	return b.due, nil
}

func (b *calendarReminderBridge) AnswerCalendarReminder(eventID string, start time.Time, snooze time.Duration) error {
	b.answered = append(b.answered, eventID+"@"+start.UTC().Format(time.RFC3339))
	b.snoozed = append(b.snoozed, snooze)
	return nil
}

func TestCalendarReminders_ListAndAnswer(t *testing.T) {
	b := &calendarReminderBridge{swarmStubBridge: &swarmStubBridge{}}
	s := New(b)
	get := func() string {
		w := httptest.NewRecorder()
		s.handleCalendarReminders(w, httptest.NewRequest(http.MethodGet, "/api/calendar/reminders", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET = %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if got := get(); got != "[]\n" {
		t.Errorf("no reminders = %q, want an empty array", got)
	}
	b.due = []calendar.DueReminder{{Event: calendar.Event{ID: "e1", Title: "Dentist"}, MinutesLeft: 20}}
	if got := get(); !strings.Contains(got, `"title":"Dentist"`) || !strings.Contains(got, `"minutes_left":20`) {
		t.Errorf("GET = %s", got)
	}

	const at = `"start_time":"2026-12-24T10:00:00Z"`
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/api/calendar/reminders/e1", `{"action":"dismiss",` + at + `}`, http.StatusOK},
		{"/api/v1/calendar/reminders/e1", `{"action":"snooze",` + at + `}`, http.StatusOK},
		{"/api/calendar/reminders/e1", `{"action":"snooze","minutes":100000,` + at + `}`, http.StatusOK},
		{"/api/calendar/reminders/e1", `{"action":"dismiss"}`, http.StatusBadRequest},
		{"/api/calendar/reminders/e1", `{"action":"eat",` + at + `}`, http.StatusBadRequest},
		{"/api/calendar/reminders/e1", `nope`, http.StatusBadRequest},
		{"/api/calendar/reminders", `{"action":"dismiss",` + at + `}`, http.StatusMethodNotAllowed},
	} {
		w := httptest.NewRecorder()
		s.handleCalendarReminders(w, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Errorf("POST %s %s = %d, want %d", tc.path, tc.body, w.Code, tc.want)
		}
	}
	if len(b.answered) != 3 || b.answered[0] != "e1@2026-12-24T10:00:00Z" || b.answered[1] != b.answered[0] {
		t.Fatalf("answers = %v", b.answered)
	}
	if b.snoozed[0] != 0 || b.snoozed[1] != 10*time.Minute || b.snoozed[2] != 24*time.Hour {
		t.Errorf("snoozes = %v, want none, the ten minute default, at most a day", b.snoozed)
	}
}

func TestCalendarRemindersDenyARestrictedAccount(t *testing.T) {
	stub := &swarmStubBridge{sessionPermissions: func(string) (config.AccountPermissions, bool) {
		return config.AccountPermissions{}, true
	}}
	s := New(stub)
	handler := s.requirePermissionStrict(s.handleCalendarReminders, hasCalendarPerm)
	req := httptest.NewRequest(http.MethodGet, "/api/calendar/reminders", nil)
	req.Header.Set("X-Memo-Token", "user-session")
	w := httptest.NewRecorder()
	handler(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("restricted read = %d", w.Code)
	}
}
