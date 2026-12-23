package webserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/mcpserver"
)

type approvalBridge struct {
	*mockBridge
	err error
}

func (b approvalBridge) ResolveMCPApproval(string, bool) error { return b.err }

// The app tells the person apart "expired, nothing was sent" and "answered
// on another device" by these codes.
func TestHandleMCPApproval_StatusSaysWhyAnAnswerHadNoEffect(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{nil, http.StatusOK},
		{mcpserver.ErrApprovalExpired, http.StatusGone},
		{mcpserver.ErrApprovalAnswered, http.StatusConflict},
	} {
		s := &Server{bridge: approvalBridge{&mockBridge{}, tc.err}}
		w := httptest.NewRecorder()
		s.handleMCPApproval(w, httptest.NewRequest(http.MethodPost, "/api/mcp/approvals/x", strings.NewReader(`{"approve":true}`)))
		if w.Code != tc.want {
			t.Errorf("%v: status %d, want %d", tc.err, w.Code, tc.want)
		}
	}
}

type agentBridge struct {
	*mockBridge
	calls *[]string
	err   error
}

func (b agentBridge) MCPAgents(context.Context, int) (any, error) {
	return []map[string]any{{"agent": "codex", "found": true}}, b.err
}

func (b agentBridge) ConnectMCPAgent(_ context.Context, name string, _ int) (any, error) {
	*b.calls = append(*b.calls, "connect "+name)
	return map[string]any{"agent": name}, b.err
}

func (b agentBridge) DisconnectMCPAgent(_ context.Context, name string, _ int) error {
	*b.calls = append(*b.calls, "disconnect "+name)
	return b.err
}

func (b agentBridge) MCPSnippets(string, int) any              { return nil }
func (b agentBridge) CheckMCP(_ context.Context, f string) any { return map[string]string{"folder": f} }

// Connecting an agent edits files on this computer. An admin's phone, or a
// tunnel that ends here, must not be able to.
func TestMCPAgents_OnlyFromThisComputer(t *testing.T) {
	var calls []string
	s := &Server{bridge: agentBridge{&mockBridge{}, &calls, nil}}
	run := func(h http.HandlerFunc, method, path, from, forwarded string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = from
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	const here = "127.0.0.1:5000"
	for _, c := range []struct{ from, forwarded string }{{"192.168.1.20:5000", ""}, {here, "203.0.113.9"}} {
		if w := run(s.handleMCPAgents, http.MethodGet, "/api/mcp/agents", c.from, c.forwarded); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"local":false`) || strings.Contains(w.Body.String(), "codex") {
			t.Errorf("list from %v: %d %s", c, w.Code, w.Body)
		}
		if w := run(s.handleMCPAgent, http.MethodPost, "/api/mcp/agents/codex", c.from, c.forwarded); w.Code != http.StatusForbidden {
			t.Errorf("connect from %v: %d", c, w.Code)
		}
	}
	// A web page in this computer's browser is no better.
	page := httptest.NewRequest(http.MethodPost, "/api/mcp/agents/codex", nil)
	page.RemoteAddr = here
	page.Header.Set("Origin", "https://evil.example")
	refused := httptest.NewRecorder()
	if s.handleMCPAgent(refused, page); refused.Code != http.StatusForbidden {
		t.Errorf("connect from a website: %d", refused.Code)
	}
	if len(calls) != 0 {
		t.Fatalf("calls = %v", calls)
	}

	if w := run(s.handleMCPAgents, http.MethodGet, "/api/mcp/agents", here, ""); !strings.Contains(w.Body.String(), "codex") {
		t.Errorf("list here: %s", w.Body)
	}
	run(s.handleMCPAgent, http.MethodPost, "/api/mcp/agents/codex", here, "")
	run(s.handleMCPAgent, http.MethodDelete, "/api/mcp/agents/codex", here, "")
	if strings.Join(calls, ", ") != "connect codex, disconnect codex" {
		t.Errorf("calls = %v", calls)
	}
	s.bridge = agentBridge{&mockBridge{}, &calls, errors.New("the codex command was not found")}
	if w := run(s.handleMCPAgent, http.MethodPost, "/api/mcp/agents/codex", here, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `{"error":"the codex command was not found"}`) {
		t.Errorf("failure: %d %s", w.Code, w.Body)
	}
}
