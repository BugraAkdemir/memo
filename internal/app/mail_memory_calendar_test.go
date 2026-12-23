package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memo/internal/calendar"
	"memo/internal/config"
	"memo/internal/identity"
	"memo/internal/intent"
	"memo/internal/mail"
	"memo/internal/memory"
)

func TestMailMemoryKeepsDistinctMessagesWithIdenticalEmbeddings(t *testing.T) {
	store, err := memory.NewStore(memory.StoreConfig{Dir: t.TempDir(), Dimension: 3, EmbeddingFunc: func(context.Context, string) ([]float32, error) { return []float32{1, 0, 0}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := &App{cfg: &config.AppConfig{Memory: config.MemoryConfig{MemoryEnabled: true}}, store: store}
	for _, uid := range []uint32{42, 43} {
		detail := &mail.MessageDetail{UID: uid, From: "same@example.com", Subject: "Repeated invitation", TextBody: fmt.Sprintf("Meet at 14:00. Reference %d", uid)}
		if err := a.indexMailInMemory(context.Background(), mail.Account{ID: "acct"}, detail, mail.TriageDecision{}); err != nil {
			t.Fatal(err)
		}
	}
	if store.Count() != 2 {
		t.Fatalf("got %d memories, want both mails despite identical embeddings", store.Count())
	}
	rows, err := store.RecentSince(context.Background(), memory.Scope{}, time.Now().Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	id := identity.New("Test", "Memo", "casual", "", false)
	block := id.BuildMemoryBlock(rows, true, 4096)
	for _, want := range []string{"UID: 42", "UID: 43", "Reference 42", "Reference 43"} {
		if !strings.Contains(block, want) {
			t.Errorf("stripAssistant removed mail content: missing %q in %s", want, block)
		}
	}
	a.store = nil
	if err := a.indexMailInMemory(context.Background(), mail.Account{}, &mail.MessageDetail{}, mail.TriageDecision{}); err == nil {
		t.Fatal("missing store must not report success")
	}
}

func TestPlainChatUpcomingCalendarContext(t *testing.T) {
	cs, err := calendar.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	now := time.Now()
	for _, e := range []calendar.Event{{Title: "Tomorrow meeting", StartTime: now.Add(24 * time.Hour)}, {Title: "Past event", StartTime: now.Add(-time.Hour)}, {Title: "Next month", StartTime: now.AddDate(0, 0, 8)}} {
		if _, err := cs.Add(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{cfg: &config.AppConfig{Llama: config.LlamaConfig{CtxSize: 4096}}, identity: identity.New("Test", "Memo", "casual", "", false), calendarStore: cs}
	// Agent mode defaults off; the summary must still reach the current user message.
	msgs := a.buildMessagesForSession(context.Background(), "", "What's coming up?", nil, nil)
	last := msgs[len(msgs)-1].GetTextContent()
	if !strings.Contains(last, "[Upcoming calendar events]") || !strings.Contains(last, "Tomorrow meeting") {
		t.Fatalf("calendar missing from plain chat: %s", last)
	}
	for _, bad := range []string{"Past event", "Next month"} {
		if strings.Contains(last, bad) {
			t.Errorf("out-of-range event included: %s", bad)
		}
	}
	if strings.Contains(msgs[0].GetTextContent(), "Tomorrow meeting") {
		t.Fatal("calendar must not change system prefix")
	}
	// A message unrelated to plans must not carry the block (token waste, and the
	// model used to volunteer meetings nobody asked about).
	for _, unrelated := range []string{"saat kaç", "telemetri kodunu düzeltiyorum", "hello"} {
		msgs = a.buildMessagesForSession(context.Background(), "", unrelated, nil, nil)
		if strings.Contains(msgs[len(msgs)-1].GetTextContent(), "Tomorrow meeting") {
			t.Errorf("calendar leaked into unrelated message %q", unrelated)
		}
	}
	for _, related := range []string{"yarın toplantım var mı", "takvimde ne var"} {
		msgs = a.buildMessagesForSession(context.Background(), "", related, nil, nil)
		if !strings.Contains(msgs[len(msgs)-1].GetTextContent(), "Tomorrow meeting") {
			t.Errorf("calendar missing for %q", related)
		}
	}
	a.identity.SetMinimalMode(true)
	msgs = a.buildMessagesForSession(context.Background(), "", "what's on my calendar", nil, nil)
	if strings.Contains(msgs[len(msgs)-1].GetTextContent(), "Tomorrow meeting") {
		t.Fatal("minimal mode leaked calendar")
	}
	a.identity.SetMinimalMode(false)
	msgs = a.buildMessagesForSession(withCodeMode(context.Background()), "", "what's on my calendar", nil, nil)
	if strings.Contains(msgs[len(msgs)-1].GetTextContent(), "Tomorrow meeting") {
		t.Fatal("code mode leaked calendar")
	}
}

// A mail only suggests; the counter follows what the person put on the calendar.
func TestMailCalendarCounterTracksAcceptedStructuredAndTextEvents(t *testing.T) {
	cs, err := calendar.NewStore(filepath.Join(t.TempDir(), "calendar"))
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	watcher := mail.NewWatcher(nil, nil, mail.WatcherConfig{})
	now := time.Now()
	a := &App{cfg: &config.AppConfig{Mail: config.MailConfig{ReadIncoming: true}}, lifecycleCtx: context.Background(), calendarStore: cs, mailWatcher: watcher}
	a.extractMailStructuredToCalendar(context.Background(), &mail.MessageDetail{Structured: mail.StructuredExtraction{CalendarInvites: []mail.CalendarInvite{{Summary: "ICS meeting", StartTime: now.Add(time.Hour)}}}})
	accept := func() {
		t.Helper()
		list, err := a.CalendarNotices()
		if err != nil || len(list) != 1 {
			t.Fatalf("one suggestion expected: %+v %v", list, err)
		}
		if err := a.AnswerCalendarNotice(list[0].ID, "accept", ""); err != nil {
			t.Fatal(err)
		}
	}
	if watcher.Stats().CalendarExtracted != 0 || cs.HasEvents(context.Background()) {
		t.Fatal("a mail changed the calendar before the person said yes")
	}
	accept()
	if watcher.Stats().CalendarExtracted != 1 || !cs.HasEvents(context.Background()) {
		t.Fatal("structured event not counted")
	}
	a.intentExtractor = intent.NewExtractor(func(context.Context, string, string) (string, error) {
		return fmt.Sprintf(`{"has_intent":true,"is_calendar_event":true,"summary":"Text meeting","event_title":"Text meeting","event_time_iso":%q,"time_explicit":true}`, now.Add(2*time.Hour).Format(time.RFC3339)), nil
	})
	a.extractMailStructuredToCalendar(context.Background(), &mail.MessageDetail{Subject: "14:00 meeting", TextBody: "Tomorrow at 14:00", Timestamp: now})
	accept()
	if watcher.Stats().CalendarExtracted != 2 {
		t.Fatal("plain-text mail event not counted")
	}
	a.processMessageIntent("Tomorrow at 14:00", intent.Source("chat"), "", now)
	if watcher.Stats().CalendarExtracted != 2 {
		t.Fatal("non-mail event counted as mail")
	}
	cs.Close()
	a.extractMailStructuredToCalendar(context.Background(), &mail.MessageDetail{Structured: mail.StructuredExtraction{CalendarInvites: []mail.CalendarInvite{{Summary: "Failed", StartTime: now.Add(time.Hour)}}}})
	if watcher.Stats().CalendarExtracted != 2 {
		t.Fatal("a failed suggestion must not increment the counter")
	}
}

func TestMentionsCalendarMatchesWordStartsOnly(t *testing.T) {
	for _, yes := range []string{"yarın toplantım var mı", "Takvimde ne var", "iptal o toplantı canım", "what's on my calendar", "remind me tomorrow", "bu hafta müsait miyim"} {
		if !mentionsCalendar(yes) {
			t.Errorf("want a calendar match for %q", yes)
		}
	}
	for _, no := range []string{"this explanation is too long", "how to prevent a race condition", "saat kaç", "telemetri kodunu düzeltiyorum", "programlama dili öner", "eventually the build passes"} {
		if mentionsCalendar(no) {
			t.Errorf("unexpected calendar match for %q", no)
		}
	}
}

func TestCalendarViaToolNeedsAHostedProviderAndAStore(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}, identity: identity.New("Test", "Memo", "casual", "", false)}
	if a.calendarViaTool(context.Background(), "") {
		t.Fatal("no calendar store / executor / provider must not enable the tool")
	}
}
