// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"memo/internal/logx"
	"memo/internal/truncate"
)

// A memory is saved whether or not the embedding model answers: with its text
// and keyword index, and without a vector when there is none. The rows without
// one are embedded later, in the background, once a model is there — after a
// start with no model, an outage, or a switch to another model
// (adoptEmbeddingModel).

const (
	// backfillInterval is how often rows without a vector are looked for;
	// KickBackfill asks at once.
	backfillInterval = 10 * time.Minute
	backfillBatch    = 16
	// backfillMaxErrors in a row mean the embedding server is away, not that
	// it dislikes one text.
	backfillMaxErrors = 3
	embedTimeout      = 30 * time.Second
)

// backfillPause between two rows leaves room for a chat turn, whose question
// needs the same embedding server. A var only so tests can shorten it.
var backfillPause = 50 * time.Millisecond

var errStoreClosed = errors.New("memory store closed")

// writeCtx is ctx for a database write that follows an embedding call. A
// hanging embedding server can use up all of ctx, and the memory must still
// be written then: this one starts fresh.
func writeCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// embedChecked embeds text and makes sure the vector fits this store.
func (s *Store) embedChecked(ctx context.Context, text string) ([]float32, error) {
	emb, err := s.embed(ctx, capForEmbedding(text, chunkMaxTokens))
	if err != nil {
		return nil, fmt.Errorf("embed: %w", err)
	}
	if len(emb) != s.dim {
		return nil, fmt.Errorf("embedding dimension %d != expected %d", len(emb), s.dim)
	}
	return emb, nil
}

// turnEmbedText is the text a chat turn's vector stands for: what the person
// said, and the reply as far as it fits (capForEmbedding cuts from the end).
// Next to a long message there is no room for a reply.
func turnEmbedText(userMsg, assistMsg string) string {
	if assistMsg == "" || truncate.EstimateTokens(userMsg) > chunkMaxTokens*2/3 {
		return userMsg
	}
	return userMsg + "\n" + assistMsg
}

// findRepeatByText is findDuplicateInteraction without a vector: a recent
// turn of the same pool with the same words on both sides.
func (s *Store) findRepeatByText(ctx context.Context, userMsg, assistMsg string, sc Scope) (string, error) {
	scopeSQL, scopeArgs := s.scopeClause(sc, "project_id")
	rows, err := s.db.QueryContext(ctx, `
		SELECT uuid, user_msg, assist_msg FROM memories
		WHERE source = 'conversation' AND total_chunks = 1 AND pending_deletion = 0`+scopeSQL+`
		ORDER BY id DESC LIMIT 200`, scopeArgs...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var uuid, user, assist string
		if err := rows.Scan(&uuid, &user, &assist); err != nil {
			return "", err
		}
		if sameWords(user, userMsg) && (sameWords(assist, assistMsg) || NearDuplicateContent(assist, assistMsg)) {
			return uuid, nil
		}
	}
	return "", rows.Err()
}

// KickBackfill asks for a backfill now, because the embedding model just
// became available. It never blocks.
func (s *Store) KickBackfill() {
	select {
	case s.backfillKick <- struct{}{}:
	default: // one is already due
	}
}

func (s *Store) runBackfill() {
	tick := time.NewTicker(backfillInterval)
	defer tick.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-s.backfillKick:
		case <-tick.C:
		}
		func() {
			defer logx.Recover("memory.Store.runBackfill")
			n, err := s.BackfillEmbeddings(context.Background())
			if n > 0 {
				logx.Printf("MEMORY: embedded %d memories saved without a vector", n)
			}
			if err != nil && !errors.Is(err, errStoreClosed) {
				logx.Printf("MEMORY: backfill stopped, trying again later: %v", err)
			}
		}()
	}
}

// BackfillEmbeddings embeds every memory that has no vector yet, newest
// first, and returns how many it did. It stops with an error when the
// embedding server does not answer.
func (s *Store) BackfillEmbeddings(ctx context.Context) (int, error) {
	type row struct {
		id                         int64
		content, user, assist, src string
	}
	done, failed := 0, 0
	below := int64(1) << 62
	for {
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, content, user_msg, assist_msg, source FROM memories
			WHERE (embedding IS NULL OR LENGTH(embedding) = 0) AND pending_deletion = 0 AND id < ?
			ORDER BY id DESC LIMIT ?`, below, backfillBatch)
		if err != nil {
			return done, err
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.content, &r.user, &r.assist, &r.src); err != nil {
				rows.Close()
				return done, err
			}
			batch = append(batch, r)
		}
		rows.Close() // the only connection: free it before writing
		if err := rows.Err(); err != nil {
			return done, err
		}
		if len(batch) == 0 {
			return done, nil
		}
		for _, r := range batch {
			below = r.id
			// The same text a save embeds: both sides of a chat turn, the
			// fact itself for everything else.
			text := r.content
			if r.src != "explicit" && r.user != "" {
				text = turnEmbedText(r.user, r.assist)
			}
			if strings.TrimSpace(text) == "" {
				continue
			}
			ectx, cancel := context.WithTimeout(ctx, embedTimeout)
			emb, err := s.embedChecked(ectx, text)
			cancel()
			if err != nil {
				if failed++; failed >= backfillMaxErrors {
					return done, err
				}
				continue
			}
			failed = 0
			if err := s.setEmbedding(ctx, r.id, r.content, emb); err != nil {
				return done, err
			}
			done++
			select {
			case <-s.stopCh:
				return done, errStoreClosed
			case <-ctx.Done():
				return done, ctx.Err()
			case <-time.After(backfillPause):
			}
		}
	}
}

// setEmbedding gives a row its vector, unless its text changed or it was
// deleted or embedded in the meantime.
func (s *Store) setEmbedding(ctx context.Context, id int64, content string, emb []float32) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE memories SET embedding = ?
			WHERE id = ? AND content = ? AND (embedding IS NULL OR LENGTH(embedding) = 0) AND pending_deletion = 0`, floatsToBlob(emb), id, content)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return s.writeVecRow(tx, id, emb)
	})
}

// ErrNoEmbeddingModel: the model this database's vectors came from is not
// running. Memories are saved without a vector and found by keyword.
var ErrNoEmbeddingModel = errors.New("the embedding model is not running")

// adoptEmbeddingModel compares the model behind this store with the one the
// stored vectors came from. Vectors of two models cannot be compared, even
// with the same length: old memories would silently stop matching. So the
// vectors of another model, and those of another length, are dropped — they
// are derived from the text, which is untouched — and BackfillEmbeddings
// builds new ones.
//
// A store that does not know its model (the placeholder before the embedding
// server is up, or after it was stopped) neither compares against nor adds
// to vectors of a known one; it works by keyword.
func (s *Store) adoptEmbeddingModel(ctx context.Context) {
	var prev string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM _metadata WHERE key = 'embedding_model'").Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		logx.Printf("MEMORY: reading the embedding model: %v", err)
		return
	}
	if s.model == "" {
		if prev != "" {
			s.embed = func(context.Context, string) ([]float32, error) { return nil, ErrNoEmbeddingModel }
		}
		return
	}
	switched := prev != "" && prev != s.model
	var dropped int64
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		q := "UPDATE memories SET embedding = NULL WHERE embedding IS NOT NULL"
		var args []any
		if !switched {
			// The first start that records the model: what is there came from
			// it, except vectors that cannot have.
			q += " AND LENGTH(embedding) != ?"
			args = append(args, s.dim*4)
		}
		res, err := tx.Exec(q, args...)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if switched && s.useVec {
			if _, err := tx.Exec("DELETE FROM vec_memories"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("INSERT OR REPLACE INTO _metadata(key, value) VALUES ('embedding_model', ?)", s.model); err != nil {
			return err
		}
		dropped = n
		return nil
	})
	if err != nil {
		logx.Printf("MEMORY: switching to embedding model %s: %v", s.model, err)
		return
	}
	if dropped > 0 {
		logx.Printf("MEMORY: embedding model is now %s, %d memories are embedded again in the background", s.model, dropped)
	}
}
