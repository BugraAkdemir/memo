package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"memo/internal/routine"
	"memo/internal/telegram"
)

func pairingApp(t *testing.T) (*App, *telegram.Store) {
	t.Helper()
	store := telegram.NewStore(filepath.Join(t.TempDir(), "telegram.json"), testMasterKey)
	store.Set(telegram.State{Enabled: true, BotToken: "123:abc"})
	return &App{tgStore: store}, store
}

func TestTelegramPairing_OnlyTheCodeLinksItsSender(t *testing.T) {
	a, store := pairingApp(t)
	from := func(id int64, text string) telegram.Message {
		return telegram.Message{ChatID: id, FromID: id, FromName: "Bugra", Text: text}
	}

	// Without a code on the screen nothing links.
	if a.pairTelegramOwner(from(555, "123456")) {
		t.Fatal("linked although no code was asked for")
	}
	code, expires, err := a.TelegramPairingCode()
	if err != nil || len(code) != 6 || time.Until(expires) <= 0 {
		t.Fatalf("code %q, expires %v, err %v", code, expires, err)
	}
	if again, _, _ := a.TelegramPairingCode(); again != code {
		t.Error("asking again while the code is good must show the same one")
	}
	if a.pairTelegramOwner(from(111, "/start")) || a.pairTelegramOwner(from(111, "hi "+code)) {
		t.Error("a message that is not the code linked its sender")
	}
	group := telegram.Message{ChatID: -100, FromID: 555, Text: code}
	if a.pairTelegramOwner(group) || store.Get().Linked() {
		t.Error("a group became the owner")
	}
	if !a.pairTelegramOwner(from(555, "/start "+code)) {
		t.Fatal("the code did not link its sender")
	}
	if st := store.Get(); st.OwnerChatID != 555 || st.OwnerName != "Bugra" {
		t.Errorf("owner = %+v", st)
	}
	if a.pairTelegramOwner(from(111, code)) || store.Get().OwnerChatID != 555 {
		t.Error("a used code took the bot over")
	}
	if _, _, err := a.TelegramPairingCode(); !errors.Is(err, errTelegramAlreadyLinked) {
		t.Errorf("a linked bot gave out a code: %v", err)
	}

	// Unlinking keeps the bot and asks for a new code.
	if err := a.UnlinkTelegramOwner(); err != nil {
		t.Fatal(err)
	}
	if st := store.Get(); st.Linked() || st.BotToken != "123:abc" || !st.Enabled {
		t.Errorf("after unlinking: %+v", st)
	}
	if a.pairTelegramOwner(from(111, code)) {
		t.Error("the old code still links")
	}
}

func TestTelegramPairing_WrongCodesAndTimeEndTheCode(t *testing.T) {
	a, store := pairingApp(t)
	code, _, err := a.TelegramPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for range telegramPairingTries {
		a.pairTelegramOwner(telegram.Message{ChatID: 111, FromID: 111, Text: wrong})
	}
	if a.pairTelegramOwner(telegram.Message{ChatID: 111, FromID: 111, Text: code}) || store.Get().Linked() {
		t.Fatal("a code can be guessed by trying")
	}
	if a.GetTelegramStatus()["pairing_active"] != false {
		t.Error("the status still says that a code is waiting")
	}

	code, _, err = a.TelegramPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	if a.GetTelegramStatus()["pairing_active"] != true {
		t.Error("the status does not say that a code is waiting")
	}
	a.tgPairing.expires = time.Now().Add(-time.Second)
	if a.pairTelegramOwner(telegram.Message{ChatID: 555, FromID: 555, Text: code}) {
		t.Error("an expired code links")
	}
}

// A routine remembers the chat it was made for. After the bot got another owner
// (an earlier version could link a whole group) that chat must neither read the
// results nor answer whether a tool may run.
func TestTelegramOwnerChange_RoutinesFollowAndTheFormerOwnerIsOut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &App{}
	tg := attachTelegram(t, a, -100, 0)
	r := routine.Routine{DeliveryTelegram: true, TelegramTargetChatID: -100}
	if err := a.runRoutineDeliver(ctx, r, "private"); err == nil || len(tg.messages()) != 0 {
		t.Fatalf("a group still gets the results: err %v, %d messages", err, len(tg.messages()))
	}

	a.tgStore.SetOwner(55, "Bugra")
	if err := a.runRoutineDeliver(ctx, r, "private"); err != nil {
		t.Fatal(err)
	}
	send, await := a.routinePermissionCallbacks(ctx, r)
	if err := send("May I?"); err != nil {
		t.Fatal(err)
	}
	sent := tg.messages()
	if len(sent) != 2 || sent[0]["chat_id"] != float64(55) || sent[1]["chat_id"] != float64(55) {
		t.Fatalf("messages = %v, want both in the owner's chat", sent)
	}

	go await(ctx)
	waiting := func() bool {
		a.tgMu.Lock()
		defer a.tgMu.Unlock()
		return a.tgPendingPermChatID == 55
	}
	for deadline := time.Now().Add(5 * time.Second); !waiting(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nobody waits for the answer")
		}
	}
	a.tgStore.SetOwner(77, "Other")
	if a.routeTelegramPermissionAnswer(telegram.Message{ChatID: 55, FromID: 55, Text: "y"}) {
		t.Error("the former owner allowed a tool")
	}
	if err := a.TelegramSend(ctx, 55, "late answer"); err == nil {
		t.Error("the former owner still gets answers")
	}
}

func TestTelegramSend_APausedBotWritesNothing(t *testing.T) {
	a, store := pairingApp(t)
	st := store.Get()
	st.Enabled = false
	store.Set(st)
	a.tgClient = telegram.NewClient("123:abc")
	if err := a.TelegramSend(context.Background(), 555, "hi"); err == nil {
		t.Error("a paused bot must not send")
	}
	if n := a.tgClient.SentTo(555); n != 0 {
		t.Errorf("%d messages went out", n)
	}
	if a.GetTelegramStatus()["paused"] != true {
		t.Error("the status does not say that the bot is paused")
	}
}
