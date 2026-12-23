// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"testing"

	"memo/internal/config"
	"memo/internal/memory"
)

func extractionApp(t *testing.T, answer string) (*App, *memory.Store) {
	t.Helper()
	store := newExtractionTestStore(t)
	return &App{
		store:              store,
		providerRouter:     newExtractionTestRouter(t, answer),
		activeProviderName: "test",
		cfg:                &config.AppConfig{Memory: config.MemoryConfig{AutoFactExtraction: true, MemoryEnabled: true}},
	}, store
}

func factTexts(t *testing.T, store *memory.Store) map[string]bool {
	t.Helper()
	facts, err := store.GetPinnedFacts(context.Background(), memory.AllProjects)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, f := range facts {
		out[f.Content] = true
	}
	return out
}

// TestExtraction_ANewStatementReplacesTheOldOne: after a move Memo used to
// keep "lives in Ankara" and "lives in Istanbul" and could use either.
func TestExtraction_ANewStatementReplacesTheOldOne(t *testing.T) {
	a, store := extractionApp(t, "REPLACE 1: User lives in Istanbul\nUser likes tea")
	ctx := context.Background()
	if err := store.SaveExplicit(ctx, memory.AllProjects, "User lives in Ankara", "auto-extracted"); err != nil {
		t.Fatal(err)
	}
	a.extractAndPinFacts(ctx, "", "I moved to Istanbul", 1)

	facts := factTexts(t, store)
	if len(facts) != 2 || !facts["User lives in Istanbul"] || !facts["User likes tea"] {
		t.Fatalf("facts = %v", facts)
	}
	gone, _, err := store.ListDeleted(ctx, 10, 0)
	if err != nil || len(gone) != 1 || gone[0].Reason != memory.ReasonReplaced || gone[0].ReplacedBy != "User lives in Istanbul" {
		t.Fatalf("the old fact must stay visible as replaced: %+v, %v", gone, err)
	}
}

// TestExtraction_NeverReplacesWhatThePersonWrote: the new fact is saved next
// to it, and the person's line stays.
func TestExtraction_NeverReplacesWhatThePersonWrote(t *testing.T) {
	a, store := extractionApp(t, "REPLACE 1: User lives in Istanbul")
	ctx := context.Background()
	if err := store.SaveExplicit(ctx, memory.AllProjects, "User lives in Ankara", ""); err != nil {
		t.Fatal(err)
	}
	a.extractAndPinFacts(ctx, "", "I moved to Istanbul", 1)
	if facts := factTexts(t, store); len(facts) != 2 || !facts["User lives in Ankara"] || !facts["User lives in Istanbul"] {
		t.Fatalf("facts = %v", facts)
	}
}

func TestResolveReplacement(t *testing.T) {
	known := []memory.MemoryResult{{ID: "a", Content: "User lives in Ankara"}, {ID: "b", Content: "User's rent is 5000 lira"}}
	for _, c := range []struct{ line, fact, old string }{
		{"User likes tea", "User likes tea", ""},
		{"REPLACE 2: User's rent is 8000 lira", "User's rent is 8000 lira", "b"},
		{"replace #1 - User lives in Izmir", "User lives in Izmir", "a"},
		{"REPLACE 7: User lives in Izmir", "User lives in Izmir", ""}, // not offered
		{"REPLACE 1: User plays chess", "User plays chess", ""},       // wrong number: nothing in common
		{"REPLACE the old one", "", ""},
	} {
		if fact, old := resolveReplacement(c.line, known); fact != c.fact || old != c.old {
			t.Errorf("resolveReplacement(%q) = %q, %q; want %q, %q", c.line, fact, old, c.fact, c.old)
		}
	}
}

// TestUpdatePinnedFact_KeepsTheOldTextRestorable: an edit in Settings of a
// fact that is not in the notes.
func TestUpdatePinnedFact_KeepsTheOldTextRestorable(t *testing.T) {
	a, store := extractionApp(t, "NONE")
	ctx := context.Background()
	if err := store.SaveExplicit(ctx, memory.ProjectScope("p_a"), "Deploys on Friday", "rule"); err != nil {
		t.Fatal(err)
	}
	facts, _ := store.GetPinnedFacts(ctx, memory.AllProjects)
	if err := a.UpdatePinnedFact(facts[0].ID, "Never deploys on Friday", ""); err != nil {
		t.Fatal(err)
	}
	facts, _ = store.GetPinnedFacts(ctx, memory.ProjectScope("p_a"))
	if len(facts) != 1 || facts[0].Content != "Never deploys on Friday" || facts[0].Tags != "rule" {
		t.Fatalf("the edited fact must stay a rule of its project: %+v", facts)
	}
	if gone, _, _ := store.ListDeleted(ctx, 10, 0); len(gone) != 1 || gone[0].Content != "Deploys on Friday" {
		t.Fatalf("recently deleted = %+v", gone)
	}
}
