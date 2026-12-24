// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"memo/internal/calendar"
	"memo/internal/config"
	"memo/internal/deskbus"
	"memo/internal/routine"
)

// fakeDesk writes down what it is told.
type fakeDesk struct {
	log    []string
	shown  []deskbus.Message
	window bool
	gone   bool
	err    error
}

func (d *fakeDesk) Connected() bool     { return !d.gone }
func (d *fakeDesk) Running(string) bool { return d.window }
func (d *fakeDesk) Take(id uint32)      { d.log = append(d.log, fmt.Sprintf("take %d", id)) }
func (d *fakeDesk) Close()              { d.log = append(d.log, "leave") }
func (d *fakeDesk) Show(_ context.Context, m deskbus.Message) (uint32, error) {
	if d.err != nil {
		return 0, d.err
	}
	d.shown = append(d.shown, m)
	d.log = append(d.log, "show "+m.Title)
	return uint32(len(d.shown)), nil
}

func (d *fakeDesk) told(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(d.log, want) {
		t.Errorf("the desktop was told %q, not %q", d.log, want)
	}
	d.log = nil
}

func TestDeskNotes(t *testing.T) {
	d, connected := &fakeDesk{}, 0
	n := deskNotes{told: map[string]uint32{}, connect: func() (desk, error) {
		connected++
		d.gone = false
		return d, nil
	}}
	note := func(key string) deskNote { return deskNote{key: key, Message: deskbus.Message{Title: key}} }
	tell := func(keys ...string) {
		var due []deskNote
		for _, k := range keys {
			due = append(due, note(k))
		}
		n.tell(t.Context(), due)
	}

	tell()
	if connected != 0 {
		t.Error("connected although there is nothing to say")
	}
	tell("a", "b")
	d.told(t, "show a", "show b")
	tell("a", "b")
	d.told(t)
	tell("b", "c") // a was answered in the window or on a phone
	d.told(t, "take 1", "show c")
	tell("c")
	d.told(t, "take 2")
	tell()
	d.told(t, "take 3", "leave")

	d.window = true // the window says it itself
	tell("a")
	d.told(t)
	d.window = false // and closing it does not repeat it
	tell("a")
	d.told(t)
	tell()
	d.told(t, "leave")

	d.err = errors.New("nobody shows messages yet")
	tell("a")
	d.err = nil
	d.told(t, "leave")
	tell("a", "b", "c", "d", "e")
	d.told(t, "show a", "show b", "show c")
	d.gone = true
	tell("a", "b", "c", "d", "e")
	d.told(t, "leave", "show d", "show e")
}

func TestDeskNotes_WhatIsDue(t *testing.T) {
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	cal, err := calendar.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cal.Close() })
	routines, err := routine.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: &config.AppConfig{}, lifecycleCtx: t.Context(), calendarStore: cal, routineStore: routines}
	a.cfg.Calendar.ReminderLeadMinutes = 30
	if notes := a.dueDeskNotes(); len(notes) != 0 {
		t.Fatalf("%+v", notes)
	}

	now := time.Now()
	for title, start := range map[string]time.Time{"Dişçi": now.Add(20*time.Minute + 10*time.Second), "Toplantı": now.Add(3 * time.Hour)} {
		if _, err := cal.Add(t.Context(), calendar.Event{Title: title, StartTime: start, CreatedAt: now.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := routines.Create(routine.Routine{Prompt: "haberler", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := routines.Modify(r.ID, func(r *routine.Routine) {
		r.Notice, r.LastGeneratedContent = routine.NoticeReady, "Bugün hava güzel."
	}); err != nil {
		t.Fatal(err)
	}

	notes := a.dueDeskNotes()
	if len(notes) != 2 {
		t.Fatalf("%+v", notes)
	}
	reminder, ready := notes[0], notes[1]
	if want := "In 20 min · " + now.Add(20*time.Minute+10*time.Second).Format("15:04"); reminder.Title != "Dişçi" || reminder.Text != want || !reminder.Stay {
		t.Errorf("%+v, not %q", reminder, want)
	}
	if ready.Title != "Your routine is ready: haberler" || ready.Text != "Bugün hava güzel." || ready.Stay {
		t.Errorf("%+v", ready)
	}

	reminder.Chosen("later", "")
	if notes := a.dueDeskNotes(); len(notes) != 1 {
		t.Errorf("the reminder is not put off: %+v", notes)
	}
	ready.Chosen("done", "")
	if notes := a.dueDeskNotes(); len(notes) != 0 {
		t.Errorf("the routine is not answered: %+v", notes)
	}
}

func TestReminderWhen(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	at := time.Date(2026, 12, 24, 9, 5, 0, 0, time.Local)
	for want, r := range map[string]calendar.DueReminder{
		"In 5 min · 09:05": {MinutesLeft: 5},
		"Now · 09:05":      {MinutesLeft: -1},
		"Began at 09:05":   {MinutesLeft: -2},
		"Today":            {Event: calendar.Event{AllDay: true}, MinutesLeft: -300},
	} {
		r.StartTime = at
		if got := a.reminderWhen(r); got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
}
