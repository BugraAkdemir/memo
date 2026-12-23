// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"memo/internal/fileutil"
	"memo/internal/memory"
)

// Store is the part of memory.Store the mirror needs.
type Store interface {
	ListPinned(ctx context.Context, sc memory.Scope) ([]memory.PinnedEntry, error)
	InsertPinned(ctx context.Context, w memory.PinnedWrite) (int64, string, error)
	UpdatePinned(ctx context.Context, rowID int64, w memory.PinnedWrite) error
	SetPinnedMirror(ctx context.Context, rowID int64, mdID, mdHash, mdNote string) error
	RetirePinned(ctx context.Context, rowIDs []int64) error
}

// base is the last synced state, the "commit" both sides are compared
// against — a three-way merge per entry, like git:
//
//	notes vs base  → what the user changed
//	store vs base  → what Memo changed (Dream, the desktop's delete…)
//
// Without it a fact Memo deleted would come straight back from the notes,
// and a fact the user deleted would be indistinguishable from one the
// notes never had. It is machine-local (the notes and the database are
// both on this machine), kept next to the database.
type base struct {
	Entries map[string]baseEntry `json:"entries"` // by md id
}

type baseEntry struct {
	Hash string `json:"hash"`
	Pool string `json:"pool"` // project id, "" = general
}

func loadBase(path string) (*base, error) {
	b := &base{Entries: map[string]baseEntry{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, b); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if b.Entries == nil {
		b.Entries = map[string]baseEntry{}
	}
	return b, nil
}

func (b *base) save(path string) error {
	data, err := json.MarshalIndent(b, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fileutil.AtomicWrite(path, data, 0o600)
}

// Report says what one sync did, for logs and the "N changes received"
// notice.
type Report struct {
	Imported, Updated, Moved, Retired int // notes → store
	Exported, Removed                 int // store → notes
	Written                           []string
}

func (r Report) Changed() bool {
	return r.Imported+r.Updated+r.Moved+r.Retired+r.Exported+r.Removed > 0 || len(r.Written) > 0
}

func (r Report) String() string {
	return fmt.Sprintf("imported=%d updated=%d moved=%d retired=%d exported=%d removed=%d files=%d",
		r.Imported, r.Updated, r.Moved, r.Retired, r.Exported, r.Removed, len(r.Written))
}

// located is one entry found in the notes.
type located struct {
	f    *folder
	note *Note
	e    *Entry
	m    Meaning
}

// Sync reconciles every pool's notes with the store once. basePath is the
// state file; today ("2006-01-02") dates entries whose row has no
// timestamp.
func Sync(ctx context.Context, st Store, l Lang, pools []Pool, basePath string, today string) (Report, error) {
	var rep Report
	b, err := loadBase(basePath)
	if err != nil {
		return rep, err
	}
	general := ""
	for _, p := range pools {
		if p.ProjectID == "" {
			general = noteName(p.Name)
		}
	}

	// Read every pool: its notes and its rows.
	folders := make([]*folder, 0, len(pools))
	rows := map[string]memory.PinnedEntry{} // by md id
	var unmirrored []memory.PinnedEntry     // rows Memo added since the last sync
	rowPool := map[int64]*folder{}
	for _, p := range pools {
		f, err := readFolder(p)
		if err != nil {
			return rep, fmt.Errorf("reading %s: %w", p.Dir, err)
		}
		folders = append(folders, f)
		prs, err := st.ListPinned(ctx, memory.ProjectScope(p.ProjectID))
		if err != nil {
			return rep, err
		}
		for _, r := range prs {
			rowPool[r.RowID] = f
			if r.MDID == "" {
				unmirrored = append(unmirrored, r)
			} else {
				rows[r.MDID] = r
			}
		}
	}

	// Older note names (and another language's) become the current ones
	// before anything is compared; ids carry the memories across.
	migrateNames(folders, l)

	// Collect the entries; give id-less and duplicate entries fresh ids.
	taken := map[string]bool{}
	for id := range b.Entries {
		taken[id] = true
	}
	for id := range rows {
		taken[id] = true
	}
	inNotes := map[string]located{}
	var order []string
	emptyPool := map[*folder]bool{}
	for _, f := range folders {
		notes := f.memoryNotes()
		if len(notes) == 0 {
			// A missing or emptied folder is never a mass delete: its
			// rows are written back out below.
			emptyPool[f] = true
		}
		for _, n := range notes {
			for _, e := range n.Entries() {
				if e.ID == "" || inNotes[e.ID].e != nil {
					e.SetID(NewID(taken))
					f.dirty[n.Name] = true
					id, text := e.ID, e.Text
					f.again[n.Name] = append(f.again[n.Name], func(n *Note) {
						if e := n.find("", text); e != nil {
							e.SetID(id)
						}
					})
				}
				taken[e.ID] = true
				inNotes[e.ID] = located{f: f, note: n, e: e, m: Interpret(e.Text, n.Name)}
				order = append(order, e.ID)
			}
		}
	}

	newBase := &base{Entries: map[string]baseEntry{}}

	// Entries in the notes.
	for _, id := range order {
		loc := inNotes[id]
		hash := loc.m.Hash()
		pool := loc.f.pool.ProjectID
		row, inStore := rows[id]
		was, inBase := b.Entries[id]
		switch {
		case inStore:
			w := memory.PinnedWrite{ProjectID: pool, Content: loc.m.Plain, Tags: StoreTags(loc.m, row.Tags), MDID: id, MDHash: hash, MDNote: loc.note.Name}
			switch {
			case row.MDHash != hash:
				if err := st.UpdatePinned(ctx, row.RowID, w); err != nil {
					return rep, err
				}
				rep.Updated++
			case row.ProjectID != pool:
				if err := st.UpdatePinned(ctx, row.RowID, w); err != nil {
					return rep, err
				}
				rep.Moved++
			case row.MDNote != loc.note.Name:
				if err := st.SetPinnedMirror(ctx, row.RowID, id, hash, loc.note.Name); err != nil {
					return rep, err
				}
				rep.Moved++
			}
		case inBase && was.Hash == hash:
			// Synced before, untouched in the notes, gone from the store:
			// Memo deleted it (Dream, the desktop). Take it out of the note.
			loc.note.Remove(id)
			loc.f.dirty[loc.note.Name] = true
			loc.f.again[loc.note.Name] = append(loc.f.again[loc.note.Name], func(n *Note) {
				if n.find(id, loc.e.Text) != nil { // rewritten since: the edit wins
					n.Remove(id)
				}
			})
			rep.Removed++
			continue
		default:
			// New in the notes — typed by the user, copied from another
			// machine, or edited after Memo deleted it (the edit wins).
			w := memory.PinnedWrite{ProjectID: pool, Content: loc.m.Plain, Tags: StoreTags(loc.m, ""), MDID: id, MDHash: hash, MDNote: loc.note.Name}
			if w.Content == "" {
				continue
			}
			if _, _, err := st.InsertPinned(ctx, w); err != nil {
				return rep, err
			}
			rep.Imported++
		}
		newBase.Entries[id] = baseEntry{Hash: hash, Pool: pool}
	}

	// Rows that have an id but no entry.
	var retire []int64
	for id, row := range rows {
		if _, ok := inNotes[id]; ok {
			continue
		}
		f := rowPool[row.RowID]
		if _, synced := b.Entries[id]; synced && !emptyPool[f] {
			retire = append(retire, row.RowID) // the user deleted it
			continue
		}
		// Never synced here (restored database, another machine) or its
		// whole folder is gone: write it back out.
		unmirrored = append(unmirrored, row)
	}
	if err := st.RetirePinned(ctx, retire); err != nil {
		return rep, err
	}
	rep.Retired = len(retire)

	// Rows Memo added: export them to their kind's note.
	for _, row := range unmirrored {
		f := rowPool[row.RowID]
		kind, ai := KindFromStore(row.Tags)
		date := today
		if ts, err := time.Parse(time.RFC3339, row.Timestamp); err == nil {
			date = ts.Local().Format("2006-01-02") // stored in UTC; the user reads local dates
		}
		noteName := row.MDNote
		if noteName == "" || (NoteKind(noteName) == "" && f.notes[noteName] == nil) {
			noteName = TopicNote(l, f.pool, kind)
		}
		n := f.note(l, noteName)
		text := RenderText(l, row.Content, kind, ai, agentFromStore(row.Tags), date)
		id := row.MDID
		if id == "" || inNotes[id].e != nil {
			id = NewID(taken)
		}
		n.Append(&Entry{Text: text, ID: id})
		f.dirty[n.Name] = true
		f.again[n.Name] = append(f.again[n.Name], func(n *Note) { n.Append(&Entry{Text: text, ID: id}) })
		m := Interpret(text, n.Name)
		if err := st.SetPinnedMirror(ctx, row.RowID, id, m.Hash(), n.Name); err != nil {
			return rep, err
		}
		newBase.Entries[id] = baseEntry{Hash: m.Hash(), Pool: f.pool.ProjectID}
		rep.Exported++
	}

	// Hubs, then write what changed.
	for _, f := range folders {
		if len(f.notes) > 0 || f.pool.ProjectID == "" || len(f.dirty) > 0 {
			f.ensureHub(l, general)
		}
		written, err := f.write()
		rep.Written = append(rep.Written, written...)
		if err != nil {
			return rep, err
		}
	}
	// Entries of pools not in this sync keep their base.
	known := map[string]bool{}
	for _, p := range pools {
		known[p.ProjectID] = true
	}
	for id, e := range b.Entries {
		if !known[e.Pool] {
			newBase.Entries[id] = e
		}
	}
	return rep, newBase.save(basePath)
}
