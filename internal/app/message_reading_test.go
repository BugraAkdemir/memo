package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/intent"
	"memo/internal/mail"
	"memo/internal/twin"
	"memo/internal/webserver"
	"memo/internal/whatsapp"
)

const friendJID = "905551112233@s.whatsapp.net"

// readingApp counts how many messages reach the model that looks for plans.
func readingApp(t *testing.T) (*App, chan string) {
	t.Helper()
	reply := `{"has_intent":false}`
	a, _ := intentApp(t, &reply)
	seen := make(chan string, 10)
	a.intentExtractor = intent.NewExtractor(func(_ context.Context, _, user string) (string, error) {
		seen <- user
		return reply, nil
	})
	return a, seen
}

func reached(seen chan string, wait time.Duration) bool {
	select {
	case <-seen:
		return true
	case <-time.After(wait):
		return false
	}
}

func TestWhatsAppMessagesReachAModelOnlyWhenSwitchedOn(t *testing.T) {
	a, seen := readingApp(t)
	ctx := context.Background()
	own := []string{"905550000037@s.whatsapp.net"}
	msg := func(chat string, fromMe bool) whatsapp.Message {
		return whatsapp.Message{ID: "m", ChatJID: chat, SenderName: "Ali", Text: "dinner tomorrow at 19:00?", Timestamp: time.Now(), FromMe: fromMe}
	}
	for _, m := range []whatsapp.Message{msg(friendJID, false), msg(friendJID, true), msg("123@g.us", false)} {
		a.learnFromWhatsApp(ctx, m, own)
	}
	if reached(seen, 100*time.Millisecond) {
		t.Fatal("a WhatsApp message went to a model without the person's consent")
	}

	on := true
	a.cfg.WhatsApp.ExtractPlans = on
	for _, jid := range []string{"123@g.us", "status@broadcast", "456@newsletter", "789@broadcast"} {
		a.learnFromWhatsApp(ctx, msg(jid, false), own)
	}
	if reached(seen, 100*time.Millisecond) {
		t.Fatal("a group, status or channel message was read")
	}
	a.learnFromWhatsApp(ctx, msg(friendJID, false), own)
	if !reached(seen, 5*time.Second) {
		t.Fatal("switched on, but the message was not read")
	}
	// The chat with Memo itself is read once, by the chat.
	a.learnFromWhatsApp(ctx, msg(own[0], true), own)
	if !reached(seen, 5*time.Second) {
		t.Fatal("a note to self was not read")
	}
	a.cfg.WhatsApp.SelfChatAssistant = true
	a.learnFromWhatsApp(ctx, msg(own[0], true), own)
	if reached(seen, 100*time.Millisecond) {
		t.Fatal("a message to the assistant would be read twice")
	}
}

func TestIncomingMailReachesAModelOnlyWhenSwitchedOn(t *testing.T) {
	a, seen := readingApp(t)
	ctx := context.Background()
	detail := &mail.MessageDetail{From: "ali@example.com", Subject: "Dinner", TextBody: "Tomorrow at 19:00?", Timestamp: time.Now()}
	a.extractMailStructuredToCalendar(ctx, detail)
	if reached(seen, 100*time.Millisecond) {
		t.Fatal("a mail went to a model without the person's consent")
	}
	if _, err := a.callMailClassifierLLM(ctx, "classify", "text"); err != errMailNotRead {
		t.Fatalf("classifier: %v", err)
	}
	if err := a.indexIncomingMail(ctx, mail.Account{}, detail, mail.TriageDecision{}); err != errMailNotRead {
		t.Fatalf("memory: %v", err)
	}
	// The optional security review is a model too.
	a.cfg.Learning.DecisionEnabled = true
	if v := a.inspectIncomingMail(ctx, mail.Account{}, detail); v.Blocked {
		t.Fatalf("a mail nobody reads was held for a review that cannot happen: %+v", v)
	}
	a.cfg.Learning.DecisionEnabled = false

	a.cfg.Mail.ReadIncoming = true
	a.extractMailStructuredToCalendar(ctx, detail)
	if !reached(seen, 5*time.Second) {
		t.Fatal("switched on, but the mail was not read")
	}
	a.cfg.Mail.ReadIncoming = false

	// Reply automation for mail includes it.
	s, err := twin.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a.twinStore = s
	if a.mailReadingAllowed(ctx) {
		t.Fatal("allowed without any switch")
	}
	if err := s.SavePreferences(ctx, twin.Preferences{Timezone: "UTC", WorkStart: "09:00", WorkEnd: "18:00", Autonomy: twin.AutonomySettings{Enabled: true, Mail: true}}); err != nil {
		t.Fatal(err)
	}
	if !a.mailReadingAllowed(ctx) || a.autonomyChannelOn(ctx, "whatsapp") {
		t.Fatal("reply automation for mail must allow mail and nothing else")
	}
}

func TestMessageReadingSwitchesAndNotice(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	a := &App{cfg: config.Default()}
	if err := config.Save(a.cfg); err != nil {
		t.Fatal(err)
	}
	got := a.MessageReading()
	if got.WhatsAppPlans || got.MailAI || !got.Notice {
		t.Fatalf("defaults = %+v", got)
	}
	// Nothing connected yet: nothing changed for this person.
	a.skipMessageReadingNotice()
	if a.MessageReading().Notice {
		t.Fatal("a fresh install is told about a change it never saw")
	}

	a.cfg.MessageReadingTold = false
	on, off := true, false
	if err := a.UpdateMessageReading(webserver.MessageReadingPatch{MailAI: &on, MailMemory: &off}); err != nil {
		t.Fatal(err)
	}
	got = a.MessageReading()
	if got.WhatsAppPlans || !got.MailAI || got.MailMemory || got.Notice {
		t.Fatalf("after the mail switch = %+v", got)
	}
	if err := a.UpdateMessageReading(webserver.MessageReadingPatch{WhatsAppPlans: &on}); err != nil {
		t.Fatal(err)
	}
	if got = a.MessageReading(); !got.WhatsAppPlans || !got.MailAI {
		t.Fatalf("after the WhatsApp switch = %+v", got)
	}
}

// The update does not switch automatic replies or drafts off, and they go on
// reading: the notice can only say so when the app is told for which channel.
func TestMessageReadingNamesTheChannelsWithReplies(t *testing.T) {
	a, _ := readingApp(t)
	s, err := twin.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a.twinStore = s
	for _, c := range []struct {
		set            twin.AutonomySettings
		mail, whatsapp bool
	}{
		{twin.AutonomySettings{Enabled: true, Mail: true}, true, false},
		{twin.AutonomySettings{Enabled: true, WhatsApp: true}, false, true},
		{twin.AutonomySettings{Mail: true, WhatsApp: true}, false, false}, // switched off as a whole
	} {
		if err := s.SavePreferences(context.Background(), twin.Preferences{Timezone: "UTC", WorkStart: "09:00", WorkEnd: "18:00", Autonomy: c.set}); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(a.MessageReading())
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got["mail_replies"] != c.mail || got["whatsapp_replies"] != c.whatsapp || got["notice"] != true {
			t.Errorf("replies %+v: the app is told %s", c.set, raw)
		}
	}
}
