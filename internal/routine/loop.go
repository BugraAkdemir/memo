// SPDX-License-Identifier: AGPL-3.0-or-later

package routine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"memo/internal/logx"
)

// generateTimeout bounds a single routine's GenerateFn call (an LLM call, or
// a full multi-step agent turn for agent-mode routines) so a stuck provider
// or a runaway tool loop can't starve every other routine forever — see
// tick's doc comment for why this matters given each routine now runs in its
// own goroutine rather than blocking the tick itself.
const generateTimeout = 5 * time.Minute

// GenerateFn produces a routine's content (running either a plain LLM call or
// a full agent turn, decided by the caller based on Routine.AgentMode).
type GenerateFn func(ctx context.Context, r Routine) (string, error)

// DeliverFn sends already-generated content through the routine's requested
// channels (WhatsApp and/or Telegram) — the caller (internal/app) branches
// on Routine.DeliveryWhatsApp/DeliveryTelegram internally; loop.go itself
// stays channel-agnostic.
type DeliverFn func(ctx context.Context, r Routine, content string) error

// ErrBusy from a GenerateFn means that it could not start because Memo is
// answering somebody. That is not a failure: the next tick tries again.
var ErrBusy = errors.New("routine: busy, another reply is being written")

// ErrRunning is returned by RunNow for a routine that is already running.
var ErrRunning = errors.New("routine: already running")

// RoutineLoop fires due routines on a one-minute tick, mirroring
// internal/calendar/reminder.go's ReminderLoop shape.
type RoutineLoop struct {
	store    *Store
	generate GenerateFn
	deliver  DeliverFn

	// Paused, when set, is asked on every tick: while it says true nothing runs.
	// What was due in the meantime is treated afterwards as if Memo had been
	// closed: it still runs if it is not too late for it, see Routine.due.
	Paused func() bool
	// OnFailed, when set, is told once per fire time that a routine failed and
	// will not be tried again. Set it before Start.
	OnFailed func(ctx context.Context, r Routine)

	runningMu sync.Mutex
	running   map[string]bool
	wg        sync.WaitGroup // lets tests wait for a tick's launched goroutines to finish
}

// NewRoutineLoop creates a RoutineLoop. generate and deliver must not be nil.
func NewRoutineLoop(store *Store, generate GenerateFn, deliver DeliverFn) *RoutineLoop {
	return &RoutineLoop{store: store, generate: generate, deliver: deliver, running: make(map[string]bool)}
}

// Start runs the tick loop until ctx is done. Meant to be run in its own
// goroutine. Checks every minute.
//
// An immediate tick before entering the ticker-wait loop closes the same
// gap fixed in calendar.ReminderLoop.Start (BUG-M7): time.NewTicker's first
// tick doesn't fire until a full interval has elapsed, so without this a
// routine due right at app startup wouldn't be checked for up to a minute.
// tick's own per-day dedup (LastRunDate) means this can never double-fire
// a routine — worst case a routine not yet due is checked one extra time
// and skipped.
func (r *RoutineLoop) Start(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	r.tick(ctx, time.Now())

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			r.tick(ctx, now)
		}
	}
}

// tick scans for due routines and fires each one in its own goroutine,
// rather than processing them one at a time inline. A routine's GenerateFn
// can be an arbitrarily long agent turn (tool calls, LLM latency) — running
// it inline used to block tick() itself for that whole duration, which in
// turn blocked Start's ticker select from ever reaching the next minute:
// every other routine due in the meantime sat starved until the slow routine
// finished, and a truly hung call
// stopped the entire routine system permanently. generateTimeout bounds the
// worst case per routine; the running map prevents the same routine from
// being launched twice concurrently if it's still mid-flight on the next
// tick (LastRunDate only gets written after a run completes, so without this
// a slow routine could otherwise be picked up again before its first run
// finishes). What is due, and for how long, is decided in Routine.due.
func (r *RoutineLoop) tick(ctx context.Context, now time.Time) {
	if r.Paused != nil && r.Paused() {
		return
	}
	for _, rt := range r.store.List() {
		if _, what := rt.due(now); what == wait {
			if err := rt.Schedule.Validate(); err != nil && rt.Enabled {
				logx.Printf("routine: bad schedule for %s: %v", rt.ID, err)
			}
			continue
		}
		if !r.tryMarkRunning(rt.ID) {
			continue // already in flight from an earlier tick
		}
		r.wg.Add(1)
		go func(id string) {
			defer logx.Recover("routine.tick")
			defer r.wg.Done()
			defer r.clearRunning(id)
			// Read again: a run may have ended between the list and the mark.
			rt, err := r.store.Get(id)
			if err != nil {
				return
			}
			switch at, what := rt.due(now); what {
			case run:
				r.runScheduled(ctx, *rt, at, now)
			case missed:
				r.save(id, func(s *Routine) {
					s.LastRunDate = at.Format(dayFormat)
					s.MissedAt = at
				})
			case giveUp:
				r.giveUp(ctx, id, at.Format(dayFormat))
			}
		}(rt.ID)
	}
}

// waitIdle blocks until every routine goroutine launched by ticks so far has
// finished. Only meant for tests — production code has no need to wait
// since the whole point of running routines in their own goroutines is that
// nothing else has to block on them.
func (r *RoutineLoop) waitIdle() {
	r.wg.Wait()
}

func (r *RoutineLoop) tryMarkRunning(id string) bool {
	r.runningMu.Lock()
	defer r.runningMu.Unlock()
	if r.running[id] {
		return false
	}
	r.running[id] = true
	return true
}

func (r *RoutineLoop) clearRunning(id string) {
	r.runningMu.Lock()
	delete(r.running, id)
	r.runningMu.Unlock()
}

// Running reports whether the routine is running at this moment.
func (r *RoutineLoop) Running(id string) bool {
	r.runningMu.Lock()
	defer r.runningMu.Unlock()
	return r.running[id]
}

// RunNow starts the routine at once, outside its schedule, and returns. The
// outcome is written down like that of a scheduled run, but a failure is not
// tried again: the person who asked for it is there.
func (r *RoutineLoop) RunNow(ctx context.Context, id string) error {
	if _, err := r.store.Get(id); err != nil {
		return err
	}
	if !r.tryMarkRunning(id) {
		return ErrRunning
	}
	r.wg.Add(1)
	go func() {
		defer logx.Recover("routine.RunNow")
		defer r.wg.Done()
		defer r.clearRunning(id)
		rt, err := r.store.Get(id)
		if err != nil {
			return
		}
		now := time.Now()
		err = r.attempt(ctx, *rt, now, now)
		if ctx.Err() != nil {
			return
		}
		r.save(id, func(s *Routine) {
			s.LastAttemptAt = now
			if err != nil {
				s.LastError = err.Error()
				return
			}
			// It also stands in for a scheduled run that failed or was missed.
			s.succeeded()
			if at, ok := s.Schedule.Previous(now); ok {
				s.LastRunDate = max(s.LastRunDate, at.Format(dayFormat))
			}
		})
	}()
	return nil
}

// runScheduled runs rt for the fire time at and writes down how it went.
func (r *RoutineLoop) runScheduled(ctx context.Context, rt Routine, at, now time.Time) {
	day := at.Format(dayFormat)
	started := time.Now()
	err := r.attempt(ctx, rt, at, now)
	if errors.Is(err, ErrBusy) {
		return
	}
	if ctx.Err() != nil {
		return // Memo is closing; it runs when Memo is back
	}
	ended := now.Add(time.Since(started))
	if err == nil {
		r.save(rt.ID, func(s *Routine) {
			s.LastAttemptAt = now
			s.succeeded()
			if !at.Before(s.since()) { // else switched on or changed meanwhile
				s.LastRunDate = day
			}
			if !s.DeliveryWhatsApp && !s.DeliveryTelegram {
				s.Notice = NoticeReady
			}
		})
		return
	}

	logx.Printf("routine: run %s: %v", rt.ID, err)
	last := false
	r.save(rt.ID, func(s *Routine) {
		s.LastAttemptAt = now
		s.LastError = err.Error()
		if at.Before(s.since()) {
			return // switched on or changed meanwhile: it counts anew
		}
		if s.AttemptDay != day {
			s.AttemptDay, s.Attempts = day, 0
		}
		s.Attempts++
		if last = s.Attempts > len(retryPauses); !last {
			s.NextAttemptAt = ended.Add(retryPauses[s.Attempts-1])
		}
	})
	if last {
		r.giveUp(ctx, rt.ID, day)
	}
}

// giveUp ends the tries for day and tells the person, once.
func (r *RoutineLoop) giveUp(ctx context.Context, id, day string) {
	rt := r.save(id, func(s *Routine) {
		s.LastRunDate = day
		s.NextAttemptAt = time.Time{}
		s.Notice = NoticeFailed
	})
	if rt != nil && r.OnFailed != nil {
		r.OnFailed(ctx, *rt)
	}
}

// attempt generates and delivers once. A result that is already there for the
// fire time at (its delivery failed last time) is sent, not written again.
func (r *RoutineLoop) attempt(ctx context.Context, rt Routine, at, now time.Time) error {
	if rt.LastGeneratedAt.Before(at) {
		genCtx, cancel := context.WithTimeout(ctx, generateTimeout)
		content, err := r.generate(genCtx, rt)
		cancel()
		if err != nil {
			return err
		}
		saved, err := r.store.Modify(rt.ID, func(s *Routine) {
			s.LastGeneratedContent = content
			s.LastGeneratedAt = now
			s.SentWhatsApp, s.SentTelegram = false, false
		})
		if err != nil {
			return fmt.Errorf("routine: save the result: %w", err)
		}
		rt = *saved
	}
	if !rt.DeliveryWhatsApp && !rt.DeliveryTelegram {
		return nil
	}
	deliverCtx, cancel := context.WithTimeout(ctx, generateTimeout)
	defer cancel()
	return r.deliver(deliverCtx, rt, rt.LastGeneratedContent)
}

// save changes the stored routine; nil when it is gone or cannot be written.
func (r *RoutineLoop) save(id string, change func(*Routine)) *Routine {
	rt, err := r.store.Modify(id, change)
	if err != nil {
		logx.Printf("routine: save %s: %v", id, err)
		return nil
	}
	return rt
}

// succeeded forgets what earlier failures left behind.
func (s *RunState) succeeded() {
	s.LastError = ""
	s.Attempts = 0
	s.NextAttemptAt = time.Time{}
	s.MissedAt = time.Time{}
	s.Notice = ""
}

// ParseFireTime resolves "HH:MM" into an absolute instant on today's date in
// utcOffsetMinutes (BUG-M4) — or, if utcOffsetMinutes is nil (no offset
// recorded on the schedule, see Schedule.UTCOffsetMinutes's doc comment),
// today's date in now's own location, exactly matching this function's
// pre-fix behavior. "Today" itself is computed in the resolved location too
// (not the caller's), so a routine correctly still fires on the fire
// timezone's own calendar day even near midnight, when it can differ from
// the backend host's.
func ParseFireTime(timeOfDay string, utcOffsetMinutes *int, now time.Time) (time.Time, error) {
	loc := now.Location()
	if utcOffsetMinutes != nil {
		loc = time.FixedZone("", *utcOffsetMinutes*60)
	}
	t, err := time.ParseInLocation("15:04", timeOfDay, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("routine: parse time_of_day %q: %w", timeOfDay, err)
	}
	today := now.In(loc)
	return time.Date(today.Year(), today.Month(), today.Day(), t.Hour(), t.Minute(), 0, 0, loc), nil
}
