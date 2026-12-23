// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"memo/internal/database"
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
	if _, err := db.ExecContext(context.Background(), schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("calendar: schema: %w", err)
	}
	if err := addDeletedAt(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("calendar: schema: %w", err)
	}
	return &Store{db: db}, nil
}

// addDeletedAt adds the column to a database from before events could be
// brought back. Every query that reads events has to leave deleted ones out.
func addDeletedAt(db *database.DB) error {
	ctx := context.Background()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('events') WHERE name = 'deleted_at'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	_, err := db.ExecContext(ctx, `ALTER TABLE events ADD COLUMN deleted_at INTEGER`)
	return err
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

	var endUnix *int64
	if e.EndTime != nil {
		v := e.EndTime.Unix()
		endUnix = &v
	}

	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, makeRoom, e.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
		INSERT INTO events (id, title, start_time, end_time, description, source, contact_name, created_at, reminder_sent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			e.ID, e.Title, e.StartTime.Unix(), endUnix,
			e.Description, string(e.Source), e.ContactName, e.CreatedAt.Unix(),
		)
		return err
	})
	if err != nil {
		return Event{}, fmt.Errorf("calendar: add: %w", err)
	}
	s.NotifyChanges()
	return e, nil
}

// List returns events whose StartTime falls within [from, to].
func (s *Store) List(ctx context.Context, from, to time.Time) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, start_time, end_time, description, source, contact_name, created_at, reminder_sent
		FROM events
		WHERE start_time BETWEEN ? AND ? AND deleted_at IS NULL
		ORDER BY start_time ASC`,
		from.Unix(), to.Unix(),
	)
	if err != nil {
		return nil, fmt.Errorf("calendar: list: %w", err)
	}
	defer rows.Close()
	return scanEvents(rows)
}

// Delete takes the event with the given ID off the calendar. It can be brought
// back with Restore for 30 days. No error if not found.
func (s *Store) Delete(ctx context.Context, id string) error {
	now := time.Now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE events SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, now.Unix(), id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM events WHERE deleted_at < ?`, now.Add(-deletedKept).Unix())
		return err
	})
	if err != nil {
		return fmt.Errorf("calendar: delete: %w", err)
	}
	s.NotifyChanges()
	return nil
}

// Restore brings a deleted event back. No error if there is nothing to restore.
func (s *Store) Restore(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE events SET deleted_at = NULL WHERE id = ?`, id); err != nil {
		return fmt.Errorf("calendar: restore: %w", err)
	}
	s.NotifyChanges()
	return nil
}

// ListUpcoming returns all events whose StartTime is after `from`, ordered by
// start time ascending. Used for title-based cancellation lookup when the
// intent did not include a time reference.
func (s *Store) ListUpcoming(ctx context.Context, from time.Time, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, start_time, end_time, description, source, contact_name, created_at, reminder_sent
		FROM events
		WHERE start_time > ? AND deleted_at IS NULL
		ORDER BY start_time ASC
		LIMIT ?`,
		from.Unix(), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("calendar: list upcoming: %w", err)
	}
	defer rows.Close()
	return scanEvents(rows)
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
//
// Lower bound (start_time > now) prevents past events from firing on restart.
func (s *Store) ClaimPendingReminders(ctx context.Context, now time.Time, leadMinutes int) ([]Event, error) {
	windowEnd := now.Add(time.Duration(leadMinutes) * time.Minute).Unix()
	var events []Event
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`UPDATE events
			 SET reminder_sent = 1
			 WHERE reminder_sent = 0 AND deleted_at IS NULL AND start_time > ? AND start_time <= ?
			 RETURNING id, title, start_time, end_time, description, source, contact_name, created_at`,
			now.Unix(), windowEnd)
		if err != nil {
			return fmt.Errorf("calendar: claim reminders: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var e Event
			var startUnix, endUnix sql.NullInt64
			var createdUnix int64
			var src string
			if err := rows.Scan(&e.ID, &e.Title, &startUnix, &endUnix,
				&e.Description, &src, &e.ContactName, &createdUnix,
			); err != nil {
				return fmt.Errorf("calendar: scan: %w", err)
			}
			if startUnix.Valid {
				e.StartTime = time.Unix(startUnix.Int64, 0)
			}
			if endUnix.Valid {
				t := time.Unix(endUnix.Int64, 0)
				e.EndTime = &t
			}
			e.Source = Source(src)
			e.ReminderSent = true
			events = append(events, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("calendar: claim reminders: %w", err)
	}
	return events, nil
}

// PendingReminders returns unsent events whose StartTime is within the next
// leadMinutes minutes (i.e. reminder should fire now).
func (s *Store) PendingReminders(ctx context.Context, now time.Time, leadMinutes int) ([]Event, error) {
	deadline := now.Add(time.Duration(leadMinutes) * time.Minute).Unix()
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, start_time, end_time, description, source, contact_name, created_at, reminder_sent
		FROM events
		WHERE reminder_sent = 0
		  AND deleted_at IS NULL
		  AND start_time > ?
		  AND start_time <= ?
		ORDER BY start_time ASC`,
		now.Unix(), deadline,
	)
	if err != nil {
		return nil, fmt.Errorf("calendar: pending reminders: %w", err)
	}
	defer rows.Close()
	return scanEvents(rows)
}

func scanEvents(rows *sql.Rows) ([]Event, error) {
	var events []Event
	for rows.Next() {
		var e Event
		var startUnix, createdUnix int64
		var endUnix sql.NullInt64
		var src string
		var reminderSent int
		if err := rows.Scan(
			&e.ID, &e.Title, &startUnix, &endUnix,
			&e.Description, &src, &e.ContactName, &createdUnix, &reminderSent,
		); err != nil {
			return nil, fmt.Errorf("calendar: scan: %w", err)
		}
		e.StartTime = time.Unix(startUnix, 0)
		e.CreatedAt = time.Unix(createdUnix, 0)
		e.Source = Source(src)
		e.ReminderSent = reminderSent != 0
		if endUnix.Valid {
			t := time.Unix(endUnix.Int64, 0)
			e.EndTime = &t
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

// ListOverlapping includes events beginning before the requested window.
// An event without an end conservatively occupies one hour.
func (s *Store) ListOverlapping(ctx context.Context, from, to time.Time) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,title,start_time,end_time,description,source,contact_name,created_at,reminder_sent FROM events WHERE start_time < ? AND COALESCE(end_time,start_time+3600) > ? AND deleted_at IS NULL ORDER BY start_time`, to.Unix(), from.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}
