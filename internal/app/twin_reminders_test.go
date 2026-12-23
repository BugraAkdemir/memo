package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"memo/internal/calendar"
	"memo/internal/twin"
)

// A meeting note used to be stored and shown to nobody. It has to come up in the
// app, and in the chosen channels when the owner asked for that.
func TestMeetingNoteIsShownAndSentWhenAsked(t *testing.T) {
	ctx := context.Background()
	a, s, cal := briefingApp(t, false, true, false)
	tg := attachTelegram(t, a, 55, 0)
	setBriefingChannels(t, s, func(b *twin.BriefingSettings) { b.Channels = []string{"telegram"} })
	now := time.Now()
	if _, err := cal.Add(ctx, calendar.Event{Title: "Standup", StartTime: now.Add(10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.runBriefings(ctx, now); err != nil {
		t.Fatal(err)
	}
	if n := len(tg.messages()); n != 0 {
		t.Fatalf("the note left the app although nobody asked for that: %d", n)
	}
	got, err := a.twinReminders(ctx, s, now)
	if err != nil || got.Briefing == nil || got.Briefing.Kind != "meeting" {
		t.Fatalf("reminders = %+v, %v; want the meeting note", got, err)
	}
	// It is of no use long after the meeting has begun.
	if later, _ := a.twinReminders(ctx, s, now.Add(time.Hour)); later.Briefing != nil {
		t.Error("an old meeting note is still shown")
	}
	if err := s.MarkBriefingRead(ctx, got.Briefing.Key); err != nil {
		t.Fatal(err)
	}
	if read, _ := a.twinReminders(ctx, s, now); read.Briefing != nil {
		t.Error("a read note is still shown")
	}

	setBriefingChannels(t, s, func(b *twin.BriefingSettings) { b.NotesToChannels = true })
	for range 2 {
		if _, err := a.runBriefings(ctx, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	sent := tg.messages()
	if len(sent) != 1 {
		t.Fatalf("%d messages, want the note exactly once", len(sent))
	}
	if text, _ := sent[0]["text"].(string); !strings.Contains(text, "Standup") || strings.Contains(text, "meeting_when") {
		t.Errorf("message = %q", text)
	}
}

// Automatic replies need a decision model. Without one the panel has to say so,
// or the person waits for replies that never go out.
func TestMailScorerReadyNeedsAnEnabledDecisionModel(t *testing.T) {
	a, _, _ := radarApp(t, 48)
	if a.mailScorerReady() {
		t.Error("ready without a decision model")
	}
	a.cfg.Learning.DecisionEnabled = true
	a.cfg.Learning.DecisionProvider, a.cfg.Learning.DecisionModel = "gone", "m"
	if a.mailScorerReady() {
		t.Error("ready although the provider does not exist")
	}
	a.cfg.Learning.DecisionProvider = "writer"
	if !a.mailScorerReady() {
		t.Error("not ready with an enabled decision model")
	}
}

func TestDuePromiseIsShownUntilClosed(t *testing.T) {
	ctx := context.Background()
	a, s, _ := briefingApp(t, false, false, false)
	tg := attachTelegram(t, a, 55, 0)
	p, _ := s.Preferences(ctx)
	p.Radar.Enabled, p.Radar.TrackPromises = true, true
	p.Briefing.Channels, p.Briefing.NotesToChannels = []string{"telegram"}, true
	if err := s.SavePreferences(ctx, p); err != nil {
		t.Fatal(err)
	}
	// Writing to somebody makes them known; a promise needs a known person.
	if err := s.RecordMessage(ctx, twin.Message{Channel: "mail", Account: "owner", EventID: "x1", Address: "ali@example.com", Outgoing: true, Body: "I will send the report.", SentAt: time.Now()}, "Ali"); err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(2 * time.Hour)
	if ok, err := s.AddPromise(ctx, twin.Promise{Channel: "mail", Account: "owner", Address: "ali@example.com", Summary: "Send the report", SourceRef: "x1", DueAt: due}); err != nil || !ok {
		t.Fatalf("AddPromise: %v %v", ok, err)
	}
	now := due.Add(time.Minute)
	if got, _ := a.twinReminders(ctx, s, now); len(got.Promises) != 0 {
		t.Fatal("shown before its date")
	}
	for range 2 {
		if _, err := a.runPromiseScan(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := a.twinReminders(ctx, s, now)
	if err != nil || len(got.Promises) != 1 || got.Promises[0].Summary != "Send the report" {
		t.Fatalf("reminders = %+v, %v", got, err)
	}
	if sent := tg.messages(); len(sent) != 1 || !strings.Contains(sent[0]["text"].(string), "Send the report") {
		t.Errorf("messages = %v, want one about the promise", sent)
	}
	if _, err := a.CallTwin(ctx, "reminder_seen", []byte(`{"id":"`+got.Promises[0].ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ = a.twinReminders(ctx, s, now); len(got.Promises) != 0 {
		t.Error("a closed reminder is still shown")
	}
	if open, _ := s.Commitments(ctx); len(open) != 1 {
		t.Errorf("%d promises, want it to stay open", len(open))
	}
}
