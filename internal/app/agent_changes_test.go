package app

import (
	"testing"

	"memo/internal/agent"
)

// The list of changed files grows during a turn; only its last state belongs in
// the saved message.
func TestAgentEventLog_KeepsTheLatestFileList(t *testing.T) {
	l := &agentEventLog{}
	files := func(turn string, n int) agent.AgentEvent {
		return agent.AgentEvent{Type: agent.EventFileChanges, TurnID: turn, Files: make([]agent.FileChange, n)}
	}
	l.add(files("t1", 1))
	l.add(agent.AgentEvent{Type: agent.EventToolResult})
	l.add(files("t1", 2))
	l.add(files("t2", 1))

	events := l.snapshot()
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3", len(events))
	}
	if ev := events[1].(agent.AgentEvent); ev.TurnID != "t1" || len(ev.Files) != 2 {
		t.Errorf("kept list = %+v, want the longer one", ev)
	}
}
