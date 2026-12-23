package app

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"memo/internal/api"
	"memo/internal/truncate"
)

// Whether a turn is private is decided once, when it starts, and travels with
// the turn's context. It used to be read from the global switch again when the
// reply ended: switching Incognito off while a private reply was still being
// written saved that reply to an ordinary chat and handed the private question
// to long-term memory, and switching it on swallowed the replies of Telegram,
// WhatsApp and Self-Driving chats that were running at that moment.

type privateTurnKey struct{}

// privateTurn is the decision. session names the Incognito session the turn
// started in, so a reply that ends after Incognito was switched off (or off and
// on again) is not written into the next session's conversation.
type privateTurn struct {
	on      bool
	session uint64
}

// withPrivacyDecided fixes whether this turn is private. A context that already
// carries a decision keeps it.
func (a *App) withPrivacyDecided(ctx context.Context) context.Context {
	if _, decided := ctx.Value(privateTurnKey{}).(privateTurn); decided {
		return ctx
	}
	a.incognitoMu.RLock()
	t := privateTurn{on: a.isIncognito, session: a.incognitoSession}
	a.incognitoMu.RUnlock()
	return context.WithValue(ctx, privateTurnKey{}, t)
}

// isPrivateTurn reports whether ctx belongs to an Incognito turn. A turn nobody
// decided about (a Telegram message, a task step) is an ordinary one.
func isPrivateTurn(ctx context.Context) bool {
	t, _ := ctx.Value(privateTurnKey{}).(privateTurn)
	return t.on
}

// ownsIncognitoLocked reports whether ctx's turn belongs to the Incognito
// session that is open now. The caller holds incognitoMu.
func (a *App) ownsIncognitoLocked(ctx context.Context) bool {
	t, _ := ctx.Value(privateTurnKey{}).(privateTurn)
	return t.on && a.isIncognito && t.session == a.incognitoSession
}

// beginIncognitoTurn adds the person's message to the private conversation and
// returns what the model is asked with.
func (a *App) beginIncognitoTurn(ctx context.Context, msg api.Message) []api.Message {
	history := []api.Message{msg}
	a.incognitoMu.Lock()
	if a.ownsIncognitoLocked(ctx) {
		a.incognitoMessages = append(a.incognitoMessages, msg)
		history = append([]api.Message(nil), a.incognitoMessages...)
	}
	a.incognitoMu.Unlock()

	a.cfgMu.RLock()
	prompt := a.cfg.Identity.IncognitoPrompt
	a.cfgMu.RUnlock()
	budget := a.incognitoBudget(ctx) - truncate.EstimateTokens(prompt)
	return append([]api.Message{api.NewTextMessage("system", prompt)}, fitIncognitoHistory(history, budget)...)
}

// endIncognitoTurn adds the reply. A turn that produced no reply (an error, a
// stop before the first word) takes its question back instead: an error line is
// not something the model said, and it used to be sent along with every later
// message of the conversation.
func (a *App) endIncognitoTurn(ctx context.Context, reply string) {
	a.incognitoMu.Lock()
	defer a.incognitoMu.Unlock()
	if !a.ownsIncognitoLocked(ctx) {
		return
	}
	if strings.TrimSpace(reply) != "" {
		a.incognitoMessages = append(a.incognitoMessages, api.NewTextMessage("assistant", reply))
		return
	}
	if n := len(a.incognitoMessages); n > 0 && a.incognitoMessages[n-1].Role == "user" {
		a.incognitoMessages = a.incognitoMessages[:n-1]
	}
}

// keepIncognitoPicture keeps a picture that was drawn in Incognito and returns the
// name the app loads it by (GetImageBase64). It is held in memory only: as a file
// it stayed on the disk when the conversation was gone, and went into the backups.
func (a *App) keepIncognitoPicture(ctx context.Context, picture []byte, extension string) (string, error) {
	// Not to be guessed: other accounts may load pictures, too.
	name := "incognito-" + uuid.NewString() + extension
	a.incognitoMu.Lock()
	defer a.incognitoMu.Unlock()
	if !a.ownsIncognitoLocked(ctx) {
		return "", errTurnStopped // its conversation ended while it was drawn
	}
	if a.incognitoPictures == nil {
		a.incognitoPictures = make(map[string][]byte)
	}
	a.incognitoPictures[name] = picture
	return name, nil
}

// incognitoPicture returns a picture drawn in the open Incognito conversation, nil
// when there is none by this name.
func (a *App) incognitoPicture(name string) []byte {
	a.incognitoMu.RLock()
	defer a.incognitoMu.RUnlock()
	return a.incognitoPictures[name]
}

// incognitoPictureTokens is a rough allowance for the one picture a private
// request may carry.
const incognitoPictureTokens = 1024

// incognitoBudget is how many tokens a private request may use: the window of the
// model that answers, without a safety margin and room for the reply.
func (a *App) incognitoBudget(ctx context.Context) int {
	window := 0
	if r := subscriptionTextRouteFromCtx(ctx); r != nil {
		window = routeWindow(r)
	} else if a.GetActiveProvider() == "" {
		window = a.localContextWindow()
	} else {
		window = a.apiContextBudget()
	}
	if window <= 0 {
		window = unknownContextBudget
	}
	return window - max(window/20, 256) - min(compactReplyReserve(window), 8192)
}

// fitIncognitoHistory drops the oldest messages of a private conversation until
// it fits. Only the newest picture is sent: every earlier one used to be sent
// (and paid for) again with each message.
func fitIncognitoHistory(history []api.Message, budget int) []api.Message {
	msgs := make([]api.Message, len(history))
	pictureSeen := false
	for i := len(history) - 1; i >= 0; i-- {
		msgs[i] = history[i]
		if !hasPicture(history[i]) {
			continue
		}
		if pictureSeen {
			msgs[i] = api.NewTextMessage(history[i].Role, strings.TrimSpace(history[i].GetTextContent()+"\n[a picture was attached here]"))
			continue
		}
		pictureSeen = true
	}
	if pictureSeen {
		budget -= incognitoPictureTokens
	}

	plain := make([]truncate.Message, len(msgs))
	for i, m := range msgs {
		plain[i] = truncate.Message{Role: m.Role, Content: m.GetTextContent(), Index: i}
	}
	// 1, not 0: TruncateMessages reads 0 as "no limit".
	kept := truncate.TruncateMessages(plain, max(budget, 1))
	// A conversation does not start with an answer to something that was dropped.
	for len(kept) > 1 && kept[0].Role == "assistant" {
		kept = kept[1:]
	}
	out := make([]api.Message, 0, len(kept))
	for _, k := range kept {
		m := msgs[k.Index]
		if k.Content != m.GetTextContent() {
			m = withText(m, k.Content)
		}
		out = append(out, m)
	}
	return out
}

func hasPicture(m api.Message) bool {
	parts, _ := m.Content.([]api.ContentPart)
	for _, p := range parts {
		if p.ImageURL != nil {
			return true
		}
	}
	return false
}

// withText returns m with other text and the same pictures.
func withText(m api.Message, text string) api.Message {
	parts, ok := m.Content.([]api.ContentPart)
	if !ok {
		return api.NewTextMessage(m.Role, text)
	}
	var pictures []string
	for _, p := range parts {
		if p.ImageURL != nil {
			pictures = append(pictures, p.ImageURL.URL)
		}
	}
	return api.NewMultimodalMessage(m.Role, text, pictures...)
}
