// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"memo/internal/database"
	"memo/internal/logx"
)

const schema = `
CREATE TABLE IF NOT EXISTS events (
    id           TEXT    PRIMARY KEY,
    title        TEXT    NOT NULL,
    start_time   INTEGER NOT NULL,
    end_time     INTEGER,
    description  TEXT    NOT NULL DEFAULT '',
    source       TEXT    NOT NULL DEFAULT 'manual',
    contact_name TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    reminder_sent INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_events_start ON events(start_time);
CREATE TABLE IF NOT EXISTS notices (
    id         TEXT    PRIMARY KEY,
    payload    TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);
`

// deletedKept is how long a deleted event can be brought back.
const deletedKept = 30 * 24 * time.Hour

// Store persists calendar events in a dedicated SQLite database.
type Store struct {
	db        *database.DB
	changesMu sync.Mutex
	changes   map[chan struct{}]struct{}
	closed    bool
}

// NewStore opens (or creates) the calendar database at dir/events.db.
func NewStore(dir string) (*Store, error) {
	path := filepath.Join(dir, "events.db")
	db, err := database.Open(database.Config{Path: path, MaxPool: 1})
	if err != nil {
		return nil, fmt.Errorf("calendar: open db: %w", err)
	}
	if _, err := db.ExecContext(context.Background(), schema+reminderAnswersSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("calendar: schema: %w", err)
	}
	if err := addColumns(context.Background(), db); err != nil {
		db.Close()
		return nil, fmt.Errorf("calendar: schema: %w", err)
	}
	if err := addDeletedAt(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("calendar: schema: %w", err)
	}
	return &Store{db: db}, nil
}

// addColumns brings the events table of an older version up to date. An older
// version opening the file again still finds everything it knows.
func addColumns(ctx context.Context, db *database.DB) error {
	for _, c := range []struct{ name, def string }{
		{"all_day", "INTEGER NOT NULL DEFAULT 0"},
		{"repeat_rule", "TEXT NOT NULL DEFAULT ''"},  // Repeat as JSON; '' happens once
		{"skipped_days", "TEXT NOT NULL DEFAULT ''"}, // comma separated
		{"time_zone", "TEXT NOT NULL DEFAULT ''"},
		{"uid", "TEXT NOT NULL DEFAULT ''"},
		{"reminded_until", "INTEGER NOT NULL DEFAULT 0"},
		{"deleted_at", "INTEGER"}, // every query that reads events leaves these out
	} {
		var n int
		if err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM pragma_table_info('events') WHERE name = ?", c.name).Scan(&n); err != nil {
			return fmt.Errorf("probe column %s: %w", c.name, err)
		}
		if n > 0 {
			continue
		}
		if _, err := db.ExecContext(ctx, "ALTER TABLE events ADD COLUMN "+c.name+" "+c.def); err != nil {
			return fmt.Errorf("add column %s: %w", c.name, err)
		}
	}
	return nil
}

// Close releases the database connection.
func (s *Store) Close() error {
	s.changesMu.Lock()
	s.closed = true
	for ch := range s.changes {
		close(ch)
		delete(s.changes, ch)
	}
	s.changesMu.Unlock()
	return s.db.Close()
}

// SubscribeChanges coalesces committed changes into snapshot-reload signals.
func (s *Store) SubscribeChanges() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.changesMu.Lock()
	if s.closed {
		close(ch)
	} else {
		if s.changes == nil {
			s.changes = make(map[chan struct{}]struct{})
		}
		s.changes[ch] = struct{}{}
		ch <- struct{}{}
	}
	s.changesMu.Unlock()
	return ch, func() { s.changesMu.Lock(); delete(s.changes, ch); s.changesMu.Unlock() }
}
func (s *Store) NotifyChanges() {
	s.changesMu.Lock()
	defer s.changesMu.Unlock()
	for ch := range s.changes {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// eventColumns are the columns scanEvents reads.
const eventColumns = "id, title, start_time, end_time, description, source, contact_name, created_at, reminder_sent, " +
	"all_day, repeat_rule, skipped_days, time_zone, uid, reminded_until"

// querier is the database or a transaction on it.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func queryEvents(ctx context.Context, q querier, query string, args ...any) ([]Event, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

// eventValues are the values of eventColumns for e.
func eventValues(e Event) ([]any, error) {
	var end any
	if e.EndTime != nil {
		end = e.EndTime.Unix()
	}
	rule := ""
	if e.Repeat != nil {
		data, err := json.Marshal(e.Repeat)
		if err != nil {
			return nil, err
		}
		rule = string(data)
	}
	return []any{
		e.ID, e.Title, e.StartTime.Unix(), end, e.Description, string(e.Source), e.ContactName, e.CreatedAt.Unix(), e.ReminderSent,
		e.AllDay, rule, strings.Join(e.Skipped, ","), e.TimeZone, e.UID, e.remindedUntil,
	}, nil
}

func insertEvent(ctx context.Context, x execer, e Event) error {
	values, err := eventValues(e)
	if err != nil {
		return err
	}
	_, err = x.ExecContext(ctx, "INSERT INTO events ("+eventColumns+") VALUES (?"+strings.Repeat(", ?", len(values)-1)+")", values...)
	return err
}

// updateEvent writes every column of the event with e.ID.
func updateEvent(ctx context.Context, x execer, e Event) error {
	values, err := eventValues(e)
	if err != nil {
		return err
	}
	set := strings.ReplaceAll(eventColumns, ", ", " = ?, ") + " = ?"
	_, err = x.ExecContext(ctx, "UPDATE events SET "+set+" WHERE id = ?", append(values, e.ID)...)
	return err
}

// Add inserts a new event. If e.ID is empty a UUID is generated.
func (s *Store) Add(ctx context.Context, e Event) (Event, error) {
	// Only a deleted event gives its id away.
	return s.insert(ctx, e, `DELETE FROM events WHERE id = ? AND deleted_at IS NOT NULL`)
}

// Put inserts e or replaces the event with the same id.
func (s *Store) Put(ctx context.Context, e Event) (Event, error) {
	return s.insert(ctx, e, `DELETE FROM events WHERE id = ?`)
}

func (s *Store) insert(ctx context.Context, e Event, makeRoom string) (Event, error) {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	if e.Source == "" {
		e.Source = SourceManual
	}
	e.SeriesID, e.ReminderSent = "", false
	if err := e.normalize(); err != nil {
		return Event{}, err
	}
	if err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, makeRoom, e.ID); err != nil {
			return err
		}
		return insertEvent(ctx, tx, e)
	}); err != nil {
		return Event{}, fmt.Errorf("calendar: add: %w", err)
	}
	s.NotifyChanges()
	return e, nil
}

// Import adds events read from another calendar in one step and returns how
// many were new. One that is here already (the same id over there, or the same
// title at the same time) is left as it is.
func (s *Store) Import(ctx context.Context, events []Event) (added int, err error) {
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		added = 0
		for _, e := range events {
			e.ID, e.CreatedAt = uuid.NewString(), time.Now()
			if err := e.normalize(); err != nil {
				continue // ends before it begins: it never happens
			}
			var n int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM events
				WHERE deleted_at IS NULL AND ((? <> '' AND uid = ?) OR id = ? OR (title = ? AND start_time = ?))`,
				e.UID, e.UID, strings.TrimSuffix(e.UID, uidSuffix), e.Title, e.StartTime.Unix()).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				continue
			}
			if err := insertEvent(ctx, tx, e); err != nil {
				return err
			}
			added++
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("calendar: import: %w", err)
	}
	s.NotifyChanges()
	return added, nil
}

// All returns what is stored: a series is one event here.
func (s *Store) All(ctx context.Context) ([]Event, error) {
	events, err := queryEvents(ctx, s.db, "SELECT "+eventColumns+" FROM events WHERE deleted_at IS NULL ORDER BY start_time")
	if err != nil {
		return nil, fmt.Errorf("calendar: all: %w", err)
	}
	return events, nil
}

// List returns events whose StartTime falls within [from, to]. A series is
// there once for every time it happens, see Event.SeriesID.
func (s *Store) List(ctx context.Context, from, to time.Time) ([]Event, error) {
	stored, err := queryEvents(ctx, s.db, "SELECT "+eventColumns+` FROM events
		WHERE deleted_at IS NULL AND start_time <= ? AND (start_time >= ? OR repeat_rule <> '')
		ORDER BY start_time ASC`,
		to.Unix(), from.Unix(),
	)
	if err != nil {
		return nil, fmt.Errorf("calendar: list: %w", err)
	}
	return expand(stored, from, to), nil
}

// find returns the stored event id belongs to; at is when, if id means one
// event of a series.
func find(ctx context.Context, q querier, id string) (stored Event, at time.Time, err error) {
	const query = "SELECT " + eventColumns + " FROM events WHERE deleted_at IS NULL AND id = ?"
	found, err := queryEvents(ctx, q, query, id)
	if err != nil {
		return Event{}, time.Time{}, err
	}
	if len(found) == 1 {
		return found[0], time.Time{}, nil
	}
	series, at, ok := splitID(id)
	if !ok {
		return Event{}, time.Time{}, ErrNotFound
	}
	if found, err = queryEvents(ctx, q, query, series); err != nil {
		return Event{}, time.Time{}, err
	}
	if len(found) != 1 || found[0].Repeat == nil || len(found[0].occurrences(at, at, 1)) == 0 {
		return Event{}, time.Time{}, ErrNotFound
	}
	return found[0], at, nil
}

// skip takes the event at at out of a series.
func (e *Event) skip(at time.Time) {
	e.Skipped = append(slices.Clone(e.Skipped), at.In(zone(e.TimeZone)).Format(dayLayout))
}

// Update gives the event with this id the title, times, description and repeat
// of e. When id means one event of a series, all decides whether the rest of the
// series changes with it; if not, that one becomes an event of its own.
func (s *Store) Update(ctx context.Context, id string, e Event, all bool) (Event, error) {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		old, at, err := find(ctx, tx, id)
		if err != nil {
			return err
		}
		e.Source, e.ContactName, e.SeriesID = old.Source, old.ContactName, ""
		e.TimeZone = ZoneFor(e.StartTime, old.TimeZone, e.TimeZone)

		if !at.IsZero() && !all {
			e.ID, e.UID, e.Repeat, e.Skipped = uuid.NewString(), "", nil, nil
			e.CreatedAt, e.ReminderSent = old.CreatedAt, false
			if !e.StartTime.Equal(at) {
				e.CreatedAt = time.Now()
			}
			if err := e.normalize(); err != nil {
				return err
			}
			old.skip(at)
			if err := updateEvent(ctx, tx, old); err != nil {
				return err
			}
			return insertEvent(ctx, tx, e)
		}

		if !at.IsZero() {
			loc := zone(old.TimeZone)
			begun := daysBetween(civil(old.StartTime.In(loc)), civil(at.In(loc)))
			if begun > 0 && (e.Repeat == nil || e.Repeat.Freq != old.Repeat.Freq) {
				// A weekly lesson that becomes a monthly one was still weekly
				// until now: the old series ends, a new one begins here.
				e.ID, e.UID, e.Skipped, e.CreatedAt = uuid.NewString(), "", nil, time.Now()
				if err := e.normalize(); err != nil {
					return err
				}
				rule := *old.Repeat
				rule.Until = at.In(loc).AddDate(0, 0, -1).Format(dayLayout)
				old.Repeat = &rule
				if err := updateEvent(ctx, tx, old); err != nil {
					return err
				}
				return insertEvent(ctx, tx, e)
			}
			e.moveDays(-begun, zone(e.TimeZone))
		}
		e.ID, e.UID, e.CreatedAt = old.ID, old.UID, old.CreatedAt
		e.ReminderSent, e.remindedUntil = old.ReminderSent, old.remindedUntil
		if err := e.normalize(); err != nil {
			return err
		}
		if e.Repeat != nil {
			moved := daysBetween(civil(old.StartTime.In(zone(old.TimeZone))), civil(e.StartTime.In(zone(e.TimeZone))))
			e.Skipped = moveSkipped(old.Skipped, moved)
		}
		if !e.StartTime.Equal(old.StartTime) {
			e.CreatedAt, e.ReminderSent, e.remindedUntil = time.Now(), false, 0
		}
		return updateEvent(ctx, tx, e)
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
		return Event{}, err
	}
	if err != nil {
		return Event{}, fmt.Errorf("calendar: update: %w", err)
	}
	s.NotifyChanges()
	return e, nil
}

func moveSkipped(days []string, by int) []string {
	out := make([]string, 0, len(days))
	for _, d := range days {
		if day, err := time.Parse(dayLayout, d); err == nil {
			out = append(out, day.AddDate(0, 0, by).Format(dayLayout))
		}
	}
	return out
}

// Delete takes the event with the given ID off the calendar: one event of a
// series, or the whole series with the id of the series. It can be brought back
// with Restore for 30 days. No error if not found.
func (s *Store) Delete(ctx context.Context, id string) error {
	now := time.Now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		stored, at, err := find(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !at.IsZero() {
			stored.skip(at)
			return updateEvent(ctx, tx, stored)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE events SET deleted_at = ? WHERE id = ?`, now.Unix(), stored.ID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM events WHERE deleted_at < ?`, now.Add(-deletedKept).Unix())
		return err
	})
	if err != nil {
		return fmt.Errorf("calendar: delete: %w", err)
	}
	s.NotifyChanges()
	return nil
}

// Restore brings a deleted event back, or one event of a series that was taken
// out of it. No error if there is nothing to restore.
func (s *Store) Restore(ctx context.Context, id string) error {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE events SET deleted_at = NULL WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n > 0 {
			return err
		}
		series, at, ok := splitID(id)
		if !ok {
			return nil
		}
		stored, _, err := find(ctx, tx, series)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		day := at.In(zone(stored.TimeZone)).Format(dayLayout)
		stored.Skipped = slices.DeleteFunc(stored.Skipped, func(d string) bool { return d == day })
		return updateEvent(ctx, tx, stored)
	})
	if err != nil {
		return fmt.Errorf("calendar: restore: %w", err)
	}
	s.NotifyChanges()
	return nil
}

// ListUpcoming returns all events whose StartTime is after `from`, ordered by
// start time ascending, a series only with the next one. Used for title-based
// cancellation lookup when the intent did not include a time reference.
func (s *Store) ListUpcoming(ctx context.Context, from time.Time, limit int) ([]Event, error) {
	stored, err := queryEvents(ctx, s.db, "SELECT "+eventColumns+` FROM events
		WHERE deleted_at IS NULL AND (start_time > ? OR repeat_rule <> '')
		ORDER BY start_time ASC`,
		from.Unix(),
	)
	if err != nil {
		return nil, fmt.Errorf("calendar: list upcoming: %w", err)
	}
	var out []Event
	for _, e := range stored {
		if e.Repeat != nil {
			out = append(out, e.occurrences(from.Add(time.Second), from.AddDate(5, 0, 0), 1)...)
		} else if e.StartTime.After(from) {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b Event) int { return a.StartTime.Compare(b.StartTime) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MarkReminderSent sets reminder_sent=1 for the given event ID.
func (s *Store) MarkReminderSent(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE events SET reminder_sent=1 WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("calendar: mark reminder: %w", err)
	}
	return nil
}

// ClaimPendingReminders atomically claims unsent reminders within the lead
// window. A single UPDATE ... RETURNING statement marks reminder_sent=1 and
// returns the rows in one operation, eliminating the SELECT+UPDATE race where
// two concurrent callers could both read reminder_sent=0 before either commits.
// A series remembers how far it was claimed instead (reminded_until). An all-day
// event has no moment to count down to and is left out.
//
// Lower bound (start_time > now) prevents past events from firing on restart.
func (s *Store) ClaimPendingReminders(ctx context.Context, now time.Time, leadMinutes int) ([]Event, error) {
	windowEnd := now.Add(time.Duration(leadMinutes) * time.Minute)
	var events []Event
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		claimed, err := queryEvents(ctx, tx,
			`UPDATE events
			 SET reminder_sent = 1
			 WHERE reminder_sent = 0 AND deleted_at IS NULL AND repeat_rule = '' AND all_day = 0
			   AND start_time > ? AND start_time <= ?
			 RETURNING `+eventColumns,
			now.Unix(), windowEnd.Unix())
		if err != nil {
			return err
		}
		series, err := queryEvents(ctx, tx,
			"SELECT "+eventColumns+" FROM events WHERE deleted_at IS NULL AND repeat_rule <> '' AND all_day = 0 AND start_time <= ?",
			windowEnd.Unix())
		if err != nil {
			return err
		}
		for _, e := range series {
			if e.Repeat == nil {
				continue
			}
			last := e.remindedUntil
			for _, one := range e.occurrences(now.Add(time.Second), windowEnd, occurrencesWhenOpen) {
				if one.StartTime.Unix() <= last {
					continue
				}
				last = one.StartTime.Unix()
				one.ReminderSent = true
				claimed = append(claimed, one)
			}
			if last == e.remindedUntil {
				continue
			}
			if _, err := tx.ExecContext(ctx, "UPDATE events SET reminded_until = ? WHERE id = ?", last, e.ID); err != nil {
				return err
			}
		}
		events = claimed
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("calendar: claim reminders: %w", err)
	}
	return events, nil
}

// PendingReminders returns unsent events whose StartTime is within the next
// leadMinutes minutes (i.e. reminder should fire now).
func (s *Store) PendingReminders(ctx context.Context, now time.Time, leadMinutes int) ([]Event, error) {
	events, err := s.List(ctx, now.Add(time.Second), now.Add(time.Duration(leadMinutes)*time.Minute))
	if err != nil {
		return nil, fmt.Errorf("calendar: pending reminders: %w", err)
	}
	return slices.DeleteFunc(events, func(e Event) bool { return e.ReminderSent || e.AllDay }), nil
}

func scanEvents(rows *sql.Rows) ([]Event, error) {
	var events []Event
	for rows.Next() {
		var e Event
		var startUnix, createdUnix int64
		var endUnix sql.NullInt64
		var src, rule, skipped string
		if err := rows.Scan(
			&e.ID, &e.Title, &startUnix, &endUnix,
			&e.Description, &src, &e.ContactName, &createdUnix, &e.ReminderSent,
			&e.AllDay, &rule, &skipped, &e.TimeZone, &e.UID, &e.remindedUntil,
		); err != nil {
			return nil, fmt.Errorf("calendar: scan: %w", err)
		}
		loc := time.Local
		if e.AllDay {
			loc = zone(e.TimeZone) // its midnight is where the person is
		}
		e.StartTime = time.Unix(startUnix, 0).In(loc)
		e.CreatedAt = time.Unix(createdUnix, 0)
		e.Source = Source(src)
		if endUnix.Valid {
			t := time.Unix(endUnix.Int64, 0).In(loc)
			e.EndTime = &t
		}
		if skipped != "" {
			e.Skipped = strings.Split(skipped, ",")
		}
		if rule != "" {
			var r Repeat
			if err := json.Unmarshal([]byte(rule), &r); err != nil {
				logx.Printf("calendar: event %s: repeat rule: %v", e.ID, err)
			} else if err := r.check(civil(e.StartTime.In(zone(e.TimeZone)))); err != nil {
				logx.Printf("calendar: event %s: %v", e.ID, err)
			} else {
				e.Repeat = &r
			}
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// HasEvents reports whether the calendar store contains at least one event.
func (s *Store) HasEvents(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM events WHERE deleted_at IS NULL LIMIT 1`).Scan(&exists)
	return err == nil && exists == 1
}

// ListOverlapping returns what takes the person's time between from and to, also
// what began before. An event without an end conservatively occupies one hour; a
// birthday or a holiday (all day, every year) takes none.
func (s *Store) ListOverlapping(ctx context.Context, from, to time.Time) ([]Event, error) {
	stored, err := queryEvents(ctx, s.db, "SELECT "+eventColumns+` FROM events
		WHERE deleted_at IS NULL AND start_time < ? AND (COALESCE(end_time, start_time+3600) > ? OR repeat_rule <> '')
		ORDER BY start_time`, to.Unix(), from.Unix())
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, e := range stored {
		if e.AllDay && e.Repeat != nil && e.Repeat.Freq == RepeatYearly {
			continue
		}
		length := time.Hour
		if e.EndTime != nil {
			length = e.EndTime.Sub(e.StartTime)
		}
		if e.Repeat == nil {
			if e.StartTime.Add(length).After(from) {
				out = append(out, e)
			}
			continue
		}
		for _, one := range e.occurrences(from.Add(-length), to, occurrencesInOneWindow) {
			if one.StartTime.Before(to) && one.StartTime.Add(length).After(from) {
				out = append(out, one)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Event) int { return a.StartTime.Compare(b.StartTime) })
	return out, nil
}
