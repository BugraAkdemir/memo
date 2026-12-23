// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/logx"
	"memo/internal/memory"
	"memo/internal/memory/memcmd"
	"memo/internal/truncate"
)

// "Remember that …" and "forget …" written as an ordinary sentence, on every
// surface that sends chat turns. Memo does what was asked itself, before the
// model is called, and tells the model what really happened: a model has no
// access to the memory store and would otherwise just claim it.
//
//   - Remembering saves at once; the model confirms it.
//   - Forgetting only lists what fits. The person's next message ("yes", "2",
//     "no") decides, and deletes without the model. In agent turns the model can
//     start the same with the forget_memory tool.

// forgetAnswerTime is how long an answer to the list still counts.
const forgetAnswerTime = 15 * time.Minute

// pendingForget is a list the person was asked about.
type pendingForget struct {
	ids, texts []string
	hint       string // where else it is mentioned
	at         time.Time
}

type memoryNoteCtxKey struct{}

// memoryNoteFromCtx is what the model is told about a memory request this
// message made, "" for every ordinary message.
func memoryNoteFromCtx(ctx context.Context) string {
	note, _ := ctx.Value(memoryNoteCtxKey{}).(string)
	return note
}

// memoryRequestForTurn handles a message that plainly asks to remember or
// forget something, or that answers "which of these?". With a channel the
// turn is answered already; otherwise it goes on to the model with the returned
// ctx.
func (a *App) memoryRequestForTurn(ctx context.Context, chatID, userMsg string) (context.Context, <-chan api.StreamChunk) {
	// Not for turns nobody typed (routines, delegated jobs, task steps).
	if off, _ := ctx.Value(noSkillCallsCtxKey{}).(bool); off || taskRunConfigFromCtx(ctx) != nil || !tools.MemoryAllowed(ctx) {
		return ctx, nil
	}
	if reply := a.answerPendingForget(chatID, userMsg); reply != "" {
		return ctx, a.answerInChat(chatID, userMsg, reply)
	}
	name, text, ok := memcmd.ParsePlain(userMsg)
	if !ok {
		return ctx, nil
	}
	sc, usable := a.memoryScopeForChat(chatID)
	if !usable {
		return ctx, nil
	}
	if name == memcmd.Forget {
		list, note := a.askToForget(chatID, sc, text)
		if list != "" {
			return ctx, a.answerInChat(chatID, userMsg, list)
		}
		return context.WithValue(ctx, memoryNoteCtxKey{}, note), nil
	}
	return context.WithValue(ctx, memoryNoteCtxKey{}, a.rememberNote(chatID, sc, text)), nil
}

// rememberNote saves text and says what the model may tell the person.
func (a *App) rememberNote(chatID string, sc memory.Scope, text string) string {
	if !a.GetMemoryEnabled() {
		return "[Memo] The user asked you to remember this, but memory is switched off: nothing was saved. Say so, and that Settings > Memory turns it on."
	}
	if err := a.saveExplicitIn(sc.InChat(chatID), text, ""); err != nil {
		logx.Printf("MEMORY: remember: %v", err)
		return "[Memo] The user asked you to remember this, but saving it failed: nothing was saved. Say so."
	}
	where := "memory"
	if project := a.memoryProjectName(chatID, sc); project != "" {
		where = fmt.Sprintf("the memory of the project %q", project)
	}
	return "[Memo] The user asked you to remember this and Memo has just saved it to " + where + ". Confirm it in one short sentence; do not save it again."
}

// askToForget looks for the saved facts text may mean and keeps them for the
// person's answer. list is the question to show; without a match it is "" and
// note tells the model that nothing was deleted.
func (a *App) askToForget(chatID string, sc memory.Scope, text string) (list, note string) {
	words := strings.Join(memcmd.ContentWords(text), " ")
	var facts []memory.MemoryResult
	inChats := 0
	err := a.withStore(func(ctx context.Context, st *memory.Store) error {
		var err error
		if facts, err = st.FindFactsLike(ctx, sc, text, forgetPreviewMax); err != nil {
			return err
		}
		if words != "" {
			_, inChats, err = st.FindByWords(ctx, sc, words, true, 1)
		}
		return err
	})
	if err != nil {
		logx.Printf("MEMORY: forget: %v", err)
		return "", "[Memo] The user asked you to forget something, but the memory could not be searched: nothing was deleted. Say so."
	}
	if len(facts) == 0 {
		note = "[Memo] The user asked you to forget something. Memo searched the saved facts and found none that fits, so nothing was deleted. Say so; never claim that something was deleted."
		if inChats > 0 {
			note += fmt.Sprintf(" Old chat messages that mention it: %d. The user can see and delete them with: /forget %s +chats", inChats, words)
		}
		return "", note
	}

	p := pendingForget{at: time.Now()}
	var b strings.Builder
	if len(facts) == 1 {
		b.WriteString(a.t("Bunu unutayım mı?\n", "Should I forget this?\n"))
	} else {
		b.WriteString(a.t("Hangisini unutayım?\n", "Which of these should I forget?\n"))
	}
	for i, f := range facts {
		text := truncate.Text(strings.Join(strings.Fields(f.Content), " "), 200)
		p.ids, p.texts = append(p.ids, f.ID), append(p.texts, text)
		fmt.Fprintf(&b, "\n%d. %s", i+1, text)
	}
	if len(facts) == 1 {
		b.WriteString(a.t("\n\nEvet ya da hayır yaz. Henüz bir şey silinmedi.", "\n\nAnswer yes or no. Nothing is deleted yet."))
	} else {
		b.WriteString(a.t("\n\nNumarasını, \"hepsi\" ya da \"hayır\" yaz. Henüz bir şey silinmedi.", "\n\nAnswer with a number, \"all\" or \"no\". Nothing is deleted yet."))
	}
	if inChats > 0 {
		p.hint = fmt.Sprintf(a.t("\n\n%d eski mesajda da geçiyor. Onlara bakmak için: /forget %s +sohbet", "\n\nOld chat messages that mention it too: %d. To see them: /forget %s +chats"), inChats, words)
	}
	a.pendingForgetMu.Lock()
	if a.pendingForgets == nil {
		a.pendingForgets = map[string]pendingForget{}
	}
	a.pendingForgets[chatID] = p
	a.pendingForgetMu.Unlock()
	return b.String(), ""
}

// answerPendingForget carries out userMsg as the answer to the list this chat
// was shown last. "" means it is not one; the list is then forgotten, so that a
// later "yes" to something else cannot delete anything.
func (a *App) answerPendingForget(chatID, userMsg string) string {
	a.pendingForgetMu.Lock()
	p, ok := a.pendingForgets[chatID]
	delete(a.pendingForgets, chatID)
	a.pendingForgetMu.Unlock()
	if !ok || time.Since(p.at) > forgetAnswerTime || !a.lastReplyShows(chatID, p.texts) {
		return ""
	}
	answer, picks := memcmd.ParseAnswer(userMsg, len(p.ids))
	ids := p.ids
	switch answer {
	case memcmd.NoAnswer:
		return ""
	case memcmd.No:
		return a.t("Tamam, hiçbir şey silmedim.", "All right, I deleted nothing.")
	case memcmd.Pick:
		ids = make([]string, len(picks))
		for i, n := range picks {
			ids[i] = p.ids[n-1]
		}
	}
	n, err := a.DeleteMemoriesByIDs(ids)
	if err != nil {
		logx.Printf("MEMORY: forget: %v", err)
		return a.t("⚠️ Olmadı: ", "⚠️ That did not work: ") + err.Error()
	}
	return a.forgottenReply(n) + p.hint
}

// lastReplyShows reports whether the chat's last reply is the one with this
// list. A tool call can find facts the model then never showed.
func (a *App) lastReplyShows(chatID string, texts []string) bool {
	sm := a.getSessionManager()
	if sm == nil {
		return true
	}
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) == 0 || msgs[len(msgs)-1].Role != "assistant" {
		return false
	}
	shown := strings.Join(memcmd.Words(msgs[len(msgs)-1].Content), " ")
	for _, t := range texts {
		if !strings.Contains(shown, strings.Join(memcmd.Words(t), " ")) {
			return false
		}
	}
	return true
}

// answerInChat puts an answer Memo gives itself into the chat's history, like
// any turn, and streams it.
func (a *App) answerInChat(chatID, userMsg, reply string) <-chan api.StreamChunk {
	if sm := a.getSessionManager(); sm != nil && chatID != "" {
		sm.AddMessageToSession(chatID, "user", userMsg, "", "")
		sm.AddMessageToSession(chatID, "assistant", reply, "", "")
		if len(sm.GetActiveMessagesForSession(chatID)) == 2 {
			a.nameCodeChat(chatID)
			if _, err := sm.RenameChatIfTitle(chatID, "New Chat", firstWordsTitle(userMsg)); err != nil {
				logx.Printf("chat title: %v", err)
			}
		}
	}
	return replyChannel(reply)
}

// memoryToolAdapter backs the remember_fact and forget_memory agent tools.
type memoryToolAdapter struct{ a *App }

func (ad memoryToolAdapter) RememberFact(ctx context.Context, text string) (string, error) {
	a, chatID := ad.a, currentChatIDFromContext(ctx)
	if !a.GetMemoryEnabled() {
		return "", fmt.Errorf("memory is switched off (Settings > Memory); nothing was saved")
	}
	sc, usable := a.memoryScopeForChat(chatID)
	if !usable {
		return "", memory.ErrNoProject
	}
	if _, known := a.pinnedFactTexts(ctx)[normalizeFactText(text)]; known && !sc.InProject() {
		return "This is in memory already.", nil
	}
	if err := a.saveExplicitIn(sc.InChat(chatID), text, ""); err != nil {
		return "", err
	}
	return "Saved to memory: " + text, nil
}

func (ad memoryToolAdapter) AskToForget(ctx context.Context, what string) (string, error) {
	chatID := currentChatIDFromContext(ctx)
	sc, usable := ad.a.memoryScopeForChat(chatID)
	if !usable {
		return "", memory.ErrNoProject
	}
	list, note := ad.a.askToForget(chatID, sc, what)
	if list == "" {
		return note, nil
	}
	return "Nothing is deleted yet. End your reply with exactly this question and list, and wait for the user's answer:\n\n" + list, nil
}
