// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestMCPConfigSnippets_UseEachClientsOwnFormat(t *testing.T) {
	s := mcpConfigSnippets("/opt/memo/memo", "http://127.0.0.1:8090/mcp", "memo-mcp-abc")
	for _, want := range []string{
		// Claude Code: HTTP transport with the bearer header.
		`claude mcp add --transport http memo http://127.0.0.1:8090/mcp --header "Authorization: Bearer memo-mcp-abc"`,
		// Codex: stdio via this binary, token through the environment.
		`command = "/opt/memo/memo"`, `args = ["mcp"]`, `MEMO_MCP_TOKEN = "memo-mcp-abc" }`, `env = { MEMO_DATA_DIR = "/`,
		// Antigravity only accepts serverUrl for remote servers.
		`"serverUrl": "http://127.0.0.1:8090/mcp"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("snippets missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, `"url":`) || strings.Contains(s, "httpUrl") {
		t.Errorf("Antigravity snippet uses a field it rejects:\n%s", s)
	}
}

func TestExplainMCPError_NamesTheFix(t *testing.T) {
	if got := explainMCPError(errors.New("POST: 503 Service Unavailable")); !strings.Contains(got, "memo mcp enable") {
		t.Errorf("503 -> %q", got)
	}
	if got := explainMCPError(errors.New("401 Unauthorized: invalid token")); !strings.Contains(got, "revoked") {
		t.Errorf("401 -> %q", got)
	}
	if got := explainMCPError(errors.New("boom")); got != "boom" {
		t.Errorf("other -> %q", got)
	}
}

func TestSplitCSV(t *testing.T) {
	if got := splitCSV(" web, ,memory,"); !slices.Equal(got, []string{"web", "memory"}) {
		t.Fatalf("splitCSV = %v", got)
	}
	if got := splitCSV(""); got != nil {
		t.Fatalf("empty -> %v", got)
	}
}

func TestMCPServe_RefusesToStartWithoutAToken(t *testing.T) {
	t.Setenv("MEMO_MCP_TOKEN", "")
	// --no-start keeps the test from ever spawning a backend; the token
	// check has to come first anyway.
	if code := runMCPCommand([]string{"--no-start", "--port", "1"}); code != 2 {
		t.Fatalf("exit code %d, want 2", code)
	}
}

func TestMCPClientCreate_SendsNameAndGroups(t *testing.T) {
	var got struct {
		Name        string   `json:"name"`
		Groups      []string `json:"groups"`
		MemoryScope string   `json:"memory_scope"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/mcp/clients":
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"client":{"id":"c1","name":"codex","groups":["web"]},"token":"memo-mcp-x","url":"http://127.0.0.1:8090/mcp"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mcp/config":
			_, _ = w.Write([]byte(`{"enabled":true,"clients":[],"groups":["web"],"url":"http://127.0.0.1:8090/mcp"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			// "a backend is running": client create must not spawn one.
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	port := addr[strings.LastIndex(addr, ":")+1:]

	if code := runMCPCommand([]string{"client", "create", "codex", "--groups", "web", "--memory", "general", "--port", port}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if got.Name != "codex" || !slices.Equal(got.Groups, []string{"web"}) || got.MemoryScope != "general" {
		t.Fatalf("request = %+v", got)
	}
}

func TestMCPClientUpdate_AddsAGroupToAClientNamedByName(t *testing.T) {
	var patched string
	var got struct {
		Groups      []string `json:"groups"`
		MemoryScope string   `json:"memory_scope"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/mcp/clients/"):
			patched = strings.TrimPrefix(r.URL.Path, "/api/mcp/clients/")
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"client":{"id":"c1","name":"claude-code","groups":["calendar","memory","memory_write","skills","web"],"memory_scope":"general"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mcp/config":
			_, _ = w.Write([]byte(`{"enabled":true,"clients":[{"id":"c1","name":"claude-code","groups":["calendar","memory","skills","web"],"memory_scope":"general"}],"groups":["web"],"url":"http://127.0.0.1:8090/mcp"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	port := addr[strings.LastIndex(addr, ":")+1:]

	if code := runMCPCommand([]string{"client", "update", "claude-code", "--add-groups", "memory_write", "--port", port}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	want := []string{"calendar", "memory", "skills", "web", "memory_write"}
	if patched != "c1" || !slices.Equal(got.Groups, want) || got.MemoryScope != "" {
		t.Fatalf("patched %q with %+v", patched, got)
	}

	// Unknown client and missing flags fail.
	if code := runMCPCommand([]string{"client", "update", "nobody", "--add-groups", "memory_write", "--port", port}); code != 1 {
		t.Fatalf("unknown client: %d", code)
	}
	if code := runMCPCommand([]string{"client", "update", "claude-code", "--port", port}); code != 1 {
		t.Fatalf("no change requested: %d", code)
	}
}

func TestMCPCommand_UnknownVerbPrintsUsage(t *testing.T) {
	if code := runMCPCommand([]string{"client"}); code != 1 {
		t.Fatalf("bare client: %d", code)
	}
	if code := runMCPCommand([]string{"frobnicate"}); code != 1 {
		t.Fatalf("unknown verb: %d", code)
	}
}
