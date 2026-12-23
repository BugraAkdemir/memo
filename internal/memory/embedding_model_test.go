// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"testing"
)

// fixedEmbedding embeds everything with the given vector.
func fixedEmbedding(vec ...float32) EmbeddingFunc {
	return func(context.Context, string) ([]float32, error) { return vec, nil }
}

func openWithModel(t *testing.T, dir, model string, forceGo bool, embed EmbeddingFunc, dim int) *Store {
	t.Helper()
	s, err := NewStore(StoreConfig{Dir: dir, Dimension: dim, EmbeddingFunc: embed, EmbeddingModel: model, ForceGoFallback: forceGo})
	if err != nil {
		t.Fatalf("NewStore(%s): %v", model, err)
	}
	return s
}

// TestEmbeddingModelSwitch_RebuildsTheVectors: a model with another vector
// size showed as running while nothing got a vector, and another model of the
// same size was compared with vectors it did not make. Either way the texts
// stay and get vectors of the new model.
func TestEmbeddingModelSwitch_RebuildsTheVectors(t *testing.T) {
	fastBackfill(t)
	eachMode(t, func(t *testing.T, forceGo bool) {
		ctx := context.Background()
		dir := t.TempDir()
		unembedded := func(s *Store, want int, when string) {
			t.Helper()
			if got := s.Stats().Unembedded; got != want || s.Count() != 2 {
				t.Fatalf("%s: %d of %d memories without a vector, want %d of 2", when, got, s.Count(), want)
			}
		}
		found := func(s *Store, query []float32, when string) {
			t.Helper()
			search := s.goSearch
			if s.useVec {
				search = s.vecSearch
			}
			if got, err := search(ctx, query, 5, 0.9, AllProjects); err != nil || len(got) != 2 {
				t.Fatalf("%s: search by meaning = %d rows, %v; want 2", when, len(got), err)
			}
		}

		a := openWithModel(t, dir, "a.gguf", forceGo, fixedEmbedding(1, 0, 0), 3)
		if err := a.SaveInteraction(ctx, AllProjects, "first memory", "ok"); err != nil {
			t.Fatal(err)
		}
		if err := a.SaveExplicit(ctx, AllProjects, "second memory", ""); err != nil {
			t.Fatal(err)
		}
		unembedded(a, 0, "model a")
		a.Close()

		// The same model again: nothing to do.
		a = openWithModel(t, dir, "a.gguf", forceGo, fixedEmbedding(1, 0, 0), 3)
		unembedded(a, 0, "model a again")
		a.Close()

		// Another model of the same size.
		b := openWithModel(t, dir, "b.gguf", forceGo, fixedEmbedding(0, 1, 0), 3)
		unembedded(b, 2, "model b before the backfill")
		if n, err := b.BackfillEmbeddings(ctx); err != nil || n != 2 {
			t.Fatalf("backfill = %d, %v", n, err)
		}
		found(b, []float32{0, 1, 0}, "model b")
		b.Close()

		// Another size.
		c := openWithModel(t, dir, "c.gguf", forceGo, fixedEmbedding(0, 0, 0, 0, 1), 5)
		unembedded(c, 2, "model c before the backfill")
		if n, err := c.BackfillEmbeddings(ctx); err != nil || n != 2 {
			t.Fatalf("backfill = %d, %v", n, err)
		}
		found(c, []float32{0, 0, 0, 0, 1}, "model c")
		c.Close()
	})
}

// TestPlaceholderStore_DoesNotMixVectors: before the embedding server is up
// (or after it was stopped) the store is wired to the chat server. What that
// answers must not end up among the vectors of the real model.
func TestPlaceholderStore_DoesNotMixVectors(t *testing.T) {
	fastBackfill(t)
	ctx := context.Background()
	dir := t.TempDir()
	a := openWithModel(t, dir, "a.gguf", true, fixedEmbedding(1, 0, 0), 3)
	if err := a.SaveInteraction(ctx, AllProjects, "with the model", "ok"); err != nil {
		t.Fatal(err)
	}
	a.Close()

	p := openWithModel(t, dir, "", true, fixedEmbedding(0, 1, 0), 3)
	if got := p.Stats().Unembedded; got != 0 {
		t.Fatalf("the placeholder dropped %d vectors", got)
	}
	if err := p.SaveInteraction(ctx, AllProjects, "without the model", "ok"); err != nil {
		t.Fatal(err)
	}
	if got := p.Stats().Unembedded; got != 1 || p.Count() != 2 {
		t.Fatalf("Unembedded = %d of %d, want the new one only", got, p.Count())
	}
	p.Close()

	a = openWithModel(t, dir, "a.gguf", true, fixedEmbedding(1, 0, 0), 3)
	defer a.Close()
	if n, err := a.BackfillEmbeddings(ctx); err != nil || n != 1 {
		t.Fatalf("backfill = %d, %v; want the one saved meanwhile", n, err)
	}
}
