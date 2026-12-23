// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"strings"
	"testing"
	"time"
)

// oneDirection embeds everything alike: every pair of texts is as similar as
// a repeat, so only the words can tell them apart.
func oneDirection(context.Context, string) ([]float32, error) { return []float32{1, 0, 0}, nil }

func duplicateStore(t *testing.T, embed EmbeddingFunc, forceGo bool) *Store {
	t.Helper()
	s, err := NewStore(StoreConfig{Dir: t.TempDir(), Dimension: 3, EmbeddingFunc: embed, ForceGoFallback: forceGo})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// TestSaveInteraction_KeepsACorrection: "my rent is 8000" said after "my rent
// is 5000" was thrown away as a duplicate, and Memo kept the old amount.
func TestSaveInteraction_KeepsACorrection(t *testing.T) {
	eachMode(t, func(t *testing.T, forceGo bool) {
		s := duplicateStore(t, oneDirection, forceGo)
		ctx := context.Background()
		said := []string{
			"my rent is 5000",
			"my rent is 8000",
			"my dog's name is really Zeytin now",
			"my dog's name is really Boncuk now",
			"I picked plan a",
			"I picked plan b",
		}
		for _, m := range said {
			if err := s.SaveInteraction(ctx, AllProjects, m, "noted"); err != nil {
				t.Fatal(err)
			}
		}
		if s.Count() != len(said) {
			t.Fatalf("Count = %d, want %d: a new statement was dropped", s.Count(), len(said))
		}
	})
}

// TestSaveInteraction_ARepeatRefreshesTheOldOne: the same words again are not
// stored twice, but the memory becomes recent again.
func TestSaveInteraction_ARepeatRefreshesTheOldOne(t *testing.T) {
	eachMode(t, func(t *testing.T, forceGo bool) {
		s := duplicateStore(t, oneDirection, forceGo)
		ctx := context.Background()
		if err := s.SaveInteraction(ctx, AllProjects, "My rent is 5000.", "noted"); err != nil {
			t.Fatal(err)
		}
		backdateMemory(t, s, "5000", time.Now().UTC().AddDate(0, -6, 0))
		if err := s.SaveInteraction(ctx, AllProjects, "my rent is 5000", "noted"); err != nil {
			t.Fatal(err)
		}
		rows, total, err := s.ListConversationMemories(ctx, 10, 0)
		if err != nil || total != 1 {
			t.Fatalf("rows = %d, %v", total, err)
		}
		if at, err := time.Parse(time.RFC3339, rows[0].Timestamp); err != nil || time.Since(at) > time.Hour {
			t.Fatalf("timestamp = %s, want now", rows[0].Timestamp)
		}
	})
}

// TestSearchPaths_UseTheSameScale: both search paths must give a pair of
// vectors the same score, or one threshold means two things. The two used to
// differ: 0.35 was "cosine -0.3" with sqlite-vec and 0.35 without it.
func TestSearchPaths_UseTheSameScale(t *testing.T) {
	embed := func(_ context.Context, text string) ([]float32, error) {
		switch {
		case strings.Contains(text, "same"):
			return []float32{1, 0, 0}, nil
		case strings.Contains(text, "half"):
			return []float32{0.6, 0.8, 0}, nil
		case strings.Contains(text, "unrelated"):
			return []float32{0, 0, 1}, nil
		}
		return []float32{1, 0, 0}, nil
	}
	eachMode(t, func(t *testing.T, forceGo bool) {
		s := duplicateStore(t, embed, forceGo)
		ctx := context.Background()
		for _, m := range []string{"same", "half", "unrelated"} {
			if err := s.SaveInteraction(ctx, AllProjects, m, ""); err != nil {
				t.Fatal(err)
			}
		}
		search := s.goSearch
		if s.useVec {
			search = s.vecSearch
		}
		got, err := search(ctx, []float32{1, 0, 0}, 10, 0, AllProjects)
		if err != nil || len(got) != 3 {
			t.Fatalf("search = %+v, %v", got, err)
		}
		for i, want := range []float32{1, 0.6, 0} {
			if d := got[i].Similarity - want; d > 0.01 || d < -0.01 {
				t.Errorf("%q = %.3f, want %.1f", got[i].UserMsg, got[i].Similarity, want)
			}
		}
		if got, _ = search(ctx, []float32{1, 0, 0}, 10, 0.25, AllProjects); len(got) != 2 {
			t.Errorf("above 0.25: %d rows, want 2 (the unrelated one is dropped)", len(got))
		}
	})
}
