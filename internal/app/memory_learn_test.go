// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/memory"
	"memo/internal/provider"
	"memo/internal/sessions"
)

// TestLearning_ASmallLocalModelIsAskedOnlyWhenIdle: below a 10000 token window
// facts used to be skipped altogether, so the free local path never learned
// anything about the person.
func TestLearning_ASmallLocalModelIsAskedOnlyWhenIdle(t *testing.T) {
	a, store := extractionApp(t, "Kullanıcının köpeğinin adı Zeytin")
	a.cfg.Llama.MaxContextTokens = 4000
	a.cfg.Memory.FactExtractionEveryNTurns = 1

	a.queueFactExtraction(context.Background(), "", "köpeğimin adı Zeytin")
	defer a.learnTimer.Stop()

	a.noteChatTurn() // someone is using the model
	a.learnWhenQuiet()
	a.lastChatTurn.Store(time.Now().Add(-2 * learnQuietTime).UnixNano())
	a.markChatStreaming("c1", 1) // a long reply is still running
	a.learnWhenQuiet()
	if facts := factTexts(t, store); len(facts) != 0 || len(a.learnWaiting) != 1 {
		t.Fatalf("read while the model was in use: %v, %d waiting", facts, len(a.learnWaiting))
	}

	a.markChatStreaming("c1", -1)
	a.learnWhenQuiet()
	if facts := factTexts(t, store); !facts["Kullanıcının köpeğinin adı Zeytin"] || len(a.learnWaiting) != 0 {
		t.Fatalf("facts = %v, %d waiting", facts, len(a.learnWaiting))
	}
}

// TestLearning_WaitingTextsStayBoundedAndWithTheirModel: they are kept small,
// and what was said to a local model does not go to another provider later.
func TestLearning_WaitingTextsStayBoundedAndWithTheirModel(t *testing.T) {
	a, store := extractionApp(t, "User likes tea")
	a.cfg.Llama.MaxContextTokens = 4000
	for range learnWaitingMax + 5 {
		a.learnLater(learnItem{text: strings.Repeat("ş", 5000)})
	}
	defer a.learnTimer.Stop()
	if len(a.learnWaiting) != learnWaitingMax || len([]rune(a.learnWaiting[0].text)) > learnTextMax+3 {
		t.Fatalf("%d waiting, %d characters each", len(a.learnWaiting), len([]rune(a.learnWaiting[0].text)))
	}
	a.learnWhenQuiet() // the active provider is "test", they were said to the local model
	if facts := factTexts(t, store); len(facts) != 0 || len(a.learnWaiting) != learnWaitingMax {
		t.Fatalf("facts = %v, %d waiting", facts, len(a.learnWaiting))
	}
}

// TestLearning_AChatMessageGoesFirst: a message that arrives while the small
// model is picking out facts must not wait for it, and the text is read later.
func TestLearning_AChatMessageGoesFirst(t *testing.T) {
	asked := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // only then does the server notice a hang-up
		asked <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer srv.Close()
	store := newExtractionTestStore(t)
	a := &App{
		store: store,
		providerRouter: provider.NewRouter([]provider.ProviderConfig{{
			Type: provider.ProviderCustom, Name: "test", BaseURL: srv.URL, Model: "m", Enabled: true,
		}}),
		activeProviderName: "test",
		cfg: &config.AppConfig{
			Llama:  config.LlamaConfig{MaxContextTokens: 4000},
			Memory: config.MemoryConfig{AutoFactExtraction: true, MemoryEnabled: true},
		},
	}
	a.learnLater(learnItem{text: "I have a cat", provider: "test"})
	defer a.learnTimer.Stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.learnWhenQuiet()
	}()
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the model was never asked")
	}
	start := time.Now()
	a.noteChatTurn()
	<-done
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the message waited %v", took)
	}
	if len(a.learnWaiting) != 1 {
		t.Fatalf("%d waiting, want the text back", len(a.learnWaiting))
	}
}

// TestLearning_KeepsTheChatAndCanBeUndone goes through what the chat shows:
// the list of what is new, undo, not learning it again, and "also forget what
// Memo learned in this chat".
func TestLearning_KeepsTheChatAndCanBeUndone(t *testing.T) {
	a, store := extractionApp(t, "User has a cat")
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.sessions = sm
	chat := sm.NewChat()
	ctx := context.Background()
	learn := func() {
		t.Helper()
		if left := a.learnFrom(ctx, []learnItem{{chatID: chat, text: "I have a cat", provider: "test"}}); len(left) != 0 {
			t.Fatalf("left = %+v", left)
		}
	}
	learn()
	if err := store.SaveExplicit(ctx, memory.AllProjects, "Typed by the person", ""); err != nil {
		t.Fatal(err)
	}
	facts, err := a.ListLearnedFacts(10)
	if err != nil || len(facts) != 1 || facts[0].Content != "User has a cat" || facts[0].SessionID != chat {
		t.Fatalf("learned = %+v, %v", facts, err)
	}
	if ok, err := a.UndoLearnedFact(facts[0].ID); err != nil || !ok {
		t.Fatalf("UndoLearnedFact = %v, %v", ok, err)
	}
	learn()
	if facts := factTexts(t, store); len(facts) != 1 || !facts["Typed by the person"] {
		t.Fatalf("learned again what was undone: %v", facts)
	}

	// Deleted while the model was reading: nothing is learned from it.
	b, other := extractionApp(t, "User has a dog")
	b.sessions = sm
	if !b.extractAndPinFacts(ctx, "deleted-chat", "I have a dog", 1) || len(factTexts(t, other)) != 0 {
		t.Fatalf("learned from a deleted chat: %v", factTexts(t, other))
	}

	if err := store.SaveInteraction(ctx, memory.AllProjects.InChat(chat), "my cat is ill", "sorry"); err != nil {
		t.Fatal(err)
	}
	if f, m, err := a.CountChatMemories(chat); err != nil || f != 0 || m != 1 {
		t.Fatalf("CountChatMemories = %d, %d, %v", f, m, err)
	}
	if n, err := a.ForgetChatMemories(chat); err != nil || n != 1 {
		t.Fatalf("ForgetChatMemories = %d, %v", n, err)
	}
}

// TestLearning_ACorrectionOfADeletedFactIsLearned: what a person deleted is
// not learned again, but "Ali moved to Istanbul" is news after "Ali lives in
// Ankara" was deleted, however alike the two lines are.
func TestLearning_ACorrectionOfADeletedFactIsLearned(t *testing.T) {
	ctx := context.Background()
	for answer, learned := range map[string]bool{
		"User's brother Ali lives in Istanbul": true,
		"User's brother lives in Ankara":       false,
	} {
		a, store := extractionApp(t, answer)
		id, _, err := store.LearnFact(ctx, memory.AllProjects, "User's brother Ali lives in Ankara", "")
		if err != nil {
			t.Fatal(err)
		}
		if n, err := store.DeleteByUUIDs(ctx, []string{id}); err != nil || n != 1 {
			t.Fatalf("DeleteByUUIDs = %d, %v", n, err)
		}
		a.extractAndPinFacts(ctx, "", "news about my brother", 1)
		if facts := factTexts(t, store); facts[answer] != learned {
			t.Errorf("%q: facts = %v, want learned = %v", answer, facts, learned)
		}
	}
}

func TestSetFactLearning_DropsWhatIsWaiting(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	a := &App{cfg: config.Default()}
	a.factExtractBuf = []learnItem{{text: "secret"}}
	if err := a.SetFactLearning(false); err != nil {
		t.Fatal(err)
	}
	if a.cfg.Memory.AutoFactExtraction || len(a.factExtractBuf) != 0 {
		t.Fatalf("on = %v, buffer = %v", a.cfg.Memory.AutoFactExtraction, a.factExtractBuf)
	}
	a.queueFactExtraction(context.Background(), "", "another one")
	if len(a.factExtractBuf) != 0 {
		t.Fatal("kept a text although learning is off")
	}
}

func TestCutFact(t *testing.T) {
	if got := cutFact("kısa"); got != "kısa" {
		t.Errorf("got %q", got)
	}
	got := cutFact(strings.Repeat("x", maxExtractedFactLength-1) + "ş")
	if got != strings.Repeat("x", maxExtractedFactLength-1) {
		t.Errorf("a letter was cut in half: ends %q", got[len(got)-3:])
	}
}

// TestRemember_GoesWhereTheChatCanReadIt: /remember in a project chat used to
// confirm and save into the general memory, which that chat never reads.
func TestRemember_GoesWhereTheChatCanReadIt(t *testing.T) {
	a, store := extractionApp(t, "NONE")
	if project, err := a.SaveExplicitMemoryInChat("", "I like tea", ""); err != nil || project != "" {
		t.Fatalf("plain chat: %q, %v", project, err)
	}
	a.cfg.Memory.MemoryEnabled = false
	if _, err := a.SaveExplicitMemoryInChat("", "I like coffee", ""); err != memory.ErrMemoryOff {
		t.Fatalf("memory off: %v", err)
	}
	if facts := factTexts(t, store); len(facts) != 1 || !facts["I like tea"] {
		t.Fatalf("facts = %v", facts)
	}

	p, sm, home := projectScopeApp(t)
	p.store = newExtractionTestStore(t)
	chat := sm.NewAgentChat(mkProject(t, home, "shop"))
	if project, err := p.SaveExplicitMemoryInChat(chat, "We deploy with make release", ""); err != nil || project != "shop" {
		t.Fatalf("project chat: %q, %v", project, err)
	}
	sc, _ := p.memoryScopeForChat(chat)
	ctx := context.Background()
	own, err := p.store.GetPinnedFacts(ctx, sc)
	if err != nil || len(own) != 1 {
		t.Fatalf("the project's facts = %+v, %v", own, err)
	}
	if general, err := p.store.GetPinnedFacts(ctx, memory.ProjectScope("")); err != nil || len(general) != 0 {
		t.Fatalf("the project's fact is in the general memory: %+v, %v", general, err)
	}
	if _, err := p.SaveExplicitMemoryInChat(sm.NewAgentChat(home), "x", ""); err != memory.ErrNoProject {
		t.Fatalf("no usable project: %v", err)
	}
}
