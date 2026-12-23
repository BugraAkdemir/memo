// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestStatus_SaysWhatIsAllowedAndWhySomethingFails(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-gen", "/work/shop")
	text, isErr := call(t, cs, "memo_status", nil)
	for _, want := range []string{"Memo 9.9.9-test", "by words only", "general memory", "/work/shop is not a Memo project", "Not allowed: ", "mail", "client update c4"} {
		if isErr || !strings.Contains(text, want) {
			t.Errorf("status lacks %q:\n%s", want, text)
		}
	}
	b.setClient("tok-gen", func(c *Client) { c.Groups = []string{GroupMail} })
	text, isErr = call(t, cs, "memo_status", nil)
	if isErr || !strings.Contains(text, "no mail account is connected") || !strings.Contains(text, "Memory: not allowed for you") {
		t.Fatalf("status after a change = %q", text)
	}
}

func TestPrompts_StartLoadsTheMemoryThatAppliesHere(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-gen", "/work/memo-project")
	get := func(name string, args map[string]string) string {
		t.Helper()
		res, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Messages[0].Content.(*mcp.TextContent).Text
	}
	text := get("start", map[string]string{"task": "fix the build"})
	if !strings.Contains(text, "sqlite_fts5") || strings.Contains(text, "Turkish") || !strings.Contains(text, "fix the build") {
		t.Fatalf("start = %q", text)
	}
	if text := get("wrap-up", nil); !strings.Contains(text, "memory_save") || !strings.Contains(text, "Wait for my answer") {
		t.Fatalf("wrap-up = %q", text)
	}
	b.setClient("tok-gen", func(c *Client) { c.Groups = []string{GroupWeb} })
	if _, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "start"}); err == nil {
		t.Fatal("start still reads the memory after the permission was removed")
	}
}

func TestAddCalendarEvent_AsksWithTheTimeAndSavesWhatWasShown(t *testing.T) {
	b := actionsBackend()
	b.approveAnswer = true
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-act")
	text, isErr := call(t, cs, "add_calendar_event", map[string]any{"title": "Review the PR", "start": "2027-01-08T10:00", "description": "https://example.com/pr/1"})
	if isErr || !strings.Contains(text, "30 minutes before") {
		t.Fatalf("add = %q", text)
	}
	b.mu.Lock()
	events, asked, approved := b.events, b.lastAsk, b.approvedCalls
	b.mu.Unlock()
	if len(events) != 1 || events[0].Title != "Review the PR" || !events[0].Start.Equal(time.Date(2027, 1, 8, 10, 0, 0, 0, time.Local)) || !events[0].End.IsZero() || !approved[0] {
		t.Fatalf("events = %+v, approved %v", events, approved)
	}
	if asked.Fields[1].Value != "Friday, 2027-01-08 10:00" || !strings.Contains(asked.Message, "Start: Friday, 2027-01-08 10:00") {
		t.Fatalf("question = %+v", asked)
	}

	for _, bad := range []map[string]any{
		{"title": "No time", "start": "2027-01-08"},
		{"title": "Backwards", "start": "2027-01-08T10:00", "end": "2027-01-08T09:00"},
		{"title": "Hidden", "start": "2027-01-08T10:00", "invite": "x@example.com"},
		{"start": "2027-01-08T10:00"},
	} {
		if text, isErr := call(t, cs, "add_calendar_event", bad); !isErr {
			t.Errorf("accepted %v: %q", bad, text)
		}
	}
	b.mu.Lock()
	b.approveAnswer = false
	b.mu.Unlock()
	if text, isErr := call(t, cs, "add_calendar_event", map[string]any{"title": "No", "start": "2027-01-08T10:00"}); !isErr || !strings.Contains(text, "did not approve") {
		t.Fatalf("refused = %q", text)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.events) != 1 {
		t.Fatalf("events = %+v", b.events)
	}
}
