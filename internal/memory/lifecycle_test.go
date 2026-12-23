// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// factID returns the uuid of the live pinned fact containing substr.
func factID(t *testing.T, s *Store, substr string) string {
	t.Helper()
	facts, err := s.GetPinnedFacts(context.Background(), AllProjects)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if strings.Contains(f.Content, substr) {
			return f.ID
		}
	}
	t.Fatalf("no pinned fact contains %q: %+v", substr, facts)
	return ""
}

func deletedRows(t *testing.T, s *Store) []DeletedMemory {
	t.Helper()
	out, total, err := s.ListDeleted(context.Background(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != len(out) {
		t.Fatalf("total = %d with %d rows", total, len(out))
	}
	return out
}

// TestDelete_CanBeRestored: a deleted memory leaves search and the facts at
// once, is listed as recently deleted, and comes back complete — keyword and
// vector search included.
func TestDelete_CanBeRestored(t *testing.T) {
	eachMode(t, func(t *testing.T, forceGo bool) {
		s := scopeStore(t, forceGo)
		ctx := context.Background()
		if err := s.SaveExplicit(ctx, AllProjects, "coffee grinder is a Niche", ""); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveInteraction(ctx, AllProjects, "coffee beans from the corner shop", "noted"); err != nil {
			t.Fatal(err)
		}
		id := factID(t, s, "Niche")
		if n, err := s.DeleteByUUIDs(ctx, []string{id}); err != nil || n != 1 {
			t.Fatalf("DeleteByUUIDs = %d, %v", n, err)
		}
		if n, err := s.DeleteByUUIDs(ctx, []string{id}); err != nil || n != 0 {
			t.Fatalf("deleting it twice = %d, %v", n, err)
		}
		if s.Count() != 1 {
			t.Fatalf("Count = %d, want the conversation only", s.Count())
		}
		if got, _ := s.RetrieveContext(ctx, AllProjects, "coffee grinder Niche", 10, 0); containsMemory(got, "Niche") {
			t.Fatalf("a deleted memory still comes up: %+v", got)
		}
		if got, _ := s.RetrieveLexicalContext(ctx, AllProjects, "Niche", 10); len(got) != 0 {
			t.Fatalf("keyword search still finds it: %+v", got)
		}
		gone := deletedRows(t, s)
		if len(gone) != 1 || gone[0].ID != id || gone[0].Reason != ReasonUser || gone[0].DeletedAt == "" {
			t.Fatalf("recently deleted = %+v", gone)
		}

		if n, err := s.Restore(ctx, []string{id, "no-such-id"}); err != nil || n != 1 {
			t.Fatalf("Restore = %d, %v", n, err)
		}
		if factID(t, s, "Niche") != id {
			t.Fatal("restored under another id")
		}
		if got, _ := s.RetrieveContext(ctx, AllProjects, "coffee grinder Niche", 10, 0.5); !containsMemory(got, "Niche") {
			t.Fatalf("restored but not found: %+v", got)
		}
		if s.useFTS {
			if got, _ := s.RetrieveLexicalContext(ctx, AllProjects, "Niche", 10); len(got) != 1 {
				t.Fatalf("keyword search after restore = %+v", got)
			}
		}
		if len(deletedRows(t, s)) != 0 {
			t.Fatal("still listed as deleted")
		}
	})
}

// TestPurge_WaitsThirtyDaysFromTheDeletion: the clock starts when a memory is
// deleted, not when it was made — an old memory deleted yesterday used to be
// removed for good the same day. Rows marked by an older version (no date)
// get the full time from now on.
func TestPurge_WaitsThirtyDaysFromTheDeletion(t *testing.T) {
	s := scopeStore(t, true)
	ctx := context.Background()
	for _, f := range []string{"deleted yesterday", "deleted long ago", "marked by an old version", "kept"} {
		if err := s.SaveExplicit(ctx, AllProjects, f, ""); err != nil {
			t.Fatal(err)
		}
		backdateMemory(t, s, f, time.Now().AddDate(-1, 0, 0))
	}
	if _, err := s.DeleteByUUIDs(ctx, []string{factID(t, s, "yesterday"), factID(t, s, "long ago"), factID(t, s, "old version")}); err != nil {
		t.Fatal(err)
	}
	set := func(text, deletedAt string) {
		t.Helper()
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE memories SET deleted_at = ? WHERE content = ?", deletedAt, text)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	ago := func(days int) string { return time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339) }
	set("deleted yesterday", ago(1))
	set("deleted long ago", ago(DeletedKeepDays+1))
	set("marked by an old version", "")

	if n, err := s.PurgePendingDeletions(ctx); err != nil || n != 1 {
		t.Fatalf("purged %d, %v; want only the one past its time", n, err)
	}
	var left []string
	for _, d := range deletedRows(t, s) {
		left = append(left, d.Content)
		if d.DeletedAt == "" {
			t.Errorf("%q has no deletion date", d.Content)
		}
	}
	if len(left) != 2 {
		t.Fatalf("restorable = %v", left)
	}
	if s.Count() != 1 {
		t.Fatalf("live rows = %d", s.Count())
	}
}

// TestPurgeDeleted_NeverTouchesALiveMemory: "delete now" works on deleted
// rows only, whatever ids it is given.
func TestPurgeDeleted_NeverTouchesALiveMemory(t *testing.T) {
	s := scopeStore(t, true)
	ctx := context.Background()
	for _, f := range []string{"stays", "goes"} {
		if err := s.SaveExplicit(ctx, AllProjects, f, ""); err != nil {
			t.Fatal(err)
		}
	}
	stays, goes := factID(t, s, "stays"), factID(t, s, "goes")
	if _, err := s.DeleteByUUIDs(ctx, []string{goes}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PurgeDeleted(ctx, []string{stays, goes}); err != nil || n != 1 {
		t.Fatalf("PurgeDeleted = %d, %v", n, err)
	}
	if factID(t, s, "stays") != stays || len(deletedRows(t, s)) != 0 {
		t.Fatal("wrong row removed")
	}
	if n, _ := s.Restore(ctx, []string{goes}); n != 0 {
		t.Fatal("restored a purged row")
	}
}

// TestClearAll_AlsoRemovesRecentlyDeleted: "clear all" is the one delete that
// is for good.
func TestClearAll_AlsoRemovesRecentlyDeleted(t *testing.T) {
	s := scopeStore(t, true)
	ctx := context.Background()
	if err := s.SaveExplicit(ctx, AllProjects, "one", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteByUUIDs(ctx, []string{factID(t, s, "one")}); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearAll(); err != nil {
		t.Fatal(err)
	}
	if len(deletedRows(t, s)) != 0 {
		t.Fatal("a cleared memory can still be restored")
	}
}

// TestRestore_WhenTheNoteLineLivesOn: the line was edited in the notes after
// the deletion, so another row carries its id now; the restored one must come
// back as a line of its own instead of fighting over the same id.
func TestRestore_WhenTheNoteLineLivesOn(t *testing.T) {
	s := scopeStore(t, true)
	ctx := context.Background()
	first, uuid, err := s.InsertPinned(ctx, PinnedWrite{Content: "old text", MDID: "m-aaaaaa", MDHash: "h1", MDNote: "Facts"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RetirePinned(ctx, []int64{first}); err != nil {
		t.Fatal(err)
	}
	if got := deletedRows(t, s); len(got) != 1 || got[0].Reason != ReasonNotes {
		t.Fatalf("recently deleted = %+v", got)
	}
	if _, _, err := s.InsertPinned(ctx, PinnedWrite{Content: "new text", MDID: "m-aaaaaa", MDHash: "h2", MDNote: "Facts"}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Restore(ctx, []string{uuid}); err != nil || n != 1 {
		t.Fatalf("Restore = %d, %v", n, err)
	}
	rows, err := s.ListPinned(ctx, AllProjects)
	if err != nil || len(rows) != 2 {
		t.Fatalf("ListPinned = %+v, %v", rows, err)
	}
	for _, r := range rows {
		if (r.Content == "old text") != (r.MDID == "") {
			t.Fatalf("note ids = %+v", rows)
		}
	}
}
