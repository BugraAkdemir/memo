package memory

import (
	"context"
	"testing"
)

func TestLookup(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(StoreConfig{Dir: t.TempDir(), Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	defer store.Close()
	for _, text := range []string{"User grinds coffee by hand", "User likes the mountain"} {
		if err := store.SaveExplicit(ctx, AllProjects, text, ""); err != nil {
			t.Fatal(err)
		}
	}
	facts, err := store.GetPinnedFacts(ctx, AllProjects)
	if err != nil || len(facts) != 2 {
		t.Fatalf("facts = %+v, %v", facts, err)
	}
	if _, err := store.DeleteByUUIDs(ctx, []string{facts[1].ID}); err != nil {
		t.Fatal(err)
	}
	found, err := store.Lookup(ctx, []string{facts[0].ID, facts[1].ID, "never"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[facts[0].ID].Content != facts[0].Content || found[facts[0].ID].Source != "explicit" {
		t.Errorf("found %+v, want only what is still there", found)
	}
	if found, err := store.Lookup(ctx, nil); err != nil || len(found) != 0 {
		t.Errorf("nothing asked: %+v, %v", found, err)
	}
}

func TestInPrompt(t *testing.T) {
	memories := []MemoryResult{
		{ID: "a", UserMsg: "one", Content: "[t] User: one\nAssistant: ok"},
		{ID: "b", Content: "two"},
	}
	block := FormatMemoriesUserOnly(memories)
	if got := InPrompt(memories, block); len(got) != 2 {
		t.Errorf("the whole block has %d memories, want 2", len(got))
	}
	if got := InPrompt(memories, FormatMemoriesUserOnly(memories[:1])); len(got) != 1 || got[0].ID != "a" {
		t.Errorf("a cut block has %+v, want the first", got)
	}
	if got := InPrompt(memories, ""); got != nil {
		t.Errorf("no block has %+v", got)
	}
	if OwnWords(memories[0]) != "one" || OwnWords(memories[1]) != "two" {
		t.Errorf("own words: %q, %q", OwnWords(memories[0]), OwnWords(memories[1]))
	}
}
