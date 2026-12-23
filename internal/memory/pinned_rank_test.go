// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"memo/internal/truncate"
)

// TestPinnedRank_TheOldestFactIsStillFound: only the 75 newest facts used to
// be looked at, so the first things a person told Memo could never reach a
// reply again, not even when asked about by name.
func TestPinnedRank_TheOldestFactIsStillFound(t *testing.T) {
	ctx := context.Background()
	var down atomic.Bool
	embed := bagOfWordsEmbedding(128)
	s := newRecallStore(t, func(ctx context.Context, text string) ([]float32, error) {
		if down.Load() {
			return nil, errors.New("connection refused")
		}
		return embed(ctx, text)
	}, 128)
	if err := s.SaveExplicit(ctx, AllProjects, "Kullanıcının kedisinin adı Zeytin", ""); err != nil {
		t.Fatal(err)
	}
	down.Store(true) // the other hundred need no vectors
	for i := range 100 {
		if err := s.SaveExplicit(ctx, AllProjects, fmt.Sprintf("later note about subject%d and topic%d", i, i), ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, away := range []bool{false, true} {
		down.Store(away)
		got, err := s.GetPinnedFactsRanked(ctx, AllProjects, "kedimin adı neydi", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 10 {
			t.Errorf("model away %v: %d facts, want 10", away, len(got))
		}
		if !containsMemory(got, "Zeytin") {
			t.Errorf("model away %v: the oldest fact is not among %+v", away, got)
		}
	}
	byWords, err := s.GetPinnedFactsByWords(ctx, AllProjects, "kedimin adı neydi", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(byWords) != 1 || !strings.Contains(byWords[0].Content, "Zeytin") {
		t.Errorf("by words = %+v, want the cat first", byWords)
	}
}

// TestPinnedRank_RecentCoreIsGeneral: a plain chat always gets a few recent
// facts, but not a project's newest notes.
func TestPinnedRank_RecentCoreIsGeneral(t *testing.T) {
	ctx := context.Background()
	s := newRecallStore(t, bagOfWordsEmbedding(128), 128)
	if err := s.SaveExplicit(ctx, AllProjects, "User plays the cello", ""); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		if err := s.SaveExplicit(ctx, ProjectScope("p_x"), fmt.Sprintf("module%d uses table%d", i, i), ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetPinnedFactsByWords(ctx, AllProjects, "completely unrelated", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !containsMemory(got, "cello") {
		t.Fatalf("the person's own recent fact is missing: %+v", got)
	}
	all, err := s.GetPinnedFacts(ctx, AllProjects)
	if err != nil || len(all) != 7 || all[0].ProjectID != "p_x" || all[6].ProjectID != "" {
		t.Fatalf("project ids are not filled in: %+v, %v", all, err)
	}
}

// TestFTS_FindsAnotherEndingOfTheWord: keyword search only knew whole words,
// and Turkish hangs its endings on them.
func TestFTS_FindsAnotherEndingOfTheWord(t *testing.T) {
	ctx := context.Background()
	s := newRecallStore(t, func(context.Context, string) ([]float32, error) {
		return nil, errors.New("connection refused")
	}, 8)
	if !s.useFTS {
		t.Skip(`requires -tags "sqlite_fts5"`)
	}
	for _, m := range []string{"kedim bugün hasta", "araba sabah çalışmadı"} {
		if err := s.SaveInteraction(ctx, AllProjects, m, ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RetrieveLexicalContext(ctx, AllProjects, "kedimin durumu", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0].Content, "kedim") {
		t.Fatalf("got %+v, want only the cat", got)
	}
}

// TestCapForEmbedding: a message just over the limit used to be embedded by
// its first 300 bytes only.
func TestCapForEmbedding(t *testing.T) {
	short := "kısa bir mesaj"
	if got := capForEmbedding(short, chunkMaxTokens); got != short {
		t.Errorf("short text changed: %q", got)
	}
	long := strings.Repeat("hatırlıyorum ", 200)
	got := capForEmbedding(long, chunkMaxTokens)
	if len(got) < 600 || truncate.EstimateTokens(got) > chunkMaxTokens || !strings.HasPrefix(long, got) || !strings.HasSuffix(got, "hatırlıyorum") {
		t.Errorf("long text: %d bytes", len(got))
	}
	for _, blob := range []string{strings.Repeat("a", 5000), strings.Repeat("漢字", 1000)} {
		got := capForEmbedding(blob, chunkMaxTokens)
		if got == "" || len(got) > chunkMaxTokens*3/2 || !strings.HasPrefix(blob, got) || !utf8.ValidString(got) {
			t.Errorf("blob: %d bytes", len(got))
		}
	}
}
