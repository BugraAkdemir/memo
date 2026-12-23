// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"memo/internal/mcpinstall"
	"memo/internal/replcli"
)

func TestFormatSnippets_NamesFileAndHTTPAddress(t *testing.T) {
	s := formatSnippets([]mcpinstall.Snippet{
		{Label: "Claude Code", Text: "claude mcp add memo"},
		{Label: "Codex", File: "/home/u/.codex/config.toml", Text: "[mcp_servers.memo]\ncommand = \"memo\""},
	}, "http://127.0.0.1:8090/mcp", "memo-mcp-abc")
	for _, want := range []string{
		"Claude Code:\n  claude mcp add memo\n", "Codex (/home/u/.codex/config.toml):\n  [mcp_servers.memo]\n  command",
		"http://127.0.0.1:8090/mcp, Authorization: Bearer memo-mcp-abc",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q:\n%s", want, s)
		}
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

// The bridge starts a backend once and then waits for it; a backend that
// went away gets the chance to come back on its own first.
func TestBridgeStarter_StartsMemoOnceAndLeavesARestartAlone(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	up, spawns := false, 0
	s := &bridgeStarter{
		autoStart: true,
		running:   func(context.Context) bool { return up },
		spawn:     func() error { spawns++; return nil },
		now:       func() time.Time { return now },
	}
	ctx := context.Background()
	for range 3 {
		if s.ensure(ctx) == nil {
			t.Fatal("reported a backend that is not up")
		}
		now = now.Add(5 * time.Second)
	}
	if spawns != 1 {
		t.Fatalf("started %d backends, want 1", spawns)
	}
	up = true
	if err := s.ensure(ctx); err != nil {
		t.Fatal(err)
	}

	up = false
	_ = s.ensure(ctx)
	now = now.Add(2 * time.Second)
	_ = s.ensure(ctx)
	if spawns != 1 {
		t.Fatal("started a backend while Memo was restarting")
	}
	now = now.Add(bridgeRestartGrace)
	_ = s.ensure(ctx)
	if spawns != 2 {
		t.Fatalf("Memo stayed away but was started %d times in all, want 2", spawns)
	}

	never := &bridgeStarter{running: func(context.Context) bool { return false }, spawn: func() error { t.Fatal("--no-start started a backend"); return nil }, now: time.Now}
	if never.ensure(ctx) == nil {
		t.Fatal("--no-start without a backend must fail")
	}
}

// The copy an AppImage leaves for agents has no engines beside it. A Memo started from it
// would be joined by the app later, which would then have no local models.
func TestBridgeStarter_TheCopyOfAnAppImageWaitsForTheApp(t *testing.T) {
	home := t.TempDir()
	starts := func(rel ...string) bool {
		exe := filepath.Join(append([]string{home}, rel...)...)
		return newBridgeStarter(replcli.NewClient("http://127.0.0.1:1"), 1, true, exe).autoStart
	}
	if starts(".memo", "bin", "memo") {
		t.Error("the copy starts a Memo without engines")
	}
	if !starts("go", "bin", "memo") || !starts("memo-src", "memo") {
		t.Error("another build of Memo no longer starts it")
	}
	if err := os.MkdirAll(filepath.Join(home, ".memo", "binaries"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !starts(".memo", "bin", "memo") {
		t.Error("an installed Memo is no longer started for the agent")
	}
}

// A restarted backend does not know the bridge; without registering again it
// would shut itself down under a connected agent.
func TestBridgeAttachment_RegistersAgainWithARestartedBackend(t *testing.T) {
	var known string
	registered := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ClientID string `json:"client_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/api/clients/register":
			registered++
			known = fmt.Sprintf("client-%d", registered)
			_, _ = fmt.Fprintf(w, `{"client_id":%q}`, known)
		case "/api/clients/heartbeat":
			if body.ClientID != known {
				http.Error(w, "unknown client", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case "/api/clients/unregister":
			if body.ClientID == known {
				known = ""
			}
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	a := &bridgeAttachment{client: replcli.NewClient(srv.URL)}
	a.refresh(context.Background())
	a.refresh(context.Background())
	if registered != 1 {
		t.Fatalf("registered %d times with the same backend", registered)
	}
	known = "" // restarted
	a.refresh(context.Background())
	if registered != 2 || a.id != "client-2" {
		t.Fatalf("after a restart: registered %d times, id %q", registered, a.id)
	}
	a.release()
	a.refresh(context.Background())
	if known != "" || registered != 2 {
		t.Fatalf("after release: known %q, registered %d", known, registered)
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
	// An empty --groups is a mistake, not a request for the defaults.
	if code := runMCPCommand([]string{"client", "create", "x", "--groups", ",", "--port", "1"}); code != 1 {
		t.Fatalf("empty groups: %d", code)
	}
	if code := runMCPCommand([]string{"frobnicate"}); code != 1 {
		t.Fatalf("unknown verb: %d", code)
	}
}
