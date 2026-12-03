// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"strings"
	"testing"
)

func TestPinnedMirror_InsertUpdateRetireKeepIndexInStep(t *testing.T) {
	eachMode(t, func(t *testing.T, forceGo bool) {
		ctx := context.Background()
		s := scopeStore(t, forceGo)

		id, uuid, err := s.InsertPinned(ctx, PinnedWrite{ProjectID: "pA", Content: "coffee machine is a Gaggia", Tags: "rule", MDID: "m-aaaaaa", MDHash: "h1", MDNote: "shop · Kurallar"})
		if err != nil || id == 0 || !strings.HasPrefix(uuid, "explicit_") {
			t.Fatalf("insert: %d %q %v", id, uuid, err)
		}
		list, err := s.ListPinned(ctx, ProjectScope("pA"))
		if err != nil || len(list) != 1 {
			t.Fatalf("list: %+v %v", list, err)
		}
		if e := list[0]; e.MDID != "m-aaaaaa" || e.MDHash != "h1" || e.MDNote != "shop · Kurallar" || e.ProjectID != "pA" || e.Tags != "rule" {
			t.Fatalf("entry = %+v", e)
		}
		// It is part of the pinned set every chat sees, and searchable.
		if facts, _ := s.GetPinnedFacts(ctx, ProjectScope("pA")); len(facts) != 1 {
			t.Fatalf("pinned facts = %+v", facts)
		}
		if got, _ := s.ListPinned(ctx, ProjectScope("")); len(got) != 0 {
			t.Fatalf("leaked into the general pool: %+v", got)
		}

		// In-place text change: same row and uuid, new text found, old gone.
		if err := s.UpdatePinned(ctx, id, PinnedWrite{ProjectID: "pA", Content: "coffee grinder is a Niche", Tags: "rule", MDID: "m-aaaaaa", MDHash: "h2", MDNote: "shop · Kurallar"}); err != nil {
			t.Fatal(err)
		}
		list, _ = s.ListPinned(ctx, ProjectScope("pA"))
		if len(list) != 1 || list[0].RowID != id || list[0].UUID != uuid || list[0].Content != "coffee grinder is a Niche" || list[0].MDHash != "h2" {
			t.Fatalf("after update: %+v", list)
		}
		lex, _ := s.RetrieveLexicalContext(ctx, ProjectScope("pA"), "Niche", 5)
		if !strings.Contains(contents(lex), "Niche") {
			t.Fatalf("FTS does not find the new text: %q", contents(lex))
		}
		if old, _ := s.RetrieveLexicalContext(ctx, ProjectScope("pA"), "Gaggia", 5); len(old) != 0 {
			t.Fatalf("FTS still finds the old text: %q", contents(old))
		}

		// Moving it to another project and note without a text change.
		if err := s.UpdatePinned(ctx, id, PinnedWrite{ProjectID: "pB", Content: "coffee grinder is a Niche", Tags: "", MDID: "m-aaaaaa", MDHash: "h3", MDNote: "café · Bilgiler"}); err != nil {
			t.Fatal(err)
		}
		if a, _ := s.ListPinned(ctx, ProjectScope("pA")); len(a) != 0 {
			t.Fatalf("still in pA: %+v", a)
		}
		b, _ := s.ListPinned(ctx, ProjectScope("pB"))
		if len(b) != 1 || b[0].MDNote != "café · Bilgiler" || b[0].Tags != "" {
			t.Fatalf("pB = %+v", b)
		}

		if err := s.SetPinnedMirror(ctx, id, "m-bbbbbb", "h4", "café · Kurallar"); err != nil {
			t.Fatal(err)
		}
		if b, _ = s.ListPinned(ctx, ProjectScope("pB")); b[0].MDID != "m-bbbbbb" || b[0].MDNote != "café · Kurallar" {
			t.Fatalf("mirror meta = %+v", b)
		}

		// Retiring is the recoverable soft delete: out of the pinned set.
		if err := s.RetirePinned(ctx, []int64{id}); err != nil {
			t.Fatal(err)
		}
		if b, _ = s.ListPinned(ctx, ProjectScope("pB")); len(b) != 0 {
			t.Fatalf("retired row still listed: %+v", b)
		}
		var pending int
		_ = s.db.QueryRowContext(ctx, "SELECT pending_deletion FROM memories WHERE id = ?", id).Scan(&pending)
		if pending != 1 {
			t.Fatal("row was not soft-deleted")
		}
	})
}

func TestPinnedMirror_WithoutEmbeddingStillSaves(t *testing.T) {
	s, err := NewStore(StoreConfig{Dir: t.TempDir(), Dimension: 3, EmbeddingFunc: func(context.Context, string) ([]float32, error) {
		return nil, context.DeadlineExceeded
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	if _, _, err := s.InsertPinned(ctx, PinnedWrite{Content: "editor is Helix", MDID: "m-cccccc"}); err != nil {
		t.Fatal(err)
	}
	if lex, _ := s.RetrieveLexicalContext(ctx, ProjectScope(""), "Helix", 5); len(lex) != 1 {
		t.Fatalf("keyword search misses a vectorless row: %+v", lex)
	}
}

func TestPinnedMirror_ColumnsMigrateOnAnOldDatabase(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(StoreConfig{Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.SaveExplicit(ctx, ProjectScope(""), "coffee first", ""); err != nil {
		t.Fatal(err)
	}
	// Simulate a database from before the mirror: drop the columns.
	for _, c := range []string{"md_id", "md_hash", "md_note"} {
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE memories DROP COLUMN "+c); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s, err = NewStore(StoreConfig{Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	list, err := s.ListPinned(ctx, ProjectScope(""))
	if err != nil || len(list) != 1 || list[0].MDID != "" {
		t.Fatalf("after migration: %+v %v", list, err)
	}
}
