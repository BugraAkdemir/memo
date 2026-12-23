// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"
)

// reminderAnswersSchema holds what the person answered to a reminder. The start
// time is part of the key: an event moved to another time reminds again.
const reminderAnswersSchema = `
CREATE TABLE IF NOT EXISTS reminder_answers (
    event_id      TEXT    NOT NULL,
    start_time    INTEGER NOT NULL,
    snoozed_until INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (event_id, start_time)
);
`

// reminderKept is how long a reminder nobody dismissed stays up after its event
// began: long enough for a computer that slept through it.
const reminderKept = 12 * time.Hour

// allDayReminder is when an all-day event reminds: in the morning of its day,
// not at midnight. It stays up until the day is over.
const allDayReminder = 9 * time.Hour

// DueReminder is a reminder the person should see now.
type DueReminder struct {
	Event
	// MinutesLeft until the event starts; negative once it has begun. It says
	// nothing about an all-day event.
	MinutesLeft int `json:"minutes_left"`
}

type reminderKey struct {
	eventID string
	start   int64
}

// DueReminders returns the reminders that are due at now and not dismissed: what
// is about to start first, then what has already begun, latest first.
//
// It is worked out from the events every time instead of being claimed once by a
// background tick, so a reminder that came due while nobody was looking (the
// computer slept, the window was closed) is still there afterwards.
func (s *Store) DueReminders(ctx context.Context, now time.Time, leadMinutes int) ([]DueReminder, error) {
	lead := time.Duration(max(leadMinutes, 0)) * time.Minute
	since := now.Add(-24 * time.Hour) // an all-day event began at midnight
	events, err := s.List(ctx, since, now.Add(lead))
	if err != nil {
		return nil, err
	}
	answers, err := s.reminderAnswers(ctx, since)
	if err != nil {
		return nil, err
	}

	out := []DueReminder{}
	for _, e := range events {
		starts, kept, lead := e.StartTime, reminderKept, lead
		if e.AllDay {
			starts, kept, lead = starts.Add(allDayReminder), 24*time.Hour-allDayReminder, 0
		}
		if starts.Add(kept).Before(now) {
			continue
		}
		if e.CreatedAt.After(starts) {
			continue // written down afterwards: nothing to remind of
		}
		at := starts.Add(-lead)
		if e.CreatedAt.After(at) {
			// "Call mum in 20 minutes" with a lead of 30: the person has just
			// said so, what they need is the reminder at the time itself.
			at = starts
		}
		if until, answered := answers[reminderKey{e.ID, e.StartTime.Unix()}]; answered {
			if until == 0 {
				continue
			}
			at = time.Unix(until, 0)
		}
		if now.Before(at) {
			continue
		}
		out = append(out, DueReminder{Event: e, MinutesLeft: int(math.Round(e.StartTime.Sub(now).Minutes()))})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].StartTime, out[j].StartTime
		if a.Before(now) != b.Before(now) {
			return b.Before(now)
		}
		if a.Before(now) {
			return b.Before(a)
		}
		return a.Before(b)
	})
	return out, nil
}

// DismissReminder takes the reminder of the event starting at start away for good.
func (s *Store) DismissReminder(ctx context.Context, eventID string, start time.Time) error {
	return s.answerReminder(ctx, eventID, start, 0)
}

// SnoozeReminder hides the reminder of the event starting at start until then.
func (s *Store) SnoozeReminder(ctx context.Context, eventID string, start, until time.Time) error {
	return s.answerReminder(ctx, eventID, start, until.Unix())
}

func (s *Store) answerReminder(ctx context.Context, eventID string, start time.Time, until int64) error {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO reminder_answers (event_id, start_time, snoozed_until) VALUES (?, ?, ?)`,
			eventID, start.Unix(), until); err != nil {
			return err
		}
		// Older ones are past what DueReminders looks at.
		_, err := tx.ExecContext(ctx, `DELETE FROM reminder_answers WHERE start_time < ?`,
			time.Now().Add(-30*24*time.Hour).Unix())
		return err
	})
	if err != nil {
		return fmt.Errorf("calendar: answer reminder: %w", err)
	}
	return nil
}

func (s *Store) reminderAnswers(ctx context.Context, since time.Time) (map[reminderKey]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT event_id, start_time, snoozed_until FROM reminder_answers WHERE start_time >= ?`, since.Unix())
	if err != nil {
		return nil, fmt.Errorf("calendar: reminder answers: %w", err)
	}
	defer rows.Close()
	out := map[reminderKey]int64{}
	for rows.Next() {
		var k reminderKey
		var until int64
		if err := rows.Scan(&k.eventID, &k.start, &until); err != nil {
			return nil, fmt.Errorf("calendar: reminder answers: %w", err)
		}
		out[k] = until
	}
	return out, rows.Err()
}
