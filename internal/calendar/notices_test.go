package calendar

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"memo/internal/database"
)

func TestDeletedEventIsHiddenEverywhereAndCanBeRestored(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now()
	e, err := s.Add(ctx, Event{ID: "meeting", Title: "Meeting", StartTime: now.Add(20 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	seen := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		list, err := s.List(ctx, now, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		up, err := s.ListUpcoming(ctx, now, 10)
		if err != nil {
			t.Fatal(err)
		}
		over, err := s.ListOverlapping(ctx, now, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		pending, err := s.PendingReminders(ctx, now, 30)
		if err != nil {
			t.Fatal(err)
		}
		out["list"], out["upcoming"], out["overlapping"], out["pending"] = len(list), len(up), len(over), len(pending)
		return out
	}
	for name, n := range seen() {
		if n != 0 {
			t.Errorf("deleted event still in %s", name)
		}
	}
	if s.HasEvents(ctx) {
		t.Error("HasEvents counts a deleted event")
	}
	if claimed, err := s.ClaimPendingReminders(ctx, now, 30); err != nil || len(claimed) != 0 {
		t.Fatalf("reminder for a deleted event: %v %v", claimed, err)
	}
	if err := s.Restore(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	for name, n := range seen() {
		if n != 1 {
			t.Errorf("restored event missing from %s", name)
		}
	}
	// It still reminds.
	if claimed, err := s.ClaimPendingReminders(ctx, now, 30); err != nil || len(claimed) != 1 {
		t.Fatalf("restored event lost its reminder: %v %v", claimed, err)
	}
	// A deleted event gives its id away, an existing one does not.
	if _, err := s.Add(ctx, e); err == nil {
		t.Fatal("duplicate id accepted")
	}
	if err := s.Delete(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(ctx, e); err != nil {
		t.Fatalf("id of a deleted event refused: %v", err)
	}
	moved := e
	moved.StartTime = now.Add(50 * time.Minute)
	if _, err := s.Put(ctx, moved); err != nil {
		t.Fatal(err)
	}
	if list, err := s.List(ctx, now, now.Add(time.Hour)); err != nil || len(list) != 1 || list[0].StartTime.Unix() != moved.StartTime.Unix() {
		t.Fatalf("Put did not move the event: %v %v", list, err)
	}
}

// A calendar from an older version has no deleted_at column.
func TestOldCalendarDatabaseIsUpgradedInPlace(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db, err := database.Open(database.Config{Path: filepath.Join(dir, "events.db"), MaxPool: 1})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(time.Hour)
	for _, q := range []string{
		`CREATE TABLE events (id TEXT PRIMARY KEY, title TEXT NOT NULL, start_time INTEGER NOT NULL, end_time INTEGER, description TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT 'manual', contact_name TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, reminder_sent INTEGER NOT NULL DEFAULT 0)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO events (id, title, start_time, created_at) VALUES ('old', 'Dentist', ?, ?)`, start.Unix(), time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second opening finds the column
		s, err := NewStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.ListUpcoming(ctx, time.Now(), 10)
		if err != nil || len(got) != 1 || got[0].Title != "Dentist" {
			t.Fatalf("old event lost: %v %v", got, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// One date of a series is no row of its own. The question about it stays as long
// as that date does.
func TestNotices_AboutOneDateOfASeries(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now()
	addSeries(t, s, "", now.AddDate(0, 0, 1).Format("2006-01-02")+" 10:00", Repeat{Freq: RepeatDaily})
	dates, err := s.List(ctx, now, now.AddDate(0, 0, 4))
	if err != nil || len(dates) < 3 {
		t.Fatalf("dates = %+v, %v", dates, err)
	}
	if _, err := s.AddNotice(ctx, Notice{Kind: NoticeSuggestRemove, Events: dates[1:2]}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1, 0} {
		got, err := s.Notices(ctx, now)
		if err != nil || len(got) != want {
			t.Fatalf("notices = %+v, %v; want %d", got, err, want)
		}
		if err := s.Delete(ctx, dates[1].ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNoticesAreShownOnceAndForgottenWhenPointless(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now()
	e, err := s.Add(ctx, Event{Title: "Meeting", StartTime: now.Add(3 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	add := func(n Notice, wantNew bool) {
		t.Helper()
		if added, err := s.AddNotice(ctx, n); err != nil || added != wantNew {
			t.Fatalf("AddNotice(%s) = %v %v, want %v", n.Kind, added, err, wantNew)
		}
	}
	add(Notice{Kind: NoticeAdded, Source: SourceChat, Events: []Event{e}}, true)
	add(Notice{Kind: NoticeSuggestRemove, Source: SourceWhatsApp, Who: "Ali", Events: []Event{e}}, true)
	add(Notice{Kind: NoticeSuggestRemove, Source: SourceWhatsApp, Who: "Ali", Events: []Event{e}}, false) // said twice
	add(Notice{Kind: NoticeSuggestAdd, Source: SourceMail, Who: "Ayşe", Events: []Event{{ID: "x", Title: "Lunch", StartTime: now.Add(5 * time.Hour)}}}, true)
	add(Notice{Kind: NoticeSuggestAdd, Source: SourceMail, Events: []Event{{ID: "y", Title: "Over", StartTime: now.Add(-48 * time.Hour)}}}, true)
	if _, err := s.AddNotice(ctx, Notice{Kind: NoticeAdded}); err == nil {
		t.Error("notice without an event accepted")
	}

	kinds := func(at time.Time) []string {
		t.Helper()
		list, err := s.Notices(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, n := range list {
			out = append(out, n.Kind+"/"+n.Events[0].Title)
		}
		return out
	}
	got := kinds(now)
	if len(got) != 3 || got[0] != "added/Meeting" || got[1] != "suggest_remove/Meeting" || got[2] != "suggest_add/Lunch" {
		t.Fatalf("notices = %v", got)
	}
	// Gone from the calendar by other means: nothing left to undo or to remove.
	if err := s.Delete(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if got := kinds(now); len(got) != 1 || got[0] != "suggest_add/Lunch" {
		t.Fatalf("after the event is gone = %v", got)
	}
	if got := kinds(now.Add(72 * time.Hour)); len(got) != 0 {
		t.Fatalf("days later = %v", got)
	}
	if _, err := s.Notice(ctx, "nope"); !errors.Is(err, ErrNoticeNotFound) {
		t.Fatalf("unknown notice: %v", err)
	}
}
