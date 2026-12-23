// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Which chat a memory came from (memories.session_id, written through
// Scope.InChat), and taking back what Memo learned by itself.

// TagLearned marks a fact Memo picked up from a conversation by itself.
const TagLearned = "auto-extracted"

// Why a chat's /remember saved nothing.
var (
	ErrMemoryOff = errors.New("memory is switched off")
	ErrNoProject = errors.New("this project's memory cannot be reached")
)

// inheritChat gives a row that takes the place of others their chat, when all
// of them came from the same one.
func inheritChat(tx *sql.Tx, rowID int64, from []int64) error {
	marks := strings.TrimSuffix(strings.Repeat("?,", len(from)), ",")
	args := make([]any, 0, len(from)+1)
	for _, id := range from {
		args = append(args, id)
	}
	_, err := tx.Exec(`UPDATE memories SET session_id = (
		SELECT CASE WHEN COUNT(DISTINCT session_id) = 1 THEN MAX(session_id) ELSE '' END
		FROM memories WHERE id IN (`+marks+`)) WHERE id = ?`, append(args, rowID)...)
	return err
}

// chatRows returns the memories Memo made from chatID by itself: the turns it
// kept and the facts it learned. What the person wrote or edited is theirs,
// it is not part of "what Memo learned in this chat".
func chatRows(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, chatID string) (facts, turns []int64, err error) {
	if chatID == "" {
		return nil, nil, nil // rows from before the chat was recorded
	}
	rows, err := q.QueryContext(ctx, `SELECT id, source, tags, user_edited FROM memories
		WHERE session_id = ? AND pending_deletion = 0`, chatID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var source, tags string
		var edited bool
		if err := rows.Scan(&id, &source, &tags, &edited); err != nil {
			return nil, nil, err
		}
		switch {
		case source != "explicit":
			turns = append(turns, id)
		case machineMade(tags, edited):
			facts = append(facts, id)
		}
	}
	return facts, turns, rows.Err()
}

// CountFromChat says how many facts Memo learned in a chat and how many of
// its messages it kept.
func (s *Store) CountFromChat(ctx context.Context, chatID string) (facts, turns int, err error) {
	f, t, err := chatRows(ctx, s.db, chatID)
	if err != nil {
		return 0, 0, fmt.Errorf("memory.CountFromChat: %w", err)
	}
	return len(f), len(t), nil
}

// ForgetChat deletes what CountFromChat counts, as one delete that can be
// restored like any other. It returns how many memories left.
func (s *Store) ForgetChat(ctx context.Context, chatID string) (int, error) {
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		facts, turns, err := chatRows(ctx, tx, chatID)
		if err != nil {
			return err
		}
		n, err = s.retireRows(tx, append(facts, turns...), retirement{reason: ReasonUser, changeID: deleteChangeID()})
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("memory.ForgetChat: %w", err)
	}
	return n, nil
}

// ListLearned returns the facts Memo learned by itself and nobody has edited
// since, newest first.
func (s *Store) ListLearned(ctx context.Context, limit int) ([]MemoryResult, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT uuid, content, timestamp, importance, source, tags, session_id, `+s.projectCol()+`
		FROM memories
		WHERE source = 'explicit' AND tags = ? AND user_edited = 0 AND pending_deletion = 0
		ORDER BY id DESC LIMIT ?`, TagLearned, limit)
	if err != nil {
		return nil, fmt.Errorf("memory.ListLearned: %w", err)
	}
	defer rows.Close()
	var out []MemoryResult
	for rows.Next() {
		var r MemoryResult
		if err := rows.Scan(&r.ID, &r.Content, &r.Timestamp, &r.Importance, &r.Source, &r.Tags, &r.SessionID, &r.ProjectID); err != nil {
			return nil, fmt.Errorf("memory.ListLearned scan: %w", err)
		}
		r.MatchType = "pinned"
		out = append(out, r)
	}
	return out, rows.Err()
}

// UndoLearned takes back one fact Memo learned by itself: it moves to
// "Recently deleted" and the fact it had replaced comes back. ok is false when
// the fact is gone already or is not Memo's own any more.
func (s *Store) UndoLearned(ctx context.Context, uuid string) (ok bool, err error) {
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		ok = false
		var id int64
		var tags string
		var edited bool
		err := tx.QueryRow(`SELECT id, tags, user_edited FROM memories
			WHERE uuid = ? AND source = 'explicit' AND pending_deletion = 0`, uuid).Scan(&id, &tags, &edited)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !machineMade(tags, edited) {
			return nil
		}
		old, err := changeRows(tx, "replace_"+uuid)
		if err != nil {
			return err
		}
		if _, err := s.retireRows(tx, []int64{id}, retirement{reason: ReasonUser, changeID: deleteChangeID()}); err != nil {
			return err
		}
		if _, err := s.restoreRows(tx, old); err != nil {
			return err
		}
		ok = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("memory.UndoLearned: %w", err)
	}
	return ok, nil
}

// RejectedFacts returns the texts of the facts a person deleted in the last
// DeletedKeepDays, so that Memo does not learn the same thing again the next
// time it comes up.
func (s *Store) RejectedFacts(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT content FROM memories
		WHERE pending_deletion = 1 AND source = 'explicit' AND deleted_reason IN (?, ?)`, ReasonUser, ReasonNotes)
	if err != nil {
		return nil, fmt.Errorf("memory.RejectedFacts: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
