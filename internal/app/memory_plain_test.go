// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"strings"
	"testing"

	"memo/internal/agent/tools"
	"memo/internal/memory"
	"memo/internal/sessions"
)

// plainApp is commandApp with a chat to talk in.
func plainApp(t *testing.T, facts ...string) (a *App, store *memory.Store, chat string) {
	t.Helper()
	a, store = commandApp(t)
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.sessions = sm
	for _, f := range facts {
		if err := store.SaveExplicit(context.Background(), memory.AllProjects, f, ""); err != nil {
			t.Fatal(err)
		}
	}
	return a, store, sm.NewChat()
}

// say is one typed message: the answer Memo gave itself, or the note the
// model gets. Both are empty for an ordinary message.
func say(t *testing.T, a *App, chat, text string) (reply, note string) {
	t.Helper()
	ctx, ch := a.memoryRequestForTurn(context.Background(), chat, text)
	if ch != nil {
		for c := range ch {
			reply += c.Content
		}
	}
	return reply, memoryNoteFromCtx(ctx)
}

// TestPlainForget_AsksAndDeletesOnlyOnYes: "forget my dog" used to go to a
// model that can delete nothing and was free to answer "done".
func TestPlainForget_AsksAndDeletesOnlyOnYes(t *testing.T) {
	a, store, chat := plainApp(t, "My dog is called Zeytin", "My cat is called Pamuk")

	reply, _ := say(t, a, chat, "Please forget everything about my dog")
	if !strings.Contains(reply, "My dog is called Zeytin") || strings.Contains(reply, "Pamuk") {
		t.Fatalf("list:\n%s", reply)
	}
	if store.Count() != 2 {
		t.Fatal("deleted before the person answered")
	}
	if reply, _ = say(t, a, chat, "no"); !strings.Contains(reply, "nothing") || store.Count() != 2 {
		t.Fatalf("after no: %q, %d left", reply, store.Count())
	}

	say(t, a, chat, "forget my dog")
	if reply, note := say(t, a, chat, "what is the weather like"); reply != "" || note != "" {
		t.Fatalf("another message was taken for an answer: %q, %q", reply, note)
	}
	if reply, _ := say(t, a, chat, "yes"); reply != "" || store.Count() != 2 {
		t.Fatalf("a later yes deleted something: %q", reply)
	}

	say(t, a, chat, "forget my dog")
	if reply, _ := say(t, a, chat, "yes"); !strings.Contains(reply, "/unforget") {
		t.Fatalf("after yes: %q", reply)
	}
	if facts := factTexts(t, store); len(facts) != 1 || !facts["My cat is called Pamuk"] {
		t.Fatalf("left: %v", facts)
	}
	msgs := a.sessions.GetActiveMessagesForSession(chat)
	if last := msgs[len(msgs)-1]; last.Role != "assistant" || !strings.Contains(last.Content, "/unforget") {
		t.Fatalf("the answer is not in the chat's history: %+v", last)
	}
}

func TestPlainForget_ByNumber(t *testing.T) {
	a, store, chat := plainApp(t, "Ali works at a bank", "Ali was born in May", "Berra plays chess")
	if reply, _ := say(t, a, chat, "Ali'yi unut"); !strings.Contains(reply, "1. ") || !strings.Contains(reply, "2. ") {
		t.Fatalf("list:\n%s", reply)
	}
	if reply, _ := say(t, a, chat, "2"); reply == "" {
		t.Fatal("the number was not taken as the answer")
	}
	// Newest first: the second one is the older fact.
	if facts := factTexts(t, store); len(facts) != 2 || facts["Ali works at a bank"] {
		t.Fatalf("left: %v", facts)
	}
}

// TestPlainForget_NothingFound goes on to the model, which is told so.
func TestPlainForget_NothingFound(t *testing.T) {
	a, _, chat := plainApp(t)
	if reply, note := say(t, a, chat, "forget my old address"); reply != "" || !strings.Contains(note, "nothing was deleted") {
		t.Fatalf("reply %q, note %q", reply, note)
	}
}

func TestPlainRemember(t *testing.T) {
	a, store, chat := plainApp(t)
	if reply, note := say(t, a, chat, "Remember that my dog is called Zeytin"); reply != "" || !strings.Contains(note, "just saved") {
		t.Fatalf("reply %q, note %q", reply, note)
	}
	if facts := factTexts(t, store); !facts["my dog is called Zeytin"] {
		t.Fatalf("facts = %v", facts)
	}
	a.cfg.Memory.MemoryEnabled = false
	if _, note := say(t, a, chat, "Remember that my cat is called Pamuk"); !strings.Contains(note, "nothing was saved") || store.Count() != 1 {
		t.Fatalf("memory off: note %q, %d saved", note, store.Count())
	}
}

// TestPlainMemory_NotForOthers: an account without the memory permission and a
// turn nobody typed change nothing.
func TestPlainMemory_NotForOthers(t *testing.T) {
	a, store, chat := plainApp(t, "My dog is called Zeytin")
	for name, ctx := range map[string]context.Context{
		"no permission": tools.WithMemoryAccess(context.Background(), false),
		"routine":       withoutSkillCalls(context.Background()),
	} {
		for _, text := range []string{"forget my dog", "remember that I like tea"} {
			ctx, ch := a.memoryRequestForTurn(ctx, chat, text)
			if ch != nil || memoryNoteFromCtx(ctx) != "" || store.Count() != 1 {
				t.Errorf("%s: %q was carried out", name, text)
			}
		}
	}
}

// TestForgetTool_NeedsTheListToBeShown: the tool deletes nothing, and a "yes"
// counts only when the reply before it showed what would go.
func TestForgetTool_NeedsTheListToBeShown(t *testing.T) {
	a, store, chat := plainApp(t, "My dog is called Zeytin")
	ctx := withCurrentChatID(context.Background(), chat)
	ask := func() string {
		t.Helper()
		out, err := memoryToolAdapter{a}.AskToForget(ctx, "the dog")
		if err != nil || !strings.Contains(out, "My dog is called Zeytin") {
			t.Fatalf("AskToForget = %q, %v", out, err)
		}
		return out
	}
	ask()
	a.sessions.AddMessageToSession(chat, "assistant", "Shall I book the table?", "", "")
	if reply, _ := say(t, a, chat, "yes"); reply != "" || store.Count() != 1 {
		t.Fatalf("deleted without showing it: %q", reply)
	}
	a.sessions.AddMessageToSession(chat, "assistant", ask(), "", "")
	if reply, _ := say(t, a, chat, "yes"); reply == "" || store.Count() != 0 {
		t.Fatalf("after yes: %q, %d left", reply, store.Count())
	}

	if out, err := (memoryToolAdapter{a}).RememberFact(ctx, "I like tea"); err != nil || !strings.Contains(out, "Saved") {
		t.Fatalf("RememberFact = %q, %v", out, err)
	}
	if out, err := (memoryToolAdapter{a}).RememberFact(ctx, "I like tea."); err != nil || store.Count() != 1 {
		t.Fatalf("the same fact again = %q, %v, %d saved", out, err, store.Count())
	}
}
