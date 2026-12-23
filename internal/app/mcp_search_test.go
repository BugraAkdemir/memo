// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"memo/internal/config"
	"memo/internal/mcpserver"
	"memo/internal/memory"
)

// twelve facts that have nothing to do with a telescope.
var unrelatedFacts = []string{
	"Prefers answers in Turkish", "Drinks filter coffee every morning", "Lives near the harbour",
	"Uses a mechanical keyboard", "Cat is called Zeytin", "Plays chess on Sundays",
	"Allergic to peanuts", "Commutes by bicycle", "Favourite colour is green",
	"Works remotely since spring", "Reads science fiction novels", "Birthday is in October",
}

// newMCPSearchApp builds an App whose embedding puts every fact fairly close
// to every query (as real sentence embeddings do) and the conversation about
// the mirror closest.
func newMCPSearchApp(t *testing.T, down *atomic.Bool) *App {
	t.Helper()
	store, err := memory.NewStore(memory.StoreConfig{
		Dir:             t.TempDir(),
		Dimension:       4,
		ForceGoFallback: true,
		EmbeddingFunc: func(_ context.Context, text string) ([]float32, error) {
			if down.Load() {
				return nil, errors.New("connection refused")
			}
			if strings.Contains(text, "mirror") || strings.Contains(text, "optics") {
				return []float32{1, 0, 0, 0}, nil
			}
			return []float32{0.9, 0.4, 0, 0}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	for _, fact := range unrelatedFacts {
		if err := store.SaveExplicit(ctx, memory.ProjectScope(""), fact, "profile"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveInteraction(ctx, memory.ProjectScope(""), "Let us build the telescope with a silver mirror", "Noted: silver mirror"); err != nil {
		t.Fatal(err)
	}
	return &App{store: store, cfg: &config.AppConfig{Memory: config.MemoryConfig{MemoryEnabled: true, TopK: 8, MinSimilarity: 0.35, PinnedFactsPerTurn: 10}}}
}

// The more facts a user saved, the less a search used to find: ten of them
// always came first. A matching conversation has to win over facts that only
// happen to be somewhere near the query.
func TestMCPSearchMemory_FindsTheConversationBehindManyFacts(t *testing.T) {
	var down atomic.Bool
	b := mcpBackend{newMCPSearchApp(t, &down)}
	general := mcpserver.MemoryAccess{General: true}

	// Found by meaning only: no word of the query is in the conversation.
	items, err := b.SearchMemory(context.Background(), general, "which optics did we choose", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 || len(items) > 8 || !strings.Contains(items[0].Content, "silver mirror") {
		t.Fatalf("conversation is not the first hit: %+v", items)
	}
	if items[0].Kind != mcpserver.MemoryKindConversation || items[0].Match == "" {
		t.Fatalf("hit does not say what it is and why it matched: %+v", items[0])
	}

	// A fact that matches is found by the same search.
	items, err = b.SearchMemory(context.Background(), general, "bicycle", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 || !strings.Contains(items[0].Content, "bicycle") || items[0].Kind != mcpserver.MemoryKindFact {
		t.Fatalf("saved fact not found first: %+v", items)
	}
}

func TestMCPSearchMemory_WithoutEmbeddingsReturnsOnlyMatches(t *testing.T) {
	var down atomic.Bool
	b := mcpBackend{newMCPSearchApp(t, &down)}
	down.Store(true)
	items, err := b.SearchMemory(context.Background(), mcpserver.MemoryAccess{General: true}, "telescope", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !strings.Contains(items[0].Content, "telescope") || items[0].Match != "words" {
		t.Fatalf("keyword search = %+v", items)
	}
}

func TestMCPSearchMemory_StoreNotReadyIsAnErrorNotAnEmptyResult(t *testing.T) {
	b := mcpBackend{&App{cfg: &config.AppConfig{}}}
	if _, err := b.SearchMemory(context.Background(), mcpserver.MemoryAccess{General: true}, "x", 8); !errors.Is(err, errMCPMemoryNotReady) {
		t.Fatalf("err = %v", err)
	}
}
