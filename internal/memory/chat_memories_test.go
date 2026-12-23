// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"strings"
	"testing"
)

// TestForgetChat: deleting a private chat used to leave everything Memo had
// kept of it, and nothing said which memories those were.
func TestForgetChat(t *testing.T) {
	ctx := context.Background()
	s := newRecallStore(t, bagOfWordsEmbedding(32), 32)
	here, there := AllProjects.InChat("c1"), AllProjects.InChat("c2")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SaveInteraction(ctx, here, "the surgery is on Monday", "noted"))
	must(s.SaveInteraction(ctx, here, strings.Repeat("a long story about the hospital ", 60), "noted"))
	must(s.SaveInteraction(ctx, there, "bread needs yeast", "right"))
	must(s.SaveInteraction(ctx, AllProjects, "saved by an older version", "ok"))
	_, _, err := s.LearnFact(ctx, here, "User has surgery on Monday", "")
	must(err)
	must(s.SaveExplicit(ctx, here, "My doctor is called Deniz", "")) // typed by the person

	facts, turns, err := s.CountFromChat(ctx, "c1")
	must(err)
	if facts != 1 || turns < 3 { // the long message is more than one row
		t.Fatalf("CountFromChat = %d facts, %d messages", facts, turns)
	}
	if f, n, err := s.CountFromChat(ctx, ""); err != nil || f != 0 || n != 0 {
		t.Fatalf("an unknown chat matched the old rows: %d, %d, %v", f, n, err)
	}
	before := s.Count()
	n, err := s.ForgetChat(ctx, "c1")
	must(err)
	if n != facts+turns || s.Count() != before-n {
		t.Fatalf("ForgetChat = %d, count %d -> %d", n, before, s.Count())
	}
	left, err := s.GetPinnedFacts(ctx, AllProjects)
	must(err)
	if len(left) != 1 || left[0].Content != "My doctor is called Deniz" {
		t.Fatalf("what the person saved must stay: %+v", left)
	}
	if back, err := s.UndoLastDelete(ctx); err != nil || back != n {
		t.Fatalf("restored %d of %d, %v", back, n, err)
	}
}

// TestUndoLearned brings back the fact the learned one had replaced, and
// leaves alone what a person has made their own.
func TestUndoLearned(t *testing.T) {
	ctx := context.Background()
	s := newRecallStore(t, bagOfWordsEmbedding(32), 32)
	old, _, err := s.LearnFact(ctx, AllProjects.InChat("c1"), "User lives in Ankara", "")
	if err != nil {
		t.Fatal(err)
	}
	id, replaced, err := s.LearnFact(ctx, AllProjects.InChat("c2"), "User lives in Izmir", old)
	if err != nil || !replaced {
		t.Fatalf("LearnFact: %v, %v", replaced, err)
	}
	if ok, err := s.UndoLearned(ctx, id); err != nil || !ok {
		t.Fatalf("UndoLearned = %v, %v", ok, err)
	}
	facts, err := s.GetPinnedFacts(ctx, AllProjects)
	if err != nil || len(facts) != 1 || facts[0].Content != "User lives in Ankara" || facts[0].SessionID != "c1" {
		t.Fatalf("facts = %+v, %v", facts, err)
	}
	if ok, err := s.UndoLearned(ctx, id); err != nil || ok {
		t.Fatalf("a second undo = %v, %v", ok, err)
	}
	if rejected, err := s.RejectedFacts(ctx); err != nil || len(rejected) != 1 || rejected[0] != "User lives in Izmir" {
		t.Fatalf("RejectedFacts = %v, %v", rejected, err)
	}
	if err := s.SaveExplicit(ctx, AllProjects, "I play chess", ""); err != nil {
		t.Fatal(err)
	}
	facts, _ = s.GetPinnedFacts(ctx, AllProjects)
	for _, f := range facts {
		if f.Content != "I play chess" {
			continue
		}
		if ok, err := s.UndoLearned(ctx, f.ID); err != nil || ok {
			t.Fatalf("undo removed what the person wrote: %v, %v", ok, err)
		}
	}
}
