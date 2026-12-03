// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// startBridge runs Bridge between an in-memory "stdio" side and a real
// /mcp HTTP server, and returns an MCP client connected to the stdio side —
// i.e. exactly what an agent that spawned `memo mcp` sees.
func startBridge(t *testing.T, b Backend, token string) (*mcp.ClientSession, error, <-chan error) {
	t.Helper()
	srv := startServer(t, b)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)

	agentSide, bridgeSide := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- Bridge(ctx, bridgeSide, RemoteTransport(srv.URL, token, "")) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "stdio-agent", Version: "1"}, nil)
	cs, err := client.Connect(ctx, agentSide, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err, done
}

func TestBridge_RelaysInitializeListAndCall(t *testing.T) {
	b := newFakeBackend()
	cs, err, _ := startBridge(t, b, "tok-web")
	if err != nil {
		t.Fatalf("connect through bridge: %v", err)
	}
	if cs.InitializeResult().Instructions != Instructions {
		t.Fatal("instructions not relayed")
	}
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 2 {
		t.Fatalf("tools through bridge = %d, want 2", len(tools.Tools))
	}
	// Several calls in a row: later requests must reuse the HTTP session the
	// relayed initialize opened.
	for i := 0; i < 3; i++ {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "q"}})
		if err != nil || res.IsError {
			t.Fatalf("call %d: err=%v res=%+v", i, err, res)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 3 || b.calls[2].session != "mcp:c1" {
		t.Fatalf("calls = %+v", b.calls)
	}
}

func TestBridge_BadTokenFailsInsteadOfHanging(t *testing.T) {
	_, err, done := startBridge(t, newFakeBackend(), "wrong")
	if err == nil {
		t.Fatal("agent connected through the bridge with a wrong token")
	}
	select {
	case berr := <-done:
		if berr == nil || !strings.Contains(strings.ToLower(berr.Error()), "unauthorized") {
			t.Fatalf("bridge error = %v, want an unauthorized error", berr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("bridge did not stop after the backend refused the token")
	}
}

func TestBridge_AgentClosingEndsBridgeCleanly(t *testing.T) {
	cs, err, done := startBridge(t, newFakeBackend(), "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	_ = cs.Close()
	select {
	case berr := <-done:
		if berr != nil {
			t.Fatalf("clean close returned %v", berr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("bridge kept running after the agent went away")
	}
}
