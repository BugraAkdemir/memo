// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"memo/internal/config"
)

// TestMCPServer_SettingsSwitchesReachConfig switches a feature through the
// real App and checks it lands in config.yaml, and that a security setting
// cannot be reached at all.
func TestMCPServer_SettingsSwitchesReachConfig(t *testing.T) {
	h := NewHarness(t)
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	token := h.createMCPClient(t, map[string]any{"name": "claude-code", "groups": []string{"settings"}})
	cs := mcpConnectWithRoots(t, h.BaseURL+"/mcp", token)

	text, isErr := mcpCall(t, cs, "memo_settings", nil)
	if isErr || !strings.Contains(text, "- memory:") || !strings.Contains(text, "- web_search:") || strings.Contains(text, "permission") {
		t.Fatalf("memo_settings = %q", text)
	}
	for _, on := range []bool{false, true} {
		text, isErr = mcpCall(t, cs, "memo_set_feature", map[string]any{"feature": "web_search", "enabled": on})
		if isErr || !strings.Contains(text, "web_search is now") {
			t.Fatalf("switch %v = %q", on, text)
		}
		data, err := os.ReadFile(config.ConfigFilePath())
		if err != nil {
			t.Fatal(err)
		}
		var saved config.AppConfig
		if err := yaml.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.WebSearch.Enabled != on {
			t.Fatalf("config.yaml web_search.enabled = %v, want %v", saved.WebSearch.Enabled, on)
		}
	}

	if text, isErr = mcpCall(t, cs, "memo_set_feature", map[string]any{"feature": "remote_access", "enabled": true}); !isErr {
		t.Fatalf("remote_access was switchable: %q", text)
	}
}
