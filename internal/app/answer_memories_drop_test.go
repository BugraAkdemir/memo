package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"memo/internal/config"
	"memo/internal/mcpserver"
	"memo/internal/memory"
	"memo/internal/memory/mdmirror"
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
		"a connected agent": func(a *App, chat string) error {
			fact, err := factAbout(a, "Ankara")
			if err != nil {
				return err
			}
			_, err = mcpBackend{a}.ForgetMemory(ctx, mcpserver.MemoryAccess{General: true}, mcpserver.MemoryID(fact.UUID))
			return err
		},
		"its line in the memory notes": func(a *App, chat string) error { return deleteFromNotes(a, "Ankara") },
		"by its id over the API": func(a *App, chat string) error {
			fact, err := factAbout(a, "Ankara")
			if err != nil {
				return err
			}
			return a.DeleteMemoryFile(fact.UUID)
		},
		"in Settings, in the words that replaced it": func(a *App, chat string) error {
			fact, err := factAbout(a, "Ankara")
			if err != nil {
				return err
			}
			if err := a.UpdatePinnedFact(fact.UUID, "Ali moved to Izmir", ""); err != nil {
				return err
			}
			if fact, err = factAbout(a, "Izmir"); err != nil {
				return err
			}
			_, err = a.DeleteMemoriesByIDs([]string{fact.UUID})
			return err
		},
		"for good": func(a *App, chat string) error {
			fact, err := factAbout(a, "Ankara")
			if err != nil {
				return err
			}
			// Deleted before the chats were told about it.
			if err := a.store.RetirePinned(ctx, []int64{fact.RowID}); err != nil {
				return err
			}
			if n, err := a.PurgeDeletedMemories([]string{fact.UUID}); err != nil || n != 1 {
				return errors.Join(err, errors.New("not purged"))
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MEMO_DATA_DIR", t.TempDir())
			config.ResetForTests()
			t.Cleanup(config.ResetForTests)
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

func factAbout(a *App, word string) (memory.PinnedEntry, error) {
	facts, err := a.store.ListPinned(context.Background(), memory.AllProjects)
	for _, f := range facts {
		if strings.Contains(f.Content, word) {
			return f, nil
		}
	}
	return memory.PinnedEntry{}, errors.Join(err, errors.New("no fact about "+word))
}

// deleteFromNotes writes the notes, takes the lines with word out of them and
// lets Memo read them again.
func deleteFromNotes(a *App, word string) error {
	a.memNotes = mdmirror.New(mdmirror.Config{
		Store:    notesStore{a},
		Pools:    a.memoryNotePools,
		Lang:     func() mdmirror.Lang { return mdmirror.LangFor("en") },
		BasePath: config.DataPath("memory", "mirror-state.json"),
	})
	if _, err := a.SyncMemoryNotes(context.Background()); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(GeneralMemoryNotesDir(), "*.md"))
	if err != nil {
		return err
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		lines := slices.DeleteFunc(strings.SplitAfter(string(data), "\n"), func(l string) bool { return strings.Contains(l, word) })
		if err := os.WriteFile(f, []byte(strings.Join(lines, "")), 0o600); err != nil {
			return err
		}
	}
	if rep, err := a.SyncMemoryNotes(context.Background()); err != nil || rep.Retired != 1 {
		return errors.Join(err, errors.New("the notes sync deleted nothing: "+rep.String()))
	}
	return nil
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
