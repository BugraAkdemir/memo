// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"memo/internal/calendar"
	"memo/internal/config"
	"memo/internal/intent"
)

func newCalendarTestApp(t *testing.T) *App {
	t.Helper()
	store, err := calendar.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return &App{cfg: &config.AppConfig{}, lifecycleCtx: context.Background(), calendarStore: store}
}

func TestCalendarEdit_ChangeExportImport(t *testing.T) {
	a := newCalendarTestApp(t)
	start := time.Date(2026, 12, 28, 10, 0, 0, 0, time.FixedZone("", 3*3600))
	e, err := a.CreateCalendarEvent(calendar.Event{
		Title: "Piano", StartTime: start, Repeat: &calendar.Repeat{Freq: calendar.RepeatWeekly, Until: "2027-01-11"},
	})
	if err != nil {
		t.Fatal(err)
	}
	events, err := a.ListCalendarEvents(start, start.AddDate(0, 1, 0))
	if err != nil || len(events) != 3 {
		t.Fatalf("%d events, %v", len(events), err)
	}
	if _, err := a.UpdateCalendarEvent(events[1].ID, calendar.Event{Title: "Piano at home", StartTime: events[1].StartTime}, false); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteCalendarEvent(events[2].ID); err != nil {
		t.Fatal(err)
	}
	if events, err = a.ListCalendarEvents(start, start.AddDate(0, 1, 0)); err != nil || len(events) != 2 || events[1].Title != "Piano at home" {
		t.Fatalf("after one changed and one deleted: %+v, %v", events, err)
	}
	if _, err := a.UpdateCalendarEvent("nobody", calendar.Event{Title: "x", StartTime: start}, false); !errors.Is(err, calendar.ErrNotFound) {
		t.Errorf("unknown event: %v", err)
	}

	file, err := a.ExportCalendar(context.Background())
	if err != nil || !strings.Contains(file, "UID:"+e.ID+"@memo") {
		t.Fatalf("export: %v\n%s", err, file)
	}
	if got, err := a.ImportCalendar(context.Background(), file); err != nil || got.Added != 0 || got.Known != 2 {
		t.Errorf("import into the same calendar = %+v, %v", got, err)
	}
	other := newCalendarTestApp(t)
	if got, err := other.ImportCalendar(context.Background(), file); err != nil || got.Added != 2 {
		t.Errorf("import into another one = %+v, %v", got, err)
	}
	if _, err := a.ImportCalendar(context.Background(), "PK"); !errors.Is(err, calendar.ErrNotICS) || strings.Contains(err.Error(), "iCalendar") {
		t.Errorf("another file: %v, want words a person understands", err)
	}
}

func TestDraftCalendarEvent_WithoutAModelTheTextIsTheTitle(t *testing.T) {
	a := newCalendarTestApp(t)
	now := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	if d := a.DraftCalendarEvent(context.Background(), "dentist fri 3", now); d.Title != "dentist fri 3" || d.StartTime != nil {
		t.Errorf("no extractor: %+v", d)
	}
	a.intentExtractor = intent.NewExtractor(func(context.Context, string, string) (string, error) {
		return "", errors.New("no model")
	})
	if d := a.DraftCalendarEvent(context.Background(), "dentist fri 3", now); d.Title != "dentist fri 3" || d.StartTime != nil {
		t.Errorf("no model: %+v", d)
	}
	a.intentExtractor = intent.NewExtractor(func(context.Context, string, string) (string, error) {
		return `{"has_intent":true,"is_calendar_event":true,"event_title":"Dentist","event_time_iso":"2026-12-25T15:00:00","time_explicit":true}`, nil
	})
	d := a.DraftCalendarEvent(context.Background(), "dentist fri 3", now)
	if d.Title != "Dentist" || d.StartTime == nil || d.StartTime.Hour() != 15 || d.TimeGuessed {
		t.Errorf("understood: %+v", d)
	}
	if events, err := a.ListCalendarEvents(now, now.AddDate(0, 0, 7)); err != nil || len(events) != 0 {
		t.Errorf("a draft must not be saved: %+v, %v", events, err)
	}
}
