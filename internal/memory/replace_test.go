// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestUpdatePinned_NewTextIsRecent: a fact corrected in the notes counts as
// said now, so it wins over an older one that disagrees — and the prompt
// tells the model that rule.
func TestUpdatePinned_NewTextIsRecent(t *testing.T) {
	s := scopeStore(t, true)
	ctx := context.Background()
	w := PinnedWrite{Content: "lives in Ankara", MDID: "m-aaaaaa", MDHash: "h1", MDNote: "Facts"}
	id, _, err := s.InsertPinned(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	backdateMemory(t, s, "Ankara", time.Now().UTC().AddDate(-1, 0, 0))
	at := func() time.Time {
		t.Helper()
		rows, err := s.ListPinned(ctx, AllProjects)
		if err != nil || len(rows) != 1 {
			t.Fatalf("ListPinned = %+v, %v", rows, err)
		}
		ts, err := time.Parse(time.RFC3339, rows[0].Timestamp)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	w.MDHash, w.Tags = "h2", "rule" // only the kind changed: not said again
	if err := s.UpdatePinned(ctx, id, w); err != nil {
		t.Fatal(err)
	}
	if time.Since(at()) < 24*time.Hour {
		t.Fatal("a new kind made the fact recent")
	}
	w.MDHash, w.Content = "h3", "lives in Istanbul"
	if err := s.UpdatePinned(ctx, id, w); err != nil {
		t.Fatal(err)
	}
	if time.Since(at()) > time.Hour {
		t.Fatal("the corrected fact still has its old date")
	}

	facts, _ := s.GetPinnedFacts(ctx, AllProjects)
	for _, render := range []func([]MemoryResult) string{FormatMemoriesUserOnly, FormatMemoriesForPrompt} {
		if !strings.Contains(render(facts), "later recorded_at is current") {
			t.Error("the prompt does not say which of two contradicting memories counts")
		}
	}
}
