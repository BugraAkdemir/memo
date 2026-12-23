// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"memo/internal/api"
	"memo/internal/logx"
	"memo/internal/memory"
	"memo/internal/memory/memcmd"
	"memo/internal/truncate"
)

// forgetPreviewMax is how many matches /forget lists before it says "and N
// more".
const forgetPreviewMax = 10

// handleMemoryCommand answers /remember, /forget and /unforget as a chat
// reply without a model call; nil means the message is not one of them. The
// desktop app answers "/remember x" and "/forget x" itself (the latter with a
// dialog); every other surface that sends chat messages ends up here. In
// Incognito nothing is remembered, and the open chat is not part of it.
func (a *App) handleMemoryCommand(ctx context.Context, chatID, userMsg string) <-chan api.StreamChunk {
	if isPrivateTurn(ctx) {
		if cmd, ok := memcmd.Parse(userMsg); ok && cmd.Name == memcmd.Remember {
			return replyChannel(a.t("Gizli Mod açık, bu yüzden bir şey kaydetmedim. Hatırlamamı istersen önce Gizli Mod'u kapat.",
				"Incognito is on, so nothing was saved. Turn it off first if I should remember this."))
		}
		chatID = ""
	}
	reply, ok := a.memoryCommand(chatID, userMsg)
	if !ok {
		return nil
	}
	return replyChannel(reply)
}

// replyChannel is a finished stream that says reply.
func replyChannel(reply string) <-chan api.StreamChunk {
	ch := make(chan api.StreamChunk, 2)
	ch <- api.StreamChunk{Content: reply}
	ch <- api.StreamChunk{Done: true}
	close(ch)
	return ch
}

// memoryCommand runs one memory command in the scope of chatID ("" = a plain
// chat). Deleting takes two messages: "/forget x" only lists what it found,
// "/forget! x" deletes it, "/unforget" brings it back.
func (a *App) memoryCommand(chatID, userMsg string) (reply string, handled bool) {
	cmd, ok := memcmd.Parse(userMsg)
	if !ok {
		return "", false
	}
	sc, usable := a.memoryScopeForChat(chatID)
	sc = sc.InChat(chatID)
	if !usable {
		return a.t("⚠️ Bu projenin hafızasına ulaşılamıyor.", "⚠️ This project's memory cannot be reached."), true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var err error
	switch cmd.Name {
	case memcmd.Remember:
		reply, err = a.rememberCommand(chatID, sc, cmd)
	case memcmd.Forget:
		reply, err = a.forgetCommand(ctx, sc, cmd)
	default:
		var n int
		n, err = a.UndoLastMemoryDelete()
		if n > 0 {
			reply = fmt.Sprintf(a.t("↩️ %d kayıt geri geldi.", "↩️ Brought back: %d"), n)
		} else {
			reply = a.t("Geri getirilecek bir silme yok.", "There is no delete to undo.")
		}
	}
	if err != nil {
		logx.Printf("MEMORY: /%s: %v", cmd.Name, err)
		return a.t("⚠️ Olmadı: ", "⚠️ That did not work: ") + err.Error(), true
	}
	return reply, true
}

func (a *App) rememberCommand(chatID string, sc memory.Scope, cmd memcmd.Command) (string, error) {
	if cmd.Text == "" {
		return a.t("Neyi hatırlayayım? Örnek: /remember Köpeğimin adı Zeytin", "What should I remember? Example: /remember My dog is called Zeytin"), nil
	}
	if !a.GetMemoryEnabled() {
		return a.t("Hafıza kapalı, bir şey kaydetmedim. Ayarlar'dan açabilirsin.", "Memory is switched off, so nothing was saved. You can turn it on in Settings."), nil
	}
	if err := a.saveExplicitIn(sc, cmd.Text, ""); err != nil {
		return "", err
	}
	if project := a.memoryProjectName(chatID, sc); project != "" {
		return fmt.Sprintf(a.t("✓ Bu projede hatırlayacağım (%s): %s", "✓ I will remember in this project (%s): %s"), project, cmd.Text), nil
	}
	return fmt.Sprintf(a.t("✓ Hatırlayacağım: %s", "✓ I will remember: %s"), cmd.Text), nil
}

func (a *App) forgetCommand(ctx context.Context, sc memory.Scope, cmd memcmd.Command) (string, error) {
	if len(memcmd.Words(cmd.Text)) == 0 {
		return a.t("Neyi unutayım? Bir ya da birkaç kelime yaz, örnek: /forget Ali\nÖnce bulduklarımı gösteririm, bir şey silmem.",
			"What should I forget? Type a word or two, for example: /forget Ali\nI show what I found first and delete nothing yet."), nil
	}
	limit := forgetPreviewMax
	if cmd.Confirm {
		limit = 0
	}
	var found []memory.MemoryResult
	var total, inChats, deleted int
	err := a.withStore(func(_ context.Context, st *memory.Store) error {
		var err error
		if found, total, err = st.FindByWords(ctx, sc, cmd.Text, cmd.Chats, limit); err != nil {
			return err
		}
		if cmd.Confirm {
			ids := make([]string, len(found))
			for i, m := range found {
				ids[i] = m.ID
			}
			deleted, err = st.DeleteByUUIDs(ctx, ids)
			return err
		}
		if !cmd.Chats {
			_, inChats, err = st.FindByWords(ctx, sc, cmd.Text, true, 1)
		}
		return err
	})
	if err != nil {
		return "", err
	}

	if cmd.Confirm {
		if deleted == 0 {
			return fmt.Sprintf(a.t("\"%s\" geçen bir kayıt bulamadım, bir şey silinmedi.", "I found nothing with \"%s\", so nothing was deleted."), cmd.Text), nil
		}
		a.dropDeletedMemoryTexts()
		a.notifyMemoryNotes()
		return a.forgottenReply(deleted), nil
	}

	var b strings.Builder
	flag := ""
	if cmd.Chats {
		flag = a.t(" +sohbet", " +chats")
	}
	switch {
	case total == 0 && cmd.Chats:
		fmt.Fprintf(&b, a.t("Eski mesajlarda \"%s\" geçmiyor.", "No old message contains \"%s\"."), cmd.Text)
	case total == 0:
		fmt.Fprintf(&b, a.t("\"%s\" geçen kayıtlı bir bilgi yok.", "No saved fact contains \"%s\"."), cmd.Text)
	default:
		fmt.Fprintf(&b, a.t("\"%s\" geçen %d kayıt buldum:\n", "With \"%s\" I found %d:\n"), cmd.Text, total)
		for i, m := range found {
			text := m.UserMsg
			if text == "" {
				text = m.Content
			}
			fmt.Fprintf(&b, "%d. %s\n", i+1, truncate.Text(strings.Join(strings.Fields(text), " "), 160))
		}
		if more := total - len(found); more > 0 {
			fmt.Fprintf(&b, a.t("… ve %d kayıt daha\n", "… and %d more\n"), more)
		}
		fmt.Fprintf(&b, a.t("\nHenüz bir şey silinmedi. Hepsini silmek için: /forget! %s%s", "\nNothing is deleted yet. To delete all of them: /forget! %s%s"), cmd.Text, flag)
	}
	if inChats > 0 {
		fmt.Fprintf(&b, a.t("\n\n%d eski mesajda da geçiyor. Onlara bakmak için: /forget %s +sohbet", "\n\nOld chat messages that mention it too: %d. To see them: /forget %s +chats"), inChats, cmd.Text)
	}
	return b.String(), nil
}

// forgottenReply says that n memories were deleted and how to get them back.
func (a *App) forgottenReply(n int) string {
	return fmt.Sprintf(a.t(
		"🗑️ %d kayıt silindi. Geri almak için: /unforget\n30 gün boyunca Ayarlar › Hafıza › Son Silinenler'de de dururlar.",
		"🗑️ Deleted: %d. To undo: /unforget\nThey also stay in Settings › Memory › Recently Deleted for 30 days."), n)
}

// UndoLastMemoryDelete brings back what the last delete removed.
func (a *App) UndoLastMemoryDelete() (n int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		n, err = st.UndoLastDelete(ctx)
		return err
	})
	if n > 0 {
		a.notifyMemoryNotes()
	}
	return n, err
}

// SearchMemoriesToForget is the search behind the desktop's /forget dialog:
// saved facts containing every word, or old chat messages with chats.
func (a *App) SearchMemoriesToForget(chatID, words string, chats bool, limit int) (out []memory.MemoryResult, total int, err error) {
	sc, usable := a.memoryScopeForChat(chatID)
	if !usable {
		return nil, 0, nil
	}
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		out, total, err = st.FindByWords(ctx, sc, words, chats, limit)
		return err
	})
	return out, total, err
}

// DeleteExplicitMemory is the older one-step "forget" of clients that show no
// preview: saved facts only, whole words only, and never on one or two
// letters. The facts can be restored like any deleted memory.
func (a *App) DeleteExplicitMemory(pattern string) (n int, err error) {
	if len([]rune(strings.Join(memcmd.Words(pattern), ""))) < 3 {
		return 0, memory.ErrNoWords
	}
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		found, _, err := st.FindByWords(ctx, memory.AllProjects, pattern, false, 0)
		if err != nil {
			return err
		}
		ids := make([]string, len(found))
		for i, m := range found {
			ids[i] = m.ID
		}
		n, err = st.DeleteByUUIDs(ctx, ids)
		return err
	})
	if n > 0 {
		a.dropDeletedMemoryTexts()
		a.notifyMemoryNotes()
	}
	return n, err
}
