// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func startMirror(t *testing.T, e *env, st Store, ready *atomic.Bool, reports chan Report) *Mirror {
	t.Helper()
	m := New(Config{
		Store: st, Pools: func() []Pool { return e.pools }, Lang: func() Lang { return LangFor("tr") },
		BasePath: e.base, Ready: ready.Load,
		OnSync: func(r Report) { reports <- r },
		Poll:   20 * time.Millisecond, Quiet: 60 * time.Millisecond, Debounce: 10 * time.Millisecond, Sweep: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return m
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMirror_PicksUpNoteEditsAndMemoWrites(t *testing.T) {
	e := newEnv(t)
	e.save("p-memo", "Deploy cuma yapılmaz", "rule")
	var ready atomic.Bool
	ready.Store(true)
	reports := make(chan Report, 32)
	m := startMirror(t, e, e.st, &ready, reports)

	select {
	case <-reports: // the notes are written, not only the ids in the store
	case <-time.After(5 * time.Second):
		t.Fatal("no startup export")
	}
	if e.pinned("p-memo")["Deploy cuma yapılmaz"].MDID == "" {
		t.Fatal("the exported entry has no id")
	}

	// The user edits the note: picked up by polling within seconds.
	e.edit(1, "memo - Kurallar", "Deploy cuma yapılmaz", "Deploy hiçbir gün yapılmaz")
	waitFor(t, "note edit", func() bool { _, ok := e.pinned("p-memo")["Deploy hiçbir gün yapılmaz"]; return ok })

	// Memo writes a fact and notifies: exported to the notes.
	e.save("p-memo", "Node 22 kullanılır", "")
	m.Notify()
	waitFor(t, "export after notify", func() bool {
		data, err := os.ReadFile(e.path(1, "memo - Bilgiler"))
		return err == nil && strings.Contains(string(data), "Node 22 kullanılır")
	})

	// Its own writes do not trigger another round.
	time.Sleep(200 * time.Millisecond)
	for len(reports) > 0 {
		<-reports
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(reports); n != 0 {
		t.Fatalf("%d syncs after Memo's own write settled", n)
	}
}

// A note the user saved in the moment Memo was syncing was taken for one of Memo's
// own files: it came in with the full sync a minute later, not within seconds.
func TestMirror_NoticesANoteSavedDuringASync(t *testing.T) {
	e := newEnv(t)
	e.write(1, "memo - Bilgiler", "- Node 22 kullanılır\n")
	var ready atomic.Bool
	ready.Store(true)
	st := &savingStore{Store: e.st, save: func() { e.write(1, "memo - Kararlar", "- Postgres kalıyor\n") }}
	startMirror(t, e, st, &ready, make(chan Report, 32))
	waitFor(t, "the note saved meanwhile", func() bool { _, ok := e.pinned("p-memo")["Postgres kalıyor"]; return ok })
}

func TestMirror_NotReadyDoesNothing(t *testing.T) {
	e := newEnv(t)
	e.save("", "Editörüm Helix", "")
	var ready atomic.Bool // memory off
	m := startMirror(t, e, e.st, &ready, make(chan Report, 8))
	if _, err := m.SyncNow(context.Background()); err != ErrNotReady {
		t.Fatalf("SyncNow while off = %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if e.pinned("")["Editörüm Helix"].MDID != "" {
		t.Fatal("synced while memory was off")
	}
	ready.Store(true)
	m.Notify()
	waitFor(t, "sync once ready", func() bool { return e.pinned("")["Editörüm Helix"].MDID != "" })
}

func TestMirror_EditEntryGoesThroughTheNote(t *testing.T) {
	e := newEnv(t)
	e.save("p-memo", "Deploy cuma yapılmaz", "rule")
	e.save("p-memo", "Kullanıcı tablo seviyor", "auto-extracted")
	var ready atomic.Bool
	ready.Store(true)
	m := New(Config{Store: e.st, Pools: func() []Pool { return e.pools }, Lang: func() Lang { return LangFor("tr") }, BasePath: e.base, Ready: ready.Load})
	if _, err := m.SyncNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	ai := e.pinned("p-memo")["Kullanıcı tablo seviyor"]
	rule := e.pinned("p-memo")["Deploy cuma yapılmaz"]

	if _, err := m.EditEntry(context.Background(), ai.MDID, "Kullanıcı tabloyu düz yazıya tercih ediyor"); err != nil {
		t.Fatal(err)
	}
	got := e.pinned("p-memo")["Kullanıcı tabloyu düz yazıya tercih ediyor"]
	if got.RowID != ai.RowID || got.MDID != ai.MDID {
		t.Fatalf("edit made a new row: %+v vs %+v", got, ai)
	}
	if c := e.read(1, "memo - AI notları"); !strings.Contains(c, "(ai · ") || !strings.Contains(c, "Kullanıcı tabloyu düz yazıya tercih ediyor ^"+ai.MDID) {
		t.Fatalf("note after edit:\n%s", c)
	}
	if _, err := m.EditEntry(context.Background(), rule.MDID, "Deploy hafta sonu yapılmaz"); err != nil {
		t.Fatal(err)
	}
	if c := e.read(1, "memo - Kurallar"); !strings.Contains(c, "- Deploy hafta sonu yapılmaz #kural ^"+rule.MDID) {
		t.Fatalf("rule after edit:\n%s", c)
	}
	if _, err := m.EditEntry(context.Background(), "m-000000", "x"); err != ErrNotInNotes {
		t.Fatalf("unknown id = %v", err)
	}
}
