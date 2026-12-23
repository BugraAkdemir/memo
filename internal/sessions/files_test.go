package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func TestFileTextStaysWithItsChat(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	m.AddFileMessageToSession(id, "", AttachedFile{Name: "kira.pdf", Text: "Kira 12.000 lira.", ReadPct: 40})
	m.AddMessageToSession(id, "assistant", "Okudum.", "", "")

	reloaded, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	msg := reloaded.GetActiveMessagesForSession(id)[0]
	if msg.FileName != "kira.pdf" || msg.FileReadPct != 40 || msg.FileText == "" || strings.Contains(msg.FileText, "Kira") {
		t.Fatalf("saved message = %+v", msg)
	}
	if title := reloaded.GetTitle(id); title != "kira.pdf" {
		t.Errorf("title = %q, want the file's name", title)
	}
	for name, history := range map[string][]map[string]string{
		"dated": reloaded.GetDatedHistoryForAPIForSession(id, 4000, 0),
		"plain": reloaded.GetHistoryForAPITokenAwareForSession(id, 4000),
	} {
		if len(history) != 2 || !strings.Contains(history[0]["content"], "Kira 12.000 lira.") || !strings.Contains(history[0]["content"], "kira.pdf") {
			t.Errorf("%s history = %+v, want the document in it", name, history)
		}
	}
	// What the memory search is asked with is what the person wrote.
	if got := reloaded.GetHistoryForAPIForSession(id, 10)[0]["content"]; got != "" {
		t.Errorf("history without a budget = %q, want no document", got)
	}

	if err := reloaded.DeleteChat(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "files", id)); !os.IsNotExist(err) {
		t.Errorf("the document outlived its chat: %v", err)
	}
}

func TestFileTextsLeaveRoomForTheConversation(t *testing.T) {
	m, _ := newTestManager(t)
	id := m.NewChat()
	m.AddFileMessageToSession(id, "first", AttachedFile{Name: "old.txt", Text: strings.Repeat("old line\n", 5000)})
	m.AddFileMessageToSession(id, "second", AttachedFile{Name: "new.txt", Text: strings.Repeat("new line\n", 5000)})
	m.AddMessageToSession(id, "assistant", "answer", "", "")

	history := m.GetHistoryForAPITokenAwareForSession(id, 6000)
	if len(history) != 3 {
		t.Fatalf("%d messages left, want all 3", len(history))
	}
	if got := history[1]["content"]; !strings.Contains(got, "new line") || !strings.Contains(got, "The file goes on") || len(got) > 6000*3*2/3 {
		t.Errorf("newest document: %d bytes, cut marker %v", len(got), strings.Contains(got, "The file goes on"))
	}
	if got := history[0]["content"]; strings.Contains(got, "old line") || !strings.Contains(got, "old.txt") {
		t.Errorf("older document should be a note by now, got %d bytes", len(got))
	}
}

func TestDeleteMessageRemovesItsFileText(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	m.AddFileMessageToSession(id, "read this", AttachedFile{Name: "a.txt", Text: "secret"})
	if err := m.DeleteMessageInSession(id, 0); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "files", id)); len(left) != 0 {
		t.Errorf("%d texts left after their message was deleted", len(left))
	}
}

func TestDeleteChatKeepsAChatWhoseFileCannotBeRemoved(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	// A directory that is not empty cannot be removed, also not by root.
	if err := os.MkdirAll(filepath.Join(dir, id+".json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteChat(id); err == nil {
		t.Fatal("a chat that is still on the disk was reported as deleted")
	}
	if !m.SessionExists(id) {
		t.Error("the chat left the list although its file is still there")
	}
}

func TestDamagedChatIsKeptAndReported(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	m.AddMessageToSession(id, "user", "hello", "", "")
	path := filepath.Join(dir, id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	half := data[:len(data)/2]
	if err := os.WriteFile(path, half, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, start := range []string{"first start", "second start"} {
		reloaded, err := NewManager(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := reloaded.DamagedChats(); len(got) != 1 || got[0] != id+".json.broken" {
			t.Fatalf("%s: DamagedChats() = %v", start, got)
		}
	}
	if kept, err := os.ReadFile(path + ".broken"); err != nil || string(kept) != string(half) {
		t.Errorf("the damaged file was not kept as it was: %v", err)
	}
}

func TestSaveErrorIsReportedUntilASaveWorks(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	blocker := filepath.Join(dir, id+".json")
	if err := os.MkdirAll(filepath.Join(blocker, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	m.AddMessageToSession(id, "user", "hello", "", "")
	if m.SaveError() == nil {
		t.Fatal("the message is not on the disk and nobody is told")
	}
	if err := os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	m.AddMessageToSession(id, "assistant", "hi", "", "")
	if err := m.SaveError(); err != nil {
		t.Errorf("SaveError() after a good save = %v", err)
	}
}

func TestSaveOnceWritesWhenItIsDone(t *testing.T) {
	m, dir := newTestManager(t)
	id := m.NewChat()
	path := filepath.Join(dir, id+".json")
	m.SaveOnce(id, func() {
		m.AddMessageToSession(id, "assistant", "answer", "", "")
		m.SetLastMessageThinking(id, "reasoning")
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("the chat was written before everything was set: %v", err)
		}
	})
	reloaded, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	msgs := reloaded.GetActiveMessagesForSession(id)
	if len(msgs) != 1 || msgs[0].Thinking != "reasoning" {
		t.Fatalf("saved messages = %+v", msgs)
	}
}
