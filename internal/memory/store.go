package memory

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"memo/internal/logx"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"memo/internal/autonomy"
	"memo/internal/database"
	"memo/internal/memory/memcmd"
	"memo/internal/models"
	"memo/internal/truncate"
)

type EmbeddingFunc func(ctx context.Context, text string) ([]float32, error)

// ConsolidationFunc merges two similar memory entries into one.
// Implementations call an LLM and return the merged text.
type ConsolidationFunc func(ctx context.Context, content1, content2 string) (string, error)

// DreamSettingsFunc reports the current Dream schedule — read fresh on
// every scheduler tick (see runDreamScheduler) so a settings change takes
// effect from the next check onward without needing to restart the
// goroutine or manage a live-reset channel.
type DreamSettingsFunc func() (initialDelay, interval time.Duration, enabled bool)

type MemoryResult = models.MemoryResult
type MemoryFileInfo = models.MemoryFileInfo
type GobFileInfo = models.MemoryFileInfo

type Store struct {
	db            *database.DB
	embed         EmbeddingFunc
	consolidateFn ConsolidationFunc
	dreamFn       DreamFunc
	dreamSettings DreamSettingsFunc
	dim           int
	model         string // see StoreConfig.EmbeddingModel
	dir           string
	dbPath        string
	mu            sync.RWMutex
	closed        bool
	useVec        bool
	useFTS        bool
	stopCh        chan struct{}
	backfillKick  chan struct{} // see KickBackfill

	// hasProjectID is true once memories.project_id exists (see
	// migrateProjectColumn). Written once in initSchema before NewStore returns.
	hasProjectID bool
	// snapshotDir is where the one-time pre-migration snapshot goes.
	snapshotDir string

	// recencyHalfLifeDays weights RetrieveContext toward newer memories: a
	// result's similarity is multiplied by 0.5 once it is this many days old
	// (halving again every further half-life, floored so a strongly relevant
	// old memory still surfaces). 0 disables it. Set once from config at
	// construction; a config change takes effect on the next store reinit.
	recencyHalfLifeDays int

	// forceGoFallback skips sqlite-vec entirely during initSchema, as if
	// the extension weren't compiled in — test-only (see StoreConfig's doc
	// comment). Read exactly once, synchronously, inside initSchema before
	// NewStore returns; never touched again afterward, unlike an earlier
	// attempt at this that mutated useVec directly from a test helper
	// *after* construction — initSchema's own background vec-migration
	// goroutine (started for exactly this Store) was already reading
	// useVec concurrently by then, a genuine data race caught by -race.
	forceGoFallback bool
}

// SetConsolidationFunc registers the LLM-backed merge function used by the
// daily consolidation pass. Pass nil to disable.
func (s *Store) SetConsolidationFunc(fn ConsolidationFunc) {
	s.mu.Lock()
	s.consolidateFn = fn
	s.mu.Unlock()
}

// SetDreamFunc registers the LLM-backed duplicate finder used by Dream
// (dream.go). Pass nil to disable.
func (s *Store) SetDreamFunc(fn DreamFunc) {
	s.mu.Lock()
	s.dreamFn = fn
	s.mu.Unlock()
}

type StoreConfig struct {
	Dir           string
	Dimension     int
	EmbeddingFunc EmbeddingFunc

	// EmbeddingModel names the model behind EmbeddingFunc (its file name). The
	// database remembers which model its vectors came from; when that is
	// another one they are dropped and rebuilt (adoptEmbeddingModel). Empty
	// means unknown.
	EmbeddingModel string

	// DreamSettings, if set, starts runDreamScheduler — nil leaves Dream
	// entirely unscheduled (still callable directly via RunDreamNow, e.g.
	// from tests, without ever running automatically).
	DreamSettings DreamSettingsFunc

	// RecencyHalfLifeDays, when > 0, makes RetrieveContext down-weight older
	// results (see Store.recencyHalfLifeDays). 0 leaves scoring purely on
	// vector/keyword similarity and importance, as before.
	RecencyHalfLifeDays int

	// ForceGoFallback makes NewStore skip sqlite-vec entirely, as if the
	// extension weren't compiled in — for tests that need to exercise
	// goSearch specifically (the code path a CI runner without sqlite-vec
	// always takes) regardless of whether the extension happens to be
	// available on the machine actually running the test. Production
	// callers should never set this.
	ForceGoFallback bool

	// SnapshotDir, if set, receives a full copy of memory.db before the one-time
	// project_id migration touches an existing database. If the copy cannot be
	// written the migration is skipped (project memory stays off). Empty skips
	// the snapshot (tests, brand-new installs).
	SnapshotDir string
}

func (c StoreConfig) dbPath() string {
	return filepath.Join(c.Dir, "memory.db")
}

func NewStore(cfg StoreConfig) (*Store, error) {
	if cfg.Dimension <= 0 {
		cfg.Dimension = 768
	}
	if cfg.EmbeddingFunc == nil {
		return nil, fmt.Errorf("memory.NewStore: embeddingFunc is nil")
	}

	dbPath := cfg.dbPath()

	dbCfg := database.Config{
		Path:    dbPath,
		MaxPool: 1,
	}

	db, err := database.Open(dbCfg)
	if err != nil {
		return nil, fmt.Errorf("memory.NewStore: %w", err)
	}

	s := &Store{
		db:                  db,
		embed:               cfg.EmbeddingFunc,
		dim:                 cfg.Dimension,
		model:               cfg.EmbeddingModel,
		dir:                 cfg.Dir,
		dbPath:              dbPath,
		forceGoFallback:     cfg.ForceGoFallback,
		dreamSettings:       cfg.DreamSettings,
		recencyHalfLifeDays: cfg.RecencyHalfLifeDays,
		snapshotDir:         cfg.SnapshotDir,
		backfillKick:        make(chan struct{}, 1),
	}

	if err := s.initSchema(); err != nil {
		db.Close()
		return nil, fmt.Errorf("memory.NewStore: schema: %w", err)
	}

	s.stopCh = make(chan struct{})
	logx.GoRecover("memory.Store.runBackfill", s.runBackfill)
	logx.GoRecover("memory.Store.runImportanceDecay", s.runImportanceDecay)
	if cfg.DreamSettings != nil {
		logx.GoRecover("memory.Store.runDreamScheduler", s.runDreamScheduler)
	}

	return s, nil
}

func (s *Store) initSchema() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS memories (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			uuid        TEXT NOT NULL UNIQUE,
			role        TEXT NOT NULL DEFAULT 'user',
			content     TEXT NOT NULL,
			timestamp   TEXT NOT NULL,
			user_msg    TEXT NOT NULL DEFAULT '',
			assist_msg  TEXT NOT NULL DEFAULT '',
			type        TEXT NOT NULL DEFAULT 'conversation',
			embedding   BLOB DEFAULT NULL,
			chunk_index  INTEGER NOT NULL DEFAULT 0,
			parent_uuid  TEXT NOT NULL DEFAULT '',
			total_chunks INTEGER NOT NULL DEFAULT 1
		)
	`); err != nil {
		return err
	}

	// Migrate: add columns to existing tables that predate this schema.
	for _, col := range []struct{ name, def string }{
		{"chunk_index", "INTEGER NOT NULL DEFAULT 0"},
		{"parent_uuid", "TEXT NOT NULL DEFAULT ''"},
		{"total_chunks", "INTEGER NOT NULL DEFAULT 1"},
		{"session_id", "TEXT NOT NULL DEFAULT ''"},
		{"importance", "INTEGER NOT NULL DEFAULT 3"},
		{"tags", "TEXT NOT NULL DEFAULT ''"},
		{"source", "TEXT NOT NULL DEFAULT 'conversation'"},
		{"retrieve_count", "INTEGER NOT NULL DEFAULT 0"},
		{"pending_deletion", "INTEGER NOT NULL DEFAULT 0"},
		// Markdown mirror of the pinned set (pinned_md.go): the entry's
		// ^m-id in the notes, the hash of its text when last synced, and
		// the note it sits in.
		{"md_id", "TEXT NOT NULL DEFAULT ''"},
		{"md_hash", "TEXT NOT NULL DEFAULT ''"},
		{"md_note", "TEXT NOT NULL DEFAULT ''"},
		// Soft delete (lifecycle.go): when a pending_deletion row was deleted,
		// why, the uuid of the row that took its place, and the run or
		// command it belongs to.
		{"deleted_at", "TEXT NOT NULL DEFAULT ''"},
		{"deleted_reason", "TEXT NOT NULL DEFAULT ''"},
		{"replaced_by", "TEXT NOT NULL DEFAULT ''"},
		{"change_id", "TEXT NOT NULL DEFAULT ''"},
		// A person changed this pinned fact (notes, Settings): Memo never
		// merges or replaces it on its own (machineMade).
		{"user_edited", "INTEGER NOT NULL DEFAULT 0"},
	} {
		var count int
		_ = s.db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM pragma_table_info('memories') WHERE name = ?", col.name,
		).Scan(&count)
		if count == 0 {
			if _, err := s.db.ExecContext(ctx,
				"ALTER TABLE memories ADD COLUMN "+col.name+" "+col.def,
			); err != nil {
				return fmt.Errorf("alter memories add %s: %w", col.name, err)
			}
			logx.Printf("MEMORY: migrated column memories.%s", col.name)
		}
	}

	s.migrateProjectColumn(s.snapshotDir)
	s.stampDeleted(ctx)

	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS _metadata (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)
	`); err != nil {
		return err
	}

	for _, idx := range []string{
		"CREATE INDEX IF NOT EXISTS idx_memories_timestamp ON memories(timestamp)",
		"CREATE INDEX IF NOT EXISTS idx_memories_importance ON memories(importance)",
		"CREATE INDEX IF NOT EXISTS idx_memories_source ON memories(source)",
		"CREATE INDEX IF NOT EXISTS idx_memories_retrieve_count ON memories(retrieve_count)",
		"CREATE INDEX IF NOT EXISTS idx_memories_pending ON memories(pending_deletion)",
	} {
		if _, err := s.db.ExecContext(ctx, idx); err != nil {
			logx.Printf("MEMORY: index warning: %v", err)
		}
	}

	if ftsErr := s.tryCreateFTSTable(ctx); ftsErr == nil {
		s.useFTS = true
		var ftsMigrated string
		if err := s.db.QueryRowContext(ctx,
			"SELECT value FROM _metadata WHERE key = 'fts_migration_done'",
		).Scan(&ftsMigrated); err != nil || ftsMigrated != "1" {
			stopCh := s.stopCh
			go func() {
				defer logx.Recover("memory.Store/FTS migration")
				migCtx, migCancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer migCancel()
				// Abort early if the store is closed during migration.
				go func() {
					defer logx.Recover("memory.Store/FTS migration watchdog")
					select {
					case <-stopCh:
						migCancel()
					case <-migCtx.Done():
					}
				}()
				if err := s.migrateFTS(migCtx); err != nil {
					logx.Printf("MEMORY: FTS migrate: %v", err)
					return
				}
				_ = s.db.Write(migCtx, func(tx *sql.Tx) error {
					_, err := tx.Exec(
						"INSERT OR REPLACE INTO _metadata(key, value) VALUES ('fts_migration_done', '1')",
					)
					return err
				})
				logx.Printf("MEMORY: FTS migration complete")
			}()
		}
	} else {
		s.useFTS = false
		logx.Printf("MEMORY: fts5 not available (%v), keyword search disabled", ftsErr)
	}

	vecErr := fmt.Errorf("forced Go fallback for testing")
	if !s.forceGoFallback {
		vecErr = s.tryCreateVecTable(ctx)
	}
	if vecErr == nil {
		s.useVec = true
		if err := s.ensureVecMetadata(ctx); err != nil {
			logx.Printf("MEMORY: metadata init: %v", err)
		}
		// Before the migration below, so it cannot index old vectors.
		s.adoptEmbeddingModel(ctx)

		var migrated string
		if err := s.db.QueryRowContext(ctx,
			"SELECT value FROM _metadata WHERE key = 'vec_migration_done'",
		).Scan(&migrated); err == nil && migrated == "1" {
			logx.Printf("MEMORY: vec migration already complete, skipping")
		} else {
			// Run migration in the background so NewStore returns immediately
			// and the store is usable right away. Writes are still serialised
			// through the DB write-loop, so there is no race with live saves.
			stopCh2 := s.stopCh
			go func() {
				defer logx.Recover("memory.Store/vec migration")
				migCtx, migCancel := context.WithTimeout(context.Background(), 120*time.Second)
				defer migCancel()
				// Abort early if the store is closed during migration.
				go func() {
					defer logx.Recover("memory.Store/vec migration watchdog")
					select {
					case <-stopCh2:
						migCancel()
					case <-migCtx.Done():
					}
				}()
				if err := s.migrateEmbeddingsToVec(migCtx); err != nil {
					logx.Printf("MEMORY: migrate to vec: %v", err)
					return
				}
				_ = s.db.Write(migCtx, func(tx *sql.Tx) error {
					_, err := tx.Exec(
						"INSERT OR REPLACE INTO _metadata(key, value) VALUES ('vec_migration_done', '1')",
					)
					return err
				})
				logx.Printf("MEMORY: vec migration complete")
			}()
		}
	} else {
		s.useVec = false
		logx.Printf("MEMORY: vec0 not available (%v), using Go fallback", vecErr)
		s.adoptEmbeddingModel(ctx)
	}

	var existingDim int
	err := s.db.QueryRowContext(ctx,
		"SELECT value FROM _metadata WHERE key = 'embedding_dimension'",
	).Scan(&existingDim)
	if err != nil {
		_ = s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(
				"INSERT OR REPLACE INTO _metadata(key, value) VALUES ('embedding_dimension', ?)",
				fmt.Sprintf("%d", s.dim),
			)
			return err
		})
	}

	return nil
}

func (s *Store) tryCreateFTSTable(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(
			content,
			user_msg,
			assist_msg,
			tokenize='unicode61'
		)
	`)
	return err
}

func (s *Store) tryCreateVecTable(ctx context.Context) error {
	q := fmt.Sprintf(`CREATE VIRTUAL TABLE IF NOT EXISTS vec_memories USING vec0(
		embedding FLOAT[%d] distance_metric=cosine
	)`, s.dim)
	_, err := s.db.ExecContext(ctx, q)
	return err
}

func (s *Store) ensureVecMetadata(ctx context.Context) error {
	var existingDim int
	err := s.db.QueryRowContext(ctx,
		"SELECT value FROM _metadata WHERE key = 'embedding_dimension'",
	).Scan(&existingDim)

	if err != nil {
		return s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(
				"INSERT OR REPLACE INTO _metadata(key, value) VALUES ('embedding_dimension', ?)",
				fmt.Sprintf("%d", s.dim),
			)
			return err
		})
	}

	if existingDim != s.dim {
		logx.Printf("MEMORY: embedding dimension changed from %d to %d, recreating vec index", existingDim, s.dim)
		return s.db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec("DROP TABLE IF EXISTS vec_memories"); err != nil {
				return err
			}
			if _, err := tx.Exec(fmt.Sprintf(
				"CREATE VIRTUAL TABLE IF NOT EXISTS vec_memories USING vec0(embedding FLOAT[%d] distance_metric=cosine)",
				s.dim,
			)); err != nil {
				return err
			}
			// The vec index was just dropped and recreated empty, so the old
			// 'vec_migration_done' flag (if any) is now stale — without
			// clearing it, initSchema's migration-done check would see "1"
			// from the previous dimension and skip re-running the backfill
			// forever, leaving vec_memories permanently empty and vector
			// search silently returning zero results.
			if _, err := tx.Exec("DELETE FROM _metadata WHERE key = 'vec_migration_done'"); err != nil {
				return err
			}
			_, err := tx.Exec(
				"INSERT OR REPLACE INTO _metadata(key, value) VALUES ('embedding_dimension', ?)",
				fmt.Sprintf("%d", s.dim),
			)
			return err
		})
	}

	return nil
}

func (s *Store) migrateFTS(ctx context.Context) error {
	type row struct {
		id        int64
		content   string
		userMsg   string
		assistMsg string
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, content, user_msg, assist_msg FROM memories
		 WHERE pending_deletion = 0
		   AND id NOT IN (SELECT rowid FROM memories_fts)`)
	if err != nil {
		return err
	}
	var pending []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.content, &r.userMsg, &r.assistMsg); err != nil {
			continue
		}
		pending = append(pending, r)
	}
	rows.Close()

	if len(pending) == 0 {
		return nil
	}

	return s.db.Write(ctx, func(tx *sql.Tx) error {
		for _, r := range pending {
			if _, err := tx.Exec(
				"INSERT INTO memories_fts(rowid, content, user_msg, assist_msg) VALUES (?, ?, ?, ?)",
				r.id, r.content, r.userMsg, r.assistMsg,
			); err != nil {
				return fmt.Errorf("fts insert row %d: %w", r.id, err)
			}
		}
		return nil
	})
}

func (s *Store) migrateEmbeddingsToVec(ctx context.Context) error {
	if !s.useVec {
		return nil
	}

	// The DB runs on a single-connection pool (MaxOpenConns=1). An open rows
	// cursor holds that one connection, so issuing a Write() while the cursor
	// is still open deadlocks: the write's BeginTx can never acquire a
	// connection until the cursor closes, and the cursor doesn't close until
	// the write finishes. The deadlock only resolves when the context deadline
	// fires (~120s), which is exactly the "migrate to vec: context deadline
	// exceeded" stall. Fix: drain all rows into memory and close the cursor
	// BEFORE writing, so the write transaction can grab the connection freely.
	type pendingVec struct {
		id  int64
		vec []float32
	}

	// Only migrate rows not already present in vec_memories. This makes the
	// migration idempotent across restarts (the previous deadlock left the
	// vec_migration_done flag unset, so it re-runs and would otherwise hit a
	// UNIQUE constraint on rows a partial run or live save already inserted).
	// vec0 virtual tables do not honour INSERT OR IGNORE, so we must filter
	// here rather than rely on a conflict clause.
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, embedding FROM memories
		 WHERE embedding IS NOT NULL
		   AND pending_deletion = 0
		   AND id NOT IN (SELECT rowid FROM vec_memories)`)
	if err != nil {
		return err
	}

	var pending []pendingVec
	var skippedDim int
	for rows.Next() {
		var id int64
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			continue
		}
		vec := blobToFloats(blob)
		if len(vec) == 0 {
			continue
		}
		// A dimension mismatch means this row's embedding predates a later
		// embedding-model switch (vec_memories is a fixed-width vec0 table
		// created for the *current* s.dim). vec0 rejects an INSERT whose
		// vector width doesn't match the declared column, and since every
		// row here is written in a single transaction, one such row would
		// abort the whole batch and — because vec_migration_done never gets
		// set on failure — retry and fail identically forever, leaving
		// vec_memories permanently empty. Skip it instead; it's still
		// reachable via FTS keyword search and goSearch's fallback path.
		if len(vec) != s.dim {
			skippedDim++
			continue
		}
		pending = append(pending, pendingVec{id: id, vec: vec})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("memory.migrateEmbeddingsToVec: scan: %w", err)
	}
	rows.Close() // release the single connection before the write

	if skippedDim > 0 {
		logx.Printf("MEMORY: vec migration skipped %d row(s) with a stale embedding dimension", skippedDim)
	}

	if len(pending) == 0 {
		return nil
	}

	return s.db.Write(ctx, func(tx *sql.Tx) error {
		for _, p := range pending {
			jsonVec, err := json.Marshal(p.vec)
			if err != nil {
				logx.Printf("MEMORY: vec migration: marshal row %d: %v", p.id, err)
				continue
			}
			// vec0 ignores INSERT OR IGNORE, so delete any stale row first to
			// stay idempotent even if one slipped past the NOT IN filter.
			if _, err := tx.Exec("DELETE FROM vec_memories WHERE rowid = ?", p.id); err != nil {
				logx.Printf("MEMORY: vec migration: delete stale row %d: %v", p.id, err)
				continue
			}
			if _, err := tx.Exec(
				"INSERT INTO vec_memories(rowid, embedding) VALUES (?, ?)",
				p.id, string(jsonVec),
			); err != nil {
				// A single row failing to insert must not roll back every
				// other row already staged in this transaction.
				logx.Printf("MEMORY: vec migration: insert row %d: %v", p.id, err)
				continue
			}
		}
		return nil
	})
}

const chunkMaxTokens = 300
const chunkOverlapTokens = 50

// duplicateInteractionSimilarity is the cosine an existing turn needs before
// a new one can be a repeat of it (e.g. another "selam" exchange), so
// repeated turns don't pile up and crowd out genuinely distinct memories
// during retrieval. It is only the first gate: "my rent is 8000" is as close
// to "my rent is 5000" as a repeat is, so the words must be the same too
// (sameWords). Below 1 because the vector covers the reply as well, which
// is worded differently each time.
const duplicateInteractionSimilarity = 0.84

// capForEmbedding returns the beginning of text that is safe for one s.embed
// call: the embedding server refuses more than 512 tokens (BUG-H3). Text
// within maxTokens by the usual estimate goes whole. From longer text it takes
// words while they fit into one and a half times that, counting two bytes a
// token, which is on the safe side for Turkish too. A word nobody would write
// (base64, a hash, a language without spaces) can cost a token per byte and is
// counted, and cut, that way.
func capForEmbedding(text string, maxTokens int) string {
	if truncate.EstimateTokens(text) <= maxTokens {
		return text
	}
	budget := maxTokens * 3 / 2
	end := 0
	for {
		i := strings.IndexFunc(text[end:], func(r rune) bool { return !unicode.IsSpace(r) })
		if i < 0 {
			return text[:end]
		}
		from, to := end+i, len(text)
		if j := strings.IndexFunc(text[from:], unicode.IsSpace); j >= 0 {
			to = from + j
		}
		cost := (to-from)/2 + 1
		if to-from > 30 {
			cost = to - from
		}
		if cost > budget {
			if to-from <= 30 {
				return text[:end]
			}
			cut := from + budget
			for cut > from && !utf8.RuneStart(text[cut]) {
				cut--
			}
			return text[:cut]
		}
		budget -= cost
		end = to
	}
}

func (s *Store) SaveInteraction(ctx context.Context, sc Scope, userMsg, assistantMsg string) error {
	return s.saveInteraction(ctx, sc, userMsg, assistantMsg, "conversation")
}

// SaveMail stores an external record without conversational near-duplicate
// suppression. Distinct mails can have identical embeddings (templates, repeated
// invitations); their account/folder/UID identity is carried in userMsg.
func (s *Store) SaveMail(ctx context.Context, sc Scope, userMsg string) error {
	return s.saveInteraction(ctx, sc, userMsg, "", "mail")
}

func (s *Store) saveInteraction(ctx context.Context, sc Scope, userMsg, assistantMsg, source string) error {
	if s.scopeUnavailable(sc) {
		return nil
	}
	chunks := chunkText(userMsg, chunkMaxTokens, chunkOverlapTokens)
	parentUUID := fmt.Sprintf("mem_%d", time.Now().UnixNano())
	totalChunks := len(chunks)

	embedding := true // until the first chunk that gets no vector
	for i, chunk := range chunks {
		var err error
		if embedding, err = s.saveChunk(ctx, sc, chunk, assistantMsg, parentUUID, i, totalChunks, source, embedding); err != nil {
			return fmt.Errorf("memory.SaveInteraction chunk[%d]: %w", i, err)
		}
	}
	return nil
}

// saveChunk stores one chunk of a turn. Without a vector — tryEmbed is false,
// or the embedding model does not answer — the text is saved all the same,
// keyword search finds it, and BackfillEmbeddings adds the vector later. It
// reports whether the embedding model answered.
func (s *Store) saveChunk(ctx context.Context, sc Scope, userChunk, assistantMsg, parentUUID string, chunkIndex, totalChunks int, source string, tryEmbed bool) (embedded bool, err error) {
	projectID := sc.WriteProjectID()
	embedStart := time.Now()
	var embedding []float32
	var embedBlob []byte
	if tryEmbed {
		if embedding, err = s.embedChecked(ctx, turnEmbedText(userChunk, assistantMsg)); err != nil {
			logx.Printf("MEMORY: %v — saved without a vector, embedded later", err)
			embedding = nil
		} else {
			embedBlob = floatsToBlob(embedding)
		}
	}
	embedded = embedding != nil
	embedDur := time.Since(embedStart)
	ctx, cancel := writeCtx(ctx)
	defer cancel()

	// Only single-chunk saves are eligible for dedup. A long message split
	// into multiple chunks (see chunkText) deliberately produces several
	// rows sharing one parentUUID, often with heavy word overlap between
	// consecutive chunks by design (chunkOverlapTokens) — treating those as
	// duplicates of each other would silently drop pieces of a single long
	// message instead of catching a genuinely repeated short turn.
	if totalChunks == 1 && source == "conversation" {
		find := func() (string, error) {
			if embedded {
				return s.findDuplicateInteraction(ctx, embedding, userChunk, ProjectScope(projectID))
			}
			return s.findRepeatByText(ctx, userChunk, assistantMsg, ProjectScope(projectID))
		}
		if dupUUID, err := find(); err != nil {
			logx.Printf("memory: duplicate check failed, saving anyway: %v", err)
		} else if dupUUID != "" {
			// Said again: the memory is as recent as the last time it was said.
			if err := s.touch(ctx, dupUUID); err != nil {
				logx.Printf("memory: refreshing %s: %v", dupUUID, err)
			}
			logx.Printf("MEMORY SAVE SKIPPED: a repeat of %s", dupUUID)
			return embedded, nil
		}
	}

	timestamp := time.Now().UTC().Format(time.RFC3339)
	uuid := parentUUID
	if totalChunks > 1 {
		uuid = fmt.Sprintf("%s_%d", parentUUID, chunkIndex)
	}

	storedAssist := assistantMsg
	content := fmt.Sprintf("[%s] User: %s", timestamp, userChunk)
	if storedAssist != "" {
		content += "\nAssistant: " + storedAssist
	}

	writeStart := time.Now()
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(
			`INSERT INTO memories(uuid, role, content, timestamp, user_msg, assist_msg, embedding,
			                      chunk_index, parent_uuid, total_chunks,
			                      session_id, importance, tags, source, retrieve_count)
             VALUES (?, 'user', ?, ?, ?, ?, ?, ?, ?, ?, ?, 3, '', ?, 0)`,
			uuid, content, timestamp, userChunk, storedAssist, embedBlob, chunkIndex, parentUUID, totalChunks, sc.chatID, source,
		)
		if err != nil {
			return fmt.Errorf("insert memory: %w", err)
		}

		rowID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := s.attachProject(tx, rowID, projectID); err != nil {
			return fmt.Errorf("attach project: %w", err)
		}

		return s.indexRow(tx, rowID, content, userChunk, storedAssist, embedding)
	})
	writeDur := time.Since(writeStart)

	logx.Printf("LATENCY memory.save total_ms=%d embed_ms=%d write_ms=%d dim=%d vec=%v fts=%v chunk=%d/%d",
		(embedDur + writeDur).Milliseconds(),
		embedDur.Milliseconds(),
		writeDur.Milliseconds(),
		s.dim,
		s.useVec,
		s.useFTS,
		chunkIndex+1,
		totalChunks,
	)

	return embedded, err
}

// touch gives a row the current time.
func (s *Store) touch(ctx context.Context, uuid string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE memories SET timestamp = ? WHERE uuid = ?", time.Now().UTC().Format(time.RFC3339), uuid)
		return err
	})
}

// sameWords reports whether two texts say the same thing word for word;
// only case, spacing and punctuation may differ.
func sameWords(a, b string) bool {
	return slices.Equal(memcmd.Words(a), memcmd.Words(b))
}

// findDuplicateInteraction looks for an existing conversation-sourced memory
// that is a repeat of this turn — a near-identical embedding (see
// duplicateInteractionSimilarity) and the same words from the user —
// returning its UUID if found. A turn that differs in one word is a new
// statement, possibly the correction of the old one, and must be kept. Pinned/
// explicit facts (source == "explicit", written by SaveExplicit) are never
// treated as a duplicate target here — SaveExplicit has its own insert path
// entirely and is never skipped or merged by this check, only ordinary chat
// turns saved via SaveInteraction are.
func (s *Store) findDuplicateInteraction(ctx context.Context, embedding []float32, userMsg string, sc Scope) (string, error) {
	// A repeated question is only a duplicate inside its own pool: the same
	// words asked in another project (or in a general chat) must still be kept.
	searchFn := s.goSearch
	if s.useVec && !sc.InProject() {
		searchFn = s.vecSearch
	}
	candidates, err := searchFn(ctx, embedding, 5, duplicateInteractionSimilarity, sc)
	if err != nil {
		return "", err
	}
	for _, c := range candidates {
		if c.Source == "conversation" && sameWords(c.UserMsg, userMsg) {
			return c.ID, nil
		}
	}
	return "", nil
}

// escapeFTSQuery turns a raw natural-language query into an FTS5 MATCH
// expression that finds a row containing ANY of its words, ranked by bm25
// (rarer words score higher, so common filler words don't dominate).
//
// Joining with plain spaces would use FTS5's default AND operator, requiring
// every single word — including "ve"/"biliyor"/"musun" filler — to appear in
// the same row. A multi-topic recall question ("adımı ve doğum günümü ve
// favori rengimi biliyor musun") then matches nothing at all, because no
// memory row contains that literal combination of words, and the FTS
// supplement silently contributes zero candidates to the hybrid RRF merge.
// OR makes each word an independent candidate match instead, which is what a
// keyword-recall pass over a multi-topic question needs.
//
// Longer words also match by their beginning (ftsStem), because Turkish writes
// "my cat's" as one word: "kedimin" must find what was said about "kedim".
func escapeFTSQuery(q string) string {
	words := strings.Fields(q)
	if len(words) == 0 {
		return q
	}
	parts := make([]string, 0, len(words))
	for _, w := range words {
		parts = append(parts, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
		if stem := ftsStem(w); stem != "" {
			parts = append(parts, `"`+stem+`"*`)
		}
	}
	return strings.Join(parts, " OR ")
}

// ftsStem is the part of a word that stays when its ending changes: all but
// the last two letters, at least four and at most six. "" for words of fewer
// than five letters and for anything that is not a plain word.
func ftsStem(w string) string {
	letters := []rune(strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }))
	if len(letters) < 5 {
		return ""
	}
	for _, r := range letters {
		if !unicode.IsLetter(r) {
			return ""
		}
	}
	n := min(max(len(letters)-2, 4), 6)
	for i := 4; i < n; i++ {
		if letters[i] == 'ğ' || letters[i] == 'Ğ' {
			n = i // "köpeğimin" and "köpek" only share "köpe"
		}
	}
	return string(letters[:n])
}

func (s *Store) ftsSearch(ctx context.Context, query string, topK int, sc Scope) ([]MemoryResult, error) {
	scopeSQL, scopeArgs := s.scopeClause(sc, "m.project_id")
	// m.pending_deletion = 0 excludes a consolidation merge's two originals
	// — see vecSearch's identical fix for the full explanation (BUG-H5).
	// Unlike vecSearch's sqlite-vec KNN query, FTS5's MATCH has no fragile
	// virtual-table shape to preserve, so this filters directly in SQL.
	rows, err := s.db.QueryContext(ctx, `
        SELECT m.uuid, m.content, m.timestamp, m.user_msg, m.assist_msg,
               memories_fts.rank,
               m.importance, m.source, m.tags, m.session_id, m.retrieve_count
        FROM memories_fts
        JOIN memories m ON m.id = memories_fts.rowid
        WHERE memories_fts MATCH ? AND m.pending_deletion = 0`+scopeSQL+`
        ORDER BY memories_fts.rank, m.uuid
        LIMIT ?
    `, append(append([]any{escapeFTSQuery(query)}, scopeArgs...), topK)...)
	if err != nil {
		return nil, fmt.Errorf("memory.ftsSearch: %w", err)
	}
	defer rows.Close()

	var results []MemoryResult
	for rows.Next() {
		var uuid, content, timestamp, userMsg, assistMsg string
		var rank float64
		var importance, retrieveCount int
		var source, tags, sessionID string
		if err := rows.Scan(&uuid, &content, &timestamp, &userMsg, &assistMsg, &rank,
			&importance, &source, &tags, &sessionID, &retrieveCount); err != nil {
			continue
		}
		results = append(results, MemoryResult{
			ID:            uuid,
			Content:       content,
			Timestamp:     timestamp,
			UserMsg:       userMsg,
			AssistMsg:     assistMsg,
			MatchType:     "fts",
			Importance:    importance,
			Source:        source,
			Tags:          tags,
			SessionID:     sessionID,
			RetrieveCount: retrieveCount,
		})
	}
	return results, rows.Err()
}

func reciprocalRankFusion(vecResults, ftsResults []MemoryResult, topK int) []MemoryResult {
	const k = 60.0
	scores := make(map[string]float64)
	best := make(map[string]MemoryResult)

	applyRank := func(results []MemoryResult, matchType string) {
		for rank, r := range results {
			scores[r.ID] += 1.0 / (k + float64(rank+1))
			if _, seen := best[r.ID]; !seen {
				r.MatchType = matchType
				best[r.ID] = r
			} else if matchType != best[r.ID].MatchType {
				m := best[r.ID]
				m.MatchType = "hybrid"
				best[r.ID] = m
			}
		}
	}

	applyRank(vecResults, "vector")
	applyRank(ftsResults, "fts")

	return topScoredByRRF(scores, best, topK)
}

// mergeVectorCandidates RRF-fuses any number of vector-search result lists
// (the whole-query search, the optional expand-query variant, and one per
// splitCompoundQuery segment) into a single ranked candidate pool in one
// pass. This deliberately replaces folding the lists together pairwise via
// repeated reciprocalRankFusion calls: each intermediate
// reciprocalRankFusion call truncates its own output back down to topK, so
// a candidate absent from the whole-query search AND an earlier segment
// (e.g. a fact sharing zero words with either) could already be evicted
// before a *later* segment — the one it actually matches well — ever got a
// chance to add it back in.
//
// Each candidate's score is its BEST (max) rank contribution across every
// list, not the sum — deliberately different from reciprocalRankFusion's
// own vec+fts merge, where summing is the correct way to reward a hybrid
// (both-vector-and-keyword) match. Here, summing across segments actively
// works against splitCompoundQuery's whole stated purpose ("a fact only
// needs to beat noise on its own specific topic, not the whole sentence,"
// see that function's doc comment): a candidate that ranks decently in
// *multiple* segments (routine conversational noise sharing common words
// with several segments at once) would out-accumulate a candidate that
// ranks #1 in exactly the one segment it's actually relevant to. Confirmed
// directly: a compound-question fact ranked #1 in its own topic segment's
// search still lost to routine noise under sum-based fusion, because the
// noise had summed contributions from two segments the fact was never
// competitive in at all — switching to max-per-candidate fixed it (see
// TestRecall_CasualFactNotCrowdedOutByRoutineNoise_GoFallback).
func mergeVectorCandidates(topK int, lists ...[]MemoryResult) []MemoryResult {
	const k = 60.0
	scores := make(map[string]float64)
	best := make(map[string]MemoryResult)

	for _, results := range lists {
		for rank, r := range results {
			if s := 1.0 / (k + float64(rank+1)); s > scores[r.ID] {
				scores[r.ID] = s
			}
			if _, seen := best[r.ID]; !seen {
				r.MatchType = "vector"
				best[r.ID] = r
			}
		}
	}

	return topScoredByRRF(scores, best, topK)
}

// topScoredByRRF sorts scores descending and returns the top topK entries
// from best, shared by reciprocalRankFusion and mergeVectorCandidates.
//
// Tiebreaks by ID when scores are exactly equal (common: two candidates
// landing at the identical rank position in the same set of merged lists
// get an identical summed score) — without this, sort.Slice's relative
// order for tied entries falls back to their position in the slice built
// from iterating the scores map, and Go's map iteration order is
// deliberately randomized per process, not per call. The same tied pair
// could then sort either way from one run to the next, silently flipping
// whether a given memory survives a topK cutoff at the tie boundary — a
// real, intermittent CI failure (TestRecall_CasualFactNotCrowdedOutByRoutineNoise),
// not a data race. The tiebreaker makes the result fully deterministic for
// a given input regardless of map iteration order.
func topScoredByRRF(scores map[string]float64, best map[string]MemoryResult, topK int) []MemoryResult {
	type scored struct {
		id    string
		score float64
	}
	ranked := make([]scored, 0, len(scores))
	for id, score := range scores {
		ranked = append(ranked, scored{id, score})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].id < ranked[j].id
	})

	if topK > len(ranked) {
		topK = len(ranked)
	}
	out := make([]MemoryResult, 0, topK)
	for _, s := range ranked[:topK] {
		r := best[s.id]
		r.Similarity = float32(s.score)
		out = append(out, r)
	}
	return out
}

// expandQuery generates a secondary search query for multi-query retrieval.
// For long queries (>7 words), it extracts the first 5 words as a topic anchor.
// Returns "" when no useful expansion is possible.
func expandQuery(q string) string {
	words := strings.Fields(q)
	if len(words) <= 7 {
		return ""
	}
	// Take only the first 5 content words — captures topic without trailing question noise
	return strings.Join(words[:5], " ")
}

// splitCompoundQuery breaks a multi-topic question into individual topic
// segments, splitting on conjunctions and clause punctuation ("ve"/"ile"/
// "and"/","). A single embedding vector for a whole compound sentence like
// "adımı ve doğum günümü ve en sevdiğim rengimi biliyor musun" blends three
// unrelated topics together — against a memory store that has accumulated
// many superficially-similar routine conversational turns (every chat turn
// is saved by default, see internal/app/memory.go's saveMemoryAsync), a
// short, specific fact about only ONE of those topics can rank below far
// more numerous "reasonably close to the whole blended question" noise
// entries and never even make the candidate pool. Splitting gives each
// topic ("adımı", "doğum günümü", "en sevdiğim rengimi") its own query, so a
// fact only needs to beat noise on its own specific topic, not the whole
// sentence. Returns nil when the query doesn't look compound (0 or 1
// segment after splitting) — callers should treat that as "no decomposition
// available" and fall back to the single whole-query search only.
func splitCompoundQuery(q string) []string {
	replacer := strings.NewReplacer(",", " , ", "?", " ", ".", " ", "!", " ")
	normalized := replacer.Replace(q)

	isSeparator := func(w string) bool {
		switch strings.ToLower(w) {
		case ",", "ve", "ile", "and", "&":
			return true
		}
		return false
	}

	var segments []string
	var current []string
	flush := func() {
		if len(current) > 0 {
			segments = append(segments, strings.Join(current, " "))
			current = nil
		}
	}
	for w := range strings.FieldsSeq(normalized) {
		if isSeparator(w) {
			flush()
			continue
		}
		current = append(current, w)
	}
	flush()

	if len(segments) <= 1 {
		return nil
	}
	return segments
}

// recencyFactor returns a multiplier in [0.15, 1] that halves for every
// halfLifeDays of age: a memory exactly one half-life old counts half as
// much toward its retrieval score, two half-lives a quarter, and so on,
// floored at 0.15 so a strongly relevant old memory can still surface.
// halfLifeDays <= 0 disables it (returns 1); an unparseable, zero or future
// timestamp also returns 1 — bad data never penalises.
func recencyFactor(tsRFC3339 string, halfLifeDays int, now time.Time) float32 {
	if halfLifeDays <= 0 || tsRFC3339 == "" {
		return 1
	}
	t, err := time.Parse(time.RFC3339, tsRFC3339)
	if err != nil {
		return 1
	}
	ageDays := now.Sub(t).Hours() / 24
	if ageDays <= 0 {
		return 1
	}
	f := math.Pow(0.5, ageDays/float64(halfLifeDays))
	if f < 0.15 {
		f = 0.15
	}
	return float32(f)
}

func (s *Store) RetrieveContext(ctx context.Context, sc Scope, query string, topK int, minSimilarity float32) ([]MemoryResult, error) {
	if s.scopeUnavailable(sc) {
		return nil, nil
	}
	start := time.Now()

	embedStart := time.Now()
	queryEmbedding, err := s.embed(ctx, capForEmbedding(query, chunkMaxTokens))
	if err != nil {
		return nil, fmt.Errorf("memory.RetrieveContext: embed: %w", err)
	}
	embedDur := time.Since(embedStart)

	if len(queryEmbedding) != s.dim {
		return nil, fmt.Errorf("memory.RetrieveContext: embedding dimension %d != expected %d", len(queryEmbedding), s.dim)
	}

	if topK <= 0 {
		return nil, nil
	}

	candidateK := min(max(topK*5, 20), 100)

	// A project scope always uses the exact in-Go search over that project's own
	// rows: sqlite-vec's KNN cannot be filtered without breaking its query shape,
	// so a small project's few rows could be crowded out of a global top-K by
	// the (much larger) general pool and never come back at all.
	baseSearch := s.goSearch
	if s.useVec && !sc.InProject() {
		baseSearch = s.vecSearch
	}
	vecSearchFn := func(ctx context.Context, emb []float32, k int, minSim float32) ([]MemoryResult, error) {
		return baseSearch(ctx, emb, k, minSim, sc)
	}

	wholeQueryResults, err := vecSearchFn(ctx, queryEmbedding, candidateK, minSimilarity)
	if err != nil {
		return nil, fmt.Errorf("memory.RetrieveContext: vector search: %w", err)
	}

	// Collect every vector-origin candidate list — the whole-query search,
	// the optional expand-query variant, and one per splitCompoundQuery
	// segment — and fuse them in a single pass at the end (mergeVectorCandidates)
	// instead of folding them together pairwise via reciprocalRankFusion.
	// Sequential pairwise fold-and-truncate used to genuinely lose
	// candidates: each intermediate reciprocalRankFusion call truncates its
	// output back down to candidateK, so a candidate excluded from the
	// whole-query search AND an earlier segment (a fact sharing zero words
	// with either) could already be evicted before a *later* segment —
	// the one it actually matches well — ever got a chance to add it back
	// in. Confirmed directly: a compound-question fact ranked #1 in its own
	// topic segment's search still lost to routine noise in the final
	// result, because the noise had already accumulated RRF score across
	// two earlier merge rounds the fact was never part of (see
	// TestRecall_CasualFactNotCrowdedOutByRoutineNoise_GoFallback).
	vectorLists := [][]MemoryResult{wholeQueryResults}

	// Multi-query: if query is long, do a second search with a topic-focused variant.
	if expanded := expandQuery(query); expanded != "" {
		if expEmb, expErr := s.embed(ctx, capForEmbedding(expanded, chunkMaxTokens)); expErr == nil && len(expEmb) == s.dim {
			if expResults, _ := vecSearchFn(ctx, expEmb, candidateK/2, minSimilarity); len(expResults) > 0 {
				vectorLists = append(vectorLists, expResults)
			}
		}
	}

	// Compound-question decomposition: each topic segment gets its own
	// full-budget vector search, so a fact about one topic doesn't have to
	// survive being blended into a single averaged vector for the whole
	// sentence — see splitCompoundQuery's doc comment.
	for _, segment := range splitCompoundQuery(query) {
		segEmb, segErr := s.embed(ctx, capForEmbedding(segment, chunkMaxTokens))
		if segErr != nil || len(segEmb) != s.dim {
			continue
		}
		if segResults, _ := vecSearchFn(ctx, segEmb, candidateK, minSimilarity); len(segResults) > 0 {
			vectorLists = append(vectorLists, segResults)
		}
	}

	vecMemories := mergeVectorCandidates(candidateK, vectorLists...)

	// Assemble the full candidate pool (up to candidateK), NOT already cut to
	// topK: importance + recency weighting below runs on this whole pool so
	// it can change which memories make the final topK, not just reorder the
	// ones that already survived a recency-blind cut (BUG-SCAN9).
	var memories []MemoryResult
	if s.useFTS {
		ftsMemories, ftsErr := s.ftsSearch(ctx, query, candidateK, sc)
		if ftsErr != nil {
			logx.Printf("MEMORY: ftsSearch: %v", ftsErr)
		} else if len(ftsMemories) > 0 {
			memories = reciprocalRankFusion(vecMemories, ftsMemories, candidateK)
			// RRF scores range ~0.008–0.016 (k=60); filter low-confidence matches.
			const minRRFScore = float32(0.008)
			filtered := memories[:0]
			for _, m := range memories {
				if m.Similarity >= minRRFScore {
					filtered = append(filtered, m)
				}
			}
			memories = filtered
		}
	}
	if len(memories) == 0 {
		memories = vecMemories
	}

	// Boost similarity scores based on importance (1–5).
	// importance=1 → ×0.90, importance=3 → ×1.10, importance=5 → ×1.30
	// Then down-weight by age (recencyHalfLifeDays, 0 = off) so a fresh
	// memory outranks a slightly-more-similar stale one — the retrieval set
	// used to be recency-blind, which is part of why it barely moved turn to
	// turn. Re-sort after both since relative order may change.
	now := time.Now()
	for i := range memories {
		imp := memories[i].Importance
		if imp < 1 {
			imp = 1
		} else if imp > 5 {
			imp = 5
		}
		memories[i].Similarity *= float32(0.8 + float64(imp)*0.1)
		memories[i].Similarity *= recencyFactor(memories[i].Timestamp, s.recencyHalfLifeDays, now)
	}
	// Same ID tiebreaker as reciprocalRankFusion, and for the same reason —
	// this slice can carry ties (e.g. two candidates with the exact same
	// RRF score and the exact same importance) whose relative order would
	// otherwise depend on whatever order they happened to arrive in from
	// upstream map-iteration-order-sensitive merges.
	sort.Slice(memories, func(i, j int) bool {
		if memories[i].Similarity != memories[j].Similarity {
			return memories[i].Similarity > memories[j].Similarity
		}
		return memories[i].ID < memories[j].ID
	})

	// Now cut to topK — after importance/recency weighting has had a say in
	// the ordering of the whole candidate pool (BUG-SCAN9).
	if topK < len(memories) {
		memories = memories[:topK]
	}

	if len(memories) > 0 {
		ids := make([]string, len(memories))
		for i, m := range memories {
			ids[i] = m.ID
		}
		logx.GoRecover("memory.Store.incrementRetrieveCounts", func() { s.incrementRetrieveCounts(ids) })
	}

	logx.Printf("LATENCY memory.retrieve total_ms=%d embed_ms=%d top_k=%d returned=%d vec=%v fts=%v",
		time.Since(start).Milliseconds(),
		embedDur.Milliseconds(),
		topK,
		len(memories),
		s.useVec,
		s.useFTS,
	)

	return memories, nil
}

// RetrieveLexicalContext is the embedding-independent recovery path. FTS hits
// retain their own match type and are not presented as cosine measurements.
func (s *Store) RetrieveLexicalContext(ctx context.Context, sc Scope, query string, topK int) ([]MemoryResult, error) {
	if !s.useFTS || topK <= 0 || strings.TrimSpace(query) == "" || s.scopeUnavailable(sc) {
		return nil, nil
	}
	return s.ftsSearch(ctx, query, topK, sc)
}

func (s *Store) vecSearch(ctx context.Context, queryEmbedding []float32, topK int, minSimilarity float32, sc Scope) ([]MemoryResult, error) {
	vecJSON, err := json.Marshal(queryEmbedding)
	if err != nil {
		return nil, fmt.Errorf("memory.vecSearch: marshal: %w", err)
	}

	// Deliberately no secondary sort key here (unlike ftsSearch's `ORDER BY
	// memories_fts.rank, m.uuid` a few lines up): `WHERE embedding MATCH ?
	// AND k = ? ORDER BY distance` is the exact shape sqlite-vec's virtual
	// table pattern-matches to run its optimized KNN scan — confirmed
	// empirically that appending `, m.uuid` here breaks that recognition
	// and silently changes which rows come back (TestRecall_CasualFactNotCrowdedOutByRoutineNoise
	// went from consistently passing to consistently failing locally with
	// vec0 available). Any remaining tie-order non-determinism from this
	// query is handled downstream instead, in reciprocalRankFusion's own ID
	// tiebreaker.
	// pending_deletion is selected (not filtered in the WHERE clause — see
	// the comment above about not touching this query's shape) and checked
	// in the Go loop below, same way minSimilarity already is: consolidation
	// (saveMergedAs) marks a merged pair's two originals pending_deletion=1
	// but leaves their rows/vectors fully intact until PurgePendingDeletions
	// eventually deletes them (up to ~187 days later) — without this check
	// those originals kept resurfacing as near-duplicates of the very
	// merged row that replaced them (BUG-H5).
	// The project is selected (never put in the WHERE clause — that would break
	// the KNN shape described above) and checked in the Go loop, like
	// pending_deletion. Only needed when the scope is narrower than "all".
	projSel := ""
	if s.hasProjectID && !sc.all {
		projSel = ", m.project_id"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.uuid, m.content, m.timestamp, m.user_msg, m.assist_msg, v.distance,
		       m.importance, m.source, m.tags, m.session_id, m.retrieve_count, m.pending_deletion`+projSel+`
		FROM vec_memories v
		JOIN memories m ON m.id = v.rowid
		WHERE v.embedding MATCH ?
		  AND k = ?
		ORDER BY v.distance
	`, string(vecJSON), topK)
	if err != nil {
		return nil, fmt.Errorf("memory.vecSearch: %w", err)
	}
	defer rows.Close()

	var results []MemoryResult
	for rows.Next() {
		var (
			uuid, content, timestamp  string
			userMsg, assistMsg        string
			distance                  float64
			importance, retrieveCount int
			source, tags, sessionID   string
			pendingDeletion           int
			rowProject                string
		)
		dest := []any{&uuid, &content, &timestamp, &userMsg, &assistMsg, &distance,
			&importance, &source, &tags, &sessionID, &retrieveCount, &pendingDeletion}
		if projSel != "" {
			dest = append(dest, &rowProject)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("memory.vecSearch: scan: %w", err)
		}
		if pendingDeletion != 0 {
			continue
		}
		if projSel != "" && !sc.matches(rowProject) {
			continue
		}

		// vec0's cosine distance is 1 - cosine. Return the plain cosine, the
		// scale goSearch uses: a threshold must mean the same whichever of
		// the two ran.
		sim := float32(1.0 - math.Max(0, math.Min(distance, 2)))
		if minSimilarity > 0 && sim < minSimilarity {
			continue
		}

		results = append(results, MemoryResult{
			ID:            uuid,
			Content:       content,
			Similarity:    sim,
			Timestamp:     timestamp,
			UserMsg:       userMsg,
			AssistMsg:     assistMsg,
			Importance:    importance,
			Source:        source,
			Tags:          tags,
			SessionID:     sessionID,
			RetrieveCount: retrieveCount,
		})
	}

	return results, rows.Err()
}

// goSearchMaxCandidateRows bounds how many embedding rows goSearch scores in
// Go when the optional sqlite-vec extension isn't available. Without a cap
// this was a genuinely unbounded full-table scan plus in-process cosine
// similarity over every embedding ever saved — and RetrieveContext calls
// this path up to 5+ times per chat turn (whole-query, expand-query, and
// one call per splitCompoundQuery segment; findDuplicateInteraction adds
// one more per SaveInteraction), so a long-lived install (months of daily
// use) made every single message measurably slower with no ceiling in
// sight (O3). This is a safety valve, not a real ANN index — sqlite-vec is
// the actual fix for exact top-K at real scale; this only keeps the no-vec0
// fallback from growing unbounded. A var (not const) so tests can shrink it
// without inserting tens of thousands of rows to prove the cap works;
// production code must never change it.
var goSearchMaxCandidateRows = 20000

func (s *Store) goSearch(ctx context.Context, queryEmbedding []float32, topK int, minSimilarity float32, sc Scope) ([]MemoryResult, error) {
	scopeSQL, scopeArgs := s.scopeClause(sc, "project_id")
	// pending_deletion = 0 excludes a consolidation merge's two originals
	// (saveMergedAs marks them pending_deletion=1 but leaves the rows
	// intact until PurgePendingDeletions eventually deletes them) — see
	// vecSearch's identical fix for the full explanation (BUG-H5). This is
	// the no-vec0 Go fallback path (unlike vecSearch, no fragile virtual
	// table query shape to worry about), so the filter goes directly in SQL.
	// ORDER BY id DESC LIMIT caps the candidate pool at the most recently
	// saved goSearchMaxCandidateRows memories (see its doc comment) — final
	// result ordering is unaffected, since the loop below re-sorts every
	// scanned candidate by similarity regardless of this scan order.
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, uuid, content, timestamp, user_msg, assist_msg, embedding,
		        importance, source, tags, session_id, retrieve_count
		 FROM memories WHERE embedding IS NOT NULL AND pending_deletion = 0`+scopeSQL+`
		 ORDER BY id DESC LIMIT ?`, append(scopeArgs, goSearchMaxCandidateRows)...)
	if err != nil {
		return nil, fmt.Errorf("memory.goSearch: %w", err)
	}
	defer rows.Close()

	type scored struct {
		uuid          string
		content       string
		ts            string
		userMsg       string
		assistMsg     string
		sim           float32
		importance    int
		source        string
		tags          string
		sessionID     string
		retrieveCount int
	}

	queryNorm := vectorNorm(queryEmbedding)

	var all []scored
	for rows.Next() {
		var id int64
		var uuid, content, timestamp, userMsg, assistMsg string
		var blob []byte
		var importance, retrieveCount int
		var source, tags, sessionID string
		if err := rows.Scan(&id, &uuid, &content, &timestamp, &userMsg, &assistMsg, &blob,
			&importance, &source, &tags, &sessionID, &retrieveCount); err != nil {
			continue
		}

		vec := blobToFloats(blob)
		if len(vec) != s.dim {
			continue
		}

		sim := cosineSimilarityFast(queryEmbedding, queryNorm, vec, vectorNorm(vec))
		if minSimilarity > 0 && sim < minSimilarity {
			continue
		}

		all = append(all, scored{
			uuid:          uuid,
			content:       content,
			ts:            timestamp,
			userMsg:       userMsg,
			assistMsg:     assistMsg,
			sim:           sim,
			importance:    importance,
			source:        source,
			tags:          tags,
			sessionID:     sessionID,
			retrieveCount: retrieveCount,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// ID tiebreak for the same reason as reciprocalRankFusion's (see its
	// comment): a plain `sim >` comparator leaves the relative order of
	// exactly-tied entries dependent on their pre-sort order in `all`,
	// which in turn depends on SQLite's row order for this ORDER-BY-less
	// scan — not something this function should rely on staying stable.
	sort.Slice(all, func(i, j int) bool {
		if all[i].sim != all[j].sim {
			return all[i].sim > all[j].sim
		}
		return all[i].uuid < all[j].uuid
	})

	if topK > len(all) {
		topK = len(all)
	}

	results := make([]MemoryResult, 0, topK)
	for _, s := range all[:topK] {
		results = append(results, MemoryResult{
			ID:            s.uuid,
			Content:       s.content,
			Similarity:    s.sim,
			Timestamp:     s.ts,
			UserMsg:       s.userMsg,
			AssistMsg:     s.assistMsg,
			Importance:    s.importance,
			Source:        s.source,
			Tags:          s.tags,
			SessionID:     s.sessionID,
			RetrieveCount: s.retrieveCount,
		})
	}

	return results, nil
}

// pinnedFactsLimit bounds the pinned facts of one prompt when the caller sets
// no limit of its own (config.Memory.PinnedFactsPerTurn does), and how many
// facts the duplicate passes look at. It is never a limit on which facts can
// be found: ranking always sees all of them.
const pinnedFactsLimit = 75

// pinnedCoreShare: at most one in this many facts of a prompt is there only
// because it is recent, the rest because it fits what was asked.
const pinnedCoreShare = 3

// GetPinnedFacts returns every explicit (importance=5, source="explicit")
// memory, most recent first: the whole of what Memo knows, for screens and
// duplicate checks. A prompt gets GetPinnedFactsRanked's selection.
func (s *Store) GetPinnedFacts(ctx context.Context, sc Scope) ([]MemoryResult, error) {
	facts, err := s.pinnedRows(ctx, sc)
	if err != nil {
		return nil, err
	}
	var out []MemoryResult
	for _, f := range facts {
		f.r.Similarity = 1.0
		out = append(out, f.r)
	}
	return out, nil
}

type pinnedRow struct {
	r   MemoryResult
	vec []float32
}

func (s *Store) pinnedRows(ctx context.Context, sc Scope) ([]pinnedRow, error) {
	if s.scopeUnavailable(sc) {
		return nil, nil
	}
	scopeSQL, scopeArgs := s.scopeClause(sc, "project_id")
	rows, err := s.db.QueryContext(ctx, `
		SELECT uuid, content, timestamp, user_msg, assist_msg,
		       importance, source, tags, session_id, retrieve_count, `+s.projectCol()+`, embedding
		FROM memories
		WHERE source = 'explicit' AND importance = 5 AND pending_deletion = 0`+scopeSQL+`
		ORDER BY timestamp DESC, id DESC`, scopeArgs...)
	if err != nil {
		return nil, fmt.Errorf("memory.pinnedRows: %w", err)
	}
	defer rows.Close()
	var out []pinnedRow
	for rows.Next() {
		var f pinnedRow
		var blob []byte
		if err := rows.Scan(&f.r.ID, &f.r.Content, &f.r.Timestamp, &f.r.UserMsg, &f.r.AssistMsg,
			&f.r.Importance, &f.r.Source, &f.r.Tags, &f.r.SessionID, &f.r.RetrieveCount, &f.r.ProjectID, &blob); err != nil {
			continue
		}
		f.r.MatchType = "pinned"
		f.vec = blobToFloats(blob)
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetPinnedFactsRanked returns at most `limit` pinned facts, the ones that fit
// `query` best out of all of them: by meaning (cosine to the query), helped by
// the words they share with it, because an exact name must win even when the
// embedding model is weak in the person's language. A few of the most recent
// ones are always there, so that a fact just pinned still counts on an
// unrelated next turn. Near-duplicates are collapsed. Similarity is the plain
// cosine, or the share of matching words where there is no vector.
//
// limit <= 0 means pinnedFactsLimit. When the query cannot be embedded, words
// alone decide.
func (s *Store) GetPinnedFactsRanked(ctx context.Context, sc Scope, query string, limit int) ([]MemoryResult, error) {
	return s.rankPinned(ctx, sc, query, limit, true)
}

// GetPinnedFactsByWords is GetPinnedFactsRanked without the embedding model,
// for a caller that already knows it does not answer.
func (s *Store) GetPinnedFactsByWords(ctx context.Context, sc Scope, query string, limit int) ([]MemoryResult, error) {
	return s.rankPinned(ctx, sc, query, limit, false)
}

func (s *Store) rankPinned(ctx context.Context, sc Scope, query string, limit int, useEmbedding bool) ([]MemoryResult, error) {
	if limit <= 0 {
		limit = pinnedFactsLimit
	}
	facts, err := s.pinnedRows(ctx, sc)
	if err != nil || len(facts) == 0 {
		return nil, err
	}

	var queryEmb []float32
	if useEmbedding && strings.TrimSpace(query) != "" {
		if queryEmb, err = s.embedChecked(ctx, query); err != nil {
			logx.Printf("MEMORY: ranking pinned facts by words: %v", err)
			queryEmb = nil
		}
	}
	qNorm := vectorNorm(queryEmb)
	texts := make([]string, len(facts))
	for i := range facts {
		texts[i] = facts[i].r.Content
	}
	words := wordMatch(query, texts)

	type scored struct {
		r     MemoryResult
		score float32
	}
	ranked := make([]scored, len(facts))
	for i, f := range facts {
		f.r.Similarity = words[i]
		score := words[i]
		if len(queryEmb) > 0 && len(f.vec) == len(queryEmb) {
			f.r.Similarity = cosineSimilarityFast(queryEmb, qNorm, f.vec, vectorNorm(f.vec))
			score = f.r.Similarity + words[i]/2
		}
		ranked[i] = scored{f.r, score}
	}

	picked := make([]scored, 0, min(limit, len(ranked)))
	inPicked := make(map[string]struct{}, limit)
	add := func(m scored) {
		if _, dup := inPicked[m.r.ID]; dup {
			return
		}
		for _, p := range picked {
			if NearDuplicateContent(p.r.Content, m.r.Content) {
				return // collapse near-identical pinned facts
			}
		}
		picked = append(picked, m)
		inPicked[m.r.ID] = struct{}{}
	}

	// ranked is still most recent first. In a plain chat the recent ones come
	// from the general pool: a project's newest notes are not news there.
	core := min(3, limit/pinnedCoreShare)
	for _, m := range ranked {
		if core == 0 {
			break
		}
		if sc.all && m.r.ProjectID != "" {
			continue
		}
		add(m)
		core--
	}
	// Equal scores (nothing matched at all) stay in order of recency.
	byScore := slices.Clone(ranked)
	sort.SliceStable(byScore, func(i, j int) bool { return byScore[i].score > byScore[j].score })
	for _, m := range byScore {
		if len(picked) >= limit {
			break
		}
		add(m)
	}

	sort.SliceStable(picked, func(i, j int) bool { return picked[i].score > picked[j].score })
	out := make([]MemoryResult, len(picked))
	for i, p := range picked {
		out[i] = p.r
	}
	return out, nil
}

// wordMatch says how well each text fits query by the words they share, 0 to
// 1. Endings do not matter (memcmd.SameWord), and a word that many of the
// texts have ("user", "the") counts for little.
func wordMatch(query string, texts []string) []float32 {
	out := make([]float32, len(texts))
	need := memcmd.Words(query)
	slices.Sort(need)
	need = slices.Compact(need)
	if len(need) > 64 {
		need = need[:64] // a pasted page; its meaning is what the vector is for
	}
	have := make([][]string, len(texts))
	for i, t := range texts {
		have[i] = memcmd.Words(t)
	}
	total := 0.0
	for _, w := range need {
		var hits []int
		for i := range have {
			if slices.ContainsFunc(have[i], func(x string) bool { return memcmd.SameWord(w, x) }) {
				hits = append(hits, i)
			}
		}
		weight := math.Log(1 + float64(len(texts))/float64(max(len(hits), 1)))
		total += weight
		for _, i := range hits {
			out[i] += float32(weight)
		}
	}
	if total > 0 {
		for i := range out {
			out[i] /= float32(total)
		}
	}
	return out
}

// NearDuplicateContent reports whether two memory contents are near-identical
// — differing only by a timestamp/id prefix, a trailing tense change, or a
// word or two — by normalized word-set overlap (Jaccard >= 0.7, pure-digit
// tokens ignored). It is deliberately lexical and conservative: catching a
// pinned fact that got re-pinned in slightly different words, or a pinned
// fact next to the RAG hit it was extracted from, without the cost of
// embeddings. It does NOT catch semantic paraphrase with different word
// forms — that is what the vector search itself is for.
func NearDuplicateContent(a, b string) bool {
	// If both sides carry numbers and they aren't the same numbers, these are
	// distinct facts even when every word matches — "kira 5000 lira" vs
	// "kira 8000 lira" (BUG-SCAN16). A number on only one side (a leading
	// timestamp/id) does not block: that is the prefix case this function is
	// meant to see through.
	if na, nb := digitTokenSet(a), digitTokenSet(b); len(na) > 0 && len(nb) > 0 && !sameStringSet(na, nb) {
		return false
	}

	ta, tb := contentTokenSet(a), contentTokenSet(b)
	if len(ta) < 2 || len(tb) < 2 {
		return false
	}
	inter := 0
	for w := range ta {
		if _, ok := tb[w]; ok {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return false
	}
	return float64(inter)/float64(union) >= 0.7
}

func contentTokenSet(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if utf8.RuneCountInString(w) < 2 {
			continue
		}
		allDigits := true
		for _, r := range w {
			if !unicode.IsDigit(r) {
				allDigits = false
				break
			}
		}
		if allDigits {
			continue // timestamps, ids — not meaningful content
		}
		out[w] = struct{}{}
	}
	return out
}

// digitTokenSet is contentTokenSet's complement: the pure-digit tokens
// (numbers) it drops. Used by NearDuplicateContent to tell two facts apart
// when they differ only by a number.
func digitTokenSet(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if utf8.RuneCountInString(w) < 1 {
			continue
		}
		allDigits := true
		for _, r := range w {
			if !unicode.IsDigit(r) {
				allDigits = false
				break
			}
		}
		if allDigits {
			out[w] = struct{}{}
		}
	}
	return out
}

func sameStringSet(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

// incrementRetrieveCounts increments retrieve_count for the given memory UUIDs.
// Called asynchronously after a successful retrieval to track usage frequency.
func (s *Store) incrementRetrieveCounts(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.mu.RLock()
	closed := s.closed
	db := s.db
	s.mu.RUnlock()
	if closed || db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(
			"UPDATE memories SET retrieve_count = retrieve_count + 1 WHERE uuid IN ("+placeholders+")",
			args...,
		)
		return err
	}); err != nil {
		logx.Printf("memory: update retrieve_count: %v", err)
	}
}

func (s *Store) DebugSearch(ctx context.Context, query string, topK int) []MemoryResult {
	results, err := s.RetrieveContext(ctx, AllProjects, query, topK, 0)
	if err != nil {
		logx.Printf("DEBUG SEARCH: %v — searching by words", err)
		results, err = s.RetrieveLexicalContext(ctx, AllProjects, query, topK)
		if err != nil {
			logx.Printf("DEBUG SEARCH ERROR: %v", err)
			return nil
		}
	}
	return results
}

func (s *Store) Count() int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var count int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories WHERE pending_deletion = 0").Scan(&count)
	if err != nil {
		return 0
	}
	return count
}

// ClearAll removes every memory for good, recently deleted ones included —
// the only delete that cannot be undone.
func (s *Store) ClearAll() error {
	return s.db.Write(context.Background(), func(tx *sql.Tx) error {
		if s.useVec {
			if _, err := tx.Exec("DELETE FROM vec_memories"); err != nil {
				return err
			}
		}
		if s.useFTS {
			if _, err := tx.Exec("DELETE FROM memories_fts"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("DELETE FROM memories"); err != nil {
			return err
		}
		return nil
	})
}

func (s *Store) ListGobFiles() []MemoryFileInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rows, err := s.db.QueryContext(ctx,
		"SELECT uuid, timestamp, LENGTH(user_msg) + LENGTH(assist_msg) FROM memories WHERE pending_deletion = 0 ORDER BY id DESC LIMIT 100",
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var files []MemoryFileInfo
	for rows.Next() {
		var uuid, ts string
		var sizeBytes int64
		if err := rows.Scan(&uuid, &ts, &sizeBytes); err != nil {
			continue
		}
		files = append(files, MemoryFileInfo{
			Path:     uuid,
			Name:     uuid,
			SizeKB:   (sizeBytes + 1023) / 1024,
			Modified: ts,
		})
	}
	return files
}

// DeleteGobFile soft-deletes one row by uuid.
func (s *Store) DeleteGobFile(relPath string) error {
	n, err := s.retireByUUIDs(context.Background(), []string{relPath}, retirement{reason: ReasonUser, changeID: deleteChangeID()})
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("memory not found: %s", relPath)
	}
	return nil
}

func (s *Store) Stats() models.MemoryStats {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var stats models.MemoryStats
	stats.Dimension = s.dim

	// Single-pass count query — one table scan instead of four round-trips.
	// pinnedChars sums content length for pinned rows only, in the same
	// pass — cheaper than a second query or fetching every pinned row's
	// content into Go just to measure it.
	// Every SUM() is COALESCE-wrapped: on a completely empty table SUM
	// returns SQL NULL regardless of what the CASE expression would
	// produce per-row (there are simply no rows to sum), which used to
	// fail this Scan outright ("converting NULL to int is unsupported")
	// on a fresh install before any memory is ever saved.
	var total, explicit, thisWeek, pending, pinnedChars, unembedded int
	scanErr := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN pending_deletion = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN pending_deletion = 0 AND source = 'explicit' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN pending_deletion = 0 AND julianday('now') - julianday(timestamp) <= 7 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN pending_deletion = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN pending_deletion = 0 AND source = 'explicit' THEN LENGTH(content) ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN pending_deletion = 0 AND (embedding IS NULL OR LENGTH(embedding) = 0) THEN 1 ELSE 0 END), 0)
		FROM memories
	`).Scan(&total, &explicit, &thisWeek, &pending, &pinnedChars, &unembedded)
	if scanErr != nil {
		logx.Printf("MEMORY: stats count query: %v", scanErr)
	}
	stats.Count = total
	stats.ExplicitCount = explicit
	stats.AddedThisWeek = thisWeek
	stats.PendingDeletion = pending
	stats.VecCount = total - unembedded
	stats.Unembedded = unembedded
	// Same len/3 heuristic as truncate.EstimateTokens (applied here to a
	// SQL-computed character sum rather than a Go string, to avoid pulling
	// every pinned row's content into memory just to measure it).
	stats.PinnedTokens = pinnedChars / truncate.CharsPerTokenEstimate

	// Top 5 most-retrieved memories for the analytics panel
	rows, err := s.db.QueryContext(ctx, `
		SELECT uuid, content, timestamp, importance, source, retrieve_count
		FROM memories
		WHERE pending_deletion = 0 AND retrieve_count > 0
		ORDER BY retrieve_count DESC
		LIMIT 5
	`)
	if err != nil {
		logx.Printf("MEMORY: stats top-retrieved query: %v", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var m models.MemoryResult
			if rErr := rows.Scan(&m.ID, &m.Content, &m.Timestamp, &m.Importance, &m.Source, &m.RetrieveCount); rErr != nil {
				logx.Printf("MEMORY: stats top-retrieved scan: %v", rErr)
			} else {
				stats.TopRetrieved = append(stats.TopRetrieved, m)
			}
		}
		if rErr := rows.Err(); rErr != nil {
			logx.Printf("MEMORY: stats top-retrieved iteration: %v", rErr)
		}
	}

	return stats
}

// FilteredSearch returns memories matching a query with optional date and tag filters.
// since: earliest timestamp (zero = no filter). tag: substring match on tags field (empty = no filter).
//
// Strategy: semantic retrieval first, post-filter by date/tag. If the semantic
// pass returns fewer than topK results after filtering (because top-ranked memories
// are all outside the filter window), fall back to a direct SQL-ordered query that
// respects the filters — ensuring recent/tagged memories are not silently dropped.
func (s *Store) FilteredSearch(ctx context.Context, sc Scope, query string, topK int, minSimilarity float32, since time.Time, tag string) ([]MemoryResult, error) {
	results, err := s.RetrieveContext(ctx, sc, query, topK*3, minSimilarity)
	if err != nil {
		return nil, err
	}
	if since.IsZero() && tag == "" {
		if topK < len(results) {
			return results[:topK], nil
		}
		return results, nil
	}

	filtered := make([]MemoryResult, 0, topK)
	for _, r := range results {
		if !since.IsZero() {
			t, parseErr := time.Parse(time.RFC3339, r.Timestamp)
			if parseErr != nil || t.Before(since) {
				continue
			}
		}
		if tag != "" && !strings.Contains(strings.ToLower(r.Tags), strings.ToLower(tag)) {
			continue
		}
		filtered = append(filtered, r)
		if len(filtered) >= topK {
			break
		}
	}

	// Fallback: semantic results were all outside the filter window.
	// Query DB directly so that recent/tagged memories are not silently dropped.
	if len(filtered) < topK {
		sqlResults, sqlErr := s.sqlFilteredFallback(ctx, topK-len(filtered), since, tag, sc)
		if sqlErr != nil {
			logx.Printf("MEMORY: FilteredSearch fallback: %v", sqlErr)
		} else {
			// Append SQL results, deduplicating by UUID.
			seen := make(map[string]struct{}, len(filtered))
			for _, r := range filtered {
				seen[r.ID] = struct{}{}
			}
			for _, r := range sqlResults {
				if _, dup := seen[r.ID]; !dup {
					filtered = append(filtered, r)
				}
			}
		}
	}

	return filtered, nil
}

// RecentSince returns up to limit memories recorded at or after since, most
// recent first — a pure time-window fetch with no query/semantic ranking,
// for callers that want everything in a window (e.g. a periodic self-insight
// digest) rather than top-K by similarity to a search query. Reuses
// FilteredSearch's own SQL fallback path instead of duplicating the query.
func (s *Store) RecentSince(ctx context.Context, sc Scope, since time.Time, limit int) ([]MemoryResult, error) {
	return s.sqlFilteredFallback(ctx, limit, since, "", sc)
}

// sqlFilteredFallback returns up to limit memories that satisfy the since/tag constraints,
// ordered by timestamp descending (most recent first). Used when semantic retrieval
// returns no results within the filter window.
func (s *Store) sqlFilteredFallback(ctx context.Context, limit int, since time.Time, tag string, sc Scope) ([]MemoryResult, error) {
	if s.scopeUnavailable(sc) {
		return nil, nil
	}
	var args []any
	where := "pending_deletion = 0"
	if scopeSQL, scopeArgs := s.scopeClause(sc, "project_id"); scopeSQL != "" {
		where += scopeSQL
		args = append(args, scopeArgs...)
	}
	if !since.IsZero() {
		where += " AND timestamp >= ?"
		args = append(args, since.UTC().Format(time.RFC3339))
	}
	if tag != "" {
		where += " AND LOWER(tags) LIKE ?"
		args = append(args, "%"+strings.ToLower(tag)+"%")
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx,
		"SELECT uuid, content, timestamp, user_msg, assist_msg, importance, source, tags, retrieve_count FROM memories WHERE "+where+" ORDER BY timestamp DESC LIMIT ?",
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemoryResult
	for rows.Next() {
		var r MemoryResult
		if sErr := rows.Scan(&r.ID, &r.Content, &r.Timestamp, &r.UserMsg, &r.AssistMsg, &r.Importance, &r.Source, &r.Tags, &r.RetrieveCount); sErr == nil {
			r.MatchType = "filter"
			r.Similarity = 0.5
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.stopCh != nil {
		close(s.stopCh)
	}
	// Deliberately not nulling s.db here: database.DB's methods (Write/
	// QueryContext/etc.) already handle the closed state gracefully,
	// returning an error instead of panicking. Nulling it previously left a
	// window where a background goroutine (e.g. the FTS/vec migration
	// goroutines started in initSchema, which can run for up to 60-120s)
	// could read s.db as nil if it raced with Close(), causing a genuine
	// nil-pointer panic — observed in practice via `go test -race`.
	return s.db.Close()
}

// Checkpoint forces a WAL checkpoint on the underlying database — see
// database.DB.CheckpointTruncate's doc comment. Callers that need to
// archive/export memory.db (ExportData, cloudsync's periodic backup) use
// this instead of opening their own raw connection to the same file.
func (s *Store) Checkpoint(ctx context.Context) error {
	return s.db.CheckpointTruncate(ctx)
}

func formatMemoryAge(timestamp string) string {
	t, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < 0:
		return "future timestamp"
	case d < 24*time.Hour:
		return "less than 24 hours ago"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d weeks ago", int(d.Hours()/(24*7)))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%d months ago", int(d.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%d years ago", int(d.Hours()/(24*365)))
	}
}

func importanceLabel(imp int) string {
	switch {
	case imp >= 5:
		return "pinned"
	case imp >= 4:
		return "high"
	case imp >= 3:
		return "normal"
	default:
		return "low"
	}
}

func FormatMemoriesForPrompt(memories []MemoryResult) string {
	if len(memories) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n--- RELEVANT MEMORIES ---\n")
	sb.WriteString("Relative days (tomorrow/yesterday/yarın/dün) refer to the source date, not today's clock. For mail use its Date/sent_at, not recorded_at (ingestion). Prefer current calendar event dates; if the source date is unknown, do not guess. If two memories contradict each other, the one with the later recorded_at is current.\n")
	for i, m := range memories {
		age := formatMemoryAge(m.Timestamp)
		imp := importanceLabel(m.Importance)
		src := m.Source
		if src == "" {
			src = "conversation"
		}
		meta := fmt.Sprintf("relevance=%.0f%% | importance=%s | source=%s", m.Similarity*100, imp, src)
		if stamp, err := time.Parse(time.RFC3339, m.Timestamp); err == nil {
			meta += " | recorded_at=" + stamp.Format(time.RFC3339)
		} else {
			meta += " | recorded_at=unknown"
		}
		if age != "" {
			meta += " | " + age
		}
		content := m.Content
		if m.Source == "mail" {
			content = autonomy.WrapUntrustedExternalMessage("", "mail", content)
		}
		fmt.Fprintf(&sb, "[Memory %d | %s]\n%s\n\n", i+1, meta, content)
	}
	sb.WriteString("--- END MEMORIES ---\n")
	return sb.String()
}

func FormatMemoriesUserOnly(memories []MemoryResult) string {
	if len(memories) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n--- RELEVANT MEMORIES ---\n")
	sb.WriteString("Relative days (tomorrow/yesterday/yarın/dün) refer to the source date, not today's clock. For mail use its Date/sent_at, not recorded_at (ingestion). Prefer current calendar event dates; if the source date is unknown, do not guess. If two memories contradict each other, the one with the later recorded_at is current.\n")
	for i, m := range memories {
		age := formatMemoryAge(m.Timestamp)
		imp := importanceLabel(m.Importance)
		src := m.Source
		if src == "" {
			src = "conversation"
		}
		meta := fmt.Sprintf("relevance=%.0f%% | importance=%s | source=%s", m.Similarity*100, imp, src)
		if stamp, err := time.Parse(time.RFC3339, m.Timestamp); err == nil {
			meta += " | recorded_at=" + stamp.Format(time.RFC3339)
		} else {
			meta += " | recorded_at=unknown"
		}
		if age != "" {
			meta += " | " + age
		}
		// Prefer the verbatim user_msg column — the raw user text is stored
		// there precisely so we don't have to parse it back out of the
		// formatted "[ts] User: …\nAssistant: …" content, which breaks when
		// the user's own message contains a line starting with "Assistant:"
		// (a pasted transcript, a prompt they're asking about) — BUG-SCAN14.
		userText := m.UserMsg
		if userText == "" {
			userText = stripAssistantReply(m.Content)
		}
		if m.Source == "mail" {
			userText = autonomy.WrapUntrustedExternalMessage("", "mail", userText)
		}
		fmt.Fprintf(&sb, "[Memory %d | %s]\n%s\n\n", i+1, meta, userText)
	}
	sb.WriteString("--- END MEMORIES ---\n")
	return sb.String()
}

// SaveExplicit saves content as a pinned fact.
func (s *Store) SaveExplicit(ctx context.Context, sc Scope, content, tags string) error {
	_, _, err := s.saveExplicit(ctx, sc, content, tags, "", false)
	return err
}

// ReplacePinned saves content as a pinned fact that takes the place of the
// one with oldUUID: the new one is saved in the same pool and the old one is
// marked replaced in the same step, still visible and restorable under
// "Recently deleted". byPerson says a person asked for exactly this; without
// it a fact the person wrote or edited is never replaced — the new one is
// then saved next to it. replaced reports which of the two happened. Empty
// tags keep the old fact's.
func (s *Store) ReplacePinned(ctx context.Context, sc Scope, oldUUID, content, tags string, byPerson bool) (replaced bool, err error) {
	_, replaced, err = s.saveExplicit(ctx, sc, content, tags, oldUUID, byPerson)
	return replaced, err
}

// LearnFact pins a fact Memo picked up itself, in the place of oldUUID when
// that is a fact Memo wrote too (see ReplacePinned; "" replaces nothing). It
// returns the new fact's uuid, with which UndoLearned takes it back.
func (s *Store) LearnFact(ctx context.Context, sc Scope, content, oldUUID string) (uuid string, replaced bool, err error) {
	return s.saveExplicit(ctx, sc, content, TagLearned, oldUUID, false)
}

func (s *Store) saveExplicit(ctx context.Context, sc Scope, content, tags, oldUUID string, byPerson bool) (uuid string, replaced bool, err error) {
	if s.scopeUnavailable(sc) {
		return "", false, fmt.Errorf("memory.SaveExplicit: project memory is unavailable")
	}
	projectID := sc.WriteProjectID()
	timestamp := time.Now().UTC().Format(time.RFC3339)
	uuid = fmt.Sprintf("explicit_%d", time.Now().UnixNano())

	// Without an embedding the fact is still saved — the same choice
	// saveMergedAs makes. An explicit memory is a pinned fact, and pinned
	// facts reach a turn through GetPinnedFactsRanked, which goes by the
	// words when it can't embed; keyword (FTS) search finds
	// it too. Refusing the save instead (what this did) meant a user with
	// only cloud providers and no local embedding model could not save a
	// single "remember this" — the request failed with a raw
	// "connection refused" to a local server they never set up (found live).
	var embedding []float32
	var embedBlob []byte
	if emb, err := s.embedChecked(ctx, content); err != nil {
		logx.Printf("MEMORY: SaveExplicit (uuid=%s): %v — saved without a vector (word and keyword search still find it)", uuid, err)
	} else {
		embedding = emb
		embedBlob = floatsToBlob(emb)
	}
	ctx, cancel := writeCtx(ctx)
	defer cancel()
	took := false // the old fact's place
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		took = false
		var oldID int64
		tags := tags
		if oldUUID != "" {
			var oldTags string
			var edited bool
			err := tx.QueryRow(`SELECT id, tags, user_edited FROM memories
				WHERE uuid = ? AND source = 'explicit' AND pending_deletion = 0`, oldUUID).Scan(&oldID, &oldTags, &edited)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("read the replaced fact: %w", err)
			}
			took = err == nil && (byPerson || machineMade(oldTags, edited))
			if took && tags == "" {
				tags = oldTags
			}
		}
		res, err := tx.Exec(
			`INSERT INTO memories(uuid, role, content, timestamp, user_msg, assist_msg, embedding,
			                      chunk_index, parent_uuid, total_chunks,
			                      session_id, importance, tags, source, retrieve_count)
			 VALUES (?, 'user', ?, ?, ?, '', ?, 0, ?, 1, ?, 5, ?, 'explicit', 0)`,
			uuid, content, timestamp, content, embedBlob, uuid, sc.chatID, tags,
		)
		if err != nil {
			return fmt.Errorf("insert explicit memory: %w", err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := s.attachProject(tx, rowID, projectID); err != nil {
			return fmt.Errorf("attach project: %w", err)
		}
		if s.useVec && embedding != nil {
			vecJSON, _ := json.Marshal(embedding)
			if _, err := tx.Exec("INSERT INTO vec_memories(rowid, embedding) VALUES (?, ?)", rowID, string(vecJSON)); err != nil {
				return fmt.Errorf("insert vec: %w", err)
			}
		}
		if s.useFTS {
			if _, err := tx.Exec("INSERT INTO memories_fts(rowid, content, user_msg, assist_msg) VALUES (?, ?, ?, '')", rowID, content, content); err != nil {
				return fmt.Errorf("insert fts: %w", err)
			}
		}
		if !took {
			return nil
		}
		if s.hasProjectID {
			if _, err := tx.Exec("UPDATE memories SET project_id = (SELECT project_id FROM memories WHERE id = ?) WHERE id = ?", oldID, rowID); err != nil {
				return err
			}
		}
		if sc.chatID == "" {
			if err := inheritChat(tx, rowID, []int64{oldID}); err != nil {
				return err
			}
		}
		if byPerson {
			if _, err := tx.Exec("UPDATE memories SET user_edited = 1 WHERE id = ?", rowID); err != nil {
				return err
			}
		}
		_, err = s.retireRows(tx, []int64{oldID}, retirement{reason: ReasonReplaced, replacedBy: uuid, changeID: "replace_" + uuid})
		return err
	})
	if err != nil {
		return "", false, err
	}
	return uuid, took, nil
}

// DeleteByUUIDs deletes exactly the rows named by uuids — the
// Settings > Memory tab's checkbox-based deletion, for both pinned facts
// and plain conversation history. Deliberately exact-match on the unique
// `uuid` column (see initSchema): a text pattern can match rows the caller
// never selected (a fact whose wording happens to contain another fact's
// text). The Settings UI always has the exact uuid of every row it displays,
// so there is no reason to accept anything looser here.
// Unknown/already-gone uuids are silently skipped (not an error), so a
// stale selection from a since-refreshed list can't fail the whole batch.
// The rows can be restored for DeletedKeepDays (lifecycle.go).
func (s *Store) DeleteByUUIDs(ctx context.Context, uuids []string) (int, error) {
	n, err := s.retireByUUIDs(ctx, uuids, retirement{reason: ReasonUser, changeID: deleteChangeID()})
	if err != nil {
		return 0, fmt.Errorf("memory.DeleteByUUIDs: %w", err)
	}
	return n, nil
}

// ListConversationMemories returns a timestamp-descending page of
// non-pinned (source != 'explicit') memories — the Settings > Memory tab's
// browsable conversation-history list, GetPinnedFacts' counterpart for the
// other half of the store. total is the full matching count (ignoring
// limit/offset) so the UI can show "showing X of Y" / decide whether a
// "load more" makes sense, computed in the same query via COUNT(*) OVER()
// rather than a second round-trip.
func (s *Store) ListConversationMemories(ctx context.Context, limit, offset int) ([]MemoryResult, int, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT uuid, content, timestamp, user_msg, assist_msg,
		       importance, source, tags, session_id, retrieve_count, `+s.projectCol()+`,
		       COUNT(*) OVER() AS total
		FROM memories
		WHERE source != 'explicit' AND pending_deletion = 0
		ORDER BY timestamp DESC
		LIMIT ? OFFSET ?
	`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("memory.ListConversationMemories: %w", err)
	}
	defer rows.Close()

	var out []MemoryResult
	total := 0
	for rows.Next() {
		var r MemoryResult
		if err := rows.Scan(&r.ID, &r.Content, &r.Timestamp, &r.UserMsg, &r.AssistMsg,
			&r.Importance, &r.Source, &r.Tags, &r.SessionID, &r.RetrieveCount, &r.ProjectID, &total); err != nil {
			continue
		}
		r.MatchType = "conversation"
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (s *Store) MarkStaleForDeletion(ctx context.Context) (int, error) {
	marked := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(`
			SELECT id FROM memories
			WHERE pending_deletion = 0
			  AND source != 'explicit'
			  AND importance <= 2
			  AND retrieve_count = 0
			  AND julianday('now') - julianday(timestamp) > 180
		`)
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
		rows.Close()
		marked, err = s.retireRows(tx, ids, retirement{reason: ReasonStale})
		return err
	})
	if err != nil {
		return 0, err
	}
	return marked, nil
}

func (s *Store) applyImportanceRules() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if marked, err := s.MarkStaleForDeletion(ctx); err != nil {
		logx.Printf("MEMORY: MarkStaleForDeletion: %v", err)
	} else if marked > 0 {
		logx.Printf("MEMORY: marked %d stale memories for deletion", marked)
	}
	if purged, err := s.PurgePendingDeletions(ctx); err != nil {
		logx.Printf("MEMORY: PurgePendingDeletions: %v", err)
	} else if purged > 0 {
		logx.Printf("MEMORY: purged %d pending-deletion memories", purged)
	}

	s.mu.RLock()
	fn := s.consolidateFn
	s.mu.RUnlock()
	if fn != nil {
		cCtx, cCancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cCancel()
		s.runConsolidation(cCtx, fn)

		pCtx, pCancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer pCancel()
		s.runPinnedConsolidation(pCtx, fn)
	}
	// Dream (runDream) is deliberately NOT run from here — unlike
	// consolidation above, it has its own user-configurable schedule
	// (DreamInitialDelayMinutes/DreamIntervalHours), independent of this
	// loop's fixed 24h cadence. See runDreamScheduler.
}

// MergeCandidate holds a pair of memories that are similar enough to merge.
type MergeCandidate struct {
	ID1        int64
	ID2        int64
	Content1   string
	Content2   string
	Similarity float32
}

const (
	consolidateSimilarityThreshold = float32(0.92)
	consolidateSampleSize          = 200
	consolidateMaxPairs            = 5

	// pinnedConsolidateMaxPairs is deliberately smaller than
	// consolidateMaxPairs: each pair costs one mergeMemoriesLLM call, which
	// on a local-model setup competes with real chat for llama-server's
	// single inference slot (--parallel 1, see AGENTS.md's Memory / Vector
	// Store notes on extractAndPinFacts) — keeping this small bounds how
	// much extra background load runPinnedConsolidation can add per day.
	pinnedConsolidateMaxPairs = 3

	// dreamThreshold gates runDream: below this many facts written by Memo
	// itself, there is nothing worth tidying yet. Deliberately well under
	// pinnedFactsLimit (75), the most Dream looks at in one pass.
	dreamThreshold = 40
)

// Mail records are excluded too: merging would erase their external source
// boundary and forward raw third-party content to a background model.
// FindMergeCandidates returns up to limit pairs of memories whose embeddings
// have cosine similarity ≥ 0.92. It samples the consolidateSampleSize most
// recent non-deleted memories to keep the O(n²) scan fast.
//
// source='explicit' (pinned facts, see GetPinnedFacts) is excluded from the
// candidate pool, not just 'merged': saveMerged writes the merge result with
// source='merged'/importance=4, so merging two pinned facts together would
// silently un-pin the result — GetPinnedFacts' WHERE clause would no longer
// match it. Pinned facts are meant to be a small, deliberately-curated set;
// this consolidation pass exists for the much larger general conversational
// pool, not for that set — see FindPinnedMergeCandidates for the pinned set's
// own, separate dedup path that keeps the merge result pinned.
func (s *Store) FindMergeCandidates(ctx context.Context, limit int) ([]MergeCandidate, error) {
	return s.findMergeCandidates(ctx, `
		SELECT id, content, embedding, tags, user_edited
		FROM memories
		WHERE embedding IS NOT NULL
		  AND pending_deletion = 0
		  AND source NOT IN ('merged', 'explicit', 'mail')`+s.generalOnlySQL()+`
		ORDER BY timestamp DESC
		LIMIT ?
	`, consolidateSampleSize, limit, nil)
}

// FindPinnedMergeCandidates is FindMergeCandidates' counterpart for the
// pinned-facts pool (source='explicit', importance=5) — the set
// FindMergeCandidates itself deliberately excludes. Its sample size is
// pinnedFactsLimit rather than consolidateSampleSize: new duplicates are among
// the most recent facts, and this pass runs every day. Results must be
// saved via savePinnedMerged, not saveMerged, or the merge would silently
// un-pin the fact (the exact bug this split was built to keep impossible).
// Only facts Memo wrote itself are eligible (machineMade): what a person
// saved, edited or marked as a rule is never merged.
func (s *Store) FindPinnedMergeCandidates(ctx context.Context, limit int) ([]MergeCandidate, error) {
	return s.findMergeCandidates(ctx, `
		SELECT id, content, embedding, tags, user_edited
		FROM memories
		WHERE embedding IS NOT NULL
		  AND pending_deletion = 0
		  AND source = 'explicit'
		  AND importance = 5`+s.generalOnlySQL()+`
		ORDER BY timestamp DESC
		LIMIT ?
	`, pinnedFactsLimit, limit, machineMade)
}

// findMergeCandidates runs query (expected to select id, content, embedding,
// tags, user_edited and take a single sample-size LIMIT parameter), keeps the
// rows eligible accepts (nil = all), then pairs up mergeable results
// whose embeddings have cosine similarity ≥ consolidateSimilarityThreshold,
// returning up to limit pairs ranked by similarity descending. Shared by
// FindMergeCandidates and FindPinnedMergeCandidates — the two differ only in
// which rows are eligible, never in how pairing/ranking works.
func (s *Store) findMergeCandidates(ctx context.Context, query string, sampleSize, limit int, eligible func(tags string, userEdited bool) bool) ([]MergeCandidate, error) {
	rows, err := s.db.QueryContext(ctx, query, sampleSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type item struct {
		id      int64
		content string
		vec     []float32
		norm    float64
	}

	var items []item
	for rows.Next() {
		var it item
		var blob []byte
		var tags string
		var edited bool
		if err := rows.Scan(&it.id, &it.content, &blob, &tags, &edited); err != nil {
			continue
		}
		if eligible != nil && !eligible(tags, edited) {
			continue
		}
		it.vec = blobToFloats(blob)
		if len(it.vec) == 0 {
			continue
		}
		var n float64
		for _, v := range it.vec {
			n += float64(v) * float64(v)
		}
		it.norm = math.Sqrt(n)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	type pair struct {
		i, j int
		sim  float32
	}
	var pairs []pair
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			sim := cosineSimilarityFast(items[i].vec, items[i].norm, items[j].vec, items[j].norm)
			if sim >= consolidateSimilarityThreshold && mergeable(items[i].content, items[j].content) {
				pairs = append(pairs, pair{i, j, sim})
			}
		}
	}
	sort.Slice(pairs, func(a, b int) bool { return pairs[a].sim > pairs[b].sim })

	used := make(map[int]bool)
	var result []MergeCandidate
	for _, p := range pairs {
		if len(result) >= limit {
			break
		}
		if used[p.i] || used[p.j] {
			continue
		}
		used[p.i] = true
		used[p.j] = true
		result = append(result, MergeCandidate{
			ID1:        items[p.i].id,
			ID2:        items[p.j].id,
			Content1:   items[p.i].content,
			Content2:   items[p.j].content,
			Similarity: p.sim,
		})
	}
	return result, nil
}

// saveMerged inserts the merged content as a new memory (source='merged') and
// marks the two originals as pending_deletion in a single transaction.
func (s *Store) saveMerged(ctx context.Context, content string, id1, id2 int64) error {
	return s.saveMergedAs(ctx, content, id1, id2, "merged", "merged", "merged", 4)
}

// savePinnedMerged is saveMerged's counterpart for FindPinnedMergeCandidates'
// results: the merge result keeps source='explicit'/importance=5, so it
// still matches GetPinnedFacts' WHERE clause — a merge here must never
// silently un-pin a fact the way running it through plain saveMerged would.
func (s *Store) savePinnedMerged(ctx context.Context, content string, id1, id2 int64) error {
	return s.saveMergedAs(ctx, content, id1, id2, "pinned_merged", "dream", "explicit", 5)
}

// saveMergedAs is saveMerged/savePinnedMerged's shared implementation —
// identical insert/embed/link-cleanup logic, differing only in the new row's
// uuid prefix, tag, source, and importance.
func (s *Store) saveMergedAs(ctx context.Context, content string, id1, id2 int64, uuidPrefix, tag, source string, importance int) error {
	uuid := fmt.Sprintf("%s_%d", uuidPrefix, time.Now().UnixNano())

	var embedBlob []byte
	var embedding []float32
	if emb, err := s.embed(ctx, content); err != nil {
		logx.Printf("MEMORY: saveMergedAs embed failed (uuid=%s): %v — merged memory will be saved without a vector and will not surface in similarity search", uuid, err)
	} else if len(emb) != s.dim {
		logx.Printf("MEMORY: saveMergedAs embed dimension mismatch (uuid=%s): got %d, want %d — merged memory will be saved without a vector and will not surface in similarity search", uuid, len(emb), s.dim)
	} else {
		embedding = emb
		embedBlob = floatsToBlob(emb)
	}

	return s.db.Write(ctx, func(tx *sql.Tx) error {
		// As recent as the newer of the two: merging is not news. And if one
		// of them was deleted while the model was thinking, the merged text
		// must not bring it back.
		var live int
		var timestamp string
		if err := tx.QueryRow("SELECT COUNT(*), COALESCE(MAX(timestamp), '') FROM memories WHERE id IN (?, ?) AND pending_deletion = 0", id1, id2).Scan(&live, &timestamp); err != nil {
			return err
		}
		if live != 2 {
			return fmt.Errorf("a memory of the pair is gone")
		}
		res, err := tx.Exec(
			`INSERT INTO memories(uuid, role, content, timestamp, user_msg, assist_msg, embedding,
			                      chunk_index, parent_uuid, total_chunks,
			                      session_id, importance, tags, source, retrieve_count)
			 VALUES (?, 'user', ?, ?, ?, '', ?, 0, ?, 1, '', ?, ?, ?, 0)`,
			uuid, content, timestamp, content, embedBlob, uuid, importance, tag, source,
		)
		if err != nil {
			return err
		}
		rowID, _ := res.LastInsertId()
		if err := inheritChat(tx, rowID, []int64{id1, id2}); err != nil {
			return err
		}
		if embedding != nil && s.useVec {
			vecJSON, _ := json.Marshal(embedding)
			if _, err := tx.Exec("INSERT INTO vec_memories(rowid, embedding) VALUES (?, ?)", rowID, string(vecJSON)); err != nil {
				logx.Printf("MEMORY: saveMergedAs vec insert: %v", err)
			}
		}
		if s.useFTS {
			if _, err := tx.Exec(
				"INSERT INTO memories_fts(rowid, content, user_msg, assist_msg) VALUES (?, ?, ?, '')",
				rowID, content, content,
			); err != nil {
				logx.Printf("MEMORY: saveMergedAs fts insert: %v", err)
			}
		}
		_, err = s.retireRows(tx, []int64{id1, id2}, retirement{reason: ReasonMerged, replacedBy: uuid, changeID: "merge_" + uuid})
		return err
	})
}

func (s *Store) runConsolidation(ctx context.Context, fn ConsolidationFunc) {
	s.runConsolidationWith(ctx, fn, s.FindMergeCandidates, s.saveMerged, consolidateMaxPairs, "consolidation")
}

// runPinnedConsolidation is runConsolidation's counterpart for the pinned
// facts pool — dedups near-duplicate pinned facts (e.g. auto-extraction
// pinning the same durable fact twice, worded differently, on separate
// occasions) while keeping the merge result pinned, so near-duplicates do not
// compete for the few places a prompt has.
func (s *Store) runPinnedConsolidation(ctx context.Context, fn ConsolidationFunc) {
	s.runConsolidationWith(ctx, fn, s.FindPinnedMergeCandidates, s.savePinnedMerged, pinnedConsolidateMaxPairs, "pinned consolidation")
}

// runConsolidationWith is runConsolidation/runPinnedConsolidation's shared
// implementation: find candidates, ask fn to merge each pair's content, and
// save. find and save are swapped between the two pools so a pinned-fact
// merge can never take the general pool's un-pinning save path.
func (s *Store) runConsolidationWith(
	ctx context.Context,
	fn ConsolidationFunc,
	find func(context.Context, int) ([]MergeCandidate, error),
	save func(context.Context, string, int64, int64) error,
	maxPairs int,
	label string,
) {
	candidates, err := find(ctx, maxPairs)
	if err != nil {
		logx.Printf("MEMORY: %s scan: %v", label, err)
		return
	}
	if len(candidates) == 0 {
		return
	}
	logx.Printf("MEMORY: %s: %d pair(s)", label, len(candidates))
	for _, c := range candidates {
		mergeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		merged, err := fn(mergeCtx, c.Content1, c.Content2)
		cancel()
		if err != nil {
			logx.Printf("MEMORY: %s LLM: %v", label, err)
			continue
		}
		merged = strings.TrimSpace(merged)
		if !keepsDetail([]string{mergeText(c.Content1), mergeText(c.Content2)}, merged) {
			logx.Printf("MEMORY: %s: the merged text would lose something, skipped", label)
			continue
		}
		saveCtx, saveCancel := context.WithTimeout(ctx, 15*time.Second)
		if err := save(saveCtx, merged, c.ID1, c.ID2); err != nil {
			logx.Printf("MEMORY: %s save: %v", label, err)
		} else {
			logx.Printf("MEMORY: %s merged pair (sim=%.2f)", label, c.Similarity)
		}
		saveCancel()
	}
}

func (s *Store) runImportanceDecay() {
	// Recovered per-call, not once around the whole loop: a panic on one
	// day's pass must not permanently disable stale-memory cleanup and
	// consolidation for the rest of the process's life (this only runs once
	// every 24h, so losing the loop silently could go unnoticed a long time).
	runOnce := func() {
		defer logx.Recover("memory.Store.runImportanceDecay/applyImportanceRules")
		s.applyImportanceRules()
	}

	select {
	case <-time.After(5 * time.Minute):
	case <-s.stopCh:
		return
	}
	runOnce()
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			runOnce()
		case <-s.stopCh:
			return
		}
	}
}

// runDreamScheduler is Dream's own loop, deliberately separate from
// runImportanceDecay above even though the shape is the same (a warmup
// delay, then a repeating interval) — that loop's 24h cadence is fixed and
// shared with unrelated cleanup/consolidation work; Dream's timing is
// user-configurable (Settings), so it needs its own independent goroutine
// that can't be affected by, or accidentally coupled to, the other one's
// schedule.
//
// s.dreamSettings is read fresh at the top of every loop iteration (both at
// warmup and after each interval), not just once at startup — this is what
// lets a settings change take effect without restarting the goroutine: it
// simply applies from the next scheduled check onward. It does not shorten
// a wait already in progress — RunDreamNow (the Settings tab's manual
// "run now" button) exists for that.
func (s *Store) runDreamScheduler() {
	getSettings := s.dreamSettings
	if getSettings == nil {
		return
	}

	initialDelay, _, _ := getSettings()
	select {
	case <-time.After(initialDelay):
	case <-s.stopCh:
		return
	}

	for {
		_, interval, enabled := getSettings()
		if enabled {
			func() {
				defer logx.Recover("memory.Store.runDreamScheduler/runDream")
				s.mu.RLock()
				fn := s.dreamFn
				s.mu.RUnlock()
				if fn == nil {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				s.runDream(ctx, fn)
			}()
		}
		if interval <= 0 {
			interval = 24 * time.Hour
		}
		select {
		case <-time.After(interval):
		case <-s.stopCh:
			return
		}
	}
}

// ExportMemory is the JSON schema for a single exported memory entry.
type ExportMemory struct {
	UUID       string `json:"uuid"`
	Content    string `json:"content"`
	Timestamp  string `json:"timestamp"`
	UserMsg    string `json:"user_msg"`
	AssistMsg  string `json:"assist_msg"`
	Importance int    `json:"importance"`
	Tags       string `json:"tags"`
	Source     string `json:"source"`
	// ProjectID files the memory under a project; empty = general pool.
	ProjectID string `json:"project_id,omitempty"`
	// UserEdited keeps a fact the person changed safe from Memo's own
	// tidying after an import, too.
	UserEdited bool `json:"user_edited,omitempty"`
}

// ExportPayload is the top-level envelope for memory export/import.
type ExportPayload struct {
	Version    int            `json:"version"`
	ExportedAt string         `json:"exported_at"`
	Memories   []ExportMemory `json:"memories"`
}

func (s *Store) Export(ctx context.Context) ([]byte, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT uuid, content, timestamp, user_msg, assist_msg, importance, tags, source, `+s.projectCol()+`, user_edited
		FROM memories
		WHERE pending_deletion = 0
		ORDER BY timestamp
	`)
	if err != nil {
		return nil, fmt.Errorf("memory.Export: query: %w", err)
	}
	defer rows.Close()
	var memories []ExportMemory
	for rows.Next() {
		var m ExportMemory
		if err := rows.Scan(&m.UUID, &m.Content, &m.Timestamp, &m.UserMsg, &m.AssistMsg, &m.Importance, &m.Tags, &m.Source, &m.ProjectID, &m.UserEdited); err != nil {
			continue
		}
		memories = append(memories, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	payload := ExportPayload{
		Version:    2,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Memories:   memories,
	}
	return json.Marshal(payload)
}

// ImportResult says what became of the memories of an imported file.
type ImportResult struct {
	Added   int `json:"added"`
	Skipped int `json:"skipped"` // already here
	Failed  int `json:"failed"`  // not a usable entry
}

// ErrNotAnExport: the file to import is not a memory export.
var ErrNotAnExport = errors.New("this file is not a memory export of Memo")

const importBatch = 200

// Import adds the memories of an Export file. One that is here already is
// left as it is; one that was deleted lately comes back. The rows go in with
// their text and keyword index only, so a large file takes seconds and needs
// no embedding model; the vectors follow in the background.
func (s *Store) Import(ctx context.Context, data []byte) (ImportResult, error) {
	var payload ExportPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version == 0 {
		return ImportResult{}, ErrNotAnExport
	}
	var res ImportResult
	stamp := time.Now().UnixNano()
	for start := 0; start < len(payload.Memories); start += importBatch {
		batch := payload.Memories[start:min(start+importBatch, len(payload.Memories))]
		var part ImportResult
		err := s.db.Write(ctx, func(tx *sql.Tx) error {
			part = ImportResult{}
			for i, m := range batch {
				if m.UUID == "" {
					m.UUID = fmt.Sprintf("import_%d_%d", stamp, start+i)
				}
				added, ok, err := s.importRow(tx, m)
				switch {
				case err != nil:
					return err
				case !ok:
					part.Failed++
				case added:
					part.Added++
				default:
					part.Skipped++
				}
			}
			return nil
		})
		if err != nil {
			return res, fmt.Errorf("memory.Import: %w", err)
		}
		res.Added += part.Added
		res.Skipped += part.Skipped
		res.Failed += part.Failed
	}
	if res.Added > 0 {
		s.KickBackfill()
	}
	return res, nil
}

// importRow writes one entry; ok is false when it cannot be used.
func (s *Store) importRow(tx *sql.Tx, m ExportMemory) (added, ok bool, err error) {
	if strings.TrimSpace(m.Content) == "" {
		return false, false, nil
	}
	if m.ProjectID != "" && !s.hasProjectID {
		return false, false, nil // never into the general memory instead
	}
	var id int64
	var deleted int
	err = tx.QueryRow("SELECT id, pending_deletion FROM memories WHERE uuid = ?", m.UUID).Scan(&id, &deleted)
	if err == nil {
		if deleted == 0 {
			return false, true, nil
		}
		_, err := s.restoreRows(tx, []int64{id})
		return true, true, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, false, err
	}
	if m.Importance < 1 || m.Importance > 5 {
		m.Importance = 3
	}
	if m.Source == "" {
		m.Source = "conversation"
	}
	if _, err := time.Parse(time.RFC3339, m.Timestamp); err != nil {
		m.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	res, err := tx.Exec(
		`INSERT INTO memories(uuid, role, content, timestamp, user_msg, assist_msg,
		                      chunk_index, parent_uuid, total_chunks,
		                      session_id, importance, tags, source, retrieve_count, user_edited)
		 VALUES (?, 'user', ?, ?, ?, ?, 0, ?, 1, '', ?, ?, ?, 0, ?)`,
		m.UUID, m.Content, m.Timestamp, m.UserMsg, m.AssistMsg, m.UUID, m.Importance, m.Tags, m.Source, m.UserEdited,
	)
	if err != nil {
		return false, false, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return false, false, err
	}
	if err := s.attachProject(tx, id, m.ProjectID); err != nil {
		return false, false, err
	}
	return true, true, s.indexRow(tx, id, m.Content, m.UserMsg, m.AssistMsg, nil)
}

// stripAssistantReply removes the trailing "\nAssistant: …" block from a
// stored "[ts] User: …\nAssistant: …" content string. It cuts at the LAST
// such delimiter, matching exactly how the content is assembled in
// SaveInteraction (`content += "\nAssistant: " + storedAssist`), so a line
// starting with "Assistant:" *inside* the user's own message (a pasted
// transcript) no longer truncates it there (BUG-SCAN14). Callers should
// prefer the verbatim user_msg column when they have it; this is the
// fallback for rows that predate it.
func stripAssistantReply(content string) string {
	cut := -1
	for _, delim := range []string{"\nAssistant: ", "\nAsistan: "} {
		if i := strings.LastIndex(content, delim); i > cut {
			cut = i
		}
	}
	if cut < 0 {
		return content
	}
	return content[:cut]
}

func vectorNorm(v []float32) float64 {
	var sum float64
	for _, val := range v {
		sum += float64(val) * float64(val)
	}
	return math.Sqrt(sum)
}

func cosineSimilarityFast(a []float32, aNorm float64, b []float32, bNorm float64) float32 {
	if len(a) == 0 || len(a) != len(b) || aNorm == 0 || bNorm == 0 {
		return 0
	}
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return float32(dot / (aNorm * bNorm))
}

func floatsToBlob(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

func blobToFloats(b []byte) []float32 {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v
}
