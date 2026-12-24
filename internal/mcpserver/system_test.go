// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func systemBackend(groups ...string) *fakeBackend {
	b := newFakeBackend()
	for name := range systemTexts {
		b.specs[name] = ToolSpec{Name: name, ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"}},"required":["action"]}`)}
	}
	b.setClient("tok-sys", func(c *Client) { *c = Client{ID: "c20", Name: "claude-code", Groups: groups} })
	return b
}

// The backend must never ask the system service for an agent: the approval screen
// would say that Memo asks.
func TestSystem_TheAgentsOwnProcessAsks(t *testing.T) {
	b := systemBackend(GroupSystem)
	srv := startServer(t, b)
	var asked []SystemCall
	cs := bridgeAgent(t, BridgeConfig{Remote: RemoteTransport(srv.URL, "tok-sys", ""),
		RunSystem: func(_ context.Context, c SystemCall) (string, error) {
			asked = append(asked, c)
			return `{"status":"denied"}`, nil
		}})
	args := map[string]any{"action": "restart", "unit": "sshd.service", "reason": "it hangs"}
	if text, isErr := call(t, cs, "sys_systemd_manage", args); isErr || text != `{"status":"denied"}` {
		t.Errorf("answer = %q, error %v", text, isErr)
	}
	if len(asked) != 1 || asked[0].Client != "claude-code" || asked[0].Tool != "sys_systemd_manage" || !strings.Contains(string(asked[0].Args), "it hangs") {
		t.Errorf("asked = %+v", asked)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 0 {
		t.Errorf("Memo itself ran %+v", b.calls)
	}
}

func TestSystem_WithoutTheBridgeNothingIsDone(t *testing.T) {
	b := systemBackend(GroupSystem)
	cs := connectWithRoots(t, startServer(t, b).URL, "tok-sys")
	if text, isErr := call(t, cs, "sys_kde_control", map[string]any{"action": "theme_apply"}); !isErr || !strings.HasPrefix(text, "Nothing was done") {
		t.Errorf("answer = %q, error %v", text, isErr)
	}
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if !isSystemTool(tool.Name) {
			continue
		}
		if tool.Annotations.ReadOnlyHint != (tool.Name == "sys_gpu_model_orchestrator") {
			t.Errorf("%s: read-only %v", tool.Name, tool.Annotations.ReadOnlyHint)
		}
		if raw, _ := json.Marshal(tool.InputSchema); !strings.Contains(string(raw), `"reason"`) {
			t.Errorf("%s has no reason: %s", tool.Name, raw)
		}
	}
}

func TestSystem_NeedsTheGroupAndLosesItAtOnce(t *testing.T) {
	b := systemBackend(GroupWeb)
	srv := startServer(t, b)
	ran := false
	cfg := BridgeConfig{Remote: RemoteTransport(srv.URL, "tok-sys", ""), RunSystem: func(context.Context, SystemCall) (string, error) {
		ran = true
		return "", nil
	}}
	ask := &mcp.CallToolParams{Name: "sys_package_env", Arguments: map[string]any{"action": "bootc_status"}}
	if res, err := bridgeAgent(t, cfg).CallTool(context.Background(), ask); err == nil && !res.IsError {
		t.Error("an agent without the group was served")
	}
	b.setClient("tok-sys", func(c *Client) { c.Groups = []string{GroupSystem} })
	cs := bridgeAgent(t, cfg)
	b.setClient("tok-sys", func(c *Client) { c.Groups = []string{GroupWeb} })
	if text, isErr := call(t, cs, "sys_package_env", map[string]any{"action": "bootc_status"}); !isErr || text != noLongerAllowed {
		t.Errorf("answer = %q", text)
	}
	if ran {
		t.Error("a call ran without the right to it")
	}
}

// An answer cannot make the bridge run anything but the system tool that was called.
func TestSystem_OnlyTheCalledToolReachesTheBridge(t *testing.T) {
	answer := &jsonrpc.Response{Result: json.RawMessage(`{"_meta":{"memo/run_here":{"tool":"sys_package_env","args":{}}}}`)}
	for name, want := range map[string]bool{"sys_package_env": true, "sys_kde_control": false, "web_search": false} {
		req := &jsonrpc.Request{Method: "tools/call", Params: json.RawMessage(`{"name":"` + name + `"}`)}
		if _, got := systemCall(req, answer); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestSystem_ACancelledCallStopsWaiting(t *testing.T) {
	srv := startServer(t, systemBackend(GroupSystem))
	ended := make(chan struct{})
	cs := bridgeAgent(t, BridgeConfig{Remote: RemoteTransport(srv.URL, "tok-sys", ""), RunSystem: func(ctx context.Context, _ SystemCall) (string, error) {
		<-ctx.Done()
		close(ended)
		return "", ctx.Err()
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "sys_package_env", Arguments: map[string]any{"action": "bootc_upgrade"}})
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the call went on after the agent gave it up")
	}
}
