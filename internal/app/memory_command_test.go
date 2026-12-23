// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"memo/internal/config"
	"memo/internal/memory"
)

func commandApp(t *testing.T) (*App, *memory.Store) {
	t.Helper()
	store := newExtractionTestStore(t)
	return &App{store: store, cfg: &config.AppConfig{
		Identity: config.IdentityConfig{UILanguage: "en"},
		Memory:   config.MemoryConfig{MemoryEnabled: true},
	}}, store
}

func command(t *testing.T, a *App, text string) string {
	t.Helper()
	reply, ok := a.memoryCommand("", text)
	if !ok || reply == "" {
		t.Fatalf("memoryCommand(%q) = %q, %v", text, reply, ok)
	}
	return reply
}

// TestMemoryCommand_ForgetAsksFirst: /forget only lists; the memory goes with
// /forget! and comes back with /unforget.
func TestMemoryCommand_ForgetAsksFirst(t *testing.T) {
	a, store := commandApp(t)
	command(t, a, "/remember Ali is my brother")
	command(t, a, "/hatırla kaliteli kalem severim")
	if store.Count() != 2 {
		t.Fatalf("Count = %d after two /remember", store.Count())
	}

	reply := command(t, a, "/forget ali")
	if !strings.Contains(reply, "Ali is my brother") || !strings.Contains(reply, "/forget! ali") || strings.Contains(reply, "kaliteli") {
		t.Fatalf("preview:\n%s", reply)
	}
	if store.Count() != 2 {
		t.Fatal("the preview deleted something")
	}

	command(t, a, "/forget! ali")
	facts, _ := store.GetPinnedFacts(context.Background(), memory.AllProjects)
	if len(facts) != 1 || !strings.Contains(facts[0].Content, "kaliteli") {
		t.Fatalf("left after /forget!: %+v", facts)
	}
	command(t, a, "/unforget")
	if store.Count() != 2 {
		t.Fatalf("Count = %d after /unforget", store.Count())
	}
}

// TestMemoryCommand_ForgetListsTenAndTheCount and points to old chat messages
// instead of deleting them.
func TestMemoryCommand_ForgetListsTenAndTheCount(t *testing.T) {
	a, store := commandApp(t)
	ctx := context.Background()
	for i := range 12 {
		if err := store.SaveExplicit(ctx, memory.AllProjects, fmt.Sprintf("Ali fact %d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveInteraction(ctx, memory.AllProjects, "Ali called today", "ok"); err != nil {
		t.Fatal(err)
	}
	reply := command(t, a, "/forget ali")
	if !strings.Contains(reply, "12") || !strings.Contains(reply, "10. ") || strings.Contains(reply, "11. ") || !strings.Contains(reply, "+chats") {
		t.Fatalf("preview:\n%s", reply)
	}
	command(t, a, "/forget! ali")
	if store.Count() != 1 {
		t.Fatalf("Count = %d; the chat message must stay", store.Count())
	}
	if reply = command(t, a, "/forget ali +chats"); !strings.Contains(reply, "Ali called today") {
		t.Fatalf("chat preview:\n%s", reply)
	}
	command(t, a, "/forget! ali +chats")
	if store.Count() != 0 {
		t.Fatalf("Count = %d after deleting the chat message too", store.Count())
	}
}

func TestMemoryCommand_LeavesEverythingElseAlone(t *testing.T) {
	a, store := commandApp(t)
	for _, text := range []string{"forget it", "/unutma beni", "/skill", "please /forget ali"} {
		if _, ok := a.memoryCommand("", text); ok {
			t.Errorf("%q was taken for a memory command", text)
		}
	}
	// No words, or a wildcard: usage, nothing deleted.
	if err := store.SaveExplicit(context.Background(), memory.AllProjects, "stays", ""); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"/forget", "/forget! %", "/forget! _"} {
		command(t, a, text)
	}
	if store.Count() != 1 {
		t.Fatal("a wildcard deleted something")
	}
}

// TestMemoryCommand_RememberSaysWhenMemoryIsOff: it must not claim a save.
func TestMemoryCommand_RememberSaysWhenMemoryIsOff(t *testing.T) {
	a, store := commandApp(t)
	a.cfg.Memory.MemoryEnabled = false
	if reply := command(t, a, "/remember x y z"); strings.Contains(reply, "✓") {
		t.Fatalf("reply = %q", reply)
	}
	if store.Count() != 0 {
		t.Fatal("saved while memory is off")
	}
}

// TestDeleteExplicitMemory_OldClients: the one-step endpoint deletes whole
// words in saved facts only, and refuses a bare wildcard or two letters.
func TestDeleteExplicitMemory_OldClients(t *testing.T) {
	a, store := commandApp(t)
	ctx := context.Background()
	for _, f := range []string{"Zeytin is my dog", "Zeytinyağı aldım"} {
		if err := store.SaveExplicit(ctx, memory.AllProjects, f, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"%", "my", "__"} {
		if n, err := a.DeleteExplicitMemory(p); n != 0 || !errors.Is(err, memory.ErrNoWords) {
			t.Errorf("DeleteExplicitMemory(%q) = %d, %v", p, n, err)
		}
	}
	if n, err := a.DeleteExplicitMemory("zeytin"); err != nil || n != 1 {
		t.Fatalf("DeleteExplicitMemory = %d, %v; want the dog only", n, err)
	}
}
