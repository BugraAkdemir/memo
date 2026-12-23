// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"errors"
	"testing"
)

// TestFindByWords_WholeWordsOnly: "/forget ali" used to delete every memory
// with those three letters in it ("kaliteli"), and "/forget %" all of them.
func TestFindByWords_WholeWordsOnly(t *testing.T) {
	s := scopeStore(t, true)
	ctx := context.Background()
	for _, f := range []string{"ALİ'nin doğum günü 5 Mayıs", "kaliteli bir kalem aldım", "Veli ve Ali kardeş"} {
		if err := s.SaveExplicit(ctx, AllProjects, f, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveExplicit(ctx, ProjectScope("p_a"), "Ali owns the deploy script", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveInteraction(ctx, AllProjects, "what is on tomorrow", "Ali comes by at nine"); err != nil {
		t.Fatal(err)
	}

	got, total, err := s.FindByWords(ctx, AllProjects, "ali", false, 2)
	if err != nil || total != 3 || len(got) != 2 {
		t.Fatalf("facts: %d of %d, %v; want 2 of 3", len(got), total, err)
	}
	if _, total, _ = s.FindByWords(ctx, AllProjects, "veli ali", false, 0); total != 1 {
		t.Fatalf("both words: %d, want 1", total)
	}
	if _, total, _ = s.FindByWords(ctx, ProjectScope("p_a"), "ali", false, 0); total != 1 {
		t.Fatalf("project scope: %d, want its own fact only", total)
	}
	if _, total, _ = s.FindByWords(ctx, AllProjects, "ali", true, 0); total != 1 {
		t.Fatalf("chat history: %d, want 1", total)
	}
	for _, w := range []string{"%", "_", "...", " "} {
		if _, _, err := s.FindByWords(ctx, AllProjects, w, false, 0); !errors.Is(err, ErrNoWords) {
			t.Errorf("FindByWords(%q) error = %v, want ErrNoWords", w, err)
		}
	}
	// The labels Memo stores a chat turn with are not the person's words.
	if _, total, _ = s.FindByWords(ctx, AllProjects, "assistant", true, 0); total != 0 {
		t.Fatalf("matched the stored label: %d", total)
	}
}

// TestUndoLastDelete_BringsBackOneDeleteAtATime: each undo returns one whole
// delete, the most recent first.
func TestUndoLastDelete_BringsBackOneDeleteAtATime(t *testing.T) {
	s := scopeStore(t, true)
	ctx := context.Background()
	for _, f := range []string{"one", "two", "three"} {
		if err := s.SaveExplicit(ctx, AllProjects, f, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DeleteByUUIDs(ctx, []string{factID(t, s, "one")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteByUUIDs(ctx, []string{factID(t, s, "two"), factID(t, s, "three")}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{2, 1, 0} {
		if n, err := s.UndoLastDelete(ctx); err != nil || n != want {
			t.Fatalf("undo %d = %d, %v; want %d", i+1, n, err, want)
		}
	}
	if s.Count() != 3 {
		t.Fatalf("Count = %d", s.Count())
	}
}
