// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSettings_ListAndSwitch(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-set")

	text, isErr := call(t, cs, "memo_settings", map[string]any{})
	if isErr || !strings.Contains(text, "- memory: off — long-term memory") || !strings.Contains(text, "- web_search: on") {
		t.Fatalf("memo_settings = %q", text)
	}
	if text, isErr = call(t, cs, "memo_set_feature", map[string]any{"feature": " Memory ", "enabled": true}); isErr || text != "memory is now on." {
		t.Fatalf("switch on = %q", text)
	}
	if text, _ = call(t, cs, "memo_settings", map[string]any{}); !strings.Contains(text, "- memory: on") {
		t.Fatalf("after switch = %q", text)
	}
	if !slices.Equal(b.featureSet, []string{"memory=on"}) {
		t.Fatalf("SetFeature calls = %v", b.featureSet)
	}
}

func TestSettings_RefusesWhatIsNotListedAndBadArguments(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-set")

	// A security setting is never on the list, so it cannot be reached
	// whatever the agent sends.
	text, isErr := call(t, cs, "memo_set_feature", map[string]any{"feature": "agent_auto_permission", "enabled": true})
	if !isErr || !strings.Contains(text, "not a feature") || !strings.Contains(text, "memory, web_search") {
		t.Fatalf("unlisted feature = %q", text)
	}
	// "enabled" missing must not read as false.
	if text, isErr = call(t, cs, "memo_set_feature", map[string]any{"feature": "memory"}); !isErr || !strings.Contains(text, "required") {
		t.Fatalf("missing enabled = %q", text)
	}
	if len(b.featureSet) != 0 {
		t.Fatalf("backend was called: %v", b.featureSet)
	}
}

func TestSettings_GroupIsOptInAndListedOnlyWhenGranted(t *testing.T) {
	if slices.Contains(DefaultGroups, GroupSettings) {
		t.Fatal("settings must not be a default group")
	}
	srv := startServer(t, newFakeBackend())
	cs := connectWithRoots(t, srv.URL, "tok-web")
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "memo_set_feature", Arguments: map[string]any{"feature": "memory", "enabled": true}})
	if err == nil && !res.IsError {
		t.Fatal("client without the group switched a feature")
	}
}
