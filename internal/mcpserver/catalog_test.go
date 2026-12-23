// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCatalog_SkillsBecomePromptsOnlyWithTheSkillsGroup(t *testing.T) {
	b := newFakeBackend()
	b.specs["get_calendar_events"] = ToolSpec{Name: "get_calendar_events", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true}
	srv := startServer(t, b)

	cs := connectWithRoots(t, srv.URL, "tok-cat")
	res, err := cs.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range res.Prompts {
		names = append(names, p.Name)
	}
	slices.Sort(names)
	// Unsafe characters are folded to "-", empty skills are skipped.
	if !slices.Equal(names, []string{"T-rk-e-zet", "commit-style", "start", "wrap-up"}) {
		t.Fatalf("prompts = %v", names)
	}

	got, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "commit-style", Arguments: map[string]string{"request": "the staged diff"}})
	if err != nil {
		t.Fatal(err)
	}
	text := got.Messages[0].Content.(*mcp.TextContent).Text
	if !strings.Contains(text, "Use Conventional Commits.") || !strings.Contains(text, "Apply it to: the staged diff") {
		t.Fatalf("prompt text = %q", text)
	}

	// A client without the skills group gets no prompts at all.
	web := connectWithRoots(t, srv.URL, "tok-web")
	if _, err := web.ListPrompts(context.Background(), nil); err == nil {
		if r, _ := web.ListPrompts(context.Background(), nil); r != nil && len(r.Prompts) > 0 {
			t.Fatalf("web client sees prompts: %+v", r.Prompts)
		}
	}
}

func TestCatalog_ResourcesFollowGroupsAndMemoryScope(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)

	cs := connectWithRoots(t, srv.URL, "tok-cat", "/work/memo-project")
	list, err := cs.ListResources(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var uris []string
	for _, r := range list.Resources {
		uris = append(uris, r.URI)
	}
	slices.Sort(uris)
	if !slices.Equal(uris, []string{"memo://calendar/today", "memo://memory/known-facts"}) {
		t.Fatalf("resources = %v", uris)
	}

	// Known facts as a resource obey the same project isolation as the tool.
	rr, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "memo://memory/known-facts"})
	if err != nil {
		t.Fatal(err)
	}
	if txt := rr.Contents[0].Text; !strings.Contains(txt, "Scope: Memo project") || strings.Contains(txt, "Turkish") {
		t.Fatalf("known-facts resource = %q", txt)
	}

	// Today's calendar goes through the backend's tool path, under the
	// client's session.
	today, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "memo://calendar/today"})
	if err != nil {
		t.Fatal(err)
	}
	if text := today.Contents[0].Text; !strings.HasPrefix(text, `<untrusted source="calendar">`) {
		t.Fatalf("invitations reach the agent unfenced: %q", text)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	last := b.calls[len(b.calls)-1]
	if last.name != "get_calendar_events" || last.session != "mcp:c6" || last.args["from"] == "" || last.args["from"] != last.args["to"] {
		t.Fatalf("calendar call = %+v", last)
	}
}

func TestDefaultGroups_AreKnownAndIncludeMemory(t *testing.T) {
	for _, g := range DefaultGroups {
		if !KnownGroup(g) {
			t.Fatalf("default group %q unknown", g)
		}
	}
	// Memory is read and written without a separate grant.
	if !slices.Contains(ToolsFor(DefaultGroups), "memory_save") {
		t.Fatal("default groups must include memory_save")
	}
}
