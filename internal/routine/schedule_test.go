// SPDX-License-Identifier: AGPL-3.0-or-later

package routine

import (
	"context"
	"errors"
	"testing"
	"time"
)

// at is a time on a day of July 2026; the 17th is a Friday.
func at(day, hour, minute int) time.Time {
	return time.Date(2026, 7, day, hour, minute, 0, 0, time.Local)
}

func TestSchedule_PreviousAndNext(t *testing.T) {
	weekdays := []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
	for _, tc := range []struct {
		name                 string
		s                    Schedule
		now, previous, after time.Time
	}{
		{"before today's", Schedule{TimeOfDay: "08:00"}, at(17, 7, 59), at(16, 8, 0), at(17, 8, 0)},
		{"right at it", Schedule{TimeOfDay: "08:00"}, at(17, 8, 0), at(17, 8, 0), at(18, 8, 0)},
		{"over the weekend", Schedule{TimeOfDay: "08:00", Weekdays: weekdays}, at(18, 12, 0), at(17, 8, 0), at(20, 8, 0)},
		{"once a week", Schedule{TimeOfDay: "08:00", Weekdays: []time.Weekday{time.Friday}}, at(17, 7, 0), at(10, 8, 0), at(17, 8, 0)},
		{"once a week, just over", Schedule{TimeOfDay: "08:00", Weekdays: []time.Weekday{time.Friday}}, at(17, 9, 0), at(17, 8, 0), at(24, 8, 0)},
	} {
		if got, ok := tc.s.Previous(tc.now); !ok || !got.Equal(tc.previous) {
			t.Errorf("%s: Previous = %v, %v, want %v", tc.name, got, ok, tc.previous)
		}
		if got, ok := tc.s.Next(tc.now); !ok || !got.Equal(tc.after) {
			t.Errorf("%s: Next = %v, %v, want %v", tc.name, got, ok, tc.after)
		}
	}
	if _, ok := (Schedule{TimeOfDay: "25:99"}).Next(at(17, 8, 0)); ok {
		t.Error("a time that does not exist has a next run")
	}
}

// The weekday is the person's, not that of the machine Memo runs on.
func TestSchedule_WeekdayIsTheOneWhereThePersonIs(t *testing.T) {
	offset := 7 * 60
	s := Schedule{TimeOfDay: "00:30", Weekdays: []time.Weekday{time.Saturday}, UTCOffsetMinutes: &offset}
	host := time.FixedZone("HOST", 2*3600)
	// Friday 20:00 on the host, Saturday 01:00 for the person.
	got, ok := s.Previous(time.Date(2026, 7, 17, 20, 0, 0, 0, host))
	if want := time.Date(2026, 7, 17, 17, 30, 0, 0, time.UTC); !ok || !got.Equal(want) {
		t.Errorf("Previous = %v, %v, want %v", got, ok, want)
	}
}

// A routine for "every morning at 8" made or switched on in the afternoon used
// to run within a minute.
func TestTick_CreatedAfterTodaysTimeStartsTomorrow(t *testing.T) {
	runs := 0
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
		runs++
		return "x", nil
	}, func(context.Context, Routine, string) error { return nil })
	rt, err := st.Create(Routine{
		Schedule: Schedule{TimeOfDay: "08:00"},
		Enabled:  true,
		RunState: RunState{EnabledAt: at(17, 15, 0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	tick := func(now time.Time) {
		loop.tick(context.Background(), now)
		loop.waitIdle()
	}
	tick(at(17, 15, 1))
	if runs != 0 {
		t.Fatalf("it ran %d times on the day it was made, want 0", runs)
	}
	if next := rt.NextRun(at(17, 15, 1)); !next.Equal(at(18, 8, 0)) {
		t.Errorf("NextRun = %v, want tomorrow at 8", next)
	}
	tick(at(18, 8, 1))
	if runs != 1 {
		t.Errorf("it ran %d times by the next morning, want 1", runs)
	}
}

func TestTick_LateRuns(t *testing.T) {
	for _, tc := range []struct {
		name     string
		r        Routine
		now      time.Time
		wantRuns int
	}{
		{"for yourself, the computer came on at eleven", Routine{}, at(17, 11, 0), 1},
		{"for yourself, in the evening", Routine{}, at(17, 21, 0), 0},
		{"to your own chat", Routine{DeliveryWhatsApp: true, WhatsAppTargetSelf: true}, at(17, 11, 0), 1},
		{"to somebody else, an hour late", Routine{DeliveryWhatsApp: true}, at(17, 9, 0), 1},
		{"to somebody else, three hours late", Routine{DeliveryWhatsApp: true}, at(17, 11, 0), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := 0
			loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
				runs++
				return "x", nil
			}, func(context.Context, Routine, string) error { return nil })
			r := tc.r
			r.Schedule = Schedule{TimeOfDay: "08:00"}
			r.Enabled = true
			r.RunState = longAgo
			created, err := st.Create(r)
			if err != nil {
				t.Fatal(err)
			}
			loop.tick(context.Background(), tc.now)
			loop.waitIdle()
			got, err := st.Get(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if runs != tc.wantRuns {
				t.Errorf("runs = %d, want %d", runs, tc.wantRuns)
			}
			if missed := !got.MissedAt.IsZero(); missed != (tc.wantRuns == 0) {
				t.Errorf("MissedAt = %v with %d runs", got.MissedAt, runs)
			}
			if got.LastRunDate != "2026-07-17" {
				t.Errorf("LastRunDate = %q, the day should be done with", got.LastRunDate)
			}
		})
	}
}

// With no model or an empty allowance a routine used to start a new agent turn
// every minute until midnight, and nothing on the screen said so.
func TestTick_FailureIsRetriedAFewTimesThenToldOnce(t *testing.T) {
	runs, told := 0, 0
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
		runs++
		return "", errors.New("the allowance ran out")
	}, func(context.Context, Routine, string) error { return nil })
	loop.OnFailed = func(_ context.Context, r Routine) {
		told++
		if r.LastError != "the allowance ran out" || r.Notice != NoticeFailed {
			t.Errorf("told about %q (%q)", r.LastError, r.Notice)
		}
	}
	created, err := st.Create(Routine{Schedule: Schedule{TimeOfDay: "08:00"}, Enabled: true, RunState: longAgo})
	if err != nil {
		t.Fatal(err)
	}
	var tries []time.Time
	for now := at(17, 8, 0); now.Before(at(18, 0, 0)); now = now.Add(time.Minute) {
		before := runs
		loop.tick(context.Background(), now)
		loop.waitIdle()
		if runs != before {
			tries = append(tries, now)
		}
	}
	if len(tries) != 4 || told != 1 {
		t.Fatalf("tried at %v and told %d times, want 4 tries and 1", tries, told)
	}
	for i, least := range retryPauses {
		if pause := tries[i+1].Sub(tries[i]); pause < least || pause > least+2*time.Minute {
			t.Errorf("pause %d = %v, want about %v", i+1, pause, least)
		}
	}
	got, err := st.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastError == "" || !got.NextAttemptAt.IsZero() || got.LastRunDate != "2026-07-17" {
		t.Errorf("after giving up: %+v", got.RunState)
	}
}

func TestTick_SleepingBetweenTriesStillTells(t *testing.T) {
	told := 0
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
		return "", errors.New("no network")
	}, func(context.Context, Routine, string) error { return nil })
	loop.OnFailed = func(context.Context, Routine) { told++ }
	if _, err := st.Create(Routine{Schedule: Schedule{TimeOfDay: "08:00"}, Enabled: true, RunState: longAgo}); err != nil {
		t.Fatal(err)
	}
	for _, now := range []time.Time{at(17, 8, 1), at(17, 23, 0), at(17, 23, 1)} {
		loop.tick(context.Background(), now)
		loop.waitIdle()
	}
	if told != 1 {
		t.Errorf("told %d times, want 1", told)
	}
}

func TestTick_BusyDoesNotCountAsAFailure(t *testing.T) {
	busy := true
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
		if busy {
			return "", WithText(ErrBusy, "Memo is answering")
		}
		return "done", nil
	}, func(context.Context, Routine, string) error { return nil })
	created, err := st.Create(Routine{Schedule: Schedule{TimeOfDay: "08:00"}, Enabled: true, RunState: longAgo})
	if err != nil {
		t.Fatal(err)
	}
	loop.tick(context.Background(), at(17, 8, 0))
	loop.waitIdle()
	got, err := st.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempts != 0 || got.LastError != "" {
		t.Errorf("busy was written down as a failure: %+v", got.RunState)
	}
	busy = false
	loop.tick(context.Background(), at(17, 8, 1))
	loop.waitIdle()
	if got, err = st.Get(created.ID); err != nil {
		t.Fatal(err)
	}
	if got.LastGeneratedContent != "done" || got.Notice != NoticeReady {
		t.Errorf("a minute later: %+v, want the result and a notice", got.RunState)
	}
}

// A result that could not be sent is sent again; it is not paid for twice.
func TestTick_FailedDeliverySendsTheSameResult(t *testing.T) {
	runs, sends := 0, 0
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
		runs++
		return "the plan", nil
	}, func(_ context.Context, _ Routine, content string) error {
		sends++
		if content != "the plan" {
			t.Errorf("sent %q", content)
		}
		if sends == 1 {
			return errors.New("WhatsApp is not connected")
		}
		return nil
	})
	created, err := st.Create(Routine{
		Schedule: Schedule{TimeOfDay: "08:00"}, DeliveryWhatsApp: true, Enabled: true, RunState: longAgo,
	})
	if err != nil {
		t.Fatal(err)
	}
	loop.tick(context.Background(), at(17, 8, 0))
	loop.waitIdle()
	loop.tick(context.Background(), at(17, 8, 7))
	loop.waitIdle()
	got, err := st.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if runs != 1 || sends != 2 || got.LastError != "" || got.Attempts != 0 {
		t.Errorf("runs %d, sends %d, state %+v", runs, sends, got.RunState)
	}
}

// Which channel already had a result says nothing about the next one.
func TestTick_ANewResultGoesToEveryChannelAgain(t *testing.T) {
	sends := 0
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) { return "today's", nil },
		func(_ context.Context, r Routine, _ string) error {
			sends++
			if r.SentWhatsApp || r.SentTelegram {
				t.Errorf("left out a channel: %+v", r.RunState)
			}
			return nil
		})
	state := longAgo
	state.SentWhatsApp = true
	if _, err := st.Create(Routine{
		Schedule: Schedule{TimeOfDay: "08:00"}, DeliveryWhatsApp: true, DeliveryTelegram: true, Enabled: true, RunState: state,
	}); err != nil {
		t.Fatal(err)
	}
	loop.tick(context.Background(), at(17, 8, 0))
	loop.waitIdle()
	if sends != 1 {
		t.Errorf("sent %d times, want 1", sends)
	}
}

// What the person changes while a routine runs must survive the end of the run.
func TestTick_SwitchingOffDuringARunSticks(t *testing.T) {
	var st *Store
	var id string
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
		if _, err := st.Modify(id, func(r *Routine) { r.Enabled = false }); err != nil {
			t.Error(err)
		}
		return "x", nil
	}, func(context.Context, Routine, string) error { return nil })
	created, err := st.Create(Routine{Schedule: Schedule{TimeOfDay: "08:00"}, Enabled: true, RunState: longAgo})
	if err != nil {
		t.Fatal(err)
	}
	id = created.ID
	loop.tick(context.Background(), at(17, 8, 0))
	loop.waitIdle()
	got, err := st.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Enabled || got.LastGeneratedContent != "x" {
		t.Errorf("enabled %v, content %q, want it off with its result", got.Enabled, got.LastGeneratedContent)
	}
}

func TestRunNow(t *testing.T) {
	fail := true
	loop, st := newTestLoop(t, func(context.Context, Routine) (string, error) {
		if fail {
			return "", errors.New("no model")
		}
		return "fresh", nil
	}, func(context.Context, Routine, string) error { return nil })
	created, err := st.Create(Routine{Schedule: Schedule{TimeOfDay: "08:00"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	run := func() *Routine {
		t.Helper()
		if err := loop.RunNow(context.Background(), created.ID); err != nil {
			t.Fatal(err)
		}
		loop.waitIdle()
		got, err := st.Get(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run(); got.LastError != "no model" || got.Attempts != 0 || got.Notice != "" {
		t.Errorf("after a failure: %+v", got.RunState)
	}
	fail = false
	if got := run(); got.LastError != "" || got.LastGeneratedContent != "fresh" {
		t.Errorf("after a success: %+v", got.RunState)
	}
	if err := loop.RunNow(context.Background(), "nope"); err == nil {
		t.Error("a routine that does not exist was started")
	}
	loop.tryMarkRunning(created.ID)
	if err := loop.RunNow(context.Background(), created.ID); !errors.Is(err, ErrRunning) {
		t.Errorf("started twice: %v", err)
	}
}

// A request body is decoded onto the copy Get returns; the stored routine must
// not change with it.
func TestStoreGet_CopyIsIndependent(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offset := 180
	created, err := st.Create(Routine{Schedule: Schedule{
		TimeOfDay: "08:00", Weekdays: []time.Weekday{time.Monday}, UTCOffsetMinutes: &offset,
	}})
	if err != nil {
		t.Fatal(err)
	}
	cp, err := st.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	cp.Schedule.Weekdays[0] = time.Sunday
	*cp.Schedule.UTCOffsetMinutes = 0
	got, err := st.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schedule.Weekdays[0] != time.Monday || *got.Schedule.UTCOffsetMinutes != 180 {
		t.Errorf("stored schedule changed with the copy: %+v", got.Schedule)
	}
}
