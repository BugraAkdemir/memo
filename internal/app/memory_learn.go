// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/memory"
	"memo/internal/truncate"
)

// When Memo picks facts out of what a person said (extractAndPinFacts,
// memory.go), and taking back what it learned.
//
// Every few turns (Memory.FactExtractionEveryNTurns) the texts of those turns
// go to the model in one extra call. A small local model has one slot and
// may need minutes for that, so there the texts wait until nobody has talked
// to it for a while; a new message always goes first.

// learnItem is something a person said that no facts were picked out of yet.
type learnItem struct {
	chatID string
	text   string
	// provider is the model connection it was said to ("" = the local model).
	// It is not sent to another one afterwards.
	provider string
}

const (
	learnWaitingMax = 24  // texts that wait for a small local model, newest kept
	learnTextMax    = 600 // characters kept of each
	learnPerRun     = 4   // texts per call to it
)

// learnQuietTime is how long nobody must have used a small local model
// before it is asked to pick out facts.
const learnQuietTime = 3 * time.Minute

func (a *App) factLearningOn() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Memory.AutoFactExtraction
}

// SetFactLearning switches learning facts from conversations on or off. What
// was learned stays; what is still waiting to be read is dropped.
func (a *App) SetFactLearning(on bool) error {
	if !on {
		a.dropLearnItems()
	}
	return a.updateConfig(func(cfg *config.AppConfig) { cfg.Memory.AutoFactExtraction = on })
}

func (a *App) dropLearnItems() {
	a.factExtractMu.Lock()
	a.factExtractBuf, a.learnWaiting = nil, nil
	a.factExtractMu.Unlock()
}

// queueFactExtraction hands over what a person said in chatID after the turn
// was saved. The buffers are in memory only and best effort, like fact
// extraction as a whole: the conversation itself is already in memory.
func (a *App) queueFactExtraction(ctx context.Context, chatID, userMsg string) {
	if !a.factLearningOn() {
		return
	}
	item := learnItem{chatID: chatID, text: userMsg, provider: a.GetActiveProvider()}
	if a.localCompactActive() && !a.decisionSettings().DecisionEnabled {
		a.learnLater(item)
		return
	}
	a.cfgMu.RLock()
	everyN := a.cfg.Memory.FactExtractionEveryNTurns
	a.cfgMu.RUnlock()
	if batch := a.bufferFactExtraction(item, everyN); batch != nil {
		goRecover("extractAndPinFacts", func() {
			if left := a.learnFrom(ctx, batch); len(left) > 0 {
				// A chat message needed the model first: read them next time.
				a.factExtractMu.Lock()
				a.factExtractBuf = lastItems(append(left, a.factExtractBuf...))
				a.factExtractMu.Unlock()
			}
		})
	}
}

// bufferFactExtraction appends item to the pending buffer and, once it holds
// everyN items, returns and clears them as a batch (nil otherwise). Split out
// purely so the accounting is testable without the extraction call.
func (a *App) bufferFactExtraction(item learnItem, everyN int) []learnItem {
	a.factExtractMu.Lock()
	defer a.factExtractMu.Unlock()
	a.factExtractBuf = append(a.factExtractBuf, item)
	if len(a.factExtractBuf) < everyN {
		return nil
	}
	batch := a.factExtractBuf
	a.factExtractBuf = nil
	return batch
}

func lastItems(items []learnItem) []learnItem {
	return items[max(len(items)-learnWaitingMax, 0):]
}

// learnFrom picks facts out of batch, one call per chat so that every fact is
// filed under the chat it was said in. It returns the items a chat message
// got in the way of. Items of a chat that is deleted by now, or that were said
// to another provider than the one that would read them, are dropped.
func (a *App) learnFrom(ctx context.Context, batch []learnItem) (left []learnItem) {
	provider := a.GetActiveProvider()
	ownModel := a.decisionSettings().DecisionEnabled
	var chats []string
	byChat := map[string][]learnItem{}
	for _, it := range batch {
		if !ownModel && it.provider != provider {
			continue
		}
		if a.chatDeleted(it.chatID) {
			continue
		}
		if _, seen := byChat[it.chatID]; !seen {
			chats = append(chats, it.chatID)
		}
		byChat[it.chatID] = append(byChat[it.chatID], it)
	}
	for _, chatID := range chats {
		items := byChat[chatID]
		texts := make([]string, len(items))
		for i, it := range items {
			texts[i] = it.text
		}
		if !a.extractAndPinFacts(ctx, chatID, strings.Join(texts, "\n---\n"), len(texts)) {
			left = append(left, items...)
		}
	}
	return left
}

// chatDeleted reports whether the chat something was said in is gone by now.
func (a *App) chatDeleted(chatID string) bool {
	sm := a.getSessionManager()
	return chatID != "" && sm != nil && !sm.SessionExists(chatID)
}

// learnLater keeps item for a quiet moment (learnWhenQuiet).
func (a *App) learnLater(item learnItem) {
	item.text = truncate.Text(item.text, learnTextMax)
	a.factExtractMu.Lock()
	defer a.factExtractMu.Unlock()
	a.learnWaiting = lastItems(append(a.learnWaiting, item))
	a.armLearnTimerLocked()
}

// armLearnTimerLocked (re)starts the wait for a quiet moment. The caller holds
// factExtractMu.
func (a *App) armLearnTimerLocked() {
	if a.learnTimer != nil {
		a.learnTimer.Reset(learnQuietTime)
		return
	}
	a.learnTimer = time.AfterFunc(learnQuietTime, func() {
		defer recoverPanic("learnWhenQuiet")
		a.learnWhenQuiet()
	})
}

// noteChatTurn marks that a chat turn starts now. A small local model that is
// picking out facts drops that at once; the texts go back into the queue.
func (a *App) noteChatTurn() {
	a.lastChatTurn.Store(time.Now().UnixNano())
	if a.localCompactActive() {
		a.preemptBackgroundLLM()
	}
}

func (a *App) chatsQuiet() bool {
	a.chatStreamMu.Lock()
	streaming := len(a.chatStreamActive)
	a.chatStreamMu.Unlock()
	return streaming == 0 && time.Since(time.Unix(0, a.lastChatTurn.Load())) >= learnQuietTime
}

// learnWhenQuiet reads a few of the waiting texts if the small local model has
// been idle long enough, and comes back later for the rest.
func (a *App) learnWhenQuiet() {
	if !a.learnRunMu.TryLock() {
		return // a run is still going on; it re-arms the timer itself
	}
	defer a.learnRunMu.Unlock()
	ctx := a.lifecycleCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	if !a.factLearningOn() || !a.GetMemoryEnabled() {
		a.dropLearnItems()
		return
	}
	if !a.localCompactActive() {
		return // another model is in use; the texts wait for this one
	}
	var left []learnItem
	if a.chatsQuiet() {
		provider := a.GetActiveProvider()
		var batch []learnItem
		a.factExtractMu.Lock()
		a.learnWaiting = slices.DeleteFunc(a.learnWaiting, func(it learnItem) bool {
			if len(batch) >= learnPerRun || it.provider != provider {
				return false
			}
			batch = append(batch, it)
			return true
		})
		a.factExtractMu.Unlock()
		left = a.learnFrom(ctx, batch)
	}
	a.factExtractMu.Lock()
	defer a.factExtractMu.Unlock()
	a.learnWaiting = lastItems(append(left, a.learnWaiting...))
	if len(a.learnWaiting) > 0 && ctx.Err() == nil {
		a.armLearnTimerLocked()
	}
}

// ListLearnedFacts returns the facts Memo learned by itself, newest first. The
// app shows new ones under the chat they came from, with an undo.
func (a *App) ListLearnedFacts(limit int) (out []memory.MemoryResult, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		out, err = st.ListLearned(ctx, limit)
		return err
	})
	return a.nameProjects(out), err
}

// UndoLearnedFact takes back a fact Memo learned by itself; the fact it had
// replaced comes back. false: it is gone already, or a person edited it.
func (a *App) UndoLearnedFact(id string) (ok bool, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		ok, err = st.UndoLearned(ctx, id)
		return err
	})
	if ok {
		a.dropDeletedMemoryTexts()
		a.notifyMemoryNotes()
	}
	return ok, err
}

// rejectedFacts are the facts the person deleted lately: Memo must not learn
// them again the next time they come up.
func (a *App) rejectedFacts(ctx context.Context) []string {
	a.storeMu.RLock()
	store := a.store
	a.storeMu.RUnlock()
	if store == nil {
		return nil
	}
	out, err := store.RejectedFacts(ctx)
	if err != nil {
		logx.Printf("MEMORY: deleted facts: %v", err)
	}
	return out
}

// CountChatMemories says what Memo keeps of a chat: facts it learned there and
// messages. Memories from before the chat was recorded are not counted.
func (a *App) CountChatMemories(chatID string) (facts, messages int, err error) {
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		facts, messages, err = st.CountFromChat(ctx, chatID)
		return err
	})
	return facts, messages, err
}

// ForgetChatMemories deletes what CountChatMemories counts, restorable for
// memory.DeletedKeepDays.
func (a *App) ForgetChatMemories(chatID string) (n int, err error) {
	a.factExtractMu.Lock()
	fromChat := func(it learnItem) bool { return it.chatID == chatID }
	a.factExtractBuf = slices.DeleteFunc(a.factExtractBuf, fromChat)
	a.learnWaiting = slices.DeleteFunc(a.learnWaiting, fromChat)
	a.factExtractMu.Unlock()
	err = a.withStore(func(ctx context.Context, st *memory.Store) error {
		n, err = st.ForgetChat(ctx, chatID)
		return err
	})
	if n > 0 {
		a.dropDeletedMemoryTexts()
		a.notifyMemoryNotes()
	}
	return n, err
}

// cutFact shortens a fact to maxExtractedFactLength bytes without cutting a
// letter in half.
func cutFact(s string) string {
	if len(s) <= maxExtractedFactLength {
		return s
	}
	end := maxExtractedFactLength
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
