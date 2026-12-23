package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/calendar"
	"memo/internal/config"
)

type calendarNoticeBridge struct {
	*swarmStubBridge
	answered []string
}

func (b *calendarNoticeBridge) CalendarNotices() ([]calendar.Notice, error) {
	return []calendar.Notice{{ID: "n1", Kind: calendar.NoticeSuggestRemove, Who: "Ali", Events: []calendar.Event{{ID: "e1", Title: "Meeting"}}}}, nil
}

func (b *calendarNoticeBridge) AnswerCalendarNotice(id, action, eventID string) error {
	b.answered = append(b.answered, id+":"+action+":"+eventID)
	switch {
	case id == "gone":
		return calendar.ErrNoticeNotFound
	case action == "nonsense":
		return ErrCalendarNoticeAction
	}
	return nil
}

func TestCalendarNotices_ListAndAnswer(t *testing.T) {
	b := &calendarNoticeBridge{swarmStubBridge: &swarmStubBridge{}}
	s := New(b)
	w := httptest.NewRecorder()
	s.handleCalendarNotices(w, httptest.NewRequest(http.MethodGet, "/api/calendar/notices", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"who":"Ali"`) || !strings.Contains(w.Body.String(), `"kind":"suggest_remove"`) {
		t.Fatalf("GET = %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/api/calendar/notices/n1", `{"action":"accept","event_id":"e1"}`, http.StatusOK},
		{"/api/v1/calendar/notices/n1", `{"action":"dismiss"}`, http.StatusOK},
		{"/api/calendar/notices/gone", `{"action":"undo"}`, http.StatusNotFound},
		{"/api/calendar/notices/n1", `{"action":"nonsense"}`, http.StatusBadRequest},
		{"/api/calendar/notices/n1", `nope`, http.StatusBadRequest},
		{"/api/calendar/notices", `{"action":"accept"}`, http.StatusMethodNotAllowed},
	} {
		w := httptest.NewRecorder()
		s.handleCalendarNotices(w, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Errorf("POST %s %s = %d, want %d", tc.path, tc.body, w.Code, tc.want)
		}
	}
	if len(b.answered) < 2 || b.answered[0] != "n1:accept:e1" || b.answered[1] != "n1:dismiss:" {
		t.Errorf("answers = %v", b.answered)
	}
}

// A suggestion names who wrote what in a private message, so reading them needs
// the calendar permission too.
func TestCalendarNoticesDenyARestrictedAccount(t *testing.T) {
	stub := &swarmStubBridge{sessionPermissions: func(string) (config.AccountPermissions, bool) {
		return config.AccountPermissions{}, true
	}}
	s := New(stub)
	handler := s.requirePermissionStrict(s.handleCalendarNotices, hasCalendarPerm)
	req := httptest.NewRequest(http.MethodGet, "/api/calendar/notices", nil)
	req.Header.Set("X-Memo-Token", "user-session")
	w := httptest.NewRecorder()
	handler(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("restricted read = %d", w.Code)
	}
}
