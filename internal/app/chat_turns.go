package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"memo/internal/api"
	"memo/internal/logx"
	"memo/internal/webserver"
)

// A turn belongs to its chat, not to the connection that started it.
//
// The turn used to live on the HTTP request: opening another chat, a phone that
// locked or a dropped Wi-Fi cancelled the answer and saved it as "Response
// stopped", though nobody had stopped it. Now the app starts a turn with
// BeginChatTurn, which takes it off the request. It ends when it is finished,
// when a time limit ends it, when the app closes, or when somebody presses stop
// (StopChatTurn).
//
// Incognito turns are the exception: nothing about them is saved, so an answer
// nobody is reading could never be seen again. They end with their connection.

var _ webserver.ChatTurnBridge = (*App)(nil)

var (
	errTurnStopped = errors.New("stopped by the person")
	errClientLeft  = errors.New("the client of a private turn left")
	errAppClosing  = errors.New("the app is closing")
)

// privateTurnChat is the registry's name for the Incognito conversation. No chat
// has it: chat ids are generated.
const privateTurnChat = "\x00incognito"

// chatTurns knows how to stop the turns that are running (or waiting for their
// place in the queue), by chat.
type chatTurns struct {
	mu    sync.Mutex
	next  uint64
	turns map[string]map[uint64]context.CancelCauseFunc
}

func (c *chatTurns) add(chat string, cancel context.CancelCauseFunc) (remove func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	id := c.next
	if c.turns == nil {
		c.turns = make(map[string]map[uint64]context.CancelCauseFunc)
	}
	if c.turns[chat] == nil {
		c.turns[chat] = make(map[uint64]context.CancelCauseFunc)
	}
	c.turns[chat][id] = cancel
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.turns[chat], id)
		if len(c.turns[chat]) == 0 {
			delete(c.turns, chat)
		}
	}
}

// stop cancels every turn of chat and reports whether there was one.
func (c *chatTurns) stop(chat string, cause error) bool {
	c.mu.Lock()
	cancels := make([]context.CancelCauseFunc, 0, len(c.turns[chat]))
	for _, cancel := range c.turns[chat] {
		cancels = append(cancels, cancel)
	}
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel(cause)
	}
	return len(cancels) > 0
}

func (c *chatTurns) running(chat string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.turns[chat]) > 0
}

// BeginChatTurn takes a turn off the request that starts it. It returns the
// context to run the turn on and whether the turn is private; finish must be
// called once the turn's stream has been read to its end.
func (a *App) BeginChatTurn(request context.Context, chatID string) (ctx context.Context, private bool, finish func()) {
	ctx = a.withPrivacyDecided(context.WithoutCancel(request))
	private = isPrivateTurn(ctx)
	key := privateTurnChat
	if !private {
		key = a.resolveChatID(chatID)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	remove := a.chatTurns.add(key, cancel)
	a.bg.start() // closing the app waits for the turn to be saved

	unhook := make([]func() bool, 0, 2)
	if a.lifecycleCtx != nil {
		unhook = append(unhook, context.AfterFunc(a.lifecycleCtx, func() { cancel(errAppClosing) }))
	}
	if private {
		unhook = append(unhook, context.AfterFunc(request, func() { cancel(errClientLeft) }))
	}
	var once sync.Once
	return ctx, private, func() {
		once.Do(func() {
			for _, stop := range unhook {
				stop()
			}
			remove()
			cancel(nil)
			a.bg.done()
		})
	}
}

// StopChatTurn is the stop button: it ends whatever is running in chatID, be it
// an ordinary answer, an agent, a turn with an attachment, one that is still
// waiting in line, or a Claude Code / Codex job. Without a chat id it ends the
// Incognito turn. It reports whether anything was running.
func (a *App) StopChatTurn(chatID string) bool {
	if chatID == "" {
		return a.chatTurns.stop(privateTurnChat, errTurnStopped)
	}
	cli := a.CancelCLIJob(chatID)
	turn := a.chatTurns.stop(chatID, errTurnStopped)
	if cli || turn {
		logx.Printf("chat %s: stopped by the person (cli=%v turn=%v)", chatID, cli, turn)
	}
	return cli || turn
}

// ChatTurn reports what chatID is doing, for a client that opens a chat whose
// turn it did not start or left earlier.
func (a *App) ChatTurn(chatID string) webserver.ChatTurnStatus {
	st := webserver.ChatTurnStatus{
		Running: a.chatTurns.running(chatID) || a.IsCLIJobRunning(chatID) || slices.Contains(a.GetStreamingChatIDs(), chatID),
	}
	if a.agentExecutor != nil {
		st.Permission = a.agentExecutor.PendingPermission(chatID)
	}
	return st
}

// stoppableStream runs a turn that Memo starts itself (a Telegram or WhatsApp
// message, the review of a sub-agent's result) so that StopChatTurn finds it too.
// It keeps the caller's own context.
func (a *App) stoppableStream(ctx context.Context, chatID string, start func(context.Context) <-chan api.StreamChunk) <-chan api.StreamChunk {
	ctx, cancel := context.WithCancelCause(ctx)
	remove := a.chatTurns.add(chatID, cancel)
	inner := start(ctx)
	out := make(chan api.StreamChunk, 128)
	go func() {
		defer close(out)
		defer cancel(nil)
		defer remove()
		defer recoverPanic("stoppableStream")
		forwardStream(ctx, inner, out)
	}()
	return out
}

// recordUnstartedTurn saves a message whose turn was stopped while it was still
// waiting behind another one. It used to disappear without a trace: the person
// saw their own message vanish. save writes the message itself.
func (a *App) recordUnstartedTurn(ctx context.Context, chatID, userMsg string, save func()) {
	if isPrivateTurn(ctx) || taskRunConfigFromCtx(ctx) != nil {
		return
	}
	// Behind the turn it was waiting for, which is saving itself right now.
	waitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if release, ok := a.lockChatStreamWait(waitCtx, chatID); ok {
		defer release()
	}
	save()
	a.recordStoppedTurn(ctx, userMsg, chatID, nil)
}
