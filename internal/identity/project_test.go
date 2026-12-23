// SPDX-License-Identifier: AGPL-3.0-or-later

package identity

import (
	"strings"
	"testing"

	"memo/internal/memory"
)

func TestBuildProjectSystemPrompt_CarriesNothingThatIdentifiesThePerson(t *testing.T) {
	id := New("Ayşe Kaya", "Memo", "casual", "You are Memo. The user's name is Ayşe Kaya.", false)
	id.SetLearnedStyleNotes("Ayşe likes terse answers and pirate jokes.")

	// Sanity: the ordinary prompt does carry them, so the assertions below mean
	// something.
	ordinary := id.BuildSystemPrompt(nil, true, true, true, false, false)
	if !strings.Contains(ordinary, "Ayşe") {
		t.Fatalf("test setup: the ordinary prompt should contain the user's name:\n%s", ordinary)
	}

	got := id.BuildProjectSystemPrompt(true, true, true, false, false)
	for _, leak := range []string{"Ayşe", "Kaya", "pirate", "terse answers"} {
		if strings.Contains(got, leak) {
			t.Errorf("project system prompt leaks %q:\n%s", leak, got)
		}
	}
	if !strings.Contains(got, "Memo") {
		t.Errorf("project prompt lost the assistant's own identity:\n%s", got)
	}
	if !strings.Contains(got, "the user") {
		t.Errorf("project prompt should refer to \"the user\":\n%s", got)
	}
}

func TestBuildProjectMemoryBlock_DoesNotNameThePerson(t *testing.T) {
	id := New("Ayşe Kaya", "Memo", "casual", "", false)
	mems := []memory.MemoryResult{{ID: "1", Content: "[t] User: the build uses make", UserMsg: "the build uses make", Similarity: 0.9}}

	if !strings.Contains(id.BuildMemoryBlock(mems, true, 0), "Ayşe") {
		t.Fatal("test setup: the ordinary memory block names the user")
	}
	got := id.BuildProjectMemoryBlock(mems, true, 0)
	if strings.Contains(got, "Ayşe") || strings.Contains(got, "Kaya") {
		t.Fatalf("project memory block names the person:\n%s", got)
	}
	if !strings.Contains(got, "the build uses make") {
		t.Fatalf("project memory block dropped its content:\n%s", got)
	}
}

// What an account may not use is neither told to the model nor promised by it.
// How the owner wants Memo to behave stays.
func TestBuildLimitedSystemPrompt(t *testing.T) {
	id := New("Ayşe", "Memo", "casual", "Answer like a patient teacher.", false)
	id.SetLearnedStyleNotes("Ayşe likes terse answers.")
	const (
		learned  = "terse answers"
		notes    = "automatically create a reminder"
		keeps    = "saved to your memory"
		noEvents = "may not use the calendar"
		noMemory = "may not use the memory"
	)
	for name, c := range map[string]struct {
		no              Withheld
		contains, lacks []string
	}{
		"calendar": {Withheld{Calendar: true}, []string{learned, keeps, noEvents}, []string{notes, noMemory}},
		"memory":   {Withheld{Memory: true}, []string{notes, noMemory}, []string{learned, keeps, noEvents}},
		"both":     {Withheld{Memory: true, Calendar: true}, []string{noEvents, noMemory}, []string{learned, notes, keeps}},
	} {
		got := id.BuildLimitedSystemPrompt(c.no, false, nil, true, false, true, true, true)
		for _, want := range append(c.contains, "patient teacher", "WhatsApp") {
			if !strings.Contains(got, want) {
				t.Errorf("without the %s: %q is missing:\n%s", name, want, got)
			}
		}
		for _, leak := range c.lacks {
			if strings.Contains(got, leak) {
				t.Errorf("without the %s: %q is still there:\n%s", name, leak, got)
			}
		}
	}
	// In a project chat the person is not named either.
	if got := id.BuildLimitedSystemPrompt(Withheld{Memory: true}, true, nil, true, true, true, false, false); strings.Contains(got, "Ayşe") ||
		strings.Contains(got, "patient teacher") || !strings.Contains(got, noMemory) {
		t.Errorf("project chat:\n%s", got)
	}
	// Nothing withheld: the ordinary prompt, to the letter.
	if id.BuildLimitedSystemPrompt(Withheld{}, false, nil, true, true, true, true, true) != id.BuildSystemPrompt(nil, true, true, true, true, true) {
		t.Error("the prompt of an account with all boxes differs from the owner's")
	}
}
