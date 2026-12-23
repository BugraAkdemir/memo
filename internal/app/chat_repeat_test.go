package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"memo/internal/config"
	"memo/internal/memory"
	"memo/internal/webserver"
)

// "Try again" removes the question with its answer; the document that came with
// it is handed back, because it has to go out with the question once more.
func TestTruncateChat_GivesTheDocumentBack(t *testing.T) {
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	readAll(t, a.SendMessageStreamTo(context.Background(), chatID, "hello"))
	readAll(t, a.SendAttachmentStream(context.Background(), chatID, "what does it say?", "kira.txt", []byte("Rent is 12000."), false))

	if _, _, err := a.TruncateChat(chatID, 1); err == nil {
		t.Error("an answer is not a question that can be asked again")
	}
	removed, att, err := a.TruncateChat(chatID, 2)
	if err != nil || removed != 2 || att == nil || att.Name != "kira.txt" || string(att.Data) != "Rent is 12000." {
		t.Fatalf("TruncateChat = %d, %+v, %v", removed, att, err)
	}
	if n := len(sm.GetActiveMessagesForSession(chatID)); n != 2 {
		t.Fatalf("%d messages left, want 2", n)
	}
	readAll(t, a.SendAttachmentStream(context.Background(), chatID, "what does it say?", att.Name, att.Data, false))
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 4 || msgs[2].FileName != "kira.txt" {
		t.Errorf("after asking again: %+v", msgs)
	}

	if _, att, err = a.TruncateChat(chatID, 0); err != nil || att != nil {
		t.Errorf("a plain question: %+v, %v", att, err)
	}
	if _, _, err = a.TruncateChat("nobody", 0); err == nil {
		t.Error("an unknown chat was cut")
	}
}

func TestTruncateChat_GivesThePictureBack(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	png := []byte("\x89PNG\r\n\x1a\nnot much of a picture")
	stored := persistChatImage("photo.png", png)
	sm.AddMessageToSession(chatID, "user", "what is this?", stored, "")
	sm.AddMessageToSession(chatID, "assistant", "no idea", "", "")

	_, att, err := a.TruncateChat(chatID, 0)
	if err != nil || att == nil || string(att.Data) != string(png) || !strings.HasSuffix(att.Name, ".png") {
		t.Fatalf("attachment = %+v, %v", att, err)
	}

	// Its file is gone now: the question stays where it is.
	sm.AddMessageToSession(chatID, "user", "and this?", stored, "")
	if _, _, err := a.TruncateChat(chatID, 0); err == nil {
		t.Error("a question whose picture is lost was removed")
	}
	if n := len(sm.GetActiveMessagesForSession(chatID)); n != 1 {
		t.Errorf("%d messages, want the question untouched", n)
	}
}

func TestTruncateChat_NotWhileItAnswers(t *testing.T) {
	srv := newPausedProvider(t)
	defer srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	sm.AddMessageToSession(chatID, "user", "q", "", "")
	release, ok := a.lockChatStream(chatID)
	if !ok {
		t.Fatal("the chat is busy already")
	}
	if _, _, err := a.TruncateChat(chatID, 0); !errors.Is(err, webserver.ErrChatBusy) {
		t.Errorf("err = %v, want ErrChatBusy", err)
	}
	release()
	if err := sm.SetCLIProvider(chatID, "claude-code-cli"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.TruncateChat(chatID, 0); err == nil {
		t.Error("a chat of Claude Code was cut")
	}
}

// The number under an answer said that memories were used, and not which.
func TestAnswerMemories(t *testing.T) {
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	store, err := memory.NewStore(memory.StoreConfig{
		Dir: t.TempDir(), Dimension: 4,
		EmbeddingFunc: func(context.Context, string) ([]float32, error) { return []float32{1, 0, 0, 0}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	drainBackground(t, a) // again: it has to be done before the store closes
	a.store = store
	a.cfg.Memory = config.MemoryConfig{MemoryEnabled: true, TopK: 5}
	if err := store.SaveExplicit(context.Background(), memory.AllProjects, "The user's cat is called Zeytin", ""); err != nil {
		t.Fatal(err)
	}
	readAll(t, a.SendMessageStreamTo(context.Background(), chatID, "what is my cat called?"))

	list, ok := a.AnswerMemories(chatID, 1)
	if !ok || len(list) != 1 || list[0].Kind != "fact" || list[0].State != "" || list[0].Text != "The user's cat is called Zeytin" || list[0].Date == "" {
		t.Fatalf("AnswerMemories = %+v, %v", list, ok)
	}
	if _, ok := a.AnswerMemories(chatID, 9); ok {
		t.Error("a message that does not exist has memories")
	}
	if own, ok := a.AnswerMemories(chatID, 0); !ok || len(own) != 0 {
		t.Errorf("the question has %+v", own)
	}

	// Reading the chat needs no memory permission, so it must not show them.
	msgs, _ := a.GetMessagesForChat(chatID)
	for _, view := range []any{msgs, a.WebGetActiveMessages()} {
		if data, _ := json.Marshal(view); strings.Contains(string(data), "Zeytin") {
			t.Errorf("the messages carry the memories: %s", data)
		}
	}

	if _, err := a.DeleteMemoriesByIDs([]string{list[0].ID}); err != nil {
		t.Fatal(err)
	}
	list, _ = a.AnswerMemories(chatID, 1)
	if len(list) != 1 || list[0].State != webserver.AnswerMemoryGone || list[0].Text != "" {
		t.Errorf("after forgetting it: %+v", list)
	}
	if kept := sm.GetActiveMessagesForSession(chatID)[1]; kept.MemoryUsed != 1 || kept.Memories[0].Text != "" {
		t.Errorf("the chat still knows it: %+v", kept)
	}
}
