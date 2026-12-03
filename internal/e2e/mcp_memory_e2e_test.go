// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memo/internal/config"
)

func mcpConnectWithRoots(t *testing.T, url, token string, roots ...string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e-agent", Version: "1"}, nil)
	for _, r := range roots {
		c.AddRoots(&mcp.Root{URI: "file://" + r})
	}
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: mcpBearer{token}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func mcpCall(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func (h *Harness) createMCPClient(t *testing.T, body map[string]any) string {
	t.Helper()
	var created struct {
		Token string `json:"token"`
	}
	decodeInto(t, h.postJSON("/api/mcp/clients", body), &created)
	if created.Token == "" {
		t.Fatalf("no token for %v", body)
	}
	return created.Token
}

// TestMCPServer_MemoryScopes runs the memory tools against the real store
// (no embedding backend in the harness, so retrieval goes through the FTS5
// fallback exactly as on a machine without a local model) and a real
// `.memo/` project, and checks the isolation rule end to end.
func TestMCPServer_MemoryScopes(t *testing.T) {
	h, home, _ := projectHarness(t)
	mcpURL := h.BaseURL + "/mcp"
	plain := filepath.Join(home, "work", "plain")
	proj := filepath.Join(home, "work", "shop")
	for _, d := range []string{plain, proj} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if code := h.postStatus("/api/projects/setup", map[string]string{"path": proj}); code != http.StatusOK {
		t.Fatalf("project setup: %d", code)
	}
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	// The harness starts with Memo's memory switch off; the MCP tools must
	// honour it (covered by the unit tests), so turn it on here.
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}

	general := h.createMCPClient(t, map[string]any{"name": "claude", "groups": []string{"memory", "memory_write"}, "memory_scope": "general"})
	deflt := h.createMCPClient(t, map[string]any{"name": "codex"})

	// Outside any project, a general client writes to and reads the
	// general pool.
	cs := mcpConnectWithRoots(t, mcpURL, general, plain)
	if text, isErr := mcpCall(t, cs, "memory_save", map[string]any{"content": "The user's favourite editor is Helixeditor"}); isErr {
		t.Fatalf("general save: %s", text)
	}
	if text, isErr := mcpCall(t, cs, "memory_search", map[string]any{"query": "Helixeditor"}); isErr ||
		!strings.Contains(text, "Helixeditor") || !strings.Contains(text, "Scope: general memory") || !strings.Contains(text, "mcp:") {
		t.Fatalf("general search = %q", text)
	}

	// Inside the project the same client sees only the project's pool.
	pcs := mcpConnectWithRoots(t, mcpURL, general, proj)
	text, isErr := mcpCall(t, pcs, "memory_search", map[string]any{"query": "Helixeditor"})
	if isErr || strings.Contains(text, "Helixeditor") || !strings.Contains(text, "Scope: Memo project") {
		t.Fatalf("general memory leaked into the project: %q", text)
	}
	if text, isErr := mcpCall(t, pcs, "memory_save", map[string]any{"content": "The shop project builds with pnpmonly"}); isErr {
		t.Fatalf("project save: %s", text)
	}
	if text, _ := mcpCall(t, pcs, "memory_search", map[string]any{"query": "pnpmonly"}); !strings.Contains(text, "pnpmonly") {
		t.Fatalf("project search = %q", text)
	}
	// …and the project's memory does not show up outside it.
	if text, _ := mcpCall(t, cs, "memory_search", map[string]any{"query": "pnpmonly"}); strings.Contains(text, "pnpmonly") {
		t.Fatalf("project memory leaked into general: %q", text)
	}

	// The default client (memory scope none) gets nothing outside projects
	// but its project's memory inside one.
	dcs := mcpConnectWithRoots(t, mcpURL, deflt, plain)
	if text, isErr := mcpCall(t, dcs, "memory_search", map[string]any{"query": "Helixeditor"}); !isErr || strings.Contains(text, "Helixeditor") {
		t.Fatalf("default client outside projects = %q", text)
	}
	dpcs := mcpConnectWithRoots(t, mcpURL, deflt, proj)
	if text, _ := mcpCall(t, dpcs, "memory_search", map[string]any{"query": "pnpmonly"}); !strings.Contains(text, "pnpmonly") {
		t.Fatalf("default client inside project = %q", text)
	}

	// Looking at a plain folder must not turn it into a pending project.
	reg, err := os.ReadFile(config.DataPath("projects.json"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if strings.Contains(string(reg), plain) {
		t.Fatalf("plain folder was registered as a project: %s", reg)
	}
}
