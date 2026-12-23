// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// What a Notice is about.
const (
	// NoticeAdded: Memo put Events[0] on the calendar because the person said so
	// in a message. Undo takes it off again.
	NoticeAdded = "added"
	// NoticeRemoved: the person said that Events[0] is cancelled and Memo took it
	// off the calendar. Undo brings it back.
	NoticeRemoved = "removed"
	// NoticeSuggestAdd: a message somebody else wrote mentions Events[0]. It is
	// NOT on the calendar.
	NoticeSuggestAdd = "suggest_add"
	// NoticeSuggestRemove: one of Events may be cancelled, because somebody else
	// wrote it or because it is not clear which one the person meant. All of them
	// are still on the calendar.
	NoticeSuggestRemove = "suggest_remove"
)

// ErrNoticeNotFound: the notice was answered already, or never existed.
var ErrNoticeNotFound = errors.New("calendar: notice not found")

// maxNotices bounds what is shown at a time; the rest follows when these are answered.
const maxNotices = 20

// Notice tells the person what a message did to their calendar, or asks before
// anything is done. It stays until it is answered or no longer matters.
type Notice struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Source Source `json:"source"`
	// Who wrote the message; empty when it was the person themselves.
	Who string `json:"who,omitempty"`
	// Conflict: a suggested event overlaps something already on the calendar.
	Conflict  bool      `json:"conflict,omitempty"`
	Events    []Event   `json:"events"`
	CreatedAt time.Time `json:"created_at"`
}

// outdated reports whether nobody needs to see n any more.
func (n Notice) outdated(now time.Time) bool {
	switch n.Kind {
	case NoticeAdded:
		return now.Sub(n.CreatedAt) > 12*time.Hour
	case NoticeRemoved:
		return now.Sub(n.CreatedAt) > 7*24*time.Hour
	}
	for _, e := range n.Events {
		if now.Before(e.StartTime.Add(24 * time.Hour)) {
			return false
		}
	}
	return true
}

// AddNotice stores n and reports whether it is new: the same suggestion made
// twice (a forwarded invitation, a repeated message) is shown once.
func (s *Store) AddNotice(ctx context.Context, n Notice) (bool, error) {
	if len(n.Events) == 0 {
		return false, errors.New("calendar: notice without an event")
	}
	n.ID = uuid.NewString()
	if n.Kind == NoticeSuggestAdd || n.Kind == NoticeSuggestRemove {
		h := sha256.New()
		fmt.Fprintf(h, "%s", n.Kind)
		for _, e := range n.Events {
			fmt.Fprintf(h, "\x00%s\x00%d", e.Title, e.StartTime.Unix())
		}
		n.ID = hex.EncodeToString(h.Sum(nil)[:16])
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	payload, err := json.Marshal(n)
	if err != nil {
		return false, fmt.Errorf("calendar: notice: %w", err)
	}
	added := false
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO notices (id, payload, created_at) VALUES (?, ?, ?)`, n.ID, string(payload), n.CreatedAt.UnixNano())
		if err != nil {
			return err
		}
		rows, err := r.RowsAffected()
		added = rows == 1
		return err
	})
	if err != nil {
		return false, fmt.Errorf("calendar: add notice: %w", err)
	}
	return added, nil
}

// Notices returns what the person should see now, oldest first, and forgets what
// has become pointless: an event that is over, or gone from the calendar.
func (s *Store) Notices(ctx context.Context, now time.Time) ([]Notice, error) {
	all, err := s.readNotices(ctx, `SELECT payload FROM notices ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	out := []Notice{}
	for _, n := range all {
		if n.outdated(now) {
			if err := s.DropNotice(ctx, n.ID); err != nil {
				return nil, err
			}
			continue
		}
		if n.Kind == NoticeAdded || n.Kind == NoticeSuggestRemove {
			present := n.Events[:0]
			for _, e := range n.Events {
				ok, err := s.has(ctx, e.ID)
				if err != nil {
					return nil, err
				}
				if ok {
					present = append(present, e)
				}
			}
			if n.Events = present; len(present) == 0 {
				if err := s.DropNotice(ctx, n.ID); err != nil {
					return nil, err
				}
				continue
			}
		}
		if len(out) < maxNotices {
			out = append(out, n)
		}
	}
	return out, nil
}

// Notice returns one notice, or ErrNoticeNotFound.
func (s *Store) Notice(ctx context.Context, id string) (Notice, error) {
	found, err := s.readNotices(ctx, `SELECT payload FROM notices WHERE id = ?`, id)
	if err != nil {
		return Notice{}, err
	}
	if len(found) == 0 {
		return Notice{}, ErrNoticeNotFound
	}
	return found[0], nil
}

// DropNotice forgets a notice. No error if it is already gone.
func (s *Store) DropNotice(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM notices WHERE id = ?`, id); err != nil {
		return fmt.Errorf("calendar: drop notice: %w", err)
	}
	return nil
}

func (s *Store) readNotices(ctx context.Context, query string, args ...any) ([]Notice, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("calendar: notices: %w", err)
	}
	defer rows.Close()
	var out []Notice
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("calendar: notices: %w", err)
		}
		var n Notice
		if err := json.Unmarshal([]byte(payload), &n); err != nil || len(n.Events) == 0 {
			continue
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// has reports whether the event, which may be one date of a series, is on the
// calendar.
func (s *Store) has(ctx context.Context, id string) (bool, error) {
	_, _, err := find(ctx, s.db, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}
