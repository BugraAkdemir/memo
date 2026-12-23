package app

import (
	"context"
	"strings"
	"testing"

	"memo/internal/memory"
	"memo/internal/sessions"
)

// What somebody deletes must not live on as a copy in the chats it was used in,
// whichever way it was deleted.
func TestDeletedMemoriesLeaveOldAnswers(t *testing.T) {
	ctx := context.Background()
	for name, del := range map[string]func(a *App, chat string) error{
		"forget command": func(a *App, chat string) error { a.memoryCommand("", "/forget! ankara"); return nil },
		"older clients":  func(a *App, chat string) error { _, err := a.DeleteExplicitMemory("ankara"); return err },
		"with its chat":  func(a *App, chat string) error { _, err := a.ForgetChatMemories(chat); return err },
	} {
		t.Run(name, func(t *testing.T) {
			a, store := commandApp(t)
			sm, err := sessions.NewManager(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a.sessions = sm
			source, asked := sm.NewChat(), sm.NewChat()
			if _, _, err := store.LearnFact(ctx, memory.AllProjects.InChat(source), "Ali lives in Ankara", ""); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveExplicit(ctx, memory.AllProjects, "The cat is called Tekir", ""); err != nil {
				t.Fatal(err)
			}
			facts, err := store.GetPinnedFacts(ctx, memory.AllProjects)
			if err != nil || len(facts) != 2 {
				t.Fatalf("facts = %+v, %v", facts, err)
			}
			sm.AddMessageToSession(asked, "assistant", "In Ankara.", "", "")
			sm.SetLastMessageMemories(asked, usedMemories(facts))

			if err := del(a, source); err != nil {
				t.Fatal(err)
			}
			for _, u := range sm.GetActiveMessagesForSession(asked)[0].Memories {
				if strings.Contains(u.Text, "Ankara") {
					t.Errorf("the deleted memory is still in the chat: %+v", u)
				}
				if u.Text == "" && u.ID == "" {
					t.Error("the answer no longer knows which memory it used")
				}
			}
			if ids := sm.UsedMemoryIDs(); len(ids) != 1 {
				t.Errorf("kept texts of %v, want only the cat's", ids)
			}
		})
	}
}

func TestMemoryCommand_RemembersNothingInIncognito(t *testing.T) {
	a, store := commandApp(t)
	a.isIncognito = true
	ctx := a.withPrivacyDecided(context.Background())
	reply := drainToReplyWith(a.handleMemoryCommand(ctx, "", "/remember my door code"), a.FriendlyError)
	if store.Count() != 0 || !strings.Contains(reply, "Incognito") {
		t.Errorf("Count = %d, reply %q", store.Count(), reply)
	}
}
