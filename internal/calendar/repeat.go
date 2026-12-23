// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no zone files of its own
)

// How often an event comes again.
const (
	RepeatDaily   = "daily"
	RepeatWeekly  = "weekly"
	RepeatMonthly = "monthly"
	RepeatYearly  = "yearly"
)

const (
	dayLayout = "2006-01-02"

	// A window longer than this is a question for everything still to come: that
	// is how a phone asks before it arms its alarms, of which the system allows
	// only a limited number. It gets the next few of each series.
	openEnded              = 400 * 24 * time.Hour
	occurrencesWhenOpen    = 30
	occurrencesInOneWindow = 1000

	// maxInterval bounds "every n days". A file can say anything, and with a
	// number that overflows the search for the next date would never end.
	maxInterval = 1000
)

var (
	// ErrInvalid marks an event that cannot be saved as it was given.
	ErrInvalid = errors.New("calendar: invalid event")
	// ErrNotFound marks an id no event has.
	ErrNotFound = errors.New("calendar: no such event")
)

// Repeat says when an event comes again. The day of the month and of the year
// are those of the first one; a month that is too short uses its last day.
type Repeat struct {
	Freq string `json:"freq"`
	// Interval 2 is every other day, week, month or year.
	Interval int `json:"interval,omitempty"`
	// Days are the weekdays of a weekly event, 0=Sunday .. 6=Saturday.
	Days []int `json:"days,omitempty"`
	// Until is the last possible day, "2006-01-02"; empty never ends.
	Until string `json:"until,omitempty"`
}

// civil is t's calendar day, as midnight UTC, so that days can be counted.
func civil(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func daysBetween(from, to time.Time) int { return int(to.Sub(from) / (24 * time.Hour)) }

func mondayOf(day time.Time) time.Time {
	return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
}

// check makes a rule for an event that first happens on day complete, or says
// what is wrong with it.
func (r *Repeat) check(first time.Time) error {
	r.Interval = max(r.Interval, 1)
	if r.Interval > maxInterval {
		return fmt.Errorf("%w: the interval is too long", ErrInvalid)
	}
	switch r.Freq {
	case RepeatWeekly:
		r.Days = slices.DeleteFunc(slices.Clone(r.Days), func(d int) bool { return d < 0 || d > 6 })
		slices.Sort(r.Days)
		r.Days = slices.Compact(r.Days)
		if len(r.Days) == 0 {
			r.Days = []int{int(first.Weekday())}
		}
	case RepeatDaily, RepeatMonthly, RepeatYearly:
		r.Days = nil
	default:
		return fmt.Errorf("%w: unknown repeat %q", ErrInvalid, r.Freq)
	}
	if r.Until != "" {
		if _, err := time.Parse(dayLayout, r.Until); err != nil {
			return fmt.Errorf("%w: the last day must look like 2006-01-02", ErrInvalid)
		}
	}
	return nil
}

// eachDay calls fn with the days of the series that begins on first, from the
// day from on, until fn returns false or the series ends.
func (r *Repeat) eachDay(first, from time.Time, fn func(day time.Time) bool) {
	step := max(r.Interval, 1)
	period := func(n int) []time.Time { return []time.Time{first.AddDate(0, 0, n*step)} }
	n := daysBetween(first, from) / step
	switch r.Freq {
	case RepeatWeekly:
		monday := mondayOf(first)
		n = daysBetween(monday, from) / (7 * step)
		period = func(n int) []time.Time {
			var days []time.Time
			for i := range 7 {
				day := monday.AddDate(0, 0, 7*step*n+i)
				if slices.Contains(r.Days, int(day.Weekday())) {
					days = append(days, day)
				}
			}
			return days
		}
	case RepeatMonthly, RepeatYearly:
		if r.Freq == RepeatYearly {
			step *= 12
		}
		n = ((from.Year()-first.Year())*12 + int(from.Month()) - int(first.Month())) / step
		period = func(n int) []time.Time {
			month := time.Date(first.Year(), first.Month()+time.Month(n*step), 1, 0, 0, 0, 0, time.UTC)
			last := month.AddDate(0, 1, -1).Day()
			return []time.Time{month.AddDate(0, 0, min(first.Day(), last)-1)}
		}
	}
	end, err := time.Parse(dayLayout, r.Until)
	ends := err == nil
	for n = max(n, 0); ; n++ {
		days := period(n)
		if len(days) == 0 {
			return
		}
		for _, day := range days {
			if ends && day.After(end) {
				return
			}
			if day.Before(first) || day.Before(from) {
				continue
			}
			if !fn(day) {
				return
			}
		}
	}
}

// zone returns the location of a stored zone name: "" is this computer's own,
// "+03:00" a fixed distance from UTC.
func zone(name string) *time.Location {
	if name == "" {
		return time.Local
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	if t, err := time.Parse("-07:00", name); err == nil {
		_, offset := t.Zone()
		return time.FixedZone(name, offset)
	}
	return time.Local
}

// ZoneFor returns the first of the named zones whose clock agrees with the way
// start is written, or its bare distance from UTC. A repeating event has to know
// the person's zone, or it moves by an hour when their clocks change. A start
// written in UTC ("...Z") says nothing about where the person is.
func ZoneFor(start time.Time, names ...string) string {
	_, want := start.Zone()
	for _, name := range names {
		if _, have := start.In(zone(name)).Zone(); have == want || start.Location() == time.UTC {
			return name
		}
	}
	return start.Format("-07:00")
}

// normalize brings e into the form that is stored.
func (e *Event) normalize() error {
	loc := zone(e.TimeZone)
	if e.EndTime != nil && e.EndTime.Before(e.StartTime) {
		e.EndTime = nil
	}
	if e.AllDay {
		first := civil(e.StartTime.In(loc))
		length := 1
		if e.EndTime != nil {
			// The hour more: loc can be a bare distance from UTC, and the
			// midnight after a clock change is then still the day before.
			length = max(daysBetween(first, civil(e.EndTime.In(loc).Add(time.Hour))), 1)
		}
		e.StartTime = midnight(first, loc)
		end := midnight(first.AddDate(0, 0, length), loc)
		e.EndTime = &end
	}
	if e.Repeat == nil {
		return nil
	}
	rule := *e.Repeat
	start := e.StartTime.In(loc)
	if err := rule.check(civil(start)); err != nil {
		return err
	}
	e.Repeat = &rule
	// "Every Wednesday", entered on a Monday, begins on Wednesday.
	shift := -1
	rule.eachDay(civil(start), civil(start), func(day time.Time) bool {
		shift = daysBetween(civil(start), day)
		return false
	})
	if shift < 0 {
		return fmt.Errorf("%w: it ends before it begins", ErrInvalid)
	}
	e.moveDays(shift, loc)
	return nil
}

func midnight(day time.Time, loc *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
}

// moveDays moves the event by whole days, keeping what the clock shows in loc.
func (e *Event) moveDays(days int, loc *time.Location) {
	if days == 0 {
		return
	}
	e.StartTime = e.StartTime.In(loc).AddDate(0, 0, days)
	if e.EndTime != nil {
		end := e.EndTime.In(loc).AddDate(0, 0, days)
		e.EndTime = &end
	}
}

// occurrences returns the events of a series that start within [from, to], at
// most limit of them.
func (e Event) occurrences(from, to time.Time, limit int) []Event {
	loc := zone(e.TimeZone)
	start := e.StartTime.In(loc)
	hour, minute, second := start.Clock()
	var out []Event
	e.Repeat.eachDay(civil(start), civil(from.In(loc)), func(day time.Time) bool {
		at := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, second, 0, loc)
		if at.Unix() > to.Unix() {
			return false
		}
		if at.Unix() >= from.Unix() && !slices.Contains(e.Skipped, day.Format(dayLayout)) {
			out = append(out, e.on(at))
		}
		return len(out) < limit
	})
	return out
}

// on is the event of the series that starts at at.
func (e Event) on(at time.Time) Event {
	one := e
	one.SeriesID = e.ID
	one.ID = e.ID + "@" + strconv.FormatInt(at.Unix(), 10)
	one.ReminderSent = at.Unix() <= e.remindedUntil
	if e.EndTime != nil {
		end := at.Add(e.EndTime.Sub(e.StartTime))
		if e.AllDay {
			loc := at.Location()
			end = at.AddDate(0, 0, daysBetween(civil(e.StartTime.In(loc)), civil(e.EndTime.In(loc))))
		} else {
			end = end.Local()
		}
		one.EndTime = &end
	}
	if e.AllDay {
		one.StartTime = at // its zone says which day it is
	} else {
		one.StartTime = at.Local()
	}
	return one
}

// splitID takes the id of one event of a series apart.
func splitID(id string) (series string, at time.Time, ok bool) {
	i := strings.LastIndexByte(id, '@')
	if i <= 0 {
		return "", time.Time{}, false
	}
	unix, err := strconv.ParseInt(id[i+1:], 10, 64)
	if err != nil {
		return "", time.Time{}, false
	}
	return id[:i], time.Unix(unix, 0), true
}

// expand puts the single events of every series in place of the series, keeps
// what starts within [from, to] and sorts by start.
func expand(stored []Event, from, to time.Time) []Event {
	limit := occurrencesInOneWindow
	if to.Sub(from) > openEnded {
		limit = occurrencesWhenOpen
	}
	var out []Event
	for _, e := range stored {
		if e.Repeat != nil {
			out = append(out, e.occurrences(from, to, limit)...)
		} else if e.StartTime.Unix() >= from.Unix() && e.StartTime.Unix() <= to.Unix() {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b Event) int { return a.StartTime.Compare(b.StartTime) })
	return out
}
