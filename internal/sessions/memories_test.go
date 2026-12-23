package sessions

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTruncateFrom(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	m.AddMessageToSession(id, "user", "first", "", "")
	m.AddMessageToSession(id, "assistant", "one", "", "")
	m.AddFileMessageToSession(id, "second", AttachedFile{Name: "kira.pdf", Text: "Rent is 12000."})
	m.AddMessageToSession(id, "assistant", "two", "", "")

	msgs := m.GetActiveMessagesForSession(id)
	if text, err := m.FileText(id, msgs[2]); err != nil || text != "Rent is 12000." {
		t.Fatalf("FileText = %q, %v", text, err)
	}
	for _, index := range []int{-1, 4} {
		if _, err := m.TruncateFrom(id, index); err == nil {
			t.Errorf("index %d was accepted", index)
		}
	}
	gone, err := m.TruncateFrom(id, 2)
	if err != nil || len(gone) != 2 || gone[0].Content != "second" {
		t.Fatalf("TruncateFrom = %+v, %v", gone, err)
	}
	if m.KeepsTitle(id) {
		t.Error("the chat still has its first answer: nothing to protect")
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "files", id)); len(left) != 0 {
		t.Errorf("the text of the removed document is still there: %v", left)
	}

	// Back to nothing: the name the chat has stays.
	if _, err := m.TruncateFrom(id, 0); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(reloaded.GetActiveMessagesForSession(id)); n != 0 {
		t.Errorf("%d messages after a restart, want none", n)
	}
	if !reloaded.KeepsTitle(id) || reloaded.GetTitle(id) != "first" {
		t.Errorf("title %q, kept %v", reloaded.GetTitle(id), reloaded.KeepsTitle(id))
	}
}

// What could not be removed on the disk is still in the chat: the person would
// lose the answer without getting a new one.
func TestRemovingMessagesThatCannotBeSavedKeepsThem(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	m.AddMessageToSession(id, "user", "first", "", "")
	m.AddMessageToSession(id, "assistant", "one", "", "")
	path := filepath.Join(dir, id+".json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// A directory that is not empty cannot be replaced, also not by root.
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.TruncateFrom(id, 0); err == nil {
		t.Error("TruncateFrom reported success")
	}
	if err := m.DeleteMessageInSession(id, 0); err == nil {
		t.Error("DeleteMessageInSession reported success")
	}
	msgs := m.GetActiveMessagesForSession(id)
	if len(msgs) != 2 || msgs[0].Content != "first" || msgs[1].Content != "one" {
		t.Errorf("the chat is %+v, want both messages", msgs)
	}
}

func TestMemoriesOfAnAnswer(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	m.AddMessageToSession(id, "user", "what is my cat called?", "", "")
	m.AddMessageToSession(id, "assistant", "Zeytin", "", "")
	m.SetLastMessageMemories(id, nil)
	if got := m.GetActiveMessagesForSession(id)[1]; got.MemoryUsed != 0 || got.Memories != nil {
		t.Fatalf("no memories left a trace: %+v", got)
	}
	m.SetLastMessageMemories(id, []UsedMemory{
		{ID: "a", Kind: "fact", Text: "The cat is called Zeytin"},
		{ID: "b", Kind: "conversation", Text: "I bought cat food"},
	})
	before := m.GetActiveMessagesForSession(id)

	m.DropMemoryTexts([]string{"a", "unknown"}, false)
	if before[1].Memories[0].Text == "" {
		t.Error("a list somebody is reading was changed under them")
	}
	reloaded, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.GetActiveMessagesForSession(id)[1]
	if got.MemoryUsed != 2 || len(got.Memories) != 2 || got.Memories[0].Text != "" || got.Memories[0].ID != "a" || got.Memories[1].Text != "I bought cat food" {
		t.Errorf("after forgetting one: %+v", got)
	}
	reloaded.DropMemoryTexts(nil, true)
	if got := reloaded.GetActiveMessagesForSession(id)[1]; got.Memories[1].Text != "" {
		t.Errorf("after clearing the memory: %+v", got)
	}
}
