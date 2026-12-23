package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memo/internal/autonomy"
	"memo/internal/config"
	"memo/internal/proactive"
	"memo/internal/telegram"
	"memo/internal/twin"
)

func pauseApp(t *testing.T) *App {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if _, err := config.Load(path); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: config.Get(), events: &eventRing{}}
	t.Cleanup(func() { _ = a.SetEverythingPaused(false) })
	return a
}

// A reply that was about to leave by itself must wait for the person once they
// pause, and also after they resume: by then it can be hours old.
func TestPause_HoldsAutomaticReplies(t *testing.T) {
	ctx := context.Background()
	a := pauseApp(t)
	s, err := twin.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a.twinStore = s
	id, err := s.SaveContact(ctx, twin.Contact{Name: "Friend", AutonomyPolicy: "full_auto", Aliases: []twin.Alias{{Channel: "mail", Address: "friend@example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Minute)
	if err := s.SaveAction(ctx, twin.Action{ID: "auto", DeliveryVersion: 1, ContactID: id, Channel: "mail", Account: "owner", Recipient: "friend@example.com", Subject: "S", Body: "B", State: "pending", Mode: "grace_period_auto", ExecuteAt: &at, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	if reply, handled := a.handleTelegramCommand("/pause"); !handled || reply == "" {
		t.Fatalf("/pause = %q, %v", reply, handled)
	}
	if !a.EverythingPaused() {
		t.Fatal("not paused")
	}
	if err := a.approvalBridge(s).Deliver(ctx, "auto", "automatic"); err == nil {
		t.Error("an automatic reply was delivered while paused")
	}
	if err := a.handleAutonomyIncoming(ctx, autonomy.IncomingEvent{Key: "k", Channel: "mail", Account: "owner", Sender: "friend@example.com", Body: "?", At: time.Now()}); err != nil {
		t.Error(err)
	}
	if list, _ := s.Actions(ctx); len(list) != 1 {
		t.Errorf("%d replies, want no new one while paused", len(list))
	}

	if _, handled := a.handleWhatsAppSelfChatCommand("/resume"); !handled || a.EverythingPaused() {
		t.Fatal("/resume did not resume")
	}
	got, err := s.Action(ctx, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != "awaiting_approval" || got.ExecuteAt != nil || got.State != "pending" {
		t.Errorf("after resuming: mode %q, at %v, state %q", got.Mode, got.ExecuteAt, got.State)
	}
}

func TestPause_SuggestionsAndStatus(t *testing.T) {
	a := pauseApp(t)
	a.cfg.Proactive.Enabled = true
	a.cfg.Proactive.Level = string(proactive.LevelNormal)
	a.tgStore = telegram.NewStore(filepath.Join(t.TempDir(), "telegram.json"), testMasterKey)
	if a.proactiveLevel() == proactive.LevelOff {
		t.Fatal("suggestions are off before pausing")
	}
	if err := a.SetEverythingPaused(true); err != nil {
		t.Fatal(err)
	}
	if a.proactiveLevel() != proactive.LevelOff {
		t.Error("suggestions go on while paused")
	}
	if st, _ := a.handleTelegramCommand("/status"); !strings.Contains(st, "/resume") {
		t.Errorf("/status does not say that Memo is paused:\n%s", st)
	}
	if err := a.SetEverythingPaused(false); err != nil {
		t.Fatal(err)
	}
	if st, _ := a.handleTelegramCommand("/status"); strings.Contains(st, "/resume") {
		t.Errorf("/status still says paused:\n%s", st)
	}
}

// "enabled" was on by default, so every installation asked WhatsApp for QR
// codes. Without a paired session nothing may start, and the flag is corrected.
func TestWhatsApp_DoesNothingUntilConnected(t *testing.T) {
	a := pauseApp(t)
	if a.cfg.WhatsApp.Enabled {
		t.Error("WhatsApp is on in a new installation")
	}
	a.cfg.WhatsApp.DataDir = t.TempDir()
	a.cfg.WhatsApp.Enabled = true
	a.startWhatsAppAtLaunch()
	if a.waClient != nil || a.cfg.WhatsApp.Enabled {
		t.Errorf("client %v, enabled %v without a paired session", a.waClient != nil, a.cfg.WhatsApp.Enabled)
	}
	if st := a.WhatsAppStatus(); st["initialized"] != false || st["paused"] != false {
		t.Errorf("status = %v, want the welcome card", st)
	}

	a.cfg.WhatsApp.Enabled = true
	a.StopWhatsApp()
	if !a.cfg.WhatsApp.Paused || a.whatsAppWanted() || a.WhatsAppStatus()["paused"] != true {
		t.Error("the pause is not remembered")
	}
	if err := a.LogoutWhatsApp(); err != nil {
		t.Fatal(err)
	}
	if a.cfg.WhatsApp.Paused || a.cfg.WhatsApp.Enabled {
		t.Error("a logout leaves WhatsApp paused or on")
	}
}
