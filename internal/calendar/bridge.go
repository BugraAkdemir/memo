// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"fmt"
	"strings"
	"time"

	"memo/internal/intent"
)

// AddFromIntent creates a calendar Event from an IntentResult and persists it.
// Returns the new event so the caller can emit a "calendar:added" notification.
// Returns an error (without persisting) when the result has no usable event time.
func AddFromIntent(ctx context.Context, store *Store, r intent.IntentResult) (Event, error) {
	e, err := FromIntent(r)
	if err != nil {
		return Event{}, err
	}
	return store.Add(ctx, e)
}

// FromIntent describes the event an IntentResult is about, without storing it.
func FromIntent(r intent.IntentResult) (Event, error) {
	if r.EventTime == nil {
		return Event{}, fmt.Errorf("calendar: intent has no event time")
	}

	title := r.EventTitle
	if title == "" {
		title = r.Summary
	}
	if title == "" {
		title = "Etkinlik"
	}

	src := Source(r.Source)
	if src == "" {
		src = SourceManual
	}

	return Event{
		Title:       title,
		StartTime:   *r.EventTime,
		Description: r.Summary,
		Source:      src,
		ContactName: r.ContactName,
		CreatedAt:   time.Now(),
	}, nil
}

// DraftFromIntent turns what was understood of text into an event to confirm. A
// plan that comes again and again starts with its next time after now.
func DraftFromIntent(text string, r intent.IntentResult, now time.Time) Draft {
	d := Draft{Title: strings.TrimSpace(r.EventTitle)}
	if d.Title == "" {
		d.Title = text
	}
	if r.IsHabit && r.HabitTime != nil {
		rule := &Repeat{Freq: RepeatDaily}
		if n := len(r.HabitDays); n > 0 && n < 7 {
			rule.Freq = RepeatWeekly
			for _, day := range r.HabitDays {
				rule.Days = append(rule.Days, int(day))
			}
		}
		start := *r.HabitTime
		if !start.After(now) {
			start = start.AddDate(0, 0, 1)
		}
		e := Event{StartTime: start, Repeat: rule, TimeZone: ZoneFor(start, "")}
		if err := e.normalize(); err == nil {
			d.StartTime, d.Repeat = &e.StartTime, e.Repeat
			return d
		}
	}
	if r.EventTime != nil {
		d.StartTime, d.TimeGuessed = r.EventTime, !r.TimeExplicit
	}
	return d
}
