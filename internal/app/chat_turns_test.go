package app

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"memo/internal/api"
	"memo/internal/provider"
	"memo/internal/subagents"
)

func readAll(t *testing.T, ch <-chan api.StreamChunk) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("the stream never ended")
		}
	}
}

// Opening another chat or losing the connection used to cancel the answer and
// save it as "Response stopped".
func TestChatTurn_GoesOnWhenItsClientLeaves(t *testing.T) {
	srv := newPausedProvider(t)
	defer srv.finish() // the follow-up title call waits for it too
	a, sm, chatID := chatAppOn(t, srv.URL)

	request, leave := context.WithCancel(context.Background())
	ctx, private, finish := a.BeginChatTurn(request, chatID)
	if private {
		t.Fatal("an ordinary turn was taken for a private one")
	}
	ch := a.SendMessageStreamTo(ctx, chatID, "a long question")
	waitForText(t, ch)
	leave()
	if !a.ChatTurn(chatID).Running {
		t.Error("the turn must still be running after its client left")
	}
	srv.finish()
	readAll(t, ch)
	finish()

	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 || msgs[1].Content != "first half second half" {
		t.Fatalf("saved %+v, want the whole answer", msgs)
	}
	if a.ChatTurn(chatID).Running {
		t.Error("the finished turn is still reported as running")
	}
}

func TestStopChatTurn_EndsTheTurnAndKeepsItsText(t *testing.T) {
	srv := newPausedProvider(t)
	defer srv.finish() // the follow-up title call waits for it too
	a, sm, chatID := chatAppOn(t, srv.URL)
	other := sm.NewChat()

	ctx, _, finish := a.BeginChatTurn(context.Background(), chatID)
	ch := a.SendMessageStreamTo(ctx, chatID, "a long question")
	waitForText(t, ch)
	if a.StopChatTurn(other) {
		t.Error("stopping a chat that does nothing must say so")
	}
	if !a.StopChatTurn(chatID) {
		t.Fatal("the running turn was not found")
	}
	readAll(t, ch)
	finish()

	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 || msgs[1].Content != "first half\n\n"+a.stopMarker() {
		t.Fatalf("saved %+v, want the text so far and the stop marker", msgs)
	}
	if a.StopChatTurn(chatID) {
		t.Error("nothing is running any more")
	}
}

// Nothing about a private turn is saved: without its client nobody could ever
// read the answer, and it holds up every other chat while it runs.
func TestPrivateTurn_EndsWithItsClientOrItsMode(t *testing.T) {
	for _, name := range []string{"client leaves", "mode is switched off", "stop"} {
		t.Run(name, func(t *testing.T) {
			srv := newPausedProvider(t)
			a, sm, chatID := chatAppOn(t, srv.URL)
			a.ToggleIncognito(true)
			request, leave := context.WithCancel(context.Background())
			defer leave()
			ctx, private, finish := a.BeginChatTurn(request, chatID)
			if !private {
				t.Fatal("the turn is not private")
			}
			ch := a.SendMessageStream(ctx, "secret")
			waitForText(t, ch)
			switch name {
			case "client leaves":
				leave()
			case "mode is switched off":
				a.ToggleIncognito(false)
			case "stop":
				a.StopChatTurn("")
			}
			readAll(t, ch) // ends although the model never does
			finish()
			if msgs := sm.GetActiveMessagesForSession(chatID); len(msgs) != 0 {
				t.Errorf("a private turn was saved: %+v", msgs)
			}
		})
	}
}

// A message that waits behind another turn of its chat and is stopped there used
// to vanish.
func TestStopChatTurn_KeepsAMessageThatWasStillWaiting(t *testing.T) {
	srv := newPausedProvider(t)
	defer srv.finish() // the follow-up title call waits for it too
	a, sm, chatID := chatAppOn(t, srv.URL)
	a.chatSubAgents = &subagents.Manager{}
	ahead := a.subAgentTurns.reserve(chatID)

	ctx, _, finish := a.BeginChatTurn(context.Background(), chatID)
	ch := a.SendMessageStreamTo(ctx, chatID, "my waiting message")
	if !a.ChatTurn(chatID).Running {
		t.Error("a waiting turn counts as running")
	}
	if !a.StopChatTurn(chatID) {
		t.Fatal("the waiting turn was not found")
	}
	readAll(t, ch)
	finish()
	ahead.release()

	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 || msgs[0].Content != "my waiting message" || msgs[1].Content != a.stopMarker() {
		t.Fatalf("saved %+v", msgs)
	}
}

// Deleting a chat must stop what runs in it: nobody could stop it afterwards.
func TestDeleteChat_StopsItsTurn(t *testing.T) {
	srv := newPausedProvider(t)
	defer srv.finish() // the follow-up title call waits for it too
	a, _, chatID := chatAppOn(t, srv.URL)
	ctx, _, finish := a.BeginChatTurn(context.Background(), chatID)
	ch := a.SendMessageStreamTo(ctx, chatID, "q")
	waitForText(t, ch)
	if err := a.DeleteChat(chatID); err != nil {
		t.Fatal(err)
	}
	readAll(t, ch)
	finish()
}

func cliChat(t *testing.T, script string) (*App, string) {
	t.Helper()
	a, sm := newTestAppForCLI(t)
	a.lifecycleCtx, a.lifecycleCancel = context.WithCancel(context.Background())
	t.Cleanup(a.lifecycleCancel)
	chat := sm.NewChat()
	if err := sm.SetCLIProvider(chat, "claude-code-cli"); err != nil {
		t.Fatalf("SetCLIProvider: %v", err)
	}
	path := writeFakeClaudeScript(t, "0")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0755); err != nil {
		t.Fatal(err)
	}
	a.providerCfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderClaudeCodeCLI, Name: "claude-code-cli", Model: "x", BaseURL: path, Enabled: true,
	})
	return a, chat
}

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}

const cliText = `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"x"}]}}'`

// A long CLI reply nobody was reading filled the buffer and blocked the job for
// good: the chat answered "a CLI job is already running" until a restart.
func TestCLIJob_FinishesWithoutAReader(t *testing.T) {
	a, chat := cliChat(t, `i=0
while [ $i -lt 400 ]; do `+cliText+`; i=$((i+1)); done
echo '{"type":"result","session_id":"s","is_error":false,"result":"ok"}'
`)
	request, leave := context.WithCancel(context.Background())
	leave()
	a.SendCLIMessageStream(request, chat, "write a lot") // never read
	waitUntil(t, "the job is over", func() bool { return !a.IsCLIJobRunning(chat) })

	msgs := a.getSessionManager().GetActiveMessagesForSession(chat)
	if len(msgs) != 2 || msgs[1].Content != strings.Repeat("x", 400) {
		t.Fatalf("saved %d messages, want the question and the whole reply", len(msgs))
	}
}

// The stop button of a Claude Code / Codex chat closed the connection and left
// the CLI running.
func TestStopChatTurn_StopsACLIJob(t *testing.T) {
	a, chat := cliChat(t, cliText+"\nexec sleep 30\n")
	ch := a.SendCLIMessageStream(context.Background(), chat, "do something")
	waitForText(t, ch)
	if !a.ChatTurn(chat).Running {
		t.Error("a CLI job counts as running")
	}
	if !a.StopChatTurn(chat) {
		t.Fatal("the CLI job was not found")
	}
	readAll(t, ch)
	if a.IsCLIJobRunning(chat) {
		t.Error("the chat is still locked")
	}
	msgs := a.getSessionManager().GetActiveMessagesForSession(chat)
	if len(msgs) != 2 || msgs[1].Content != "x\n\n"+a.stopMarker() {
		t.Fatalf("saved %+v, want the text so far and the stop marker", msgs)
	}
}
