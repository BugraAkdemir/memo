// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func inZone(t *testing.T, name, at string) time.Time {
	t.Helper()
	got, err := time.ParseInLocation("2006-01-02 15:04", at, zone(name))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// startsIn lists when the stored events start in [from, to], as a clock in zoneName.
func startsIn(t *testing.T, s *Store, zoneName, from, to string) []string {
	t.Helper()
	events, err := s.List(context.Background(), inZone(t, zoneName, from), inZone(t, zoneName, to))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range events {
		out = append(out, e.StartTime.In(zone(zoneName)).Format("2006-01-02 15:04"))
	}
	return out
}

func addSeries(t *testing.T, s *Store, zoneName, start string, rule Repeat) Event {
	t.Helper()
	at := inZone(t, zoneName, start)
	end := at.Add(45 * time.Minute)
	e, err := s.Add(context.Background(), Event{
		Title: "Piano", StartTime: at, EndTime: &end, TimeZone: zoneName, Repeat: &rule,
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRepeat_WhenItHappens(t *testing.T) {
	for _, tc := range []struct {
		name, start, from, to string
		rule                  Repeat
		want                  []string
	}{
		{"every day until a last day", "2026-12-23 09:00", "2026-12-01 00:00", "2027-01-31 00:00",
			Repeat{Freq: RepeatDaily, Until: "2026-12-25"},
			[]string{"2026-12-23 09:00", "2026-12-24 09:00", "2026-12-25 09:00"}},
		{"every third day, looked at later", "2026-12-01 09:00", "2026-12-09 00:00", "2026-12-15 00:00",
			Repeat{Freq: RepeatDaily, Interval: 3},
			[]string{"2026-12-10 09:00", "2026-12-13 09:00"}},
		{"on two weekdays", "2026-12-23 18:00", "2026-12-20 00:00", "2027-01-05 00:00",
			Repeat{Freq: RepeatWeekly, Days: []int{3, 1}},
			[]string{"2026-12-23 18:00", "2026-12-28 18:00", "2026-12-30 18:00", "2027-01-04 18:00"}},
		{"every other week", "2026-12-20 18:00", "2026-12-20 00:00", "2027-01-20 00:00", // a Sunday
			Repeat{Freq: RepeatWeekly, Interval: 2},
			[]string{"2026-12-20 18:00", "2027-01-03 18:00", "2027-01-17 18:00"}},
		{"entered on a Wednesday, happens on Fridays", "2026-12-23 18:00", "2026-12-20 00:00", "2027-01-02 00:00",
			Repeat{Freq: RepeatWeekly, Days: []int{5}},
			[]string{"2026-12-25 18:00", "2027-01-01 18:00"}},
		{"the last day of short months", "2026-12-31 10:00", "2027-02-01 00:00", "2027-05-01 00:00",
			Repeat{Freq: RepeatMonthly},
			[]string{"2027-02-28 10:00", "2027-03-31 10:00", "2027-04-30 10:00"}},
		{"every year", "2024-02-29 10:00", "2026-01-01 00:00", "2028-12-31 00:00",
			Repeat{Freq: RepeatYearly},
			[]string{"2026-02-28 10:00", "2027-02-28 10:00", "2028-02-29 10:00"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, cleanup := newTestStore(t)
			defer cleanup()
			addSeries(t, s, "Europe/Istanbul", tc.start, tc.rule)
			if got := startsIn(t, s, "Europe/Istanbul", tc.from, tc.to); !slices.Equal(got, tc.want) {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}

// Ten o'clock stays ten o'clock when the clocks change, wherever Memo runs.
func TestRepeat_KeepsTheClockOfThePerson(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	addSeries(t, s, "Europe/Berlin", "2027-03-22 10:00", Repeat{Freq: RepeatWeekly})
	want := []string{"2027-03-22 09:00", "2027-03-29 08:00"}
	if got := startsIn(t, s, "UTC", "2027-03-20 00:00", "2027-04-01 00:00"); !slices.Equal(got, want) {
		t.Errorf("in UTC = %v, want %v", got, want)
	}
}

func TestZoneFor(t *testing.T) {
	start, err := time.Parse(time.RFC3339, "2027-01-10T10:00:00+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if got := ZoneFor(start, "Europe/Berlin", "Europe/Istanbul"); got != "Europe/Istanbul" {
		t.Errorf("the zone with that clock = %q", got)
	}
	got := ZoneFor(start, "Europe/Berlin")
	if got != "+03:00" {
		t.Errorf("no zone fits = %q", got)
	}
	if _, offset := start.In(zone(got)).Zone(); offset != 3*3600 {
		t.Errorf("fixed zone is %d seconds off UTC", offset)
	}
	if got := ZoneFor(start.UTC(), "Europe/Berlin"); got != "Europe/Berlin" {
		t.Errorf("a time in UTC says nothing, got %q", got)
	}
}

func TestAdd_RefusesARepeatThatNeverHappens(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	start := inZone(t, "", "2026-12-23 10:00")
	for _, rule := range []Repeat{
		{Freq: "sometimes"},
		{Freq: RepeatDaily, Until: "2026-12-22"},
		{Freq: RepeatDaily, Until: "soon"},
		{Freq: RepeatYearly, Interval: 1 << 62},
	} {
		if _, err := s.Add(context.Background(), Event{Title: "x", StartTime: start, Repeat: &rule}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: err = %v, want ErrInvalid", rule, err)
		}
	}
}

func listAll(t *testing.T, s *Store) []Event {
	t.Helper()
	events, err := s.List(context.Background(), inZone(t, "", "2026-12-01 00:00"), inZone(t, "", "2027-01-31 00:00"))
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func describe(events []Event) string {
	var out []string
	for _, e := range events {
		out = append(out, e.StartTime.Format("01-02 15:04")+" "+e.Title)
	}
	return strings.Join(out, ", ")
}

func TestUpdate_AnEventKeepsItsIdAndRemindsAgain(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	start := inZone(t, "", "2026-12-23 10:00")
	e, err := s.Add(ctx, Event{Title: "Dentist", StartTime: start, Source: SourceChat, ContactName: "Dr. K", CreatedAt: start.Add(-72 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkReminderSent(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	end := start.Add(90 * time.Minute)
	if _, err := s.Update(ctx, e.ID, Event{Title: "Dentist, upstairs", StartTime: start, EndTime: &end, Description: "Bring the card"}, false); err != nil {
		t.Fatal(err)
	}
	got := listAll(t, s)
	if len(got) != 1 || got[0].ID != e.ID || got[0].Title != "Dentist, upstairs" || got[0].Description != "Bring the card" ||
		got[0].EndTime == nil || !got[0].EndTime.Equal(end) || got[0].Source != SourceChat || got[0].ContactName != "Dr. K" {
		t.Fatalf("after the first change: %+v", got)
	}
	if !got[0].ReminderSent {
		t.Error("a new title is no reason to remind again")
	}
	if _, err := s.Update(ctx, e.ID, Event{Title: "Dentist", StartTime: start.Add(24 * time.Hour)}, false); err != nil {
		t.Fatal(err)
	}
	if got = listAll(t, s); len(got) != 1 || got[0].ReminderSent || !got[0].StartTime.Equal(start.Add(24*time.Hour)) {
		t.Fatalf("after moving it: %+v", got)
	}
	if _, err := s.Update(ctx, "nobody", Event{Title: "x", StartTime: start}, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func TestUpdate_OneOfASeriesOrAllOfIt(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	addSeries(t, s, "", "2026-12-07 10:00", Repeat{Freq: RepeatWeekly, Until: "2026-12-28"})

	third := listAll(t, s)[2] // 21 December
	moved := inZone(t, "", "2026-12-22 15:00")
	if _, err := s.Update(ctx, third.ID, Event{Title: "Piano, late", StartTime: moved, Repeat: third.Repeat}, false); err != nil {
		t.Fatal(err)
	}
	if got, want := describe(listAll(t, s)), "12-07 10:00 Piano, 12-14 10:00 Piano, 12-22 15:00 Piano, late, 12-28 10:00 Piano"; got != want {
		t.Fatalf("one moved:\n got %s\nwant %s", got, want)
	}

	// All of them half an hour later and on Tuesdays, changed from the second one.
	second := listAll(t, s)[1]
	end := inZone(t, "", "2026-12-15 11:15")
	if _, err := s.Update(ctx, second.ID, Event{
		Title: "Piano", StartTime: inZone(t, "", "2026-12-15 10:30"), EndTime: &end,
		Repeat: &Repeat{Freq: RepeatWeekly, Days: []int{2}, Until: "2026-12-29"},
	}, true); err != nil {
		t.Fatal(err)
	}
	if got, want := describe(listAll(t, s)), "12-08 10:30 Piano, 12-15 10:30 Piano, 12-22 15:00 Piano, late, 12-29 10:30 Piano"; got != want {
		t.Fatalf("all moved:\n got %s\nwant %s", got, want)
	}

	// From here on it happens every day; what was, stays.
	last := listAll(t, s)[3]
	if _, err := s.Update(ctx, last.ID, Event{
		Title: "Piano", StartTime: last.StartTime, Repeat: &Repeat{Freq: RepeatDaily, Until: "2026-12-31"},
	}, true); err != nil {
		t.Fatal(err)
	}
	if got, want := describe(listAll(t, s)), "12-08 10:30 Piano, 12-15 10:30 Piano, 12-22 15:00 Piano, late, 12-29 10:30 Piano, 12-30 10:30 Piano, 12-31 10:30 Piano"; got != want {
		t.Fatalf("another rhythm:\n got %s\nwant %s", got, want)
	}
}

func TestDelete_OneOfASeriesOrAllOfIt(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	series := addSeries(t, s, "", "2026-12-07 10:00", Repeat{Freq: RepeatWeekly, Until: "2026-12-21"})
	second := listAll(t, s)[1]
	if second.SeriesID != series.ID || second.Repeat == nil {
		t.Fatalf("one event of a series = %+v", second)
	}
	for range 2 { // the second time it is gone already
		if err := s.Delete(ctx, second.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := describe(listAll(t, s)), "12-07 10:00 Piano, 12-21 10:00 Piano"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if err := s.Restore(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	all := "12-07 10:00 Piano, 12-14 10:00 Piano, 12-21 10:00 Piano"
	if got := describe(listAll(t, s)); got != all {
		t.Fatalf("one brought back: got %s", got)
	}
	if err := s.Delete(ctx, series.ID); err != nil {
		t.Fatal(err)
	}
	if got := listAll(t, s); len(got) != 0 || s.HasEvents(ctx) {
		t.Fatalf("after deleting the series: %s", describe(got))
	}
	if err := s.Restore(ctx, series.ID); err != nil {
		t.Fatal(err)
	}
	if got := describe(listAll(t, s)); got != all {
		t.Fatalf("the series brought back: got %s", got)
	}
}

func TestSeries_RemindsEveryTimeAndCountsAsBusy(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	e, err := s.Add(ctx, Event{
		Title: "Piano", StartTime: inZone(t, "", "2026-12-07 10:00"), CreatedAt: inZone(t, "", "2026-12-01 10:00"),
		Repeat: &Repeat{Freq: RepeatDaily},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{"2026-12-08", "2026-12-09"} {
		now := inZone(t, "", day+" 09:45")
		for i, want := range []int{1, 0} {
			got, err := s.ClaimPendingReminders(ctx, now, 30)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != want {
				t.Errorf("%s, claim %d: %d events, want %d", day, i+1, len(got), want)
			}
		}
		due, err := s.DueReminders(ctx, now, 30)
		if err != nil {
			t.Fatal(err)
		}
		// Not yesterday's any more: it began more than twelve hours ago.
		if len(due) != 1 || due[0].MinutesLeft != 15 {
			t.Fatalf("%s: due = %+v", day, due)
		}
		if err := s.DismissReminder(ctx, due[0].ID, due[0].StartTime); err != nil {
			t.Fatal(err)
		}
	}
	busy, err := s.ListOverlapping(ctx, inZone(t, "", "2026-12-20 10:30"), inZone(t, "", "2026-12-20 10:40"))
	if err != nil {
		t.Fatal(err)
	}
	if len(busy) != 1 || busy[0].SeriesID != e.ID {
		t.Errorf("busy = %+v", busy)
	}
	next, err := s.ListUpcoming(ctx, inZone(t, "", "2026-12-20 11:00"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := describe(next); got != "12-21 10:00 Piano" {
		t.Errorf("upcoming = %s, want only the next one", got)
	}
}

// An imported birthday must not make the day look taken; a day off does.
func TestListOverlapping_ABirthdayTakesNoTime(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	for _, e := range []Event{
		{Title: "Birthday", StartTime: inZone(t, "", "2020-12-24 00:00"), AllDay: true, Repeat: &Repeat{Freq: RepeatYearly}},
		{Title: "Day off", StartTime: inZone(t, "", "2026-12-24 00:00"), AllDay: true},
	} {
		if _, err := s.Add(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	from, to := inZone(t, "", "2026-12-24 10:00"), inZone(t, "", "2026-12-24 11:00")
	busy, err := s.ListOverlapping(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(busy) != 1 || busy[0].Title != "Day off" {
		t.Errorf("busy = %s", describe(busy))
	}
}

// A phone asks for everything still to come; a daily event must not fill the
// alarms the system allows.
func TestList_OpenEndedGivesTheNextFewOfASeries(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	addSeries(t, s, "", "2026-12-07 10:00", Repeat{Freq: RepeatDaily})
	events, err := s.List(context.Background(), inZone(t, "", "2027-06-01 00:00"), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != occurrencesWhenOpen || events[0].StartTime.Format(dayLayout) != "2027-06-01" {
		t.Errorf("%d events from %v", len(events), events[0].StartTime)
	}
}

func TestAllDay_IsAWholeDayAndRemindsInTheMorning(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	e, err := s.Add(ctx, Event{
		Title: "Birthday", AllDay: true, StartTime: inZone(t, "Europe/Istanbul", "2026-12-25 00:00"),
		TimeZone: "Europe/Istanbul", CreatedAt: inZone(t, "", "2026-12-01 10:00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.EndTime == nil || e.EndTime.Sub(e.StartTime) != 24*time.Hour {
		t.Fatalf("end = %v", e.EndTime)
	}
	got := listAll(t, s)
	if len(got) != 1 || got[0].StartTime.Format(time.RFC3339) != "2026-12-25T00:00:00+03:00" {
		t.Fatalf("listed as %+v", got)
	}
	for at, want := range map[string]int{
		"2026-12-24 23:45": 0, "2026-12-25 08:59": 0, "2026-12-25 09:00": 1, "2026-12-25 22:00": 1, "2026-12-26 00:30": 0,
	} {
		due, err := s.DueReminders(ctx, inZone(t, "Europe/Istanbul", at), 30)
		if err != nil {
			t.Fatal(err)
		}
		if len(due) != want {
			t.Errorf("at %s: %d reminders, want %d", at, len(due), want)
		}
	}
}

// Where nobody knows the person's zone there is only the distance from UTC, and
// that changes on the night the clocks do.
func TestAllDay_KeepsItsDaysOverAClockChange(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	winter, summer := time.FixedZone("", 3600), time.FixedZone("", 2*3600)
	end := time.Date(2027, 3, 30, 0, 0, 0, 0, summer)
	e, err := s.Add(context.Background(), Event{
		Title: "Trip", AllDay: true, StartTime: time.Date(2027, 3, 27, 0, 0, 0, 0, winter), EndTime: &end, TimeZone: "+01:00",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.EndTime.Sub(e.StartTime); got != 3*24*time.Hour {
		t.Errorf("three days became %v", got)
	}
}

// A calendar written by an older version keeps its events.
func TestNewStore_OpensAnOlderCalendar(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	start := inZone(t, "", "2026-12-23 10:00")
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO events (id, title, start_time, created_at, reminder_sent) VALUES ('old', 'Dentist', ?, ?, 1)",
		start.Unix(), start.Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // and opens it again
		s, err := NewStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		got := listAll(t, s)
		if len(got) != 1 || got[0].ID != "old" || !got[0].StartTime.Equal(start) || !got[0].ReminderSent || got[0].Repeat != nil {
			t.Fatalf("got %+v", got)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
