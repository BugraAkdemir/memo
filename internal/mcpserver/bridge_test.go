// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
	go func() { done <- Bridge(ctx, bridgeSide, BridgeConfig{Remote: RemoteTransport(srv.URL, token, "")}) }()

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
	if len(tools.Tools) != 3 { // web_search, fetch_page, memo_status
		t.Fatalf("tools through bridge = %d, want 3", len(tools.Tools))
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

// serveAt runs an /mcp server for b on addr ("" picks a free port) and
// returns its address and a function that ends it the way a killed process
// does: open connections break, later ones are refused.
func serveAt(t *testing.T, addr string, b Backend) (string, func()) {
	t.Helper()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(NewHandler(b))
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	var stopped atomic.Bool
	stop := func() {
		if !stopped.CompareAndSwap(false, true) {
			return
		}
		_ = l.Close()
		srv.CloseClientConnections()
		srv.Close()
	}
	t.Cleanup(stop)
	return l.Addr().String(), stop
}

// bridgeAgent connects an agent through a bridge configured by cfg.
func bridgeAgent(t *testing.T, cfg BridgeConfig, onToolsChanged ...func()) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	agentSide, bridgeSide := mcp.NewInMemoryTransports()
	go func() { _ = Bridge(ctx, bridgeSide, cfg) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "stdio-agent", Version: "1"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			for _, f := range onToolsChanged {
				f()
			}
		},
	})
	cs, err := client.Connect(ctx, agentSide, nil)
	if err != nil {
		t.Fatalf("connect through bridge: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// Memo restarting (an update, a crash) used to end the bridge, and every
// Memo tool vanished from the running agent.
func TestBridge_SurvivesARestartOfMemo(t *testing.T) {
	before := newFakeBackend()
	addr, stop := serveAt(t, "", before)
	var sessions atomic.Int32
	cs := bridgeAgent(t, BridgeConfig{
		Remote:    RemoteTransport("http://"+addr, "tok-act", ""),
		OnSession: func(context.Context) { sessions.Add(1) },
	})
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	stop()
	after := actionsBackend()
	after.approveAnswer = true
	serveAt(t, addr, after)

	// Nothing was running, so even a call that sends something is simply
	// delivered to the new process, once.
	if text, isErr := call(t, cs, "mail_send", mailTo("x@example.com")); isErr {
		t.Fatalf("call after the restart = %q", text)
	}
	after.mu.Lock()
	calls := len(after.calls)
	after.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Memo received %d calls, want 1", calls)
	}
	deadline := time.Now().Add(5 * time.Second)
	for sessions.Load() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("OnSession ran %d times, want 2", sessions.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBridge_RepeatsOnlyWhatChangesNothing(t *testing.T) {
	before := newFakeBackend()
	before.hold, before.running = make(chan struct{}), make(chan string, 2)
	addr, stop := serveAt(t, "", before)
	// Runs before the server's own cleanup, so its handlers can end.
	t.Cleanup(func() { close(before.hold) })
	cs := bridgeAgent(t, BridgeConfig{Remote: RemoteTransport("http://"+addr, "tok-web", "")})
	// web_search is listed as read-only, fetch_page (in this fake) is not.
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	type answer struct {
		res *mcp.CallToolResult
		err error
	}
	run := func(tool string, args map[string]any) <-chan answer {
		ch := make(chan answer, 1)
		go func() {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
			ch <- answer{res, err}
		}()
		return ch
	}
	read := run("web_search", map[string]any{"query": "q"})
	write := run("fetch_page", map[string]any{"url": "https://example.com"})
	for range 2 {
		<-before.running
	}

	go stop()
	after := newFakeBackend()
	deadline := time.Now().Add(10 * time.Second)
	for {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			_ = l.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	serveAt(t, addr, after)

	got := <-read
	if got.err != nil || got.res.IsError {
		t.Fatalf("read-only call was not repeated: %+v", got)
	}
	got = <-write
	if got.err != nil || !got.res.IsError || !strings.Contains(got.res.Content[0].(*mcp.TextContent).Text, "may or may not have been carried out") {
		t.Fatalf("interrupted call = %+v", got)
	}
	after.mu.Lock()
	defer after.mu.Unlock()
	for _, c := range after.calls {
		if c.name != "web_search" {
			t.Fatalf("%s was sent a second time", c.name)
		}
	}
}

// Codex gives a server ten seconds to start; Memo may need longer on a slow
// computer.
func TestBridge_AnswersTheAgentWhileMemoStarts(t *testing.T) {
	addr, _ := serveAt(t, "", newFakeBackend())
	var ready atomic.Bool
	cs := bridgeAgent(t, BridgeConfig{
		Remote: RemoteTransport("http://"+addr, "tok-web", ""),
		Ensure: func(context.Context) error {
			if !ready.Load() {
				return errors.New("Memo is starting")
			}
			return nil
		},
		Version:       "1.2.3",
		HandshakeWait: 50 * time.Millisecond,
	})
	if got := cs.InitializeResult(); got.Instructions != Instructions || got.ServerInfo.Version != "1.2.3" {
		t.Fatalf("initialize while starting = %+v", got)
	}
	if err := cs.Ping(context.Background(), nil); err != nil {
		t.Fatalf("ping while starting: %v", err)
	}
	time.AfterFunc(300*time.Millisecond, func() { ready.Store(true) })
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools once Memo is up = %+v, %v", tools, err)
	}
}

// The bridge of an AppImage's copy cannot start Memo. An agent that was there first has
// asked for the tools once, in vain.
func TestBridge_TellsTheAgentWhenMemoIsOpenedLater(t *testing.T) {
	addr, _ := serveAt(t, "", newFakeBackend())
	var open atomic.Bool
	changed := make(chan struct{}, 8)
	cs := bridgeAgent(t, BridgeConfig{
		Remote: RemoteTransport("http://"+addr, "tok-web", ""),
		Ensure: func(context.Context) error {
			if !open.Load() {
				return errors.New("Memo is not running")
			}
			return nil
		},
		HandshakeWait: 20 * time.Millisecond,
		ConnectWait:   40 * time.Millisecond,
		LookAgain:     20 * time.Millisecond,
	}, func() { changed <- struct{}{} })
	if _, err := cs.ListTools(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "open Memo") {
		t.Fatalf("tools without Memo: %v", err)
	}
	select {
	case <-changed:
		t.Fatal("the agent was told about tools although Memo is not open")
	default:
	}
	open.Store(true)
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent is not told that Memo is there now")
	}
	if tools, err := cs.ListTools(context.Background(), nil); err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools once Memo is open = %+v, %v", tools, err)
	}
}

func TestBridge_SaysWhatToDoWhenMemoIsSwitchedOff(t *testing.T) {
	b := newFakeBackend()
	addr, _ := serveAt(t, "", b)
	cs := bridgeAgent(t, BridgeConfig{Remote: RemoteTransport("http://"+addr, "tok-web", "")})
	b.setEnabled(false)
	if text, isErr := call(t, cs, "web_search", map[string]any{"query": "q"}); !isErr || !strings.Contains(text, "turned off") {
		t.Fatalf("while off = %q", text)
	}
	b.setEnabled(true)
	if text, isErr := call(t, cs, "web_search", map[string]any{"query": "q"}); isErr {
		t.Fatalf("on again = %q", text)
	}
}
