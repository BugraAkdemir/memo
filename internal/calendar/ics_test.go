// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"memo/internal/intent"
)

func icsFile(lines ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VCALENDAR\r\n"
}

func TestParseICS_WhatOtherCalendarsWrite(t *testing.T) {
	events, simplified, err := ParseICS(icsFile(
		"BEGIN:VTIMEZONE", "TZID:Office", "BEGIN:STANDARD", "DTSTART:19700101T000000",
		"TZOFFSETFROM:+0530", "TZOFFSETTO:+0530", "END:STANDARD", "END:VTIMEZONE",

		"BEGIN:VEVENT", "UID:one@example.com", "DTSTART;TZID=Europe/Istanbul:20261224T093000",
		"DURATION:PT1H30M", "SUMMARY:Dentist\\, upstairs", "LOCATION:Main street 5",
		"DESCRIPTION:Bring the card\\nand a very long line that was fol", " ded",
		"BEGIN:VALARM", "TRIGGER:-PT15M", "DESCRIPTION:Not this", "END:VALARM", "END:VEVENT",

		"BEGIN:VEVENT", "UID:two", "DTSTART;VALUE=DATE:20261225", "DTEND;VALUE=DATE:20261227", "SUMMARY:Holiday", "END:VEVENT",

		"BEGIN:VEVENT", "UID:three", "DTSTART;TZID=Turkey Standard Time:20261207T100000",
		"RRULE:FREQ=WEEKLY;COUNT=4;BYDAY=MO", "EXDATE;TZID=Turkey Standard Time:20261214T100000", "SUMMARY:Piano", "END:VEVENT",
		"BEGIN:VEVENT", "UID:three", "RECURRENCE-ID;TZID=Turkey Standard Time:20261221T100000",
		"DTSTART;TZID=Turkey Standard Time:20261222T150000", "SUMMARY:Piano\\, late", "END:VEVENT",

		"BEGIN:VEVENT", "UID:four", "DTSTART;TZID=Office:20261224T100000", "RRULE:FREQ=MONTHLY;BYDAY=2TU", "SUMMARY:Board", "END:VEVENT",
		"BEGIN:VEVENT", "UID:five", "DTSTART:20261224T100000Z", "STATUS:CANCELLED", "SUMMARY:Off", "END:VEVENT",
		"BEGIN:VEVENT", "UID:six", "SUMMARY:No time", "END:VEVENT",
	), "", "Event")
	if err != nil {
		t.Fatal(err)
	}
	if simplified != 1 {
		t.Errorf("simplified = %d, want the second Tuesday", simplified)
	}
	byTitle := map[string]Event{}
	for _, e := range events {
		byTitle[e.Title] = e
	}
	if len(events) != 5 || len(byTitle) != 5 {
		t.Fatalf("events = %+v", events)
	}
	dentist := byTitle["Dentist, upstairs"]
	if got := dentist.StartTime.UTC().Format(time.RFC3339); got != "2026-12-24T06:30:00Z" {
		t.Errorf("dentist starts %s", got)
	}
	if dentist.EndTime == nil || dentist.EndTime.Sub(dentist.StartTime) != 90*time.Minute {
		t.Errorf("dentist ends %v", dentist.EndTime)
	}
	if want := "Bring the card\nand a very long line that was folded\nMain street 5"; dentist.Description != want {
		t.Errorf("description = %q, want %q", dentist.Description, want)
	}
	if h := byTitle["Holiday"]; !h.AllDay || h.EndTime == nil || h.EndTime.Sub(h.StartTime) != 48*time.Hour {
		t.Errorf("holiday = %+v", h)
	}
	if got := byTitle["Board"].StartTime.UTC().Format(time.RFC3339); got != "2026-12-24T04:30:00Z" {
		t.Errorf("a zone only the file knows: %s", got)
	}

	s, cleanup := newTestStore(t)
	defer cleanup()
	for i, want := range []int{5, 0} { // the same file twice
		added, err := s.Import(context.Background(), events)
		if err != nil {
			t.Fatal(err)
		}
		if added != want {
			t.Errorf("import %d added %d, want %d", i+1, added, want)
		}
	}
	var piano []string
	for _, e := range listAll(t, s) {
		if strings.HasPrefix(e.Title, "Piano") {
			piano = append(piano, e.StartTime.In(zone("Europe/Istanbul")).Format("01-02 15:04"))
		}
	}
	if got := strings.Join(piano, ", "); got != "12-07 10:00, 12-22 15:00, 12-28 10:00" {
		t.Errorf("piano = %s", got)
	}
}

func TestParseICS_NotACalendar(t *testing.T) {
	if _, _, err := ParseICS("<html>", "", "Event"); !errors.Is(err, ErrNotICS) {
		t.Errorf("err = %v", err)
	}
}

// What Memo writes, Memo reads: on another computer nothing is lost, on the same
// one nothing is there twice.
func TestExportICS_ThereAndBack(t *testing.T) {
	from, cleanup := newTestStore(t)
	defer cleanup()
	ctx := context.Background()
	long := strings.Repeat("Ağaç; dağ, \\ yağmur\n", 12) + "end"
	start := inZone(t, "", "2026-12-24 10:00")
	if _, err := from.Add(ctx, Event{Title: "Görüşme; önemli", Description: long, StartTime: start, ContactName: "Ayşe"}); err != nil {
		t.Fatal(err)
	}
	if _, err := from.Add(ctx, Event{Title: "New year", AllDay: true, StartTime: inZone(t, "", "2027-01-01 00:00")}); err != nil {
		t.Fatal(err)
	}
	addSeries(t, from, "Europe/Berlin", "2026-12-07 10:00", Repeat{Freq: RepeatWeekly, Days: []int{1, 4}, Until: "2027-01-10"})
	addSeries(t, from, "Europe/Istanbul", "2026-12-31 10:00", Repeat{Freq: RepeatMonthly})
	if err := from.Delete(ctx, listAll(t, from)[0].ID); err != nil {
		t.Fatal(err)
	}
	stored, err := from.All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := ExportICS(stored, start, "")
	for _, line := range strings.Split(strings.TrimSuffix(data, "\r\n"), "\r\n") {
		if len(line) > 75 || strings.ContainsAny(line, "\r\n") {
			t.Errorf("line of %d bytes: %q", len(line), line)
		}
	}
	for _, want := range []string{
		"TZID:Europe/Berlin", "BEGIN:DAYLIGHT", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH;WKST=MO;UNTIL=20270110T225959Z",
		"EXDATE;TZID=Europe/Berlin:20261207T100000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=-1", "DTSTART;VALUE=DATE:20270101",
	} {
		if !strings.Contains(data, want+"\r\n") {
			t.Errorf("missing %q in\n%s", want, data)
		}
	}

	events, simplified, err := ParseICS(data, "", "Event")
	if err != nil || simplified != 0 {
		t.Fatalf("read back: %d simplified, %v", simplified, err)
	}
	if added, err := from.Import(ctx, events); err != nil || added != 0 {
		t.Errorf("into the same calendar: %d added, %v", added, err)
	}
	to, cleanup2 := newTestStore(t)
	defer cleanup2()
	if added, err := to.Import(ctx, events); err != nil || added != len(stored) {
		t.Fatalf("into another calendar: %d of %d added, %v", added, len(stored), err)
	}
	if got, want := describe(listAll(t, to)), describe(listAll(t, from)); got != want {
		t.Errorf("read back\n got %s\nwant %s", got, want)
	}
	for _, e := range listAll(t, to) {
		if e.Title == "Görüşme; önemli" && (e.Description != long || e.ContactName != "Ayşe") {
			t.Errorf("text changed: %q, %q", e.Description, e.ContactName)
		}
	}
}

func TestParseRRule_OnlyWhatMeansTheSame(t *testing.T) {
	start := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC) // a Thursday
	e := Event{StartTime: start, TimeZone: "UTC"}
	for rule, want := range map[string]*Repeat{
		"FREQ=DAILY;INTERVAL=2;UNTIL=20270105T090000Z": {Freq: RepeatDaily, Interval: 2, Until: "2027-01-04"},
		"FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR":              {Freq: RepeatWeekly, Interval: 1, Days: []int{1, 2, 3, 4, 5}},
		"FREQ=WEEKLY;WKST=SU;COUNT=3":                  {Freq: RepeatWeekly, Interval: 1, Days: []int{4}, Until: "2027-01-07"},
		"FREQ=MONTHLY;BYMONTHDAY=24":                   {Freq: RepeatMonthly, Interval: 1},
		"FREQ=YEARLY;BYMONTH=12;BYMONTHDAY=24":         {Freq: RepeatYearly, Interval: 1},
		"FREQ=MONTHLY;BYMONTHDAY=1,15":                 nil,
		"FREQ=MONTHLY;BYMONTHDAY=-1":                   nil,
		"FREQ=MONTHLY;BYDAY=-1FR":                      nil,
		"FREQ=HOURLY":                                  nil,
		"FREQ=WEEKLY;BYHOUR=9,12":                      nil,
		// Numbers no calendar means: neither may keep Memo busy for minutes.
		"FREQ=DAILY;COUNT=2000000000":              {Freq: RepeatDaily, Interval: 1},
		"FREQ=YEARLY;INTERVAL=4611686018427387904": nil,
	} {
		got := parseRRule(rule, e)
		if (got == nil) != (want == nil) {
			t.Errorf("%s = %+v, want %+v", rule, got, want)
			continue
		}
		if got != nil && (got.Freq != want.Freq || got.Interval != want.Interval || got.Until != want.Until || len(got.Days) != len(want.Days)) {
			t.Errorf("%s = %+v, want %+v", rule, *got, *want)
		}
	}
}

// Text from a mail can hold bytes that are no characters.
func TestICSWriter_FoldsBytesThatAreNoCharacters(t *testing.T) {
	w := &icsWriter{}
	w.line(strings.Repeat("\x80", 200))
	got := w.b.String()
	if n := strings.Count(got, "\x80"); n != 200 {
		t.Errorf("%d of 200 bytes left", n)
	}
	for _, line := range strings.Split(strings.TrimSuffix(got, "\r\n"), "\r\n") {
		if len(line) > 75 {
			t.Errorf("line of %d bytes", len(line))
		}
	}
}

func TestDraftFromIntent(t *testing.T) {
	now := time.Date(2026, 12, 23, 14, 0, 0, 0, time.FixedZone("", 3*3600)) // a Wednesday
	at := now.Add(48 * time.Hour)
	d := DraftFromIntent("dentist fri 14", intent.IntentResult{IsCalendarEvent: true, EventTitle: "Dentist", EventTime: &at}, now)
	if d.Title != "Dentist" || d.StartTime == nil || !d.StartTime.Equal(at) || !d.TimeGuessed || d.Repeat != nil {
		t.Errorf("one event = %+v", d)
	}

	clock := time.Date(2026, 12, 23, 10, 0, 0, 0, now.Location())
	d = DraftFromIntent("piano every monday at 10", intent.IntentResult{IsHabit: true, HabitTime: &clock, HabitDays: []time.Weekday{time.Monday}}, now)
	if d.Title != "piano every monday at 10" || d.Repeat == nil || d.Repeat.Freq != RepeatWeekly ||
		d.StartTime == nil || d.StartTime.Format(time.RFC3339) != "2026-12-28T10:00:00+03:00" {
		t.Errorf("a weekly one = %+v, starts %v", d, d.StartTime)
	}
	// Ten o'clock is over for today.
	d = DraftFromIntent("vitamins every day at 10", intent.IntentResult{IsHabit: true, HabitTime: &clock}, now)
	if d.Repeat == nil || d.Repeat.Freq != RepeatDaily || d.StartTime == nil || d.StartTime.Format(dayLayout) != "2026-12-24" {
		t.Errorf("a daily one = %+v, starts %v", d, d.StartTime)
	}

	if d = DraftFromIntent("something", intent.IntentResult{}, now); d.Title != "something" || d.StartTime != nil {
		t.Errorf("not understood = %+v", d)
	}
}
