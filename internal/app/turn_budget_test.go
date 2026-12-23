package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"memo/internal/agent"
	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/identity"
	"memo/internal/provider"
	"memo/internal/sessions"
)

func budgetTestApp(t *testing.T) (*App, *sessions.Manager, string) {
	t.Helper()
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager: %v", err)
	}
	return &App{
		cfg:      &config.AppConfig{},
		identity: identity.New("Test", "Memo", "casual", "", false),
		sessions: sm,
		events:   &eventRing{},
	}, sm, sm.NewChat()
}

// An agent that edits files for ten minutes and then runs into a rate limit used
// to leave only the error line: the list of what it had changed was gone.
func TestDrainAgentStream_ErrorKeepsTheToolHistory(t *testing.T) {
	a, sm, chatID := budgetTestApp(t)
	log := &agentEventLog{}
	log.add(agent.AgentEvent{Type: agent.EventToolResult, ToolName: "write_file", Result: "ok"})
	stream := make(chan provider.StreamChunk, 2)
	stream <- provider.StreamChunk{Thinking: "now the tests"}
	stream <- provider.StreamChunk{Error: "something broke", Done: true}
	out := make(chan api.StreamChunk, 8)
	a.drainAgentStream(context.Background(), stream, out, time.Now(), "q", chatID, &usageMeta{}, log)
	close(out)

	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 1 || len(msgs[0].AgentEvents) != 1 {
		t.Fatalf("the failed turn lost its tool history: %+v", msgs)
	}
	if !strings.Contains(msgs[0].Content, "something broke") || msgs[0].Thinking != "now the tests" {
		t.Errorf("saved %q, thinking %q", msgs[0].Content, msgs[0].Thinking)
	}
}

func TestDrainAgentStream_EmptyReplyKeepsTheToolHistory(t *testing.T) {
	a, sm, chatID := budgetTestApp(t)
	log := &agentEventLog{}
	log.add(agent.AgentEvent{Type: agent.EventToolResult, ToolName: "run_command", Result: "ok"})
	stream := make(chan provider.StreamChunk)
	close(stream)
	a.drainAgentStream(context.Background(), stream, make(chan api.StreamChunk, 8), time.Now(), "q", chatID, &usageMeta{}, log)
	if msgs := sm.GetActiveMessagesForSession(chatID); len(msgs) != 1 || len(msgs[0].AgentEvents) != 1 {
		t.Fatalf("got %+v", msgs)
	}
}

// A turn that runs out of time says so, keeps its work and is not an error; it
// used to end with "Response stopped" or "Agent execution cancelled".
func TestDrainAgentStream_TimeLimitIsNotAStop(t *testing.T) {
	for name, pipelineReports := range map[string]bool{"silent": false, "pipeline reports cancelled": true} {
		t.Run(name, func(t *testing.T) {
			a, sm, chatID := budgetTestApp(t)
			parent := context.Background()
			limited, cancel := context.WithTimeoutCause(parent, 50*time.Millisecond, errTurnBudget)
			defer cancel()
			ctx := context.WithValue(limited, turnBudgetKey{}, turnBudget{parent: parent, limit: 20 * time.Minute})

			log := &agentEventLog{}
			log.add(agent.AgentEvent{Type: agent.EventToolResult, ToolName: "write_file", Result: "ok"})
			stream := make(chan provider.StreamChunk, 2)
			stream <- provider.StreamChunk{Content: "half the work"}
			if pipelineReports {
				go func() {
					<-limited.Done()
					stream <- provider.StreamChunk{Error: "Agent execution cancelled", Done: true}
				}()
			}
			out := make(chan api.StreamChunk, 8)
			if _, chainable, _ := a.drainAgentStream(ctx, stream, out, time.Now(), "q", chatID, &usageMeta{}, log); chainable {
				t.Error("a turn without time left must not start another pass")
			}
			close(out)

			var shown strings.Builder
			var last api.StreamChunk
			for c := range out {
				shown.WriteString(c.Content)
				last = c
			}
			if !last.Done || last.Error != "" {
				t.Errorf("last chunk = %+v, want a normal end", last)
			}
			msgs := sm.GetActiveMessagesForSession(chatID)
			if len(msgs) != 1 || len(msgs[0].AgentEvents) != 1 {
				t.Fatalf("saved %+v", msgs)
			}
			got := msgs[0].Content
			if !strings.HasPrefix(got, "half the work") || !strings.Contains(got, "20-minute") || !strings.Contains(got, "continue") {
				t.Errorf("saved %q, want the work so far and why it ended", got)
			}
			if strings.Contains(got, a.stopMarker()) || shown.String() != got {
				t.Errorf("shown %q, saved %q", shown.String(), got)
			}
		})
	}
}

// The app's card under a failed answer goes on from an answer that says this, and
// knows it by the word in quotes (failedWithWork in failed_answer_card.dart).
func TestTurnBudgetNotice_QuotesTheWordThatGoesOn(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errTurnBudget)
	ctx = context.WithValue(ctx, turnBudgetKey{}, turnBudget{limit: 20 * time.Minute})
	for lang, word := range map[string]string{"tr": `"devam et"`, "en": `"continue"`} {
		a := &App{cfg: &config.AppConfig{}}
		a.cfg.Identity.UILanguage = lang
		if got := a.turnBudgetNotice(ctx); !strings.HasPrefix(got, "⏱️") || !strings.Contains(got, word) {
			t.Errorf("%s: %q does not say %s", lang, got, word)
		}
	}
}

// The pipeline notices a pressed stop too and reports it as an error of its own.
func TestDrainAgentStream_StopReportedByThePipelineIsAStop(t *testing.T) {
	a, sm, chatID := budgetTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := make(chan provider.StreamChunk, 1)
	stream <- provider.StreamChunk{Error: "Agent execution cancelled", Done: true}
	a.drainAgentStream(ctx, stream, make(chan api.StreamChunk, 8), time.Now(), "q", chatID, &usageMeta{}, nil)
	if msgs := sm.GetActiveMessagesForSession(chatID); len(msgs) != 1 || msgs[0].Content != a.stopMarker() {
		t.Fatalf("got %+v, want the stop marker", msgs)
	}
}

func TestWithTurnBudget(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	limitOf := func(ctx context.Context) time.Duration {
		limited, cancel := a.withTurnBudget(ctx)
		defer cancel()
		b, _ := limited.Value(turnBudgetKey{}).(turnBudget)
		return b.limit
	}
	if got := limitOf(context.Background()); got != 0 {
		t.Errorf("0 = no limit, got %v", got)
	}
	a.cfg.AgentMode.TurnBudgetSecs = 1200
	if got := limitOf(context.Background()); got != 20*time.Minute {
		t.Errorf("limit = %v, want 20m", got)
	}
	if got := limitOf(withCodeMode(context.Background())); got != time.Hour {
		t.Errorf("Code Mode limit = %v, want 1h", got)
	}
	if got := a.GetAgentTurnLimit(); got != 20 {
		t.Errorf("GetAgentTurnLimit = %d, want 20", got)
	}
	if err := a.SetAgentTurnLimit(-1); err == nil {
		t.Error("a negative limit must be refused")
	}
}

func TestTurnClock_WaitingForThePersonDoesNotCount(t *testing.T) {
	ctx, pause, cancel := withTurnClock(context.Background(), 300*time.Millisecond)
	defer cancel()
	pause(true)
	select {
	case <-ctx.Done():
		t.Fatal("the turn ended while it waited for an answer")
	case <-time.After(700 * time.Millisecond):
	}
	pause(false)
	select {
	case <-ctx.Done():
		if !errors.Is(context.Cause(ctx), errTurnBudget) {
			t.Errorf("cause = %v, want errTurnBudget", context.Cause(ctx))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the time limit no longer works after a pause")
	}
}
