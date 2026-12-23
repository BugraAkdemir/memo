// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"memo/internal/mcpserver"
)

// waitingApproval starts a question and returns it as the app would list it.
func waitingApproval(t *testing.T, a *App, timeout time.Duration) (MCPApproval, <-chan mcpserver.ApprovalAnswer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	done := make(chan mcpserver.ApprovalAnswer, 1)
	go func() {
		answer, err := mcpBackend{a}.RequestApproval(ctx, mcpserver.Client{Name: "codex"}, mcpserver.ApprovalRequest{
			Tool:    "mail_send",
			Message: "question",
			Fields:  []mcpserver.ApprovalField{{Name: "to", Value: "boss@example.com"}},
		})
		if err != nil {
			t.Error(err)
		}
		done <- answer
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if list := a.ListMCPApprovals(); len(list) == 1 {
			return list[0], done
		}
		if time.Now().After(deadline) {
			t.Fatal("the question never showed up")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestMCPApproval_AnswerReachesTheCallOnce(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	ap, done := waitingApproval(t, a, time.Minute)
	if ap.Client != "codex" || ap.ExpiresIn < 50 || ap.ExpiresIn > 60 || len(ap.Fields) != 1 || ap.Fields[0].Value != "boss@example.com" {
		t.Fatalf("listed approval = %+v", ap)
	}
	if err := a.ResolveMCPApproval(ap.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got != mcpserver.ApprovalGranted {
		t.Fatalf("answer = %v", got)
	}
	// A second device answering the same question.
	if err := a.ResolveMCPApproval(ap.ID, false); !errors.Is(err, mcpserver.ErrApprovalAnswered) {
		t.Fatalf("second answer: %v", err)
	}
	if len(a.ListMCPApprovals()) != 0 {
		t.Fatal("answered question still listed")
	}
}

// Approving a call nobody waits for any more must not look like success.
func TestMCPApproval_LateAnswerSaysItHasExpired(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	ap, done := waitingApproval(t, a, 300*time.Millisecond)
	if got := <-done; got != mcpserver.ApprovalExpired {
		t.Fatalf("answer = %v, want expired", got)
	}
	if err := a.ResolveMCPApproval(ap.ID, true); !errors.Is(err, mcpserver.ErrApprovalExpired) {
		t.Fatalf("late answer: %v", err)
	}
	if err := a.ResolveMCPApproval("from-before-a-restart", true); !errors.Is(err, mcpserver.ErrApprovalExpired) {
		t.Fatalf("unknown approval: %v", err)
	}
}
