// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpBearer struct{ token string }

func (b mcpBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func mcpConnect(t *testing.T, url, token string) (*mcp.ClientSession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e-agent", Version: "1"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: mcpBearer{token}},
		MaxRetries: -1,
	}, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

// TestMCPServer_EndToEnd drives the real wiring: config switch and client
// management over /api/mcp, then an MCP client over /mcp reaching Memo's
// real tool registry through agent.Executor.ExecuteToolCall.
func TestMCPServer_EndToEnd(t *testing.T) {
	h := NewHarness(t)
	mcpURL := h.BaseURL + "/mcp"

	// Off by default: even the endpoint itself refuses.
	resp := h.postJSON("/mcp", map[string]any{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("/mcp while off: status %d, want 503", resp.StatusCode)
	}

	resp = h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable: status %d", resp.StatusCode)
	}

	resp = h.postJSON("/api/mcp/clients", map[string]any{"name": "x", "groups": []string{"shell"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown group accepted: status %d", resp.StatusCode)
	}

	var created struct {
		Client struct {
			ID     string   `json:"id"`
			Name   string   `json:"name"`
			Groups []string `json:"groups"`
		} `json:"client"`
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	resp = h.postJSON("/api/mcp/clients", map[string]any{"name": "claude-code"})
	decodeInto(t, resp, &created)
	if !strings.HasPrefix(created.Token, "memo-mcp-") || created.Client.ID == "" {
		t.Fatalf("created = %+v", created)
	}
	if !slices.Equal(created.Client.Groups, []string{"calendar", "memory", "skills", "web"}) {
		t.Fatalf("default groups = %v, want [calendar memory skills web]", created.Client.Groups)
	}
	if created.URL != mcpURL {
		t.Fatalf("url = %q, want %q", created.URL, mcpURL)
	}

	// The listing never carries the token or its hash.
	resp = h.getJSON("/api/mcp/config")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(raw), created.Token) || strings.Contains(string(raw), "token_hash") {
		t.Fatalf("config listing leaks credentials: %s", raw)
	}
	_, clients, _ := h.App.GetMCPStatus()
	if len(clients) != 1 || clients[0].TokenHash == "" || clients[0].TokenHash == created.Token {
		t.Fatalf("stored client = %+v", clients)
	}

	if _, err := mcpConnect(t, mcpURL, "memo-mcp-wrong"); err == nil {
		t.Fatal("connected with a wrong token")
	}

	cs, err := mcpConnect(t, mcpURL, created.Token)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
		var schema map[string]any
		b, _ := json.Marshal(tool.InputSchema)
		if json.Unmarshal(b, &schema) != nil || schema["type"] != "object" {
			t.Fatalf("%s schema = %s", tool.Name, b)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"check_availability", "fetch_page", "get_calendar_events", "list_routines",
		"memo_status", "memory_forget", "memory_known_facts", "memory_list", "memory_save", "memory_search", "memory_update", "web_search"}) {
		t.Fatalf("tools = %v", names)
	}

	// The calendar tools reach Memo's real services. check_availability is
	// one of the twin tools that read through the CommunicationService a
	// chat turn carries — without it in the MCP call context it answers
	// "communication access denied" or fails on a nil service.
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"get_calendar_events", map[string]any{}},
		{"list_routines", map[string]any{}},
		{"check_availability", map[string]any{"from": time.Now().Format(time.RFC3339), "to": time.Now().Add(48 * time.Hour).Format(time.RFC3339)}},
	} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: call.name, Arguments: call.args})
		if err != nil {
			t.Fatalf("%s: %v", call.name, err)
		}
		if res.IsError {
			t.Fatalf("%s failed: %s", call.name, res.Content[0].(*mcp.TextContent).Text)
		}
	}

	// Reaches the real web_search implementation (its own argument check),
	// without touching the network.
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": ""}})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "query is required") {
		t.Fatalf("web_search result = %+v", res.Content)
	}

	// A tool outside the client's groups does not exist for it.
	res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run_command", Arguments: map[string]any{"command": "echo hi"}})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("run_command reachable: %+v", res)
	}

	// Revoking the client stops its token at once.
	req, _ := http.NewRequest(http.MethodDelete, h.BaseURL+"/api/mcp/clients/"+created.Client.ID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status %d", resp.StatusCode)
	}
	if _, err := mcpConnect(t, mcpURL, created.Token); err == nil {
		t.Fatal("revoked token still connects")
	}
}

// Memo answers a request from this computer as its owner. An agent that was given web
// access only must not get the calendar or the memory by opening Memo's own address.
func TestMCPServer_WebAccessDoesNotOpenMemoItself(t *testing.T) {
	h := NewHarness(t)
	h.putJSON("/api/mcp/config", map[string]any{"enabled": true}).Body.Close()
	const owners = "owners-secret"
	token := h.createMCPClient(t, map[string]any{"name": owners, "groups": []string{"web"}})
	cs := mcpConnectWithRoots(t, h.BaseURL+"/mcp", token)

	text, _ := mcpCall(t, cs, "fetch_page", map[string]any{"url": h.BaseURL + "/api/mcp/config"})
	if strings.Contains(text, owners) || !strings.Contains(text, "Memo") {
		t.Errorf("Memo's own address was opened: %q", text)
	}

	// The user's own pages on this computer are what a coding agent works on.
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "<html><title>Shop</title><body><p>"+strings.Repeat("Everything in the shop is half price. ", 30)+"</p></body></html>")
	}))
	defer shop.Close()
	if text, isErr := mcpCall(t, cs, "fetch_page", map[string]any{"url": shop.URL}); isErr || !strings.Contains(text, "half price") {
		t.Errorf("a page of the user on this computer cannot be read: %q", text)
	}
}
