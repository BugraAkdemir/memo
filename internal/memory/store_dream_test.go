package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// pinnedContents is a small test helper: GetPinnedFacts' content strings,
// in whatever order the store returns them.
func pinnedContents(t *testing.T, ctx context.Context, store *Store) []string {
	t.Helper()
	facts, err := store.GetPinnedFacts(ctx, AllProjects)
	if err != nil {
		t.Fatalf("GetPinnedFacts() error = %v", err)
	}
	out := make([]string, len(facts))
	for i, f := range facts {
		out[i] = f.Content
	}
	return out
}

// seedPinnedFacts saves n facts the way automatic extraction does: only
// facts Memo wrote itself are ever offered to Dream.
func seedPinnedFacts(t *testing.T, ctx context.Context, store *Store, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := store.SaveExplicit(ctx, AllProjects, fmt.Sprintf("fact number %d", i), "auto-extracted"); err != nil {
			t.Fatalf("SaveExplicit(%d) error = %v", i, err)
		}
	}
}

func dreamStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStore(StoreConfig{Dir: t.TempDir(), Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// mergeLines is a fake model that merges the facts containing any of texts
// into one line and leaves the rest alone.
func mergeLines(into string, texts ...string) DreamFunc {
	return func(_ context.Context, facts []string) ([]DreamMerge, error) {
		m := DreamMerge{Text: into}
		for i, f := range facts {
			for _, want := range texts {
				if f == want {
					m.From = append(m.From, i+1)
				}
			}
		}
		return []DreamMerge{m}, nil
	}
}

func has(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TestRunDream_MergesOnlyWhatTheModelNames: the two lines about the same dog
// become one, everything the model did not mention stays exactly as it was.
func TestRunDream_MergesOnlyWhatTheModelNames(t *testing.T) {
	ctx := context.Background()
	store := dreamStore(t)
	seedPinnedFacts(t, ctx, store, dreamThreshold)
	dog1, dog2 := "User's dog is named Zeytin", "User has a golden retriever called Zeytin"
	for _, f := range []string{dog1, dog2} {
		if err := store.SaveExplicit(ctx, AllProjects, f, "auto-extracted"); err != nil {
			t.Fatal(err)
		}
	}
	merged := "User has a golden retriever named Zeytin"
	store.runDream(ctx, mergeLines(merged, dog1, dog2))

	got := pinnedContents(t, ctx, store)
	if len(got) != dreamThreshold+1 || !has(got, merged) || has(got, dog1) || has(got, dog2) || !has(got, "fact number 0") {
		t.Fatalf("after Dream: %d facts, %v", len(got), got)
	}
}

// TestRunDream_NeverOffersWhatAPersonWrote: rules, decisions, sources,
// /remember, facts saved through MCP and hand-edited lines are not shown to
// the model at all, so no answer can touch them.
func TestRunDream_NeverOffersWhatAPersonWrote(t *testing.T) {
	ctx := context.Background()
	store := dreamStore(t)
	for content, tags := range map[string]string{
		"typed with remember": "",
		"a rule":              "auto-extracted,rule",
		"a decision":          "decision",
		"a source":            "imported,source",
		"from an agent":       "mcp,mcp:claude",
		"learned one":         "auto-extracted",
		"learned two":         "imported",
		"an old dream line":   "explicit",
	} {
		if err := store.SaveExplicit(ctx, AllProjects, content, tags); err != nil {
			t.Fatal(err)
		}
	}
	// A learned fact the person then changed in the notes is theirs.
	id, _, err := store.InsertPinned(ctx, PinnedWrite{Content: "learned three", Tags: "auto-extracted", MDID: "m-aaaaaa", MDHash: "h1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdatePinned(ctx, id, PinnedWrite{Content: "corrected by hand", Tags: "auto-extracted", MDID: "m-aaaaaa", MDHash: "h2"}); err != nil {
		t.Fatal(err)
	}

	var offered []string
	store.SetDreamFunc(func(_ context.Context, facts []string) ([]DreamMerge, error) {
		offered = facts
		return nil, nil
	})
	if _, _, ran, err := store.RunDreamNow(ctx); err != nil || ran {
		t.Fatalf("RunDreamNow: ran=%v err=%v", ran, err)
	}
	if len(offered) != 3 || !has(offered, "learned one") || !has(offered, "learned two") || !has(offered, "an old dream line") {
		t.Fatalf("offered to the model: %v", offered)
	}
}

// TestRunDream_DropsAMergeThatLosesSomething: a name, a number or a "not"
// missing from the merged line, or no line at all, leaves the facts alone.
func TestRunDream_DropsAMergeThatLosesSomething(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ a, b, into string }{
		{"User pays 5000 rent", "User pays rent of 5000 lira", "User pays rent"},
		{"User's brother is Ali", "User has a brother, Ali", "User has a brother"},
		{"User lives in Ankara", "User lives in Istanbul", "User lives in Istanbul"},
		{"User does not eat meat", "User eats meat", "User eats meat"},
		{"User likes tea", "User enjoys tea", "  "},
	} {
		store := dreamStore(t)
		for _, f := range []string{c.a, c.b} {
			if err := store.SaveExplicit(ctx, AllProjects, f, "auto-extracted"); err != nil {
				t.Fatal(err)
			}
		}
		store.SetDreamFunc(mergeLines(c.into, c.a, c.b))
		if _, _, ran, err := store.RunDreamNow(ctx); err != nil || ran {
			t.Errorf("%q + %q => %q was applied (ran=%v err=%v)", c.a, c.b, c.into, ran, err)
		}
		if got := pinnedContents(t, ctx, store); !has(got, c.a) || !has(got, c.b) {
			t.Errorf("facts changed: %v", got)
		}
	}
}

// TestRunDream_RefusesToRemoveMostFacts: an answer that folds the whole list
// into one line is a broken answer, not a tidy list.
func TestRunDream_RefusesToRemoveMostFacts(t *testing.T) {
	ctx := context.Background()
	store := dreamStore(t)
	for _, f := range []string{"one", "two", "three", "four", "five", "six"} {
		if err := store.SaveExplicit(ctx, AllProjects, f, "auto-extracted"); err != nil {
			t.Fatal(err)
		}
	}
	store.SetDreamFunc(mergeLines("one two three four five six", "one", "two", "three", "four", "five", "six"))
	if _, _, ran, err := store.RunDreamNow(ctx); ran || !errors.Is(err, ErrUnusableAnswer) {
		t.Fatalf("ran=%v err=%v, want ErrUnusableAnswer", ran, err)
	}
	if got := pinnedContents(t, ctx, store); len(got) != 6 {
		t.Fatalf("facts = %v", got)
	}
}

// TestDreamRun_ShowsWhatItChangedAndCanBeUndone as a whole; a merged line the
// person has edited since stays.
func TestDreamRun_ShowsWhatItChangedAndCanBeUndone(t *testing.T) {
	ctx := context.Background()
	store := dreamStore(t)
	a, b, merged := "User likes tea", "User enjoys drinking tea", "User likes drinking tea"
	for _, f := range []string{a, b, "User plays chess"} {
		if err := store.SaveExplicit(ctx, AllProjects, f, "auto-extracted"); err != nil {
			t.Fatal(err)
		}
	}
	store.SetDreamFunc(mergeLines(merged, a, b))
	before, after, ran, err := store.RunDreamNow(ctx)
	if err != nil || !ran || before != 3 || after != 2 {
		t.Fatalf("RunDreamNow = %d -> %d, ran=%v, %v", before, after, ran, err)
	}
	runs, err := store.ListTidyRuns(ctx)
	if err != nil || len(runs) != 1 || runs[0].Reason != ReasonDream || len(runs[0].Changes) != 1 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if c := runs[0].Changes[0]; c.Into != merged || len(c.From) != 2 || !has(c.From, a) || !has(c.From, b) {
		t.Fatalf("change = %+v", c)
	}
	if gone := deletedRows(t, store); len(gone) != 2 || gone[0].Reason != ReasonDream || gone[0].ReplacedBy != merged {
		t.Fatalf("recently deleted = %+v", gone)
	}

	if n, err := store.UndoTidyRun(ctx, runs[0].ID); err != nil || n != 2 {
		t.Fatalf("UndoTidyRun = %d, %v", n, err)
	}
	if got := pinnedContents(t, ctx, store); len(got) != 3 || !has(got, a) || !has(got, b) || has(got, merged) {
		t.Fatalf("after undo: %v", got)
	}
	if runs, _ = store.ListTidyRuns(ctx); len(runs) != 0 {
		t.Fatalf("an undone run is still listed: %+v", runs)
	}
	if len(deletedRows(t, store)) != 0 {
		t.Fatal("undo left something in recently deleted")
	}
	if n, err := store.UndoTidyRun(ctx, "dream_0"); err != nil || n != 0 {
		t.Fatalf("undoing an unknown run = %d, %v", n, err)
	}
}

func TestParseDreamReply(t *testing.T) {
	good := []struct {
		reply string
		want  []DreamMerge
	}{
		{"NONE", nil},
		{"none.\nEND", nil},
		{"END", nil},
		{"3,7 => User has a dog\nEND", []DreamMerge{{From: []int{3, 7}, Text: "User has a dog"}}},
		{"<think>1,2 are close</think>\n- 1, 2 -> a\n\n[3 + 4] → b\n**END**", []DreamMerge{{From: []int{1, 2}, Text: "a"}, {From: []int{3, 4}, Text: "b"}}},
		{"5 => the same line again\nEND", nil}, // nothing merged: the fact stays
	}
	for _, c := range good {
		got, err := ParseDreamReply(c.reply, 8)
		if err != nil || fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("ParseDreamReply(%q) = %v, %v; want %v", c.reply, got, err, c.want)
		}
	}
	for _, reply := range []string{
		"",
		"I'm sorry, I can't help with that.",
		"1,2 => User has a dog", // no END: cut off
		"Here is the list:\n1,2 => a\nEND",
		"1,9 => a\nEND",            // 9 was not offered
		"1,2 => a\n2,3 => b\nEND", // 2 used twice
		"User has a dog\nUser lives in Ankara\nEND",
		"END\nand one more thing",
	} {
		if got, err := ParseDreamReply(reply, 8); !errors.Is(err, ErrUnusableAnswer) {
			t.Errorf("ParseDreamReply(%q) = %v, %v; want ErrUnusableAnswer", reply, got, err)
		}
	}
}

func TestKeepsDetail(t *testing.T) {
	cases := []struct {
		from []string
		into string
		want bool
	}{
		{[]string{"User's dog is named Zeytin", "Zeytin is a golden retriever"}, "User has a golden retriever named Zeytin", true},
		{[]string{"Kullanıcının köpeği Zeytin'i her sabah gezdirir", "Zeytin her sabah gezer"}, "Kullanıcı köpeği Zeytini her sabah gezdirir", true},
		{[]string{"Ankara'da yaşıyor", "başkentte yaşıyor"}, "başkentte yaşıyor", false},
		{[]string{"born on 5 May 1995", "birthday is 5 May"}, "birthday is 5 May 1995", true},
		{[]string{"born on 5 May 1995", "birthday is 5 May"}, "birthday is 5 May", false},
		{[]string{"does not smoke", "never smokes"}, "does not smoke", true},
		{[]string{"does not smoke", "never smokes"}, "smokes", false},
		{[]string{"a", "b"}, strings.Repeat("x", mergedFactMaxRunes+1), false},
	}
	for _, c := range cases {
		if got := keepsDetail(c.from, c.into); got != c.want {
			t.Errorf("keepsDetail(%q, %q) = %v, want %v", c.from, c.into, got, c.want)
		}
	}
}

// TestRunDream_BelowThresholdSkipsLLM asserts the cheap guard
// actually guards: with fewer pinned facts than dreamThreshold,
// the (expensive) summarize function must never be invoked at all, and the
// existing set must be left completely untouched.
func TestRunDream_BelowThresholdSkipsLLM(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store, err := NewStore(StoreConfig{Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	defer store.Close()

	seedPinnedFacts(t, ctx, store, dreamThreshold-1)
	before := pinnedContents(t, ctx, store)

	called := false
	fn := func(_ context.Context, facts []string) ([]DreamMerge, error) {
		called = true
		return nil, fmt.Errorf("must not be called below threshold")
	}

	store.runDream(ctx, fn)

	if called {
		t.Fatal("summarize fn was called below dreamThreshold")
	}
	after := pinnedContents(t, ctx, store)
	if len(after) != len(before) {
		t.Fatalf("pinned fact count changed with no summarization run: before=%d after=%d", len(before), len(after))
	}
}

// TestRunDreamNow_BypassesSchedulerThreshold covers the manual-trigger path
// (Settings tab's "run now" button): unlike the automatic schedule,
// RunDreamNow only needs a couple of facts to bother, not dreamThreshold.
func TestRunDreamNow_BypassesSchedulerThreshold(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store, err := NewStore(StoreConfig{Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	defer store.Close()

	const seeded = 5
	if seeded >= dreamThreshold {
		t.Fatalf("test setup: seeded (%d) must be below dreamThreshold (%d)", seeded, dreamThreshold)
	}
	seedPinnedFacts(t, ctx, store, seeded)

	store.SetDreamFunc(func(_ context.Context, facts []string) ([]DreamMerge, error) {
		return []DreamMerge{{From: []int{1, 2}, Text: facts[0] + " and " + facts[1]}}, nil
	})

	before, after, ran, err := store.RunDreamNow(ctx)
	if err != nil {
		t.Fatalf("RunDreamNow() error = %v", err)
	}
	if !ran {
		t.Fatal("RunDreamNow() ran = false, want true (below scheduler threshold but above manual minimum)")
	}
	if before != seeded {
		t.Errorf("before = %d, want %d", before, seeded)
	}
	if after != seeded-1 {
		t.Errorf("after = %d, want %d", after, seeded-1)
	}
}

// TestRunDreamNow_DisabledReturnsError covers Dream being off
// (SetDreamFunc never called, or called with nil) — the manual trigger must
// report this clearly rather than silently no-op.
func TestRunDreamNow_DisabledReturnsError(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store, err := NewStore(StoreConfig{Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	defer store.Close()

	seedPinnedFacts(t, ctx, store, 5)

	_, _, ran, err := store.RunDreamNow(ctx)
	if err == nil {
		t.Fatal("RunDreamNow() error = nil, want an error when Dream is disabled")
	}
	if ran {
		t.Fatal("RunDreamNow() ran = true while disabled")
	}
}

// TestRunDreamNow_TooFewFactsSkipsWithoutError covers the manual path's own
// (lower) floor: 1 pinned fact cannot be a duplicate, so this
// should cleanly skip — not error, since nothing went wrong, there just
// wasn't enough to do.
func TestRunDreamNow_TooFewFactsSkipsWithoutError(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store, err := NewStore(StoreConfig{Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding})
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	defer store.Close()

	seedPinnedFacts(t, ctx, store, 1)
	store.SetDreamFunc(func(_ context.Context, facts []string) ([]DreamMerge, error) {
		t.Fatal("dream fn must not be called with only 1 pinned fact")
		return nil, nil
	})

	before, after, ran, err := store.RunDreamNow(ctx)
	if err != nil {
		t.Fatalf("RunDreamNow() error = %v, want nil", err)
	}
	if ran {
		t.Fatal("RunDreamNow() ran = true with only 1 pinned fact")
	}
	if before != 1 || after != 1 {
		t.Errorf("before=%d after=%d, want 1/1", before, after)
	}
}

// TestRunDreamScheduler_RespectsEnabledFlag exercises the actual background
// goroutine (not just runDream/dreamPass directly): a very short initial
// delay + enabled=true must result in a call; enabled=false must not, even
// after the same wait — proving the scheduler re-reads DreamSettingsFunc
// rather than deciding once at startup.
func TestRunDreamScheduler_RespectsEnabledFlag(t *testing.T) {
	ctx := context.Background()

	t.Run("enabled", func(t *testing.T) {
		dir := t.TempDir()
		called := make(chan struct{}, 1)

		store, err := NewStore(StoreConfig{
			Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding,
			// initialDelay must comfortably outlast seedPinnedFacts+SetDreamFunc
			// below, not just be "short": runDreamScheduler's first tick reads
			// s.dreamFn once and, finding it nil, skips silently and sleeps for
			// the full interval (an hour here) before checking again — so if
			// the scheduler's first tick beats SetDreamFunc's assignment, this
			// test can never observe a call inside its 3s window regardless of
			// how long that window is. 10ms flaked exactly this way in CI
			// (reproduced twice: 2026-08-19 and 2026-08-20), where
			// seedPinnedFacts' real DB writes occasionally took longer than
			// 10ms under a loaded/shared runner; 150ms gives enough headroom
			// while still exercising a "fires quickly" scheduler.
			DreamSettings: func() (time.Duration, time.Duration, bool) {
				return 150 * time.Millisecond, time.Hour, true
			},
		})
		if err != nil {
			t.Fatalf("NewStore() error = %v", err)
		}
		defer store.Close()

		seedPinnedFacts(t, ctx, store, dreamThreshold)
		store.SetDreamFunc(func(_ context.Context, facts []string) ([]DreamMerge, error) {
			select {
			case called <- struct{}{}:
			default:
			}
			return nil, nil
		})

		select {
		case <-called:
		case <-time.After(3 * time.Second):
			t.Fatal("scheduler never called the dream fn while enabled")
		}
	})

	t.Run("disabled", func(t *testing.T) {
		dir := t.TempDir()
		called := make(chan struct{}, 1)

		store, err := NewStore(StoreConfig{
			Dir: dir, Dimension: 3, EmbeddingFunc: testEmbedding,
			DreamSettings: func() (time.Duration, time.Duration, bool) {
				return 10 * time.Millisecond, time.Hour, false
			},
		})
		if err != nil {
			t.Fatalf("NewStore() error = %v", err)
		}
		defer store.Close()

		seedPinnedFacts(t, ctx, store, dreamThreshold)
		store.SetDreamFunc(func(_ context.Context, facts []string) ([]DreamMerge, error) {
			select {
			case called <- struct{}{}:
			default:
			}
			return nil, nil
		})

		select {
		case <-called:
			t.Fatal("scheduler called the dream fn while disabled")
		case <-time.After(200 * time.Millisecond):
		}
	})
}
