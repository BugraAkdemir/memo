package app

import (
	"context"
	"strings"
	"testing"

	"memo/internal/api"
	"memo/internal/config"
)

// waitForText reads ch until the reply has begun.
func waitForText(t *testing.T, ch <-chan api.StreamChunk) {
	t.Helper()
	for c := range ch {
		if c.Error != "" {
			t.Fatalf("the turn failed: %s", c.Error)
		}
		if c.FinishReason == "" && c.Content != "" {
			return
		}
	}
	t.Fatal("the stream ended before the reply began")
}

// Clicking another chat switches Incognito off. A private reply that was still
// being written then landed in the chat on disk, and its question and answer in
// the long-term memory queue.
func TestIncognito_SwitchedOffWhileAnswering_SavesNothing(t *testing.T) {
	srv := newPausedProvider(t)
	a, sm, chatID := chatAppOn(t, srv.URL)
	a.cfg.Memory = config.MemoryConfig{MemoryEnabled: true}
	a.memorySaveCh = make(chan saveTask, 4)

	a.ToggleIncognito(true)
	ch := a.SendMessageStream(context.Background(), "my secret question")
	waitForText(t, ch)
	a.ToggleIncognito(false)
	srv.finish()
	for range ch {
	}

	if msgs := sm.GetActiveMessagesForSession(chatID); len(msgs) != 0 {
		t.Errorf("the private turn was saved to a chat: %+v", msgs)
	}
	select {
	case task := <-a.memorySaveCh:
		t.Errorf("the private turn was queued for memory: %+v", task)
	default:
	}
	if len(a.incognitoMessages) != 0 {
		t.Errorf("the private reply outlived its Incognito session: %+v", a.incognitoMessages)
	}
}

// Incognito off and on again is a new private conversation: the late reply of
// the old one does not belong in it.
func TestIncognito_LateReplyDoesNotEnterTheNextSession(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	a.ToggleIncognito(true)
	ctx := a.withPrivacyDecided(context.Background())
	a.beginIncognitoTurn(ctx, api.NewTextMessage("user", "old"))
	a.ToggleIncognito(false)
	a.ToggleIncognito(true)
	a.endIncognitoTurn(ctx, "old reply")
	if len(a.incognitoMessages) != 0 {
		t.Fatalf("got %+v", a.incognitoMessages)
	}
}

// A Telegram, WhatsApp or Self-Driving turn never belongs to the Incognito
// conversation on screen. Its reply used to disappear from its own chat into the
// private one, and was sent to the model with the next private message.
func TestIncognito_OnScreenDoesNotSwallowOtherChatsReplies(t *testing.T) {
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	a.ToggleIncognito(true)
	for range a.SendMessageStreamTo(context.Background(), chatID, "from the phone") {
	}
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 || msgs[1].Content != "first half second half" {
		t.Errorf("the reply is missing from its own chat: %+v", msgs)
	}
	if len(a.incognitoMessages) != 0 {
		t.Errorf("another chat's turn entered the private conversation: %+v", a.incognitoMessages)
	}
}

// An error line is not something the model said. It stayed in the private
// conversation and was sent along with every later message.
func TestIncognito_FailedTurnLeavesNoErrorBehind(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	a.ToggleIncognito(true)
	ctx := a.withPrivacyDecided(context.Background())

	a.beginIncognitoTurn(ctx, api.NewTextMessage("user", "one"))
	a.recordStreamError(ctx, "one", "⚠️ status 500", "")
	if len(a.incognitoMessages) != 0 {
		t.Fatalf("after a failure: %+v", a.incognitoMessages)
	}
	a.beginIncognitoTurn(ctx, api.NewTextMessage("user", "two"))
	a.recordFailedTurn(ctx, "two", "half an answer", "⚠️ unexpected EOF", "")
	if len(a.incognitoMessages) != 2 || a.incognitoMessages[1].GetTextContent() != "half an answer" {
		t.Fatalf("after a cut answer: %+v", a.incognitoMessages)
	}
}

func TestFitIncognitoHistory(t *testing.T) {
	long := strings.Repeat("word ", 300) // ~500 tokens
	history := []api.Message{
		api.NewMultimodalMessage("user", "first picture", "data:image/png;base64,AAAA"),
		api.NewTextMessage("assistant", long),
		api.NewMultimodalMessage("user", "second picture", "data:image/png;base64,BBBB"),
		api.NewTextMessage("assistant", "short"),
		api.NewTextMessage("user", "the newest question"),
	}

	all := fitIncognitoHistory(history, 100000)
	if len(all) != 5 {
		t.Fatalf("with room for everything: %d messages, want 5", len(all))
	}
	if hasPicture(all[0]) || !strings.Contains(all[0].GetTextContent(), "first picture") {
		t.Errorf("an old picture is still sent, or its words are gone: %+v", all[0])
	}
	if !hasPicture(all[2]) {
		t.Error("the newest picture is gone")
	}
	if !hasPicture(history[0]) {
		t.Error("the stored conversation was changed")
	}

	few := fitIncognitoHistory(history, incognitoPictureTokens+100)
	if len(few) != 3 || few[0].Role != "user" || few[2].GetTextContent() != "the newest question" {
		t.Errorf("a small window keeps the newest messages, starting with the person's: %+v", few)
	}

	one := fitIncognitoHistory([]api.Message{api.NewTextMessage("user", long)}, 100)
	if len(one) != 1 || !strings.Contains(one[0].GetTextContent(), "[...]") {
		t.Errorf("a too long message is clipped: %+v", one)
	}
}
