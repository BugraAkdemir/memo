package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"memo/internal/logx"
	"memo/internal/memory"
	"memo/internal/sessions"
	"memo/internal/truncate"
	"memo/internal/webserver"
)

var _ webserver.AnswerMemoryBridge = (*App)(nil)

// usedMemoryChars is how much of a memory is kept with the answer it was used
// for. The whole text is read from the memory itself.
const usedMemoryChars = 280

// usedMemories is what is kept of the memories that went into an answer.
func usedMemories(memories []memory.MemoryResult) []sessions.UsedMemory {
	used := make([]sessions.UsedMemory, 0, len(memories))
	for _, m := range memories {
		used = append(used, sessions.UsedMemory{
			ID:   m.ID,
			Kind: memoryKind(m),
			Text: truncate.Text(memory.OwnWords(m), usedMemoryChars),
			Date: m.Timestamp,
		})
	}
	return used
}

// memoryKind says what sort of memory m is: something Memo keeps as a fact, a
// mail, or what was said in a conversation.
func memoryKind(m memory.MemoryResult) string {
	switch m.Source {
	case "explicit":
		return "fact"
	case "mail":
		return "mail"
	default:
		return "conversation"
	}
}

// AnswerMemories lists the memories that went into the answer at index of a
// chat, each as it is now. ok is false when there is no such message.
func (a *App) AnswerMemories(chatID string, index int) (list []webserver.AnswerMemory, ok bool) {
	sm := a.getSessionManager()
	if sm == nil {
		return nil, false
	}
	msgs := sm.GetActiveMessagesForSession(chatID)
	if index < 0 || index >= len(msgs) {
		return nil, false
	}
	used := msgs[index].Memories
	list = make([]webserver.AnswerMemory, 0, len(used))
	ids := make([]string, 0, len(used))
	for _, u := range used {
		ids = append(ids, u.ID)
	}
	now, err := a.lookupMemories(ids)
	for _, u := range used {
		item := webserver.AnswerMemory{ID: u.ID, Kind: u.Kind, Text: u.Text, Date: u.Date}
		if m, exists := now[u.ID]; exists {
			text := memory.OwnWords(m)
			if u.Text != "" && truncate.Text(text, usedMemoryChars) != u.Text {
				item.State = webserver.AnswerMemoryChanged
			}
			item.ID, item.Kind, item.Text, item.Date = m.ID, memoryKind(m), text, m.Timestamp
		} else if err != nil {
			item.State = webserver.AnswerMemoryUnknown
		} else {
			item.State = webserver.AnswerMemoryGone
		}
		list = append(list, item)
	}
	return list, true
}

func (a *App) lookupMemories(ids []string) (map[string]memory.MemoryResult, error) {
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	if a.store == nil {
		return nil, fmt.Errorf("memory store not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	found, err := a.store.Lookup(ctx, ids)
	if err != nil {
		logx.Printf("MEMORY: the memories of an answer: %v", err)
	}
	return found, err
}

// dropMemoryTexts takes deleted memories out of the answers they were used for.
func (a *App) dropMemoryTexts(ids []string, all bool) {
	if sm := a.getSessionManager(); sm != nil {
		sm.DropMemoryTexts(ids, all)
	}
}

// dropDeletedMemoryTexts is dropMemoryTexts for a delete that does not say which
// memories it took: it looks for the ones that are gone. Not under storeMu.
func (a *App) dropDeletedMemoryTexts() {
	sm := a.getSessionManager()
	if sm == nil {
		return
	}
	for ids := range slices.Chunk(sm.UsedMemoryIDs(), 500) {
		found, err := a.lookupMemories(ids)
		if err != nil {
			return
		}
		gone := slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			_, exists := found[id]
			return exists
		})
		if len(gone) > 0 {
			a.dropMemoryTexts(gone, false)
		}
	}
}

// withoutMemories is msgs as they go to a client. What the memories of an answer
// say needs the memory permission, which reading a chat does not (see
// AnswerMemories).
func withoutMemories(msgs []sessions.ChatMessage) []sessions.ChatMessage {
	for i := range msgs {
		msgs[i].Memories = nil
	}
	return msgs
}
