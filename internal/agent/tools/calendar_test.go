package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type fakeCalendarClient struct {
	events         []CalendarEvent
	gotFrom, gotTo time.Time
}

func (f *fakeCalendarClient) ListEvents(ctx context.Context, from, to time.Time) ([]CalendarEvent, error) {
	f.gotFrom, f.gotTo = from, to
	return f.events, nil
}

// TestGetCalendarEvents_NotInitialized is the regression guard for BUG-M5:
// before this tool existed, the model had no way to query real calendar
// events at all and fell back to guessing from RAG/chat memory. A nil client
// (calendar not initialized) must return a clear message, not a panic.
func TestGetCalendarEvents_NotInitialized(t *testing.T) {
	old := CalendarClient
	CalendarClient = nil
	defer func() { CalendarClient = old }()
	// The assertion below matches the Turkish wording; pin the language so
	// the default-English unset state doesn't flip the message.
	SetUILanguage("tr")
	defer SetUILanguage("")
	got, err := GetCalendarEvents(context.Background(), nil, "", nil)
	if err != nil {
		t.Fatalf("GetCalendarEvents() error = %v", err)
	}
	if !strings.Contains(got, "başlatılmamış") {
		t.Errorf("GetCalendarEvents() = %q, want a not-initialized message", got)
	}
}

func TestGetCalendarEvents_ReturnsRealEvents(t *testing.T) {
	fake := &fakeCalendarClient{events: []CalendarEvent{
		{Title: "Dentist appointment", StartTime: time.Date(2026, 7, 18, 15, 0, 0, 0, time.Local), Source: "chat"},
		{Title: "Birthday", StartTime: time.Date(2026, 7, 19, 0, 0, 0, 0, time.Local), AllDay: true, Source: "import"},
	}}
	old := CalendarClient
	CalendarClient = fake
	defer func() { CalendarClient = old }()

	got, err := GetCalendarEvents(context.Background(), nil, "", nil)
	if err != nil {
		t.Fatalf("GetCalendarEvents() error = %v", err)
	}
	if !strings.Contains(got, "Dentist appointment") {
		t.Errorf("GetCalendarEvents() = %q, want it to contain the real event title", got)
	}
	if strings.Contains(got, "00:00") || !strings.Contains(got, "2026-07-19") {
		t.Errorf("GetCalendarEvents() = %q, a whole day does not begin at midnight for the person", got)
	}
}

func TestGetCalendarEvents_NoEventsInRange(t *testing.T) {
	fake := &fakeCalendarClient{events: nil}
	old := CalendarClient
	CalendarClient = fake
	defer func() { CalendarClient = old }()

	got, err := GetCalendarEvents(context.Background(), nil, "", nil)
	if err != nil {
		t.Fatalf("GetCalendarEvents() error = %v", err)
	}
	if strings.Contains(got, "—") {
		t.Errorf("GetCalendarEvents() = %q, want an empty-range message, not event-formatted output", got)
	}
}

func TestGetCalendarEvents_UsesGivenDateRange(t *testing.T) {
	fake := &fakeCalendarClient{}
	old := CalendarClient
	CalendarClient = fake
	defer func() { CalendarClient = old }()

	args, _ := json.Marshal(CalendarEventsArgs{From: "2026-01-01", To: "2026-01-31"})
	if _, err := GetCalendarEvents(context.Background(), args, "", nil); err != nil {
		t.Fatalf("GetCalendarEvents() error = %v", err)
	}
	if fake.gotFrom.Year() != 2026 || fake.gotFrom.Month() != 1 || fake.gotFrom.Day() != 1 {
		t.Errorf("gotFrom = %v, want 2026-01-01", fake.gotFrom)
	}
	if fake.gotTo.Day() != 31 {
		t.Errorf("gotTo = %v, want day 31", fake.gotTo)
	}
}

func TestParseCalendarDate_InvalidReturnsError(t *testing.T) {
	if _, err := parseCalendarDate("not-a-date"); err == nil {
		t.Error("parseCalendarDate(\"not-a-date\") = nil error, want error")
	}
	if _, err := parseCalendarDate(""); err == nil {
		t.Error("parseCalendarDate(\"\") = nil error, want error")
	}
}

// Asking the model must be no way around the permission.
func TestGetCalendarEvents_NeedsTheCalendarPermission(t *testing.T) {
	old := CalendarClient
	CalendarClient = &fakeCalendarClient{events: []CalendarEvent{{Title: "Dentist appointment", StartTime: time.Now()}}}
	defer func() { CalendarClient = old }()

	if got, err := GetCalendarEvents(WithCalendarAccess(context.Background(), false), nil, "", nil); err == nil || got != "" {
		t.Errorf("without the permission: %q, %v; want it refused", got, err)
	}
	for name, ctx := range map[string]context.Context{
		"with the permission": WithCalendarAccess(context.Background(), true),
		"no account at all":   context.Background(),
	} {
		if got, err := GetCalendarEvents(ctx, nil, "", nil); err != nil || !strings.Contains(got, "Dentist appointment") {
			t.Errorf("%s: %q, %v; want the event", name, got, err)
		}
	}
}
