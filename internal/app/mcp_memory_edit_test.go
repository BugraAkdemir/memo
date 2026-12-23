// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"memo/internal/mcpserver"
	"memo/internal/memory"
)

func newMCPMemoryApp(t *testing.T) mcpBackend {
	t.Helper()
	var down atomic.Bool
	b := mcpBackend{newMCPSearchApp(t, &down)}
	down.Store(true) // keyword search is enough here
	return b
}

func TestMCPMemory_CorrectingAFactLeavesOneFact(t *testing.T) {
	b, ctx := newMCPMemoryApp(t), context.Background()
	general := mcpserver.MemoryAccess{General: true}
	tags := []string{"mcp", "mcp:c1", "decision"}

	saved, err := b.SaveMemory(ctx, general, "The backend is built with yarn workspaces", tags, false)
	if err != nil || !saved.New || saved.ID == "" {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	again, err := b.SaveMemory(ctx, general, "the backend is built with  yarn workspaces.", tags, true)
	if err != nil || again.New || again.ID != saved.ID || again.Similar != "" {
		t.Fatalf("the same fact again = %+v, %v", again, err)
	}
	near, err := b.SaveMemory(ctx, general, "The backend is built with pnpm workspaces", tags, false)
	if err != nil || near.New || near.ID != saved.ID || near.Similar == "" {
		t.Fatalf("nearly the same = %+v, %v", near, err)
	}

	old, err := b.UpdateMemory(ctx, general, saved.ID, "The backend is built with pnpm workspaces")
	if err != nil || !strings.Contains(old.Content, "yarn") {
		t.Fatalf("update = %+v, %v", old, err)
	}
	items, err := b.SearchMemory(ctx, general, "backend workspaces", 8)
	if err != nil || len(items) != 1 || items[0].ID != saved.ID || !strings.Contains(items[0].Content, "pnpm") {
		t.Fatalf("after the update = %+v, %v", items, err)
	}

	decisions, err := b.ListMemories(ctx, general, "decision", 0, 10)
	if err != nil || len(decisions) != 1 || decisions[0].ID != saved.ID || decisions[0].Kind != mcpserver.MemoryKindDecision {
		t.Fatalf("decisions = %+v, %v", decisions, err)
	}
	if facts, err := b.ListMemories(ctx, general, "fact", 10, 10); err != nil || len(facts) != len(unrelatedFacts)-10 {
		t.Fatalf("second page of facts = %+v, %v", facts, err)
	}
	if talks, err := b.ListMemories(ctx, general, "conversation", 0, 10); err != nil || len(talks) != 1 || talks[0].ID != "" {
		t.Fatalf("conversations = %+v, %v", talks, err)
	}
	if all, err := b.ListMemories(ctx, general, "", 0, 50); err != nil || len(all) != len(unrelatedFacts)+2 {
		t.Fatalf("everything = %d items, %v", len(all), err)
	}

	if _, err := b.ForgetMemory(ctx, general, saved.ID); err != nil {
		t.Fatal(err)
	}
	if items, err := b.SearchMemory(ctx, general, "backend workspaces", 8); err != nil || len(items) != 0 {
		t.Fatalf("after forgetting = %+v, %v", items, err)
	}
	if _, err := b.ForgetMemory(ctx, general, saved.ID); !errors.Is(err, mcpserver.ErrUnknownMemory) {
		t.Fatalf("forgetting twice = %v", err)
	}
}

// The pool is checked on every call: an id from the general memory opens
// nothing inside a project, and the other way round.
func TestMCPMemory_IdsDoNotCrossProjects(t *testing.T) {
	b, ctx := newMCPMemoryApp(t), context.Background()
	general, project := mcpserver.MemoryAccess{General: true}, mcpserver.MemoryAccess{ProjectID: "p1", ProjectRoot: "/work/p1"}
	saved, err := b.SaveMemory(ctx, project, "Deploys happen on Tuesdays only", []string{"mcp"}, false)
	if err != nil || !saved.New {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	if _, err := b.UpdateMemory(ctx, general, saved.ID, "x"); !errors.Is(err, mcpserver.ErrUnknownMemory) {
		t.Fatalf("update from outside = %v", err)
	}
	facts, err := b.a.store.GetPinnedFacts(ctx, memory.ProjectScope(""))
	if err != nil || len(facts) == 0 {
		t.Fatal(err)
	}
	if _, err := b.ForgetMemory(ctx, project, mcpserver.MemoryID(facts[0].ID)); !errors.Is(err, mcpserver.ErrUnknownMemory) {
		t.Fatalf("forget from inside the project = %v", err)
	}
	if _, err := b.UpdateMemory(ctx, project, saved.ID, "Deploys happen on Mondays only"); err != nil {
		t.Fatal(err)
	}
	items, err := b.ListMemories(ctx, project, "", 0, 10)
	if err != nil || len(items) != 1 || !strings.Contains(items[0].Content, "Mondays") {
		t.Fatalf("project pool = %+v, %v", items, err)
	}
}

// "Uses pnpm here" saved in one folder says nothing about another one.
func TestSimilarFact_AnotherFoldersFactIsAnotherFact(t *testing.T) {
	facts := []memory.PinnedEntry{
		{Content: "This repository uses pnpm", Tags: "mcp,dir:/work/shop"},
		{Content: "Commits are written in English", Tags: "mcp"},
	}
	if f, _ := similarFact(facts, "This repository uses pnpm", "/work/blog"); f != nil {
		t.Fatalf("matched %+v", f)
	}
	if f, same := similarFact(facts, "this repository uses pnpm.", "/work/shop"); f == nil || !same {
		t.Fatal("the same fact in the same folder was not found")
	}
	if f, same := similarFact(facts, "Commits are written in English", "/work/blog"); f == nil || !same {
		t.Fatal("a fact without a folder is true everywhere")
	}
	if f, same := similarFact(facts, "Commits are written in German", ""); f != nil && same {
		t.Fatal("a different fact counts as the same")
	}
	if !slices.Contains([]string{"rule"}, savedKind("mcp,mcp:c1,rule")) || savedKind("mcp") != mcpserver.MemoryKindFact {
		t.Fatal("savedKind")
	}
}
