// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"memo/internal/mcpserver"
	"memo/internal/memory"
	"memo/internal/memory/mdmirror"
)

// Listing, saving, correcting and removing memories for MCP clients
// (mcpserver/memory_manage.go). All of it stays in the one pool the access
// may write to.

// withMCPStore runs fn with the store and the pool of acc.
func (b mcpBackend) withMCPStore(ctx context.Context, acc mcpserver.MemoryAccess, fn func(context.Context, *memory.Store, memory.Scope) error) error {
	sc, err := mcpMemoryScope(acc)
	if err != nil {
		return err
	}
	b.a.storeMu.Lock()
	defer b.a.storeMu.Unlock()
	if b.a.store == nil {
		return errMCPMemoryNotReady
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return fn(ctx, b.a.store, sc)
}

func (b mcpBackend) SaveMemory(ctx context.Context, acc mcpserver.MemoryAccess, content string, tags []string, separate bool) (mcpserver.SavedMemory, error) {
	var out mcpserver.SavedMemory
	joined := strings.Join(tags, ",")
	err := b.withMCPStore(ctx, acc, func(ctx context.Context, st *memory.Store, sc memory.Scope) error {
		facts, err := st.ListPinned(ctx, sc)
		if err != nil {
			return err
		}
		if known, same := similarFact(facts, content, mcpserver.SavedInFolder(joined)); known != nil && (same || !separate) {
			out.ID = mcpserver.MemoryID(known.UUID)
			if !same {
				out.Similar = known.Content
			}
			return nil
		}
		if err := st.SaveExplicit(ctx, sc, content, joined); err != nil {
			return err
		}
		out.New = true
		// SaveExplicit does not say which row it made: the newest one with
		// this text.
		facts, _ = st.ListPinned(ctx, sc) // it is saved, whatever this says
		for _, f := range slices.Backward(facts) {
			if f.Content == content {
				out.ID = mcpserver.MemoryID(f.UUID)
				break
			}
		}
		return nil
	})
	if out.New {
		b.a.notifyMemoryNotes()
	}
	return out, err
}

// similarFact finds the fact that already says content: the very same words,
// or nearly the same ones. A fact saved from another folder is about that
// folder ("use pnpm here") and does not count.
func similarFact(facts []memory.PinnedEntry, content, folder string) (fact *memory.PinnedEntry, same bool) {
	text := plainFact(content)
	for i := range facts {
		f := &facts[i]
		if from := mcpserver.SavedInFolder(f.Tags); from != "" && from != folder {
			continue
		}
		if plainFact(f.Content) == text {
			return f, true
		}
		if memory.NearDuplicateContent(f.Content, content) {
			fact = f
		}
	}
	return fact, false
}

// plainFact is a fact without case, extra spaces and the dot at its end.
func plainFact(s string) string {
	return strings.ToLower(strings.TrimRight(strings.Join(strings.Fields(s), " "), ".!"))
}

func (b mcpBackend) ListMemories(ctx context.Context, acc mcpserver.MemoryAccess, kind string, offset, limit int) ([]mcpserver.MemoryItem, error) {
	var out []mcpserver.MemoryItem
	err := b.withMCPStore(ctx, acc, func(ctx context.Context, st *memory.Store, sc memory.Scope) error {
		var all []memory.MemoryResult
		var err error
		switch kind {
		case "", mcpserver.MemoryKindConversation:
			fetch := offset + limit
			if kind != "" {
				fetch = 1000 // conversations sit between saved facts
			}
			all, err = st.RecentSince(ctx, sc, time.Time{}, fetch)
		default:
			var facts []memory.PinnedEntry
			facts, err = st.ListPinned(ctx, sc) // oldest first
			for _, f := range slices.Backward(facts) {
				all = append(all, memory.MemoryResult{ID: f.UUID, Content: f.Content, Timestamp: f.Timestamp, Tags: f.Tags, Source: "explicit", Importance: 5})
			}
		}
		if err != nil {
			return err
		}
		for _, it := range toMCPItems(all, len(all)) {
			it.Match = ""
			if it.Kind == mcpserver.MemoryKindFact {
				it.Kind = savedKind(it.Tags)
			}
			if kind == "" || it.Kind == kind || (kind == "fact" && it.Kind == mcpserver.MemoryKindFact) {
				out = append(out, it)
			}
		}
		return nil
	})
	out = out[min(offset, len(out)):]
	return out[:min(limit, len(out))], err
}

// savedKind is what kind of saved fact the tags name, the same way the
// memory notes file it.
func savedKind(tags string) string {
	switch kind, _ := mdmirror.KindFromStore(tags); kind {
	case mdmirror.KindRule:
		return mcpserver.MemoryKindRule
	case mdmirror.KindDecision:
		return mcpserver.MemoryKindDecision
	case mdmirror.KindSource:
		return mcpserver.MemoryKindSource
	}
	return mcpserver.MemoryKindFact
}

// pinnedByID finds the saved fact an agent named by its short id.
func pinnedByID(ctx context.Context, st *memory.Store, sc memory.Scope, id string) (memory.PinnedEntry, error) {
	facts, err := st.ListPinned(ctx, sc)
	if err != nil {
		return memory.PinnedEntry{}, err
	}
	var found []memory.PinnedEntry
	for _, f := range facts {
		if mcpserver.MemoryID(f.UUID) == id {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return memory.PinnedEntry{}, mcpserver.ErrUnknownMemory
	case 1:
		return found[0], nil
	}
	return memory.PinnedEntry{}, fmt.Errorf("two saved facts share the id %s; change this one in Memo", id)
}

func mcpFactItem(f memory.PinnedEntry) mcpserver.MemoryItem {
	return mcpserver.MemoryItem{ID: mcpserver.MemoryID(f.UUID), Content: f.Content, Date: f.Timestamp, Tags: f.Tags, Kind: savedKind(f.Tags)}
}

func (b mcpBackend) UpdateMemory(ctx context.Context, acc mcpserver.MemoryAccess, id, content string) (mcpserver.MemoryItem, error) {
	var old memory.PinnedEntry
	find := func() error {
		return b.withMCPStore(ctx, acc, func(ctx context.Context, st *memory.Store, sc memory.Scope) (err error) {
			old, err = pinnedByID(ctx, st, sc, id)
			return err
		})
	}
	err := find()
	if err != nil {
		return mcpserver.MemoryItem{}, err
	}
	// A fact that is in the memory notes is edited there, and the store
	// follows (see App.UpdatePinnedFact). Not under storeMu: the sync takes it.
	if notes := b.a.memoryNotes(); notes != nil {
		if old.MDID == "" {
			// Saved a moment ago and not in the notes yet: a sync that is
			// writing the old text out right now must not win.
			if _, err := notes.SyncNow(ctx); err == nil {
				if err := find(); err != nil {
					return mcpserver.MemoryItem{}, err
				}
			}
		}
		if old.MDID != "" {
			_, err := notes.EditEntry(ctx, old.MDID, content)
			if err == nil {
				return mcpFactItem(old), nil
			}
			if !errors.Is(err, mdmirror.ErrNotInNotes) && !errors.Is(err, mdmirror.ErrNotReady) {
				return mcpserver.MemoryItem{}, err
			}
		}
	}
	err = b.withMCPStore(ctx, acc, func(ctx context.Context, st *memory.Store, _ memory.Scope) error {
		// Without its note bookkeeping: the next sync writes the new text out.
		return st.UpdatePinned(ctx, old.RowID, memory.PinnedWrite{ProjectID: old.ProjectID, Content: content, Tags: old.Tags, MDNote: old.MDNote})
	})
	if err != nil {
		return mcpserver.MemoryItem{}, err
	}
	b.a.notifyMemoryNotes()
	return mcpFactItem(old), nil
}

func (b mcpBackend) ForgetMemory(ctx context.Context, acc mcpserver.MemoryAccess, id string) (mcpserver.MemoryItem, error) {
	var old memory.PinnedEntry
	err := b.withMCPStore(ctx, acc, func(ctx context.Context, st *memory.Store, sc memory.Scope) (err error) {
		if old, err = pinnedByID(ctx, st, sc, id); err != nil {
			return err
		}
		return st.RetirePinned(ctx, []int64{old.RowID}) // recoverable
	})
	if err != nil {
		return mcpserver.MemoryItem{}, err
	}
	b.a.dropDeletedMemoryTexts()
	b.a.notifyMemoryNotes()
	return mcpFactItem(old), nil
}
