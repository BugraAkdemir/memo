// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"memo/internal/logx"
)

// ErrNotReady tells the mirror to skip a round: no store yet, or memory
// switched off. The next round tries again.
var ErrNotReady = errors.New("memory not ready")

// Config wires a Mirror to the app.
type Config struct {
	Store    Store
	Pools    func() []Pool
	Lang     func() Lang
	BasePath string
	// Ready reports whether syncing may run now (memory on, store open).
	Ready func() bool
	// OnSync is told about every sync that changed something.
	OnSync func(Report)

	Poll     time.Duration // how often folders are checked; default 2s
	Quiet    time.Duration // how long a folder must stay unchanged before syncing; default 1.5s
	Debounce time.Duration // delay after Notify; default 300ms
	Sweep    time.Duration // full sync regardless of changes (Dream, restores); default 1m
}

// Mirror keeps the notes and the store in step in the background.
//
// Folders are polled (mtime+size of every .md file) rather than watched:
// no extra dependency, and editors that save by writing a temp file and
// renaming it, network drives and Windows all look the same to a poll.
// There are only a few notes per pool, so a poll is a handful of stats.
type Mirror struct {
	cfg  Config
	kick chan struct{}

	mu   sync.Mutex // one sync at a time
	snap string     // folder signature the last sync started from
}

// New makes a Mirror; Run starts it.
func New(cfg Config) *Mirror {
	if cfg.Poll <= 0 {
		cfg.Poll = 2 * time.Second
	}
	if cfg.Quiet <= 0 {
		cfg.Quiet = 1500 * time.Millisecond
	}
	if cfg.Debounce <= 0 {
		cfg.Debounce = 300 * time.Millisecond
	}
	if cfg.Sweep <= 0 {
		cfg.Sweep = time.Minute
	}
	return &Mirror{cfg: cfg, kick: make(chan struct{}, 1)}
}

// Notify asks for a sync soon: Memo just changed the pinned set.
func (m *Mirror) Notify() {
	if m == nil {
		return
	}
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// SyncNow runs one sync and returns what it did.
func (m *Mirror) SyncNow(ctx context.Context) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.Ready != nil && !m.cfg.Ready() {
		return Report{}, ErrNotReady
	}
	pools := m.cfg.Pools()
	// Taken before reading: a note the user saves while this sync runs is still
	// new to the next poll. What Memo writes itself is, too; that costs one more
	// sync, which finds nothing to do.
	m.snap = signature(pools)
	rep, err := Sync(ctx, m.cfg.Store, m.cfg.Lang(), pools, m.cfg.BasePath, time.Now().Format("2006-01-02"))
	if err != nil {
		return rep, err
	}
	if rep.Changed() && m.cfg.OnSync != nil {
		m.cfg.OnSync(rep)
	}
	return rep, nil
}

// Run syncs once, then keeps syncing until ctx ends.
func (m *Mirror) Run(ctx context.Context) {
	m.run(ctx, "startup")
	poll := time.NewTicker(m.cfg.Poll)
	defer poll.Stop()
	lastSweep := time.Now()
	var changedAt time.Time
	var pending string
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.kick:
			select {
			case <-ctx.Done():
				return
			case <-time.After(m.cfg.Debounce):
			}
			m.run(ctx, "notify")
			changedAt, pending = time.Time{}, ""
		case now := <-poll.C:
			if m.cfg.Ready != nil && !m.cfg.Ready() {
				continue
			}
			sig := signature(m.cfg.Pools())
			m.mu.Lock()
			synced := m.snap
			m.mu.Unlock()
			switch {
			case sig != synced && sig != pending:
				// Changed since the last look: wait until it settles.
				pending, changedAt = sig, now
			case sig != synced && now.Sub(changedAt) >= m.cfg.Quiet:
				m.run(ctx, "notes changed")
				changedAt, pending = time.Time{}, ""
				lastSweep = now
			case now.Sub(lastSweep) >= m.cfg.Sweep:
				m.run(ctx, "sweep")
				lastSweep = now
			}
		}
	}
}

func (m *Mirror) run(ctx context.Context, why string) {
	rep, err := m.SyncNow(ctx)
	switch {
	case errors.Is(err, ErrNotReady):
	case err != nil:
		logx.Printf("MEMORY NOTES: sync (%s) failed: %v", why, err)
	case rep.Changed():
		logx.Printf("MEMORY NOTES: sync (%s): %s", why, rep)
	}
}

// signature fingerprints every pool folder's .md files by name, size and
// modification time.
func signature(pools []Pool) string {
	var parts []string
	for _, p := range pools {
		ents, err := os.ReadDir(p.Dir)
		if err != nil {
			parts = append(parts, p.Dir+"|-")
			continue
		}
		var files []string
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			files = append(files, fmt.Sprintf("%s:%d:%d", e.Name(), info.Size(), info.ModTime().UnixNano()))
		}
		sort.Strings(files)
		parts = append(parts, filepath.Clean(p.Dir)+"|"+strings.Join(files, ","))
	}
	return strings.Join(parts, "\n")
}

// ErrNotInNotes: the entry is not (or no longer) in any note.
var ErrNotInNotes = errors.New("entry not found in the notes")

// EditEntry changes one entry's text in its note — where it is, keeping
// its AI mark and kind — and syncs, so the store follows the note. This is
// how Memo edits a mirrored fact: through the source of truth, never by
// rewriting the row behind the note's back.
func (m *Mirror) EditEntry(ctx context.Context, id, plain string) (Report, error) {
	m.mu.Lock()
	err := m.editLocked(id, plain)
	m.mu.Unlock()
	if err != nil {
		return Report{}, err
	}
	return m.SyncNow(ctx)
}

func (m *Mirror) editLocked(id, plain string) error {
	if m.cfg.Ready != nil && !m.cfg.Ready() {
		return ErrNotReady
	}
	l := m.cfg.Lang()
	for _, p := range m.cfg.Pools() {
		f, err := readFolder(p)
		if err != nil {
			return err
		}
		for _, n := range f.memoryNotes() {
			for _, e := range n.Entries() {
				if e.ID != id {
					continue
				}
				old := Interpret(e.Text, n.Name)
				date := ""
				if pre := aiPrefixRe.FindStringSubmatch(strings.TrimSpace(e.Text)); pre != nil {
					date = strings.TrimSpace(pre[2])
				}
				was, text := e.Text, RenderText(l, strings.TrimSpace(plain), old.Kind, old.AI, old.Agent, date)
				e.SetText(text)
				f.dirty[n.Name] = true
				f.again[n.Name] = append(f.again[n.Name], func(n *Note) {
					if e := n.find(id, was); e != nil {
						e.SetText(text)
					}
				})
				_, err := f.write()
				return err
			}
		}
	}
	return ErrNotInNotes
}
