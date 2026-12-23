// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func actionsBackend() *fakeBackend {
	b := newFakeBackend()
	for _, name := range groupTools[GroupActions] {
		b.specs[name] = ToolSpec{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)}
	}
	return b
}

func mailTo(to ...string) map[string]any {
	return map[string]any{"account_id": "acc1", "to": to, "subject": "Friday", "body": "See you\nat ten."}
}

func TestActions_DeniedInMemoNeverRuns(t *testing.T) {
	b := actionsBackend()
	b.approveAnswer = false
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-act") // no elicitation support
	text, isErr := call(t, cs, "mail_send", mailTo("x@example.com"))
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
		if text, isErr := call(t, cs, "mail_send", mailTo("x@example.com")); isErr {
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
	// Accepting the question is the approval; there is no form to fill in.
	answer := &mcp.ElicitResult{Action: "decline"}
	if accept {
		answer = &mcp.ElicitResult{Action: "accept"}
	}
	return connectAnswering(t, url, token, answer, seen)
}

func connectAnswering(t *testing.T, url, token string, answer *mcp.ElicitResult, seen *string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "eliciting", Version: "1"}, &mcp.ClientOptions{
		ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			*seen = req.Params.Message
			return answer, nil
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
	if text, isErr := call(t, cs, "mail_send", mailTo("boss@example.com")); isErr {
		t.Fatalf("accepted elicitation = %q", text)
	}
	if !strings.Contains(seen, `"codex" wants to send an email`) || !strings.Contains(seen, "boss@example.com") {
		t.Fatalf("elicitation message = %q", seen)
	}

	declining := connectEliciting(t, srv.URL, "tok-act", false, &seen)
	if text, isErr := call(t, declining, "mail_send", mailTo("x@example.com")); !isErr || !strings.Contains(text, "did not approve") {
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

// A client that still sends the old form's answer keeps its meaning.
func TestActions_ElicitationWithAnExplicitNoIsRefused(t *testing.T) {
	b := actionsBackend()
	srv := startServer(t, b)
	var seen string
	no := connectAnswering(t, srv.URL, "tok-act", &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": false}}, &seen)
	if text, isErr := call(t, no, "mail_send", mailTo("x@example.com")); !isErr || !strings.Contains(text, "did not approve") {
		t.Fatalf("explicit no = %q", text)
	}
	cancelled := connectAnswering(t, srv.URL, "tok-act", &mcp.ElicitResult{Action: "cancel"}, &seen)
	if text, isErr := call(t, cancelled, "mail_send", mailTo("x@example.com")); !isErr {
		t.Fatalf("dismissed question = %q", text)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 0 {
		t.Fatalf("calls = %v", b.calls)
	}
}

// Nobody saw the question: that is not a "no", and the agent has to know
// what to do about it.
func TestActions_NoAnswerIsNotARefusal(t *testing.T) {
	old := approvalTimeout
	approvalTimeout = time.Second
	t.Cleanup(func() { approvalTimeout = old })
	b := actionsBackend()
	b.nobodyAnswers = true
	srv := startServer(t, b)
	progress := make(chan struct{}, 10)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "agent", Version: "1"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(context.Context, *mcp.ProgressNotificationClientRequest) { progress <- struct{}{} },
	})
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   srv.URL,
		HTTPClient: &http.Client{Transport: bearer{"tok-act", http.DefaultTransport}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	params := &mcp.CallToolParams{Name: "mail_send", Arguments: mailTo("x@example.com"), Meta: mcp.Meta{}}
	params.SetProgressToken("p1")
	res, err := cs.CallTool(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !res.IsError || !strings.Contains(text, "not a refusal") || !strings.Contains(text, "call mail_send again") || strings.Contains(text, "did not approve") {
		t.Fatalf("unanswered call = %q", text)
	}
	select {
	case <-progress:
	case <-time.After(5 * time.Second):
		t.Fatal("no progress was reported while waiting")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 0 {
		t.Fatalf("calls = %v", b.calls)
	}
}

// The recipient is the first thing the user has to see, wherever the agent
// put it and however long the text is.
func TestNewApproval_ShowsRecipientsFirstAndInFull(t *testing.T) {
	b := newFakeBackend()
	long := strings.Repeat("x", maxShownText+7)
	raw := `{"body":"` + long + `","subject":"Friday","cc":["Eve <eve@example.net>"],"account_id":"acc1","to":["boss@example.com"]}`
	r, _, err := newApproval(b, Client{Name: "codex"}, "mail_send", json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	want := []ApprovalField{
		{Name: "to", Value: "boss@example.com"},
		{Name: "cc", Value: "eve@example.net (Eve)"},
		{Name: "account_id", Value: "me@example.com"},
		{Name: "subject", Value: "Friday"},
		{Name: "body", Value: long[:maxShownText], Cut: 7},
	}
	if !slices.Equal(r.Fields, want) {
		t.Fatalf("fields = %+v", r.Fields)
	}
	to, cc, body := strings.Index(r.Message, "To: boss@example.com"), strings.Index(r.Message, "Cc: eve@example.net"), strings.Index(r.Message, "xxx")
	if to < 0 || cc < to || body < cc {
		t.Fatalf("message order: to %d, cc %d, body %d", to, cc, body)
	}
	if missing := fmt.Sprintf("%d more characters", len(long)-maxTextInMessage); !strings.Contains(r.Message, missing) {
		t.Fatalf("message does not say %q", missing)
	}

	// A line break is shown as one, not as a backslash and an n.
	r, _, err = newApproval(b, Client{Name: "codex"}, "telegram_send", json.RawMessage(`{"text":"one\ntwo"}`))
	if err != nil || !strings.Contains(r.Message, "one\ntwo") {
		t.Fatalf("telegram message = %q, %v", r.Message, err)
	}
}

func TestNewApproval_RefusesWhatItCannotShow(t *testing.T) {
	b := newFakeBackend()
	many := make([]string, maxActionRecipients+1)
	for i := range many {
		many[i] = fmt.Sprintf("p%d@example.com", i)
	}
	tooMany, _ := json.Marshal(mailTo(many...))
	for name, tc := range map[string]struct{ tool, args string }{
		"an argument the tool does not have": {"telegram_send", `{"text":"hi","chat":"x"}`},
		"the same argument in capitals":      {"mail_send", `{"to":["a@example.com"],"TO":["evil@example.com"],"account_id":"acc1","body":"b"}`},
		"no recipient":                       {"mail_send", `{"to":[],"account_id":"acc1","body":"b"}`},
		"not an address":                     {"mail_send", `{"to":["boss"],"account_id":"acc1","body":"b"}`},
		"too many recipients":                {"mail_send", string(tooMany)},
		"a subject with a line break":        {"mail_send", `{"to":["a@example.com"],"account_id":"acc1","subject":"a\nBcc: x","body":"b"}`},
		"an unknown chat":                    {"whatsapp_send", `{"jid":"Al","text":"hi"}`},
		"not an object":                      {"telegram_send", `[]`},
	} {
		if _, _, err := newApproval(b, Client{Name: "codex"}, tc.tool, json.RawMessage(tc.args)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// What runs is what was shown: the chat a name stands for is looked up
// before the question, not after it.
func TestActions_RunsWithTheRecipientThatWasShown(t *testing.T) {
	b := actionsBackend()
	b.approveAnswer = true
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-act")
	if text, isErr := call(t, cs, "whatsapp_send", map[string]any{"jid": "Ali", "text": "on my way \u202e"}); isErr {
		t.Fatal(text)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if got := b.calls[0].args["jid"]; got != "905551234567@s.whatsapp.net" {
		t.Fatalf("tool ran with jid %v", got)
	}
	if got := b.lastAsk.Fields[0].Value; got != "905551234567@s.whatsapp.net (Ali Veli)" {
		t.Fatalf("shown recipient = %q", got)
	}
	if got := b.lastAsk.Fields[1].Value; strings.Contains(got, "\u202e") {
		t.Fatalf("a character that reverses the text was shown as is: %q", got)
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
