// SPDX-License-Identifier: AGPL-3.0-or-later

package routine

import (
	"slices"
	"time"
)

const dayFormat = "2006-01-02"

// A routine whose time passed while Memo was not running still runs this much
// later. A plan for the day is worth having at eleven instead of eight; a
// "good morning" to somebody else is not.
const (
	catchUpOwn    = 10 * time.Hour
	catchUpOthers = 2 * time.Hour
)

// retryPauses follow the first, second and third failure for the same time.
// The fourth is the last.
var retryPauses = []time.Duration{5 * time.Minute, 15 * time.Minute, time.Hour}

// retryWindow bounds the tries once catching up is over, for a computer that
// went to sleep between two of them.
const retryWindow = 2 * time.Hour

// fireTime returns the time s fires on the day that lies days after now's own,
// whether or not that is one of its weekdays.
func (s Schedule) fireTime(now time.Time, days int) (time.Time, error) {
	t, err := ParseFireTime(s.TimeOfDay, s.UTCOffsetMinutes, now)
	if err != nil {
		return time.Time{}, err
	}
	return time.Date(t.Year(), t.Month(), t.Day()+days, t.Hour(), t.Minute(), 0, 0, t.Location()), nil
}

// Previous returns the last time s fired or should have, now included, in the
// schedule's own time zone. ok is false for a schedule that never fires.
func (s Schedule) Previous(now time.Time) (at time.Time, ok bool) {
	for days := 0; days >= -7; days-- {
		at, err := s.fireTime(now, days)
		if err != nil {
			return time.Time{}, false
		}
		if !at.After(now) && s.FiresOn(at.Weekday()) {
			return at, true
		}
	}
	return time.Time{}, false
}

// Next returns the next time s fires after now. ok as in Previous.
func (s Schedule) Next(now time.Time) (at time.Time, ok bool) {
	for days := 0; days <= 7; days++ {
		at, err := s.fireTime(now, days)
		if err != nil {
			return time.Time{}, false
		}
		if at.After(now) && s.FiresOn(at.Weekday()) {
			return at, true
		}
	}
	return time.Time{}, false
}

// SameTimes reports whether s and other fire at the same time on the same days.
func (s Schedule) SameTimes(other Schedule) bool {
	for day := time.Sunday; day <= time.Saturday; day++ {
		if s.FiresOn(day) != other.FiresOn(day) {
			return false
		}
	}
	return s.TimeOfDay == other.TimeOfDay
}

// NextRun returns when r runs next; zero when it is off or its schedule is bad.
func (r Routine) NextRun(now time.Time) time.Time {
	if !r.Enabled {
		return time.Time{}
	}
	at, _ := r.Schedule.Next(now)
	return at
}

// since is when r was created or last switched on. A time before that is not one
// it missed: a routine for "every morning at 8" made at 15:00 starts tomorrow.
func (r Routine) since() time.Time {
	if r.EnabledAt.IsZero() {
		return r.CreatedAt // saved before EnabledAt existed
	}
	return r.EnabledAt
}

// Restart makes r count from now on: when it is switched on, or its times change.
func (r *Routine) Restart(now time.Time) {
	r.EnabledAt = now
	r.LastRunDate = ""
	r.AttemptDay = ""
	r.Attempts = 0
	r.NextAttemptAt = time.Time{}
	r.MissedAt = time.Time{}
}

func (r Routine) catchUp() time.Duration {
	if r.DeliveryWhatsApp && !r.WhatsAppTargetSelf {
		return catchUpOthers
	}
	return catchUpOwn
}

type action int

const (
	wait   action = iota // nothing to do now
	run                  // run it
	missed               // Memo was not running at that time, and now it is too late
	giveUp               // it failed, and the time for trying again is over
)

// due says what to do with r at now, and for which fire time.
func (r Routine) due(now time.Time) (time.Time, action) {
	if !r.Enabled {
		return time.Time{}, wait
	}
	at, ok := r.Schedule.Previous(now)
	if !ok || at.Before(r.since()) || r.LastRunDate >= at.Format(dayFormat) {
		return at, wait
	}
	late := now.Sub(at)
	if r.AttemptDay != at.Format(dayFormat) || r.Attempts == 0 {
		if late > r.catchUp() {
			return at, missed
		}
		return at, run
	}
	if late > r.catchUp()+retryWindow {
		return at, giveUp
	}
	if now.Before(r.NextAttemptAt) {
		return at, wait
	}
	return at, run
}

// clone copies what r points to, so that changing the copy (a request body
// decoded onto it, for example) leaves the stored routine alone.
func (r Routine) clone() Routine {
	r.Schedule.Weekdays = slices.Clone(r.Schedule.Weekdays)
	if r.Schedule.UTCOffsetMinutes != nil {
		offset := *r.Schedule.UTCOffsetMinutes
		r.Schedule.UTCOffsetMinutes = &offset
	}
	return r
}
