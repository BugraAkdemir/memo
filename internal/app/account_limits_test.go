// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/calendar"
	"memo/internal/intent"
	"memo/internal/livemode"
	"memo/internal/memory"
	moodpkg "memo/internal/mood"
	"memo/internal/observer"
	"memo/internal/proactive"
)

// ownersThings is what Memo adds to a message by itself, each with words that
// give it away in a request to the model.
var ownersThings = map[string]string{
	"a saved memory":          "Zeytin",
	"an event":                "Dr. Arslan",
	"the calendar tool":       `"name":"get_calendar_events"`,
	"a habit":                 "guitar practice",
	"what Memo learned":       "hates exclamation marks",
	"the mood":                "Current Emotional State",
	"that it notes plans":     "automatically create a reminder",
	"that it remembers facts": "saved to your memory",
}

// ownersApp is a Memo that has got to know its owner. seen gets the messages
// Memo looks through for plans.
func ownersApp(t *testing.T) (a *App, fp *fakeProvider, chat string, seen func() []string) {
	t.Helper()
	fp = newFakeProvider(t, func(int, map[string]any) map[string]any {
		return respText("fake-model", "That sounds like a full and rather busy day to me.", 10, 5)
	})
	h := newLongSessionApp(t, fp, true)
	a = h.a
	a.agentEnabled, a.cfg.WebSearch.Enabled = false, false
	a.webSearchExecutor = agent.NewWebSearchExecutor(a.agentExecutor)

	if err := a.store.SaveExplicit(context.Background(), memory.AllProjects, "The dog of the user is called Zeytin", "profile"); err != nil {
		t.Fatal(err)
	}
	cs, err := calendar.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	a.calendarStore = cs
	addTestEvent(t, a, "Dentist, Dr. Arslan", time.Now().Add(20*time.Hour))

	a.identity.SetLearnedStyleNotes("The user hates exclamation marks.")
	if a.mood, err = moodpkg.New(moodpkg.DefaultConfig(filepath.Join(t.TempDir(), "mood.db"))); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.mood.Close() })
	if err := a.mood.Update(context.Background(), 100); err != nil { // a neutral mood says nothing
		t.Fatal(err)
	}

	a.cfg.Proactive.Enabled, a.cfg.Proactive.Level = true, "subtle"
	a.observerPatterns = observer.NewPatternStore(filepath.Join(t.TempDir(), "patterns.json"))
	a.proactivePending = proactive.NewPendingStore(filepath.Join(t.TempDir(), "pending.json"))
	a.proactiveEngine = proactive.NewEngine(proactive.Config{}, a.observerPatterns, a.proactivePending, nil, nil, a.proactiveLevel)
	if err := a.observerPatterns.Save([]observer.TimePattern{activePattern("time:guitar", "guitar practice", time.Now())}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var texts []string
	a.intentExtractor = intent.NewExtractor(func(_ context.Context, _, user string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		texts = append(texts, user)
		return `{"has_intent":false}`, nil
	})
	drainBackground(t, a)
	return a, fp, h.chatID, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), texts...)
	}
}

// account is a message of an account with these boxes, the way the web server
// hands it on.
func account(agent, memory, calendar bool) context.Context {
	ctx := tools.WithCommunicationAccess(context.Background(), false)
	ctx = tools.WithAgentAccess(ctx, agent)
	ctx = tools.WithMemoryAccess(ctx, memory)
	return tools.WithCalendarAccess(ctx, calendar)
}

// sent is everything the model got for one message.
func sent(t *testing.T, a *App, fp *fakeProvider, ctx context.Context, chat, text string) string {
	t.Helper()
	before := fp.callCount()
	readAll(t, a.SendMessageStreamTo(ctx, chat, text))
	return strings.Join(fp.reqBodies()[before:], "\n")
}

// An account that may only chat asked Memo in a chat for what its screens
// refuse, and was told: the owner's memories and appointments were in the
// request already.
func TestChat_AnAccountGetsNothingOfItsOwnerWithoutTheBox(t *testing.T) {
	const question = "What is my dog called, and what is on my calendar today?"
	memories := []string{"a saved memory", "a habit", "what Memo learned", "the mood", "that it remembers facts"}
	for name, c := range map[string]struct {
		ctx       context.Context
		webSearch bool // then the calendar is written into the message, else it is a tool
		agent     bool
		want      []string
	}{
		"the owner":                   {ctx: context.Background(), want: append([]string{"the calendar tool", "that it notes plans"}, memories...)},
		"the owner, web search on":    {ctx: context.Background(), webSearch: true, want: append([]string{"an event", "that it notes plans"}, memories...)},
		"the owner, agent mode on":    {ctx: context.Background(), agent: true, want: append([]string{"the calendar tool", "that it notes plans"}, memories...)},
		"nothing ticked":              {ctx: account(false, false, false)},
		"nothing ticked, web search":  {ctx: account(false, false, false), webSearch: true},
		"nothing ticked, agent mode":  {ctx: account(false, false, false), agent: true},
		"only Agent, agent mode on":   {ctx: account(true, false, false), agent: true},
		"only Calendar":               {ctx: account(false, false, true), want: []string{"the calendar tool", "that it notes plans"}},
		"only Calendar, web search":   {ctx: account(false, false, true), webSearch: true, want: []string{"an event", "that it notes plans"}},
		"only Memory":                 {ctx: account(false, true, false), want: memories},
		"only Memory, web search":     {ctx: account(false, true, false), webSearch: true, want: memories},
		"all boxes":                   {ctx: account(true, true, true), want: append([]string{"the calendar tool", "that it notes plans"}, memories...)},
		"all boxes and web search on": {ctx: account(true, true, true), webSearch: true, want: append([]string{"an event", "that it notes plans"}, memories...)},
	} {
		t.Run(name, func(t *testing.T) {
			a, fp, chat, _ := ownersApp(t)
			a.cfg.WebSearch.Enabled = c.webSearch
			a.agentEnabled = c.agent
			a.cfg.AgentMode.OnDemandTools = false // so that every tool is named
			got := sent(t, a, fp, c.ctx, chat, question)
			if !strings.Contains(got, question) {
				t.Fatalf("the question never reached the model:\n%s", got)
			}
			want := map[string]bool{}
			for _, thing := range c.want {
				want[thing] = true
			}
			for thing, words := range ownersThings {
				if has := strings.Contains(got, words) || strings.Contains(got, strings.ReplaceAll(words, `"`, `\"`)); has != want[thing] {
					t.Errorf("%s in the request = %v, want %v", thing, has, want[thing])
				}
			}
		})
	}
}

// The other way round: what such an account writes went into the owner's memory,
// and "my dentist is cancelled" took the owner's appointment off the calendar.
func TestChat_AnAccountChangesNothingOfItsOwnerWithoutTheBox(t *testing.T) {
	a, fp, chat, seen := ownersApp(t)
	before := a.store.Count()
	const (
		child = "My dentist appointment tomorrow is cancelled, I have a football match at 5pm instead"
		owner = "I have a meeting with the bank tomorrow at 3pm, about the loan for the house"
	)
	sent(t, a, fp, account(false, false, false), chat, child)
	sent(t, a, fp, context.Background(), chat, owner)

	// moods is what the mood was read from.
	moods := func() (out []string) {
		for _, body := range fp.reqBodies() {
			if strings.Contains(body, "sentiment scoring") {
				out = append(out, body)
			}
		}
		return out
	}
	// All of this happens after the answer, the owner's after the child's.
	deadline := time.Now().Add(10 * time.Second)
	for (a.store.Count() == before || len(seen()) == 0 || len(moods()) == 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := a.store.Count() - before; got != 1 {
		t.Errorf("%d messages were remembered, want the owner's only", got)
	}
	for what, got := range map[string][]string{"plans": seen(), "the mood": moods()} {
		if len(got) != 1 || !strings.Contains(got[0], "bank") {
			t.Errorf("Memo looked for %s in %q, want the owner's message only", what, got)
		}
	}
}

// Live Mode needs the Agent box, so somebody without the memory can be talking.
func TestLiveMode_WithoutTheMemoryBoxTheOwnersMemoriesStay(t *testing.T) {
	for name, c := range map[string]struct {
		ctx  context.Context
		want bool
	}{
		"the owner":     {context.Background(), true},
		"only Agent":    {account(true, false, false), false},
		"and Memory":    {account(true, true, false), true},
		"only Calendar": {account(true, false, true), false},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, _, _ := ownersApp(t)
			prompt := a.buildLiveModeSystemPrompt(c.ctx, "delegate")
			for _, thing := range []string{"a saved memory", "what Memo learned", "that it remembers facts"} {
				if has := strings.Contains(prompt, ownersThings[thing]); has != c.want {
					t.Errorf("%s at the start = %v, want %v", thing, has, c.want)
				}
			}

			inner := newRecordingInjectSession()
			session := a.wrapLiveModeSessionForPermissionRouting(inner)
			if err := session.Start(c.ctx); err != nil {
				t.Fatal(err)
			}
			inner.events <- livemode.SessionEvent{Type: livemode.EventTranscript, Role: livemode.RoleUser, Transcript: "what is my dog called"}
			close(inner.events)
			for range session.Events() {
			}
			wait := 5 * time.Second
			if !c.want {
				wait = 300 * time.Millisecond
			}
			select {
			case got := <-inner.injected:
				if !c.want || !strings.Contains(got, "Zeytin") {
					t.Errorf("while talking the voice model was told %q", got)
				}
			case <-time.After(wait):
				if c.want {
					t.Error("the memory never came while talking")
				}
			}
		})
	}
}
