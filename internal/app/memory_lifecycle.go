// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"time"

	"memo/internal/memory"
)

// Recently deleted memories (memory.DeletedKeepDays): list, bring back, or
// remove for good now. What deletes softly and what does not is described in
// internal/memory/lifecycle.go.

// withStore runs fn with the open store, or fails when there is none.
func (a *App) withStore(fn func(ctx context.Context, st *memory.Store) error) error {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return fmt.Errorf("memory store not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return fn(ctx, a.store)
}

// ListDeletedMemories returns a page of the memories that can be restored.
func (a *App) ListDeletedMemories(limit, offset int) (out []memory.DeletedMemory, total int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		out, total, err = st.ListDeleted(ctx, limit, offset)
		return err
	})
	return out, total, err
}

// RestoreMemories brings deleted memories back, into search, prompts and the
// memory notes.
func (a *App) RestoreMemories(ids []string) (n int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		n, err = st.Restore(ctx, ids)
		return err
	})
	if n > 0 {
		a.notifyMemoryNotes()
	}
	return n, err
}

// PurgeDeletedMemories removes already deleted memories for good.
func (a *App) PurgeDeletedMemories(ids []string) (n int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		n, err = st.PurgeDeleted(ctx, ids)
		return err
	})
	if n > 0 {
		a.dropDeletedMemoryTexts()
	}
	return n, err
}

// ListMemoryTidyRuns returns the background runs that merged memories and can
// still be undone (memory.ListTidyRuns).
func (a *App) ListMemoryTidyRuns() (out []memory.TidyRun, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		out, err = st.ListTidyRuns(ctx)
		return err
	})
	return out, err
}

// UndoMemoryTidyRun undoes one of them as a whole.
func (a *App) UndoMemoryTidyRun(id string) (n int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		n, err = st.UndoTidyRun(ctx, id)
		return err
	})
	if n > 0 {
		a.notifyMemoryNotes()
	}
	return n, err
}
