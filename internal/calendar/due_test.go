// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"testing"
	"time"
)

func dueTitles(t *testing.T, s *Store, now time.Time, lead int) []string {
	t.Helper()
	due, err := s.DueReminders(context.Background(), now, lead)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, d := range due {
		out = append(out, d.Title)
	}
	return out
}

func sameTitles(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func addAt(t *testing.T, s *Store, title string, start, created time.Time) Event {
	t.Helper()
	e, err := s.Add(context.Background(), Event{Title: title, StartTime: start, CreatedAt: created})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A reminder used to be claimed by a background tick and pushed into a log no
// screen read. It has to stay until somebody dismisses it.
func TestDueReminders_StayUntilDismissed(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	now := time.Now().Truncate(time.Second)
	start := now.Add(20 * time.Minute)
	e := addAt(t, s, "Dentist", start, now.Add(-24*time.Hour))

	if got := dueTitles(t, s, now.Add(-15*time.Minute), 30); len(got) != 0 {
		t.Errorf("35 minutes before = %v, want nothing yet", got)
	}
	// The background tick claims it for the event log; the person still sees it.
	NewReminderLoop(s, func() int { return 30 }, func(string, string) {}).tick(context.Background(), now)
	due, err := s.DueReminders(context.Background(), now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != e.ID || due[0].MinutesLeft != 20 {
		t.Fatalf("due = %+v, want the dentist in 20 minutes", due)
	}
	// The computer slept through it.
	if got := dueTitles(t, s, start.Add(3*time.Hour), 30); !sameTitles(got, "Dentist") {
		t.Errorf("three hours after = %v, want the missed one", got)
	}
	if got := dueTitles(t, s, start.Add(13*time.Hour), 30); len(got) != 0 {
		t.Errorf("thirteen hours after = %v, want nothing", got)
	}

	if err := s.DismissReminder(context.Background(), e.ID, start); err != nil {
		t.Fatal(err)
	}
	if got := dueTitles(t, s, now, 30); len(got) != 0 {
		t.Errorf("after dismissing = %v", got)
	}
}

func TestDueReminders_Snooze(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	now := time.Now().Truncate(time.Second)
	start := now.Add(30 * time.Minute)
	e := addAt(t, s, "Call", start, now.Add(-time.Hour))

	if err := s.SnoozeReminder(context.Background(), e.ID, start, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := dueTitles(t, s, now.Add(9*time.Minute), 30); len(got) != 0 {
		t.Errorf("while snoozed = %v", got)
	}
	if got := dueTitles(t, s, now.Add(10*time.Minute), 30); !sameTitles(got, "Call") {
		t.Errorf("after the snooze = %v, want it back", got)
	}
}

func TestDueReminders_WhenAnEventRemindsAtItsStart(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	now := time.Now().Truncate(time.Second)
	start := now.Add(20 * time.Minute)
	addAt(t, s, "Call mum", start, now)

	if got := dueTitles(t, s, now.Add(time.Minute), 30); len(got) != 0 {
		t.Errorf("right after writing it down = %v, want nothing", got)
	}
	if got := dueTitles(t, s, start, 30); !sameTitles(got, "Call mum") {
		t.Errorf("at the start = %v", got)
	}
	// Lead time 0 means "at the start" for every event.
	addAt(t, s, "Meeting", start, now.Add(-24*time.Hour))
	if got := dueTitles(t, s, start.Add(-time.Minute), 0); len(got) != 0 {
		t.Errorf("lead 0, a minute early = %v", got)
	}
	if got := dueTitles(t, s, start, 0); len(got) != 2 {
		t.Errorf("lead 0, at the start = %v, want both", got)
	}
}

func TestDueReminders_OrderAndThePast(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	now := time.Now().Truncate(time.Second)
	before := now.Add(-48 * time.Hour)
	addAt(t, s, "began first", now.Add(-3*time.Hour), before)
	addAt(t, s, "began last", now.Add(-time.Hour), before)
	addAt(t, s, "later", now.Add(25*time.Minute), before)
	addAt(t, s, "soon", now.Add(5*time.Minute), before)
	// Written down after it happened.
	addAt(t, s, "diary", now.Add(-2*time.Hour), now.Add(-time.Hour))

	if got := dueTitles(t, s, now, 30); !sameTitles(got, "soon", "later", "began last", "began first") {
		t.Errorf("order = %v", got)
	}
}
