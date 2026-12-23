// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/memory"
	"memo/internal/memory/mdmirror"
)

// Memory notes: the pinned memory as linked Markdown notes the user can
// edit (internal/memory/mdmirror, docs/plans/PLAN_memory_markdown.md).
//
//	data/memory/notes/            general memory
//	<project>/.memo/memory/       one folder per set-up Memo project
//
// The notes are the source of truth for the pinned set; the database stays
// the search index. Memo's own writers keep writing the database and call
// notifyMemoryNotes, after which the mirror exports the new rows; edits in
// the notes reach the database within a few seconds.

// GeneralMemoryNotesDir is where the general pool's notes live, as an
// absolute path: the data dir may be relative ("data" next to a dev
// build), and a vault link to a relative target would point nowhere.
func GeneralMemoryNotesDir() string {
	dir := config.DataPath("memory", "notes")
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// ProjectMemoryNotesDir is where a project's notes live.
func ProjectMemoryNotesDir(root string) string { return filepath.Join(root, ".memo", "memory") }

func (a *App) startMemoryNotes() {
	ctx, cancel := context.WithCancel(context.Background())
	m := mdmirror.New(mdmirror.Config{
		Store:    notesStore{a},
		Pools:    a.memoryNotePools,
		Lang:     func() mdmirror.Lang { return mdmirror.LangFor(a.uiLanguage()) },
		BasePath: config.DataPath("memory", "mirror-state.json"),
		Ready: func() bool {
			a.storeMu.RLock()
			open := a.store != nil
			a.storeMu.RUnlock()
			return open && a.GetMemoryEnabled()
		},
		OnSync: func(r mdmirror.Report) {
			if ev, err := json.Marshal(map[string]int{
				"imported": r.Imported, "updated": r.Updated, "moved": r.Moved, "retired": r.Retired,
				"exported": r.Exported, "removed": r.Removed,
			}); err == nil {
				a.emitEvent("memory:notes_synced", string(ev))
			}
		},
	})
	a.memNotesMu.Lock()
	if a.memNotesCancel != nil {
		a.memNotesCancel()
	}
	a.memNotes, a.memNotesCancel = m, cancel
	a.memNotesMu.Unlock()
	goRecover("memoryNotes", func() { m.Run(ctx) })
	logx.Printf("MEMORY NOTES: watching %s and project .memo/memory folders", GeneralMemoryNotesDir())
}

func (a *App) stopMemoryNotes() {
	a.memNotesMu.Lock()
	cancel := a.memNotesCancel
	a.memNotes, a.memNotesCancel = nil, nil
	a.memNotesMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) memoryNotes() *mdmirror.Mirror {
	a.memNotesMu.Lock()
	defer a.memNotesMu.Unlock()
	return a.memNotes
}

// notifyMemoryNotes asks for a sync soon: the pinned set just changed.
func (a *App) notifyMemoryNotes() { a.memoryNotes().Notify() }

// SyncMemoryNotes runs one sync now (desktop "sync now", tests).
func (a *App) SyncMemoryNotes(ctx context.Context) (mdmirror.Report, error) {
	m := a.memoryNotes()
	if m == nil {
		return mdmirror.Report{}, mdmirror.ErrNotReady
	}
	return m.SyncNow(ctx)
}

func (a *App) uiLanguage() string {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	if a.cfg == nil {
		return ""
	}
	return a.cfg.Identity.UILanguage
}

// memoryNotePools is the general pool plus every set-up Memo project.
func (a *App) memoryNotePools() []mdmirror.Pool {
	l := mdmirror.LangFor(a.uiLanguage())
	pools := []mdmirror.Pool{{ProjectID: "", Name: l.General, Dir: GeneralMemoryNotesDir()}}
	for _, p := range a.projectManager().Registered() {
		pools = append(pools, mdmirror.Pool{ProjectID: p.ID, Name: projectDisplayName(p), Dir: ProjectMemoryNotesDir(p.Root)})
	}
	return pools
}

// notesStore gives the mirror the current store on every call: the store is
// swapped on embedding changes and restores, and is nil while that happens.
type notesStore struct{ a *App }

var errNoStore = errors.New("memory store not open")

func (s notesStore) with(fn func(*memory.Store) error) error {
	s.a.storeMu.RLock()
	defer s.a.storeMu.RUnlock()
	if s.a.store == nil {
		return errNoStore
	}
	return fn(s.a.store)
}

func (s notesStore) ListPinned(ctx context.Context, sc memory.Scope) (out []memory.PinnedEntry, err error) {
	err = s.with(func(st *memory.Store) error { out, err = st.ListPinned(ctx, sc); return err })
	return out, err
}

func (s notesStore) InsertPinned(ctx context.Context, w memory.PinnedWrite) (id int64, uuid string, err error) {
	err = s.with(func(st *memory.Store) error { id, uuid, err = st.InsertPinned(ctx, w); return err })
	return id, uuid, err
}

func (s notesStore) UpdatePinned(ctx context.Context, rowID int64, w memory.PinnedWrite) error {
	return s.with(func(st *memory.Store) error { return st.UpdatePinned(ctx, rowID, w) })
}

func (s notesStore) SetPinnedMirror(ctx context.Context, rowID int64, mdID, mdHash, mdNote string) error {
	return s.with(func(st *memory.Store) error { return st.SetPinnedMirror(ctx, rowID, mdID, mdHash, mdNote) })
}

func (s notesStore) RetirePinned(ctx context.Context, rowIDs []int64) error {
	err := s.with(func(st *memory.Store) error { return st.RetirePinned(ctx, rowIDs) })
	if err == nil && len(rowIDs) > 0 {
		s.a.dropDeletedMemoryTexts()
	}
	return err
}

// MemoryNotesPools lists the note folders (for the API and the CLI).
func (a *App) MemoryNotesPools() any {
	type pool struct {
		Name      string `json:"name"`
		ProjectID string `json:"project_id"`
		Dir       string `json:"dir"`
	}
	var out []pool
	for _, p := range a.memoryNotePools() {
		out = append(out, pool{p.Name, p.ProjectID, p.Dir})
	}
	return out
}

// SyncMemoryNotesNow runs one sync and returns what it did.
func (a *App) SyncMemoryNotesNow() (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := a.SyncMemoryNotes(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"imported": rep.Imported, "updated": rep.Updated, "moved": rep.Moved, "retired": rep.Retired,
		"exported": rep.Exported, "removed": rep.Removed, "files": rep.Written,
	}, nil
}

// LinkMemoryNotesVault makes the note folders appear in an Obsidian vault.
func (a *App) LinkMemoryNotesVault(vault string) (any, error) {
	if !filepath.IsAbs(vault) {
		return nil, errors.New("vault must be an absolute path")
	}
	// The general folder may not exist before the first sync.
	_, _ = a.SyncMemoryNotes(context.Background())
	return mdmirror.LinkVault(vault, mdmirror.LangFor(a.uiLanguage()).Vault, a.memoryNotePools())
}
