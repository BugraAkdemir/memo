// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Agents pick tools by these texts. They have to be English, whatever
// language the registry's own text is in, and must not send the agent to a
// tool it cannot have.
func TestToolTexts_PlainEnglishAndNoToolAClientCannotHave(t *testing.T) {
	names := map[string]bool{} // tools and arguments a text may mention
	texts := map[string]string{}
	lists := [][]string{alwaysTools}
	for _, g := range KnownGroups() {
		lists = append(lists, groupTools[g])
	}
	for _, list := range lists {
		for _, name := range list {
			names[name] = true
			text, schema := toolTexts[name].description, toolTexts[name].schema
			if nt, ok := nativeTools[name]; ok {
				raw, _ := json.Marshal(nt.tool.InputSchema)
				text, schema = nt.tool.Description, string(raw)
			}
			if text == "" {
				t.Errorf("%s has no English description", name)
			}
			texts[name] = text + "\n" + schema
			if schema == "" {
				continue
			}
			if err := validObjectSchema(json.RawMessage(schema)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			var s struct {
				Properties map[string]json.RawMessage `json:"properties"`
			}
			_ = json.Unmarshal([]byte(schema), &s)
			for arg := range s.Properties {
				names[arg] = true
			}
		}
	}
	for _, result := range []string{"seq_num", "message_id", "part_id", "text_note"} {
		names[result] = true
	}
	word := regexp.MustCompile(`[a-z]+(?:_[a-z]+)+`)
	for name, text := range texts {
		for _, r := range text {
			if r > 127 && !strings.ContainsRune("–—…", r) {
				t.Errorf("%s: %q is not English text: %s", name, r, text)
				break
			}
		}
		for _, w := range word.FindAllString(text, -1) {
			if !names[w] {
				t.Errorf("%s mentions %s, which an MCP client does not have", name, w)
			}
		}
	}
}

func TestRegistryTool_ReplacesTextAndSetsHints(t *testing.T) {
	b := newFakeBackend()
	b.specs["get_calendar_events"] = ToolSpec{Name: "get_calendar_events", Description: "Gerçek takvimden okur", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true}
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-cat")
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == "get_calendar_events" })
	if i < 0 || !strings.Contains(res.Tools[i].Description, "Memo calendar") {
		t.Fatalf("tools = %+v", res.Tools)
	}

	for name, want := range map[string]struct{ readOnly, destructive, outside bool }{
		"web_search":          {true, false, true},
		"get_calendar_events": {true, false, false},
		"mail_send":           {false, true, true},
		"mail_save_draft":     {false, false, true},
	} {
		a := annotationsFor(name, want.readOnly)
		destructive := a.DestructiveHint == nil || *a.DestructiveHint
		if a.ReadOnlyHint != want.readOnly || destructive != want.destructive || *a.OpenWorldHint != want.outside {
			t.Errorf("%s: %+v", name, a)
		}
	}
	save := nativeTools["memory_save"].tool.Annotations
	if save == nil || save.ReadOnlyHint || save.DestructiveHint == nil || *save.DestructiveHint {
		t.Errorf("memory_save: %+v", save)
	}
}
