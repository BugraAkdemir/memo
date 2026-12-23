// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// switchedEmbedding is an embedding model that can be away.
func switchedEmbedding(away *atomic.Bool) EmbeddingFunc {
	return func(ctx context.Context, text string) ([]float32, error) {
		if away.Load() {
			return nil, errors.New("connection refused")
		}
		return scopeEmbedding(ctx, text)
	}
}

func fastBackfill(t *testing.T) {
	t.Helper()
	old := backfillPause
	backfillPause = 0
	t.Cleanup(func() { backfillPause = old })
}

// TestSaveInteraction_WithoutAModelIsKeptAndEmbeddedLater: with no embedding
// model running every conversation was lost for good, although keyword search
// needs no vector. Starting the model later recovered nothing.
func TestSaveInteraction_WithoutAModelIsKeptAndEmbeddedLater(t *testing.T) {
	eachMode(t, func(t *testing.T, forceGo bool) {
		fastBackfill(t)
		var away atomic.Bool
		away.Store(true)
		s := duplicateStore(t, switchedEmbedding(&away), forceGo)
		ctx := context.Background()

		for _, m := range []string{"coffee beans from Izmir", "coffee beans from Izmir", "coffee grinder is broken"} {
			if err := s.SaveInteraction(ctx, AllProjects, m, "noted"); err != nil {
				t.Fatalf("SaveInteraction without a model: %v", err)
			}
		}
		if err := s.SaveExplicit(ctx, AllProjects, "coffee without sugar", ""); err != nil {
			t.Fatal(err)
		}
		if s.Count() != 3 {
			t.Fatalf("Count = %d, want 3 (the repeat is not stored twice)", s.Count())
		}
		if got := s.Stats().Unembedded; got != 3 {
			t.Fatalf("Unembedded = %d, want 3", got)
		}
		if s.useFTS {
			if got, _ := s.RetrieveLexicalContext(ctx, AllProjects, "grinder", 5); !containsMemory(got, "broken") {
				t.Fatalf("keyword search misses it: %+v", got)
			}
		}
		// Still away: nothing done, nothing lost.
		if n, err := s.BackfillEmbeddings(ctx); n != 0 || err == nil {
			t.Fatalf("backfill without a model = %d, %v", n, err)
		}

		away.Store(false)
		if n, err := s.BackfillEmbeddings(ctx); err != nil || n != 3 {
			t.Fatalf("BackfillEmbeddings = %d, %v; want 3", n, err)
		}
		if got := s.Stats().Unembedded; got != 0 {
			t.Fatalf("Unembedded = %d after the backfill", got)
		}
		emb, _ := s.embed(ctx, "coffee grinder")
		search := s.goSearch
		if s.useVec {
			search = s.vecSearch
		}
		if got, err := search(ctx, emb, 1, 0.9, AllProjects); err != nil || !containsMemory(got, "broken") {
			t.Fatalf("search by meaning after the backfill = %+v, %v", got, err)
		}
		if n, err := s.BackfillEmbeddings(ctx); err != nil || n != 0 {
			t.Fatalf("second backfill = %d, %v", n, err)
		}
	})
}

// TestSaveInteraction_AHangingModelDoesNotCostTheMemory: the embedding call
// uses up the whole time budget of the save; the text is written anyway, and
// a long message does not wait for the model once per chunk.
func TestSaveInteraction_AHangingModelDoesNotCostTheMemory(t *testing.T) {
	var calls atomic.Int32
	s := duplicateStore(t, func(ctx context.Context, _ string) ([]float32, error) {
		calls.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := s.SaveInteraction(ctx, AllProjects, strings.Repeat("word ", 2000), "ok"); err != nil {
		t.Fatalf("SaveInteraction: %v", err)
	}
	if s.Count() < 2 {
		t.Fatalf("Count = %d, want every chunk", s.Count())
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("asked the hanging model %d times", n)
	}
}

// TestBackfill_SkipsATextTheModelRefuses instead of stopping at it forever.
func TestBackfill_SkipsATextTheModelRefuses(t *testing.T) {
	fastBackfill(t)
	var away atomic.Bool
	away.Store(true)
	embed := switchedEmbedding(&away)
	s := duplicateStore(t, func(ctx context.Context, text string) ([]float32, error) {
		if strings.Contains(text, "poison") {
			return nil, errors.New("status 400")
		}
		return embed(ctx, text)
	}, true)
	ctx := context.Background()
	for _, m := range []string{"coffee one", "poison", "coffee two"} {
		if err := s.SaveInteraction(ctx, AllProjects, m, ""); err != nil {
			t.Fatal(err)
		}
	}
	away.Store(false)
	if n, err := s.BackfillEmbeddings(ctx); err != nil || n != 2 {
		t.Fatalf("BackfillEmbeddings = %d, %v; want 2", n, err)
	}
}
