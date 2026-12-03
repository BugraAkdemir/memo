// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func actionsBackend() *fakeBackend {
	b := newFakeBackend()
	b.specs["mail_send"] = ToolSpec{Name: "mail_send", InputSchema: json.RawMessage(`{"type":"object"}`)}
	return b
}

func TestActions_DeniedInMemoNeverRuns(t *testing.T) {
	b := actionsBackend()
	b.approveAnswer = false
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-act") // no elicitation support
	text, isErr := call(t, cs, "mail_send", map[string]any{"to": []string{"x@example.com"}})
	if !isErr || !strings.Contains(text, "did not approve") {
		t.Fatalf("denied call = %q", text)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 0 || len(b.approvalAsks) != 1 || b.approvalAsks[0] != "mail_send" {
		t.Fatalf("calls=%v asks=%v", b.calls, b.approvalAsks)
	}
}

func TestActions_ApprovedInMemoRunsOnceWithTheApprovalMark(t *testing.T) {
	b := actionsBackend()
	b.approveAnswer = true
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-act")
	for i := 0; i < 2; i++ {
		if text, isErr := call(t, cs, "mail_send", map[string]any{"to": []string{"x@example.com"}}); isErr {
			t.Fatalf("approved call %d = %q", i, text)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// Every call is asked again: an approval is for one call only.
	if len(b.approvalAsks) != 2 || len(b.approvedCalls) != 2 || !b.approvedCalls[0] || !b.approvedCalls[1] {
		t.Fatalf("asks=%v approved=%v", b.approvalAsks, b.approvedCalls)
	}
}

// connectEliciting connects a client that answers elicitations itself, the
// way Claude Code shows the question to the person.
func connectEliciting(t *testing.T, url, token string, accept bool, seen *string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "eliciting", Version: "1"}, &mcp.ClientOptions{
		ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			*seen = req.Params.Message
			if accept {
				return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, nil
			}
			return &mcp.ElicitResult{Action: "decline"}, nil
		},
	})
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: bearer{token, http.DefaultTransport}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestActions_ElicitationAsksThePersonInTheClient(t *testing.T) {
	b := actionsBackend()
	srv := startServer(t, b)

	var seen string
	cs := connectEliciting(t, srv.URL, "tok-act", true, &seen)
	if text, isErr := call(t, cs, "mail_send", map[string]any{"to": []string{"boss@example.com"}, "subject": "hi"}); isErr {
		t.Fatalf("accepted elicitation = %q", text)
	}
	if !strings.Contains(seen, `"codex" wants Memo to run mail_send`) || !strings.Contains(seen, "boss@example.com") {
		t.Fatalf("elicitation message = %q", seen)
	}

	declining := connectEliciting(t, srv.URL, "tok-act", false, &seen)
	if text, isErr := call(t, declining, "mail_send", map[string]any{"to": []string{"x@example.com"}}); !isErr || !strings.Contains(text, "did not approve") {
		t.Fatalf("declined elicitation = %q", text)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.approvalAsks) != 0 {
		t.Fatalf("Memo was asked although the client could ask: %v", b.approvalAsks)
	}
	if len(b.calls) != 1 {
		t.Fatalf("calls = %v", b.calls)
	}
}

func TestActions_RoutinesAreNotExposed(t *testing.T) {
	for _, g := range KnownGroups() {
		for _, name := range groupTools[g] {
			if name == "create_routine" || name == "cancel_routine" {
				t.Fatalf("%s exposed in group %s", name, g)
			}
		}
	}
	for _, g := range DefaultGroups {
		if g == GroupActions {
			t.Fatal("actions must not be a default group")
		}
	}
}
