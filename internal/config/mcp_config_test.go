// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// The token hash must survive a config.yaml round trip (or every client
// would be locked out after a restart) and must never appear in JSON, which
// is what the API and the frontend see.
func TestMCPConfig_HashPersistsInYAMLButNeverInJSON(t *testing.T) {
	in := AppConfig{MCP: MCPConfig{Enabled: true, Clients: []MCPClient{{
		ID: "abc", Name: "codex", TokenHash: "deadbeef", Groups: []string{"web"},
		CreatedAt: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC),
	}}}}

	y, err := yaml.Marshal(&in)
	if err != nil {
		t.Fatal(err)
	}
	var out AppConfig
	if err := yaml.Unmarshal(y, &out); err != nil {
		t.Fatal(err)
	}
	got := out.MCP
	if !got.Enabled || len(got.Clients) != 1 || got.Clients[0].TokenHash != "deadbeef" ||
		got.Clients[0].Name != "codex" || !got.Clients[0].CreatedAt.Equal(in.MCP.Clients[0].CreatedAt) {
		t.Fatalf("yaml round trip = %+v", got)
	}

	j, err := json.Marshal(in.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(j), "deadbeef") {
		t.Fatalf("json leaks the token hash: %s", j)
	}
}

// An existing config.yaml without an mcp: section must load as "off, no
// clients" — never as an open server.
func TestMCPConfig_AbsentSectionMeansOff(t *testing.T) {
	var out AppConfig
	if err := yaml.Unmarshal([]byte("active_provider: x\n"), &out); err != nil {
		t.Fatal(err)
	}
	if out.MCP.Enabled || len(out.MCP.Clients) != 0 {
		t.Fatalf("absent mcp section = %+v", out.MCP)
	}
	if Default().MCP.Enabled {
		t.Fatal("Default() turns the MCP server on")
	}
}
