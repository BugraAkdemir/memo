// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"memo/internal/logx"
	"memo/internal/memory/memcmd"
)

// Deleting a memory is soft everywhere except "clear all": the row keeps its
// text, leaves every search and prompt at once (pending_deletion = 1, index
// rows removed) and can be restored for DeletedKeepDays. After that the daily
// pass removes it for good. "Recently deleted" in Settings > Memory lists
// these rows and why each one left.

// DeletedKeepDays is how long a deleted memory can still be restored.
const DeletedKeepDays = 30

// Why a row was retired (memories.deleted_reason).
const (
	ReasonUser     = "user"     // deleted by the person (Settings, /forget)
	ReasonNotes    = "notes"    // its line was deleted from the memory notes
	ReasonReplaced = "replaced" // a newer statement took its place
	ReasonDream    = "dream"    // folded into one line by Dream
	ReasonMerged   = "merged"   // folded into one line by the daily duplicate pass
	ReasonStale    = "stale"    // unimportant and never used for half a year
	ReasonUndone   = "undone"   // a line Dream wrote, removed when the run was undone
)

// retirement says why a row leaves, what took its place and which run or
// command it belongs to (so the whole thing can be undone at once).
type retirement struct {
	reason     string
	replacedBy string // uuid of the row that took its place
	changeID   string
}

// DeletedMemory is one row of "Recently deleted".
type DeletedMemory struct {
	ID        string `json:"id"`
	Content   string `json:"content"`
	UserMsg   string `json:"user_msg,omitempty"`
	Timestamp string `json:"timestamp"`
	Source    string `json:"source,omitempty"`
	Tags      string `json:"tags,omitempty"`
	DeletedAt string `json:"deleted_at"`
	Reason    string `json:"reason"`
	// ReplacedBy is the text that took this row's place, "" when nothing did.
	ReplacedBy string `json:"replaced_by,omitempty"`
}

// retireRows soft-deletes rows inside tx and returns how many were still live.
func (s *Store) retireRows(tx *sql.Tx, ids []int64, r retirement) (int, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	n := 0
	for _, id := range ids {
		res, err := tx.Exec(`UPDATE memories
			SET pending_deletion = 1, deleted_at = ?, deleted_reason = ?, replaced_by = ?, change_id = ?
			WHERE id = ? AND pending_deletion = 0`, now, r.reason, r.replacedBy, r.changeID, id)
		if err != nil {
			return n, err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			continue // already gone
		}
		if err := s.deleteIndexRows(tx, id); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// retireByUUIDs is retireRows by uuid, in a transaction of its own. Unknown
// and already deleted uuids are skipped, not an error.
func (s *Store) retireByUUIDs(ctx context.Context, uuids []string, r retirement) (int, error) {
	if len(uuids) == 0 {
		return 0, nil
	}
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		ids, err := rowIDs(tx, uuids, 0)
		if err != nil {
			return err
		}
		n, err = s.retireRows(tx, ids, r)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// rowIDs resolves uuids to row ids, keeping only rows whose pending_deletion
// is pending.
func rowIDs(tx *sql.Tx, uuids []string, pending int) ([]int64, error) {
	ids := make([]int64, 0, len(uuids))
	for _, u := range uuids {
		var id int64
		err := tx.QueryRow("SELECT id FROM memories WHERE uuid = ? AND pending_deletion = ?", u, pending).Scan(&id)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// ListDeleted returns a page of the rows that can still be restored, most
// recently deleted first, and how many there are.
func (s *Store) ListDeleted(ctx context.Context, limit, offset int) ([]DeletedMemory, int, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.uuid, m.content, m.user_msg, m.timestamp, m.source, m.tags,
		       m.deleted_at, m.deleted_reason, COALESCE(n.content, ''),
		       COUNT(*) OVER() AS total
		FROM memories m
		LEFT JOIN memories n ON m.replaced_by != '' AND n.uuid = m.replaced_by
		WHERE m.pending_deletion = 1 AND m.deleted_reason != ?
		ORDER BY m.deleted_at DESC, m.id DESC
		LIMIT ? OFFSET ?`, ReasonUndone, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("memory.ListDeleted: %w", err)
	}
	defer rows.Close()
	var out []DeletedMemory
	total := 0
	for rows.Next() {
		var d DeletedMemory
		if err := rows.Scan(&d.ID, &d.Content, &d.UserMsg, &d.Timestamp, &d.Source, &d.Tags,
			&d.DeletedAt, &d.Reason, &d.ReplacedBy, &total); err != nil {
			return nil, 0, fmt.Errorf("memory.ListDeleted scan: %w", err)
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

// Restore brings deleted rows back exactly as they were, search included.
// Unknown uuids and rows that are not deleted are skipped.
func (s *Store) Restore(ctx context.Context, uuids []string) (int, error) {
	if len(uuids) == 0 {
		return 0, nil
	}
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		ids, err := rowIDs(tx, uuids, 1)
		if err != nil {
			return err
		}
		n, err = s.restoreRows(tx, ids)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("memory.Restore: %w", err)
	}
	return n, nil
}

func (s *Store) restoreRows(tx *sql.Tx, ids []int64) (int, error) {
	n := 0
	for _, id := range ids {
		var content, userMsg, assistMsg, mdID string
		var blob []byte
		if err := tx.QueryRow("SELECT content, user_msg, assist_msg, embedding, md_id FROM memories WHERE id = ?", id).
			Scan(&content, &userMsg, &assistMsg, &blob, &mdID); err != nil {
			return n, err
		}
		// importance: a row that left as "stale" would be marked stale again
		// on the next daily pass.
		if _, err := tx.Exec(`UPDATE memories
			SET pending_deletion = 0, deleted_at = '', deleted_reason = '', replaced_by = '', change_id = '',
			    importance = MAX(importance, 3)
			WHERE id = ?`, id); err != nil {
			return n, err
		}
		if mdID != "" {
			// Its line in the notes was edited after the deletion and lives on
			// as another row: this one comes back as a line of its own.
			var other int
			if err := tx.QueryRow("SELECT COUNT(*) FROM memories WHERE md_id = ? AND id != ? AND pending_deletion = 0", mdID, id).Scan(&other); err != nil {
				return n, err
			}
			if other > 0 {
				if _, err := tx.Exec("UPDATE memories SET md_id = '', md_hash = '' WHERE id = ?", id); err != nil {
					return n, err
				}
			}
		}
		if err := s.deleteIndexRows(tx, id); err != nil {
			return n, err
		}
		vec := blobToFloats(blob)
		if len(vec) != s.dim {
			vec = nil
		}
		if err := s.indexRow(tx, id, content, userMsg, assistMsg, vec); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// PurgeDeleted removes already deleted rows for good, before their time is
// up. A row that is not in "Recently deleted" is never touched.
func (s *Store) PurgeDeleted(ctx context.Context, uuids []string) (int, error) {
	if len(uuids) == 0 {
		return 0, nil
	}
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		ids, err := rowIDs(tx, uuids, 1)
		if err != nil {
			return err
		}
		n, err = s.removeRows(tx, ids)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("memory.PurgeDeleted: %w", err)
	}
	return n, nil
}

// removeRows deletes rows and their index entries for good.
func (s *Store) removeRows(tx *sql.Tx, ids []int64) (int, error) {
	n := 0
	for _, id := range ids {
		if _, err := tx.Exec("DELETE FROM memories WHERE id = ?", id); err != nil {
			return n, err
		}
		if err := s.deleteIndexRows(tx, id); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// stampDeleted dates rows an older version (or this one, before deletions had
// a date) marked for deletion, so they too can be restored for the full
// DeletedKeepDays from now on.
func (s *Store) stampDeleted(ctx context.Context) {
	now := time.Now().UTC().Format(time.RFC3339)
	if err := s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE memories SET deleted_at = ? WHERE pending_deletion = 1 AND deleted_at = ''", now)
		return err
	}); err != nil {
		logx.Printf("MEMORY: dating deleted rows: %v", err)
	}
}

// PurgePendingDeletions removes the rows whose restore time is over.
func (s *Store) PurgePendingDeletions(ctx context.Context) (int, error) {
	s.stampDeleted(ctx)
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		rows, err := tx.Query(`SELECT id FROM memories
			WHERE pending_deletion = 1 AND deleted_at != ''
			  AND julianday('now') - julianday(deleted_at) > ?`, DeletedKeepDays)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		n, err = s.removeRows(tx, ids)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ForgetHistory deletes every kept conversation and mail, as one delete that
// can be restored; the saved facts stay.
func (s *Store) ForgetHistory(ctx context.Context) (int, error) {
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		rows, err := tx.Query("SELECT id FROM memories WHERE source != 'explicit' AND pending_deletion = 0")
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		n, err = s.retireRows(tx, ids, retirement{reason: ReasonUser, changeID: deleteChangeID()})
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("memory.ForgetHistory: %w", err)
	}
	return n, nil
}

// ErrNoWords: a search for what to forget had no word in it ("%", "...").
var ErrNoWords = errors.New("type at least one word to look for")

// FindByWords lists the memories that contain every word of text as a whole
// word, newest first — how /forget finds what to delete. Upper and lower case
// and the Turkish i forms are the same, and nothing is a wildcard. history
// looks at old chat messages (and mails) instead of the saved facts. At most
// limit rows come back (0 = all); total counts every match.
func (s *Store) FindByWords(ctx context.Context, sc Scope, text string, history bool, limit int) ([]MemoryResult, int, error) {
	need := memcmd.Words(text)
	if len(need) == 0 {
		return nil, 0, ErrNoWords
	}
	if s.scopeUnavailable(sc) {
		return nil, 0, nil
	}
	pool := "source = 'explicit'"
	if history {
		pool = "source != 'explicit'"
	}
	scopeSQL, scopeArgs := s.scopeClause(sc, "project_id")
	rows, err := s.db.QueryContext(ctx, `
		SELECT uuid, content, timestamp, user_msg, assist_msg, importance, source, tags
		FROM memories
		WHERE pending_deletion = 0 AND `+pool+scopeSQL+`
		ORDER BY timestamp DESC, id DESC`, scopeArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("memory.FindByWords: %w", err)
	}
	defer rows.Close()
	var out []MemoryResult
	total := 0
	for rows.Next() {
		var r MemoryResult
		if err := rows.Scan(&r.ID, &r.Content, &r.Timestamp, &r.UserMsg, &r.AssistMsg, &r.Importance, &r.Source, &r.Tags); err != nil {
			return nil, 0, fmt.Errorf("memory.FindByWords scan: %w", err)
		}
		// Not content for a chat turn: it repeats both texts behind
		// "User:"/"Assistant:", which are not the person's words.
		text := r.UserMsg + " " + r.AssistMsg
		if r.UserMsg == "" {
			text = r.Content
		}
		if !memcmd.HasWords(text, need) {
			continue
		}
		total++
		if limit <= 0 || len(out) < limit {
			out = append(out, r)
		}
	}
	return out, total, rows.Err()
}

// UndoLastDelete restores everything the person's most recent delete removed
// (one /forget, or one delete in Settings) and returns how many came back.
func (s *Store) UndoLastDelete(ctx context.Context) (int, error) {
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		var changeID string
		err := tx.QueryRow(`SELECT change_id FROM memories
			WHERE pending_deletion = 1 AND deleted_reason = ? AND change_id != ''
			ORDER BY change_id DESC LIMIT 1`, ReasonUser).Scan(&changeID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ids, err := changeRows(tx, changeID)
		if err != nil {
			return err
		}
		n, err = s.restoreRows(tx, ids)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("memory.UndoLastDelete: %w", err)
	}
	return n, nil
}

// changeRows returns the deleted rows that belong to one run or command.
func changeRows(tx *sql.Tx, changeID string) ([]int64, error) {
	rows, err := tx.Query("SELECT id FROM memories WHERE pending_deletion = 1 AND change_id = ? ORDER BY id", changeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// deleteChangeID names one delete, so it can be undone as a whole.
func deleteChangeID() string { return fmt.Sprintf("delete_%d", time.Now().UnixNano()) }
