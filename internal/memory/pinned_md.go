// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"memo/internal/logx"
)

// Store-side support for the Markdown mirror of the pinned set
// (docs/plans/PLAN_memory_markdown.md, internal/memory/mdmirror). The
// mirror owns the notes on disk; these calls let it read and change the
// pinned rows by row id while keeping uuid, vector and FTS rows in step.
//
// "Pinned" is exactly GetPinnedFacts' set: source='explicit',
// importance=5, not pending deletion.

// PinnedEntry is one pinned row with its mirror bookkeeping.
type PinnedEntry struct {
	RowID     int64
	UUID      string
	Content   string
	Tags      string
	Timestamp string
	ProjectID string
	MDID      string // ^m-… id in the notes, "" until mirrored
	MDHash    string // hash of the entry when last synced
	MDNote    string // note (file name without .md) it sits in
}

// PinnedWrite is what the mirror writes for one entry.
type PinnedWrite struct {
	ProjectID string
	Content   string // plain text: what is embedded, searched and shown
	Tags      string
	MDID      string
	MDHash    string
	MDNote    string
}

// ListPinned returns every pinned row of one pool (ProjectScope("") is the
// general pool). AllProjects lists every pool.
func (s *Store) ListPinned(ctx context.Context, sc Scope) ([]PinnedEntry, error) {
	if s.scopeUnavailable(sc) {
		return nil, nil
	}
	scopeSQL, scopeArgs := s.scopeClause(sc, "project_id")
	projectCol := "''"
	if s.hasProjectID {
		projectCol = "project_id"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, uuid, content, tags, timestamp, `+projectCol+`, md_id, md_hash, md_note
		FROM memories
		WHERE source = 'explicit' AND importance = 5 AND pending_deletion = 0`+scopeSQL+`
		ORDER BY timestamp ASC, id ASC`, scopeArgs...)
	if err != nil {
		return nil, fmt.Errorf("memory.ListPinned: %w", err)
	}
	defer rows.Close()
	var out []PinnedEntry
	for rows.Next() {
		var e PinnedEntry
		if err := rows.Scan(&e.RowID, &e.UUID, &e.Content, &e.Tags, &e.Timestamp, &e.ProjectID, &e.MDID, &e.MDHash, &e.MDNote); err != nil {
			return nil, fmt.Errorf("memory.ListPinned scan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// embedForRow embeds text, or returns nils when no embedding backend is
// up: the row is then kept without a vector (keyword search and pinned
// recency still find it), the same choice SaveExplicit makes.
func (s *Store) embedForRow(ctx context.Context, text string) ([]float32, []byte) {
	if s.embed == nil {
		return nil, nil
	}
	emb, err := s.embed(ctx, capForEmbedding(text, chunkMaxTokens))
	if err != nil {
		logx.Printf("MEMORY: pinned embed failed: %v — kept without a vector", err)
		return nil, nil
	}
	if len(emb) != s.dim {
		logx.Printf("MEMORY: pinned embed dimension mismatch: got %d, want %d — kept without a vector", len(emb), s.dim)
		return nil, nil
	}
	return emb, floatsToBlob(emb)
}

// InsertPinned adds a pinned row carrying its mirror bookkeeping and
// returns its row id and uuid. It came from the notes, so it counts as the
// person's own: Memo never merges or replaces it by itself (machineMade).
func (s *Store) InsertPinned(ctx context.Context, w PinnedWrite) (int64, string, error) {
	if w.ProjectID != "" && !s.hasProjectID {
		return 0, "", fmt.Errorf("memory.InsertPinned: project memory is unavailable")
	}
	emb, blob := s.embedForRow(ctx, w.Content)
	now := time.Now()
	uuid := fmt.Sprintf("explicit_%d", now.UnixNano())
	var rowID int64
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(
			`INSERT INTO memories(uuid, role, content, timestamp, user_msg, assist_msg, embedding,
			                      chunk_index, parent_uuid, total_chunks,
			                      session_id, importance, tags, source, retrieve_count,
			                      md_id, md_hash, md_note, user_edited)
			 VALUES (?, 'user', ?, ?, ?, '', ?, 0, ?, 1, '', 5, ?, 'explicit', 0, ?, ?, ?, 1)`,
			uuid, w.Content, now.UTC().Format(time.RFC3339), w.Content, blob, uuid, w.Tags,
			w.MDID, w.MDHash, w.MDNote,
		)
		if err != nil {
			return fmt.Errorf("insert pinned: %w", err)
		}
		if rowID, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := s.attachProject(tx, rowID, w.ProjectID); err != nil {
			return fmt.Errorf("attach project: %w", err)
		}
		return s.writeIndexRows(tx, rowID, w.Content, emb)
	})
	return rowID, uuid, err
}

// UpdatePinned rewrites a pinned row in place — same row id and uuid, so
// retrieve counts and links to it survive — re-embedding only when the
// text changed.
func (s *Store) UpdatePinned(ctx context.Context, rowID int64, w PinnedWrite) error {
	var old, oldHash string
	if err := s.db.QueryRowContext(ctx, "SELECT content, md_hash FROM memories WHERE id = ?", rowID).Scan(&old, &oldHash); err != nil {
		return fmt.Errorf("memory.UpdatePinned: %w", err)
	}
	textChanged := old != w.Content
	// The notes are where a person edits: a changed entry (its text, its
	// kind, its AI mark) is theirs from now on.
	edited := oldHash != w.MDHash
	var emb []float32
	var blob []byte
	if textChanged {
		emb, blob = s.embedForRow(ctx, w.Content)
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		if textChanged {
			// The new text was said now: when two facts disagree, the later
			// one counts.
			if _, err := tx.Exec(`UPDATE memories SET content = ?, user_msg = ?, embedding = ?, tags = ?,
				timestamp = ?, md_id = ?, md_hash = ?, md_note = ? WHERE id = ?`,
				w.Content, w.Content, blob, w.Tags, time.Now().UTC().Format(time.RFC3339),
				w.MDID, w.MDHash, w.MDNote, rowID); err != nil {
				return err
			}
			if err := s.deleteIndexRows(tx, rowID); err != nil {
				return err
			}
			if err := s.writeIndexRows(tx, rowID, w.Content, emb); err != nil {
				return err
			}
		} else if _, err := tx.Exec(`UPDATE memories SET tags = ?, md_id = ?, md_hash = ?, md_note = ? WHERE id = ?`,
			w.Tags, w.MDID, w.MDHash, w.MDNote, rowID); err != nil {
			return err
		}
		if edited {
			if _, err := tx.Exec("UPDATE memories SET user_edited = 1 WHERE id = ?", rowID); err != nil {
				return err
			}
		}
		if s.hasProjectID {
			if _, err := tx.Exec("UPDATE memories SET project_id = ? WHERE id = ?", w.ProjectID, rowID); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetPinnedMirror records where a row sits in the notes without touching
// its text (first export, a move between notes).
func (s *Store) SetPinnedMirror(ctx context.Context, rowID int64, mdID, mdHash, mdNote string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE memories SET md_id = ?, md_hash = ?, md_note = ? WHERE id = ?", mdID, mdHash, mdNote, rowID)
		return err
	})
}

// RetirePinned soft-deletes rows whose entries left the notes; they can be
// restored from "Recently deleted" (lifecycle.go).
func (s *Store) RetirePinned(ctx context.Context, rowIDs []int64) error {
	if len(rowIDs) == 0 {
		return nil
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := s.retireRows(tx, rowIDs, retirement{reason: ReasonNotes})
		return err
	})
}

// writeIndexRows indexes a pinned row: its text is both content and user_msg.
func (s *Store) writeIndexRows(tx *sql.Tx, rowID int64, content string, emb []float32) error {
	return s.indexRow(tx, rowID, content, content, "", emb)
}

// indexRow writes a row's search entries; emb may be nil (keyword search only).
func (s *Store) indexRow(tx *sql.Tx, rowID int64, content, userMsg, assistMsg string, emb []float32) error {
	if emb != nil {
		if err := s.writeVecRow(tx, rowID, emb); err != nil {
			return err
		}
	}
	if s.useFTS {
		if _, err := tx.Exec("INSERT INTO memories_fts(rowid, content, user_msg, assist_msg) VALUES (?, ?, ?, ?)", rowID, content, userMsg, assistMsg); err != nil {
			return fmt.Errorf("insert fts: %w", err)
		}
	}
	return nil
}

// writeVecRow puts a row's vector into the sqlite-vec index, if there is one.
func (s *Store) writeVecRow(tx *sql.Tx, rowID int64, emb []float32) error {
	if !s.useVec {
		return nil
	}
	vecJSON, err := json.Marshal(emb)
	if err != nil {
		return err
	}
	// vec0 knows no INSERT OR REPLACE.
	if _, err := tx.Exec("DELETE FROM vec_memories WHERE rowid = ?", rowID); err != nil {
		return fmt.Errorf("delete vec: %w", err)
	}
	if _, err := tx.Exec("INSERT INTO vec_memories(rowid, embedding) VALUES (?, ?)", rowID, string(vecJSON)); err != nil {
		return fmt.Errorf("insert vec: %w", err)
	}
	return nil
}

func (s *Store) deleteIndexRows(tx *sql.Tx, rowID int64) error {
	if s.useVec {
		if _, err := tx.Exec("DELETE FROM vec_memories WHERE rowid = ?", rowID); err != nil {
			return fmt.Errorf("delete vec: %w", err)
		}
	}
	if s.useFTS {
		if _, err := tx.Exec("DELETE FROM memories_fts WHERE rowid = ?", rowID); err != nil {
			return fmt.Errorf("delete fts: %w", err)
		}
	}
	return nil
}
