// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memo/internal/localkey"
)

// WorkdirHeader carries the working directory of the agent behind a stdio
// bridge (path-escaped: paths are not ASCII-safe header values). Clients
// such as Codex do not support MCP roots, so without it Memo could not tell
// that the agent is working inside a Memo project — and would fall back to
// the client's general memory scope there, breaking project isolation.
const WorkdirHeader = "X-Memo-Workdir"

// bearerTransport adds the client token (and the bridge's working
// directory, when known) to every request to /mcp.
type bearerTransport struct {
	token   string
	workdir string
	base    http.RoundTripper
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	if b.workdir != "" {
		r.Header.Set(WorkdirHeader, url.PathEscape(b.workdir))
	}
	return b.base.RoundTrip(r)
}

// RemoteTransport is the client side of Memo's /mcp endpoint, carrying the
// given client token and, if not empty, the agent's working directory (the
// bridge's own: an agent starts its stdio servers in its workspace).
func RemoteTransport(endpoint, token, workdir string) mcp.Transport {
	return &mcp.StreamableClientTransport{
		Endpoint: endpoint,
		// A new connection for every request: on a kept one that a stopped
		// backend has just closed, "sent" and "not sent" look the same, and
		// Bridge would have to treat the call as possibly carried out.
		HTTPClient: &http.Client{Transport: bearerTransport{token, workdir, localkey.Transport{Base: &http.Transport{DisableKeepAlives: true}}}},
	}
}

// workdirFromRequest reads WorkdirHeader; only an absolute path counts.
func workdirFromRequest(r *http.Request) string {
	raw := r.Header.Get(WorkdirHeader)
	if raw == "" {
		return ""
	}
	p, err := url.PathUnescape(raw)
	if err != nil || !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// BridgeConfig says how a bridge reaches Memo.
type BridgeConfig struct {
	// Remote is Memo's /mcp endpoint (RemoteTransport). Connect is called
	// again for every new session.
	Remote mcp.Transport
	// Ensure, if set, is called before every attempt to connect and makes
	// Memo run. It must not block: while Memo is still starting it returns an
	// error and is asked again.
	Ensure func(ctx context.Context) error
	// OnSession, if set, runs after every newly opened session.
	OnSession func(ctx context.Context)
	// RunSystem carries out a call for the computer itself (GroupSystem). It is
	// asked here, in the agent's own process, so that the agent is who asks.
	RunSystem func(ctx context.Context, c SystemCall) (string, error)
	// Version is reported to the agent when it has to be answered before
	// Memo is up.
	Version string
	// HandshakeWait is how long the agent's initialize waits for Memo before
	// the bridge answers it itself (default 5 s: agents give a server about
	// ten seconds to start). ConnectWait is how long any other request waits
	// for a Memo that is starting (default 45 s).
	HandshakeWait time.Duration
	ConnectWait   time.Duration
	// LookAgain is for a bridge that cannot start Memo itself: how often it
	// looks whether Memo was opened, when the agent had to be answered without
	// it. An agent asks for the tools once and would never see them.
	LookAgain time.Duration
}

const (
	bridgeRetryEvery       = 300 * time.Millisecond
	bridgeHandshakeTimeout = 10 * time.Second
	bridgeMaxRepeats       = 3
)

// Bridge relays MCP messages between local (normally the stdio transport an
// agent like Codex spawned `memo mcp` with) and Memo's /mcp endpoint until
// the agent closes its side or ctx ends.
//
// It decides nothing about access: tool lists, groups, permissions and the
// audit log all come from the running backend, exactly as for an HTTP
// client — the stdio path is not a second, separately policed way in. It
// also never opens Memo's databases itself, so a bridge can never write to
// them next to the backend that owns them.
//
// What it does add is that the agent's connection outlives Memo's process. A
// session exists only in the memory of the backend that opened it, so after
// an update, a crash or a restart the bridge opens a new one, replays the
// agent's handshake and carries on:
//
//   - Requests that never reached Memo are sent again.
//   - Requests that were running are repeated only if they change nothing (a
//     list, a resource, a tool Memo marks read-only). Any other tool call is
//     answered with "it may or may not have been carried out": repeating it
//     could send a mail twice.
//   - While Memo starts, initialize and ping are answered by the bridge.
//
// A clean end of input returns nil. A connection Memo refuses at the start
// (switched off, unknown token) is returned as an error.
func Bridge(ctx context.Context, local mcp.Transport, cfg BridgeConfig) error {
	if cfg.HandshakeWait <= 0 {
		cfg.HandshakeWait = 5 * time.Second
	}
	if cfg.ConnectWait <= 0 {
		cfg.ConnectWait = 45 * time.Second
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	agent, err := local.Connect(ctx)
	if err != nil {
		return err
	}
	defer agent.Close()
	b := &bridge{
		cfg:      cfg,
		ctx:      ctx,
		stop:     cancel,
		agent:    agent,
		calls:    map[jsonrpc.ID]*bridgeCall{},
		asks:     map[string]bridgeAsk{},
		readOnly: map[string]bool{},
	}
	defer b.closeSession()
	for {
		msg, err := agent.Read(ctx)
		if err != nil {
			return b.result(err)
		}
		switch msg := msg.(type) {
		case *jsonrpc.Request:
			b.fromAgent(msg)
		case *jsonrpc.Response:
			go b.answerMemo(msg)
		}
	}
}

type bridge struct {
	cfg   BridgeConfig
	ctx   context.Context
	stop  context.CancelFunc
	agent mcp.Connection

	connectMu sync.Mutex // one attempt to connect at a time

	mu       sync.Mutex
	init     json.RawMessage // params of the agent's initialize, replayed for every session
	session  *bridgeSession  // nil until connected and after a loss
	opened   int             // sessions opened so far
	calls    map[jsonrpc.ID]*bridgeCall
	asks     map[string]bridgeAsk
	nextAsk  int
	readOnly map[string]bool // tools Memo listed with readOnlyHint
	fatal    error
}

// bridgeSession is one session with one backend process.
type bridgeSession struct {
	conn mcp.Connection
	init json.RawMessage // Memo's InitializeResult
	lost bool            // guarded by bridge.mu
}

// bridgeCall is a request of the agent that has no answer yet. Its fields
// are guarded by bridge.mu.
type bridgeCall struct {
	req     *jsonrpc.Request
	sentOn  *bridgeSession // set once Memo has accepted the request
	attempt int            // goes up whenever somebody else takes the call over
	repeats int
	stop    context.CancelFunc // set while the bridge itself carries the call out
}

// bridgeAsk is a request Memo sent to the agent (roots, elicitation). The
// agent sees it under an id of the bridge's own: every session numbers its
// requests from one, so two sessions would use the same ids.
type bridgeAsk struct {
	session *bridgeSession
	id      jsonrpc.ID
}

func (b *bridge) result(err error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fatal != nil {
		return b.fatal
	}
	if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) || errors.Is(err, mcp.ErrConnectionClosed) {
		return nil
	}
	return err
}

func (b *bridge) closeSession() {
	b.mu.Lock()
	s := b.session
	b.session = nil
	if s != nil {
		s.lost = true
	}
	b.mu.Unlock()
	b.stop()
	if s != nil {
		_ = s.conn.Close()
	}
}

// ── from the agent ───────────────────────────────────────────────────────

func (b *bridge) fromAgent(req *jsonrpc.Request) {
	switch {
	case req.Method == "initialize" && req.IsCall():
		b.mu.Lock()
		b.init = req.Params
		b.mu.Unlock()
		go b.initialize(req)
	case req.Method == "ping" && req.IsCall():
		go b.reply(req.ID, struct{}{})
	case req.Method == "server/discover" && req.IsCall():
		// The probe for the sessionless protocol, which Memo's endpoint does
		// not serve; on this answer clients go on with initialize.
		go b.replyError(req.ID, jsonrpc.CodeMethodNotFound, "server/discover is not supported; use initialize")
	case req.Method == "notifications/initialized":
		// Every session gets its own from connect.
	case req.Method == "notifications/cancelled":
		b.cancelCall(req)
	case !req.IsCall():
		go b.notifyMemo(req)
	default:
		call := &bridgeCall{req: req}
		b.mu.Lock()
		b.calls[req.ID] = call
		b.mu.Unlock()
		go b.forward(call)
	}
}

func (b *bridge) initialize(req *jsonrpc.Request) {
	type outcome struct {
		session *bridgeSession
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		s, err := b.connected(time.Now().Add(b.cfg.ConnectWait))
		done <- outcome{s, err}
	}()
	wait := time.NewTimer(b.cfg.HandshakeWait)
	defer wait.Stop()
	select {
	case o := <-done:
		if o.err != nil {
			b.mu.Lock()
			b.fatal = o.err
			b.mu.Unlock()
			b.replyError(req.ID, jsonrpc.CodeInternalError, explainBridgeError(o.err))
			b.stop()
			return
		}
		b.reply(req.ID, o.session.init)
	case <-wait.C:
		b.reply(req.ID, b.ownInitializeResult(req.Params))
		if b.cfg.LookAgain > 0 {
			b.awaitMemo()
		}
	case <-b.ctx.Done():
	}
}

// awaitMemo tells the agent that the tools are there once Memo is.
func (b *bridge) awaitMemo() {
	for {
		_, err := b.connected(time.Now())
		if err == nil {
			b.toolsChanged()
			return
		}
		if refusedByMemo(err) {
			return
		}
		select {
		case <-time.After(b.cfg.LookAgain):
		case <-b.ctx.Done():
			return
		}
	}
}

// ownInitializeResult answers an agent before Memo is up. What it promises
// is what NewServer offers; which tools there are is answered by Memo.
func (b *bridge) ownInitializeResult(params json.RawMessage) *mcp.InitializeResult {
	var asked struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &asked)
	version := newestSessionProtocol
	if asked.ProtocolVersion < version && slices.Contains(mcp.SupportedProtocolVersions(), asked.ProtocolVersion) {
		version = asked.ProtocolVersion
	}
	return &mcp.InitializeResult{
		Capabilities: &mcp.ServerCapabilities{
			Prompts:   &mcp.PromptCapabilities{ListChanged: true},
			Resources: &mcp.ResourceCapabilities{ListChanged: true},
			Tools:     &mcp.ToolCapabilities{ListChanged: true},
		},
		Instructions:    Instructions,
		ProtocolVersion: version,
		ServerInfo:      &mcp.Implementation{Name: "memo", Title: "Memo", Version: b.cfg.Version},
	}
}

// newestSessionProtocol is the newest protocol version that still has
// sessions, which is what Memo's endpoint serves.
const newestSessionProtocol = "2025-11-25"

// forward sends one request to Memo, connecting first when needed. The
// answer comes back through readMemo.
func (b *bridge) forward(call *bridgeCall) {
	deadline := time.Now().Add(b.cfg.ConnectWait)
	for {
		s, err := b.connected(deadline)
		if err != nil {
			b.fail(call, explainBridgeError(err))
			return
		}
		attempt, ok := b.beginAttempt(call)
		if !ok {
			return // cancelled meanwhile
		}
		err = s.conn.Write(b.ctx, call.req)
		if err == nil {
			if b.accepted(call, s, attempt) {
				return
			}
			b.interrupted(call)
			return
		}
		if b.ctx.Err() != nil {
			return
		}
		var wire *jsonrpc.Error
		var network *url.Error
		switch {
		case notDelivered(err):
			b.drop(s)
			if !b.mayRepeat(call) {
				b.fail(call, explainBridgeError(err))
				return
			}
		case refusedByMemo(err):
			if !strings.Contains(err.Error(), http.StatusText(http.StatusServiceUnavailable)) {
				b.drop(s) // switched off keeps the session, a revoked token ends it
			}
			b.fail(call, explainBridgeError(err))
			return
		case errors.As(err, &network):
			b.drop(s)
			b.interrupted(call)
			return
		case errors.As(err, &wire) && wire.Code != codeRejectedByTransport:
			b.failWith(call, wire)
			return
		default:
			b.drop(s)
			b.fail(call, "Memo could not handle the request: "+err.Error())
			return
		}
	}
}

// codeRejectedByTransport marks the SDK's own "this request failed, the
// connection did not" errors (jsonrpc2.ErrRejected, which is not exported).
const codeRejectedByTransport = -32005

// beginAttempt makes the caller the one that decides what happens to call.
func (b *bridge) beginAttempt(call *bridgeCall) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls[call.req.ID] != call {
		return 0, false
	}
	call.attempt++
	call.sentOn = nil
	return call.attempt, true
}

// accepted records that Memo took the request on s. False: the session broke
// before that could be noted, and nobody else will notice for this call.
func (b *bridge) accepted(call *bridgeCall, s *bridgeSession, attempt int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls[call.req.ID] != call || call.attempt != attempt {
		return true // answered, cancelled or taken over already
	}
	if s.lost {
		call.attempt++
		return false
	}
	call.sentOn = s
	return true
}

// mayRepeat counts one more try and says whether there is one left.
func (b *bridge) mayRepeat(call *bridgeCall) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	call.repeats++
	return call.repeats <= bridgeMaxRepeats
}

// interrupted handles a request whose session broke after Memo may have
// started on it.
func (b *bridge) interrupted(call *bridgeCall) {
	if b.changesNothing(call.req) && b.mayRepeat(call) {
		go b.forward(call)
		return
	}
	b.fail(call, "Memo stopped or restarted while this call was running. It may or may not have been carried out: check that first (or ask the user) before calling it again.")
}

// changesNothing reports whether req can safely be sent a second time.
func (b *bridge) changesNothing(req *jsonrpc.Request) bool {
	if req.Method != "tools/call" {
		return true
	}
	var p struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.readOnly[p.Name]
}

func (b *bridge) notifyMemo(req *jsonrpc.Request) {
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	if s != nil {
		_ = s.conn.Write(b.ctx, req)
	}
}

func (b *bridge) cancelCall(req *jsonrpc.Request) {
	if id, ok := cancelledID(req.Params); ok {
		b.mu.Lock()
		if call := b.calls[id]; call != nil && call.stop != nil {
			call.stop()
		}
		delete(b.calls, id)
		b.mu.Unlock()
	}
	go b.notifyMemo(req)
}

// cancelledID reads the request id out of a notifications/cancelled.
func cancelledID(params json.RawMessage) (jsonrpc.ID, bool) {
	var p struct {
		RequestID any `json:"requestId"`
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.UseNumber() // a float64 would round large ids
	if dec.Decode(&p) != nil {
		return jsonrpc.ID{}, false
	}
	id, err := jsonrpc.MakeID(p.RequestID)
	return id, err == nil && id.IsValid()
}

// answerMemo passes the agent's answer to the session that asked for it.
func (b *bridge) answerMemo(resp *jsonrpc.Response) {
	key, _ := resp.ID.Raw().(string)
	b.mu.Lock()
	ask, ok := b.asks[key]
	delete(b.asks, key)
	b.mu.Unlock()
	if ok {
		_ = ask.session.conn.Write(b.ctx, &jsonrpc.Response{ID: ask.id, Result: resp.Result, Error: resp.Error})
	}
}

// ── to the agent ─────────────────────────────────────────────────────────

func (b *bridge) toAgent(msg jsonrpc.Message) {
	if err := b.agent.Write(b.ctx, msg); err != nil {
		b.stop()
	}
}

func (b *bridge) reply(id jsonrpc.ID, result any) {
	raw, err := json.Marshal(result)
	if err != nil {
		b.replyError(id, jsonrpc.CodeInternalError, err.Error())
		return
	}
	b.toAgent(&jsonrpc.Response{ID: id, Result: raw})
}

func (b *bridge) replyError(id jsonrpc.ID, code int64, text string) {
	b.toAgent(&jsonrpc.Response{ID: id, Error: &jsonrpc.Error{Code: code, Message: text}})
}

// fail ends a call with a text the agent's model can act on: a tool call
// gets a failed result (models read those), anything else an error.
func (b *bridge) fail(call *bridgeCall, text string) {
	if !b.finish(call) {
		return
	}
	if call.req.Method == "tools/call" {
		b.reply(call.req.ID, textResult(true, "%s", text))
		return
	}
	b.replyError(call.req.ID, jsonrpc.CodeInternalError, text)
}

func (b *bridge) failWith(call *bridgeCall, wire *jsonrpc.Error) {
	if b.finish(call) {
		b.toAgent(&jsonrpc.Response{ID: call.req.ID, Error: wire})
	}
}

// finish takes the call off the list; false when it was off already.
func (b *bridge) finish(call *bridgeCall) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls[call.req.ID] != call {
		return false
	}
	delete(b.calls, call.req.ID)
	return true
}

// ── the session with Memo ────────────────────────────────────────────────

var errBridgeNotInitialized = errors.New("the client has not sent initialize yet")

// connected returns the open session, or opens one, trying until deadline
// (at least once).
func (b *bridge) connected(deadline time.Time) (*bridgeSession, error) {
	b.connectMu.Lock()
	defer b.connectMu.Unlock()
	for {
		b.mu.Lock()
		s, params := b.session, b.init
		b.mu.Unlock()
		if s != nil {
			return s, nil
		}
		if params == nil {
			return nil, errBridgeNotInitialized
		}
		s, err := b.connect(params)
		if err == nil {
			return s, nil
		}
		if b.ctx.Err() != nil {
			return nil, b.ctx.Err()
		}
		if refusedByMemo(err) || time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-time.After(bridgeRetryEvery):
		case <-b.ctx.Done():
			return nil, b.ctx.Err()
		}
	}
}

func (b *bridge) connect(params json.RawMessage) (*bridgeSession, error) {
	ctx, cancel := context.WithTimeout(b.ctx, bridgeHandshakeTimeout)
	defer cancel()
	if b.cfg.Ensure != nil {
		if err := b.cfg.Ensure(ctx); err != nil {
			return nil, err
		}
	}
	conn, err := b.cfg.Remote.Connect(ctx)
	if err != nil {
		return nil, err
	}
	init, err := bridgeHandshake(ctx, conn, params)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	s := &bridgeSession{conn: conn, init: init}
	b.mu.Lock()
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		_ = conn.Close()
		return nil, b.ctx.Err()
	}
	b.session = s
	b.opened++
	again := b.opened > 1
	b.mu.Unlock()
	go b.readMemo(s)
	if b.cfg.OnSession != nil {
		go b.cfg.OnSession(b.ctx)
	}
	if again {
		// An updated Memo may offer other tools than the one before.
		b.toolsChanged()
	}
	return s, nil
}

func (b *bridge) toolsChanged() {
	b.toAgent(&jsonrpc.Request{Method: "notifications/tools/list_changed", Params: json.RawMessage(`{}`)})
}

// bridgeHandshake opens an MCP session on conn with the agent's own
// initialize parameters, so Memo sees the agent's name and capabilities.
func bridgeHandshake(ctx context.Context, conn mcp.Connection, params json.RawMessage) (json.RawMessage, error) {
	id, err := jsonrpc.MakeID("memo-bridge")
	if err != nil {
		return nil, err
	}
	if err := conn.Write(ctx, &jsonrpc.Request{ID: id, Method: "initialize", Params: params}); err != nil {
		return nil, err
	}
	for {
		msg, err := conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		resp, ok := msg.(*jsonrpc.Response)
		if !ok || resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		if err := conn.Write(ctx, &jsonrpc.Request{Method: "notifications/initialized", Params: json.RawMessage(`{}`)}); err != nil {
			return nil, err
		}
		return resp.Result, nil
	}
}

// drop gives a session up. What was running on it is repeated or answered.
func (b *bridge) drop(s *bridgeSession) {
	b.mu.Lock()
	if s.lost {
		b.mu.Unlock()
		return
	}
	s.lost = true
	if b.session == s {
		b.session = nil
	}
	var running []*bridgeCall
	for _, call := range b.calls {
		if call.sentOn == s {
			call.sentOn = nil
			call.attempt++
			running = append(running, call)
		}
	}
	var asked []string
	for key, ask := range b.asks {
		if ask.session == s {
			delete(b.asks, key)
			asked = append(asked, key)
		}
	}
	b.mu.Unlock()

	go func() { _ = s.conn.Close() }()
	if b.ctx.Err() != nil {
		return
	}
	for _, key := range asked {
		// Close a question the agent may still be showing.
		b.cancelAsk(key, "Memo restarted")
	}
	for _, call := range running {
		b.interrupted(call)
	}
}

// readMemo passes on what Memo sends until the session ends.
func (b *bridge) readMemo(s *bridgeSession) {
	for {
		msg, err := s.conn.Read(b.ctx)
		if err != nil {
			b.drop(s)
			return
		}
		switch msg := msg.(type) {
		case *jsonrpc.Response:
			b.answered(msg)
		case *jsonrpc.Request:
			b.askAgent(s, msg)
		}
	}
}

func (b *bridge) answered(resp *jsonrpc.Response) {
	b.mu.Lock()
	call := b.calls[resp.ID]
	if call == nil {
		b.mu.Unlock()
		return
	}
	var wire *jsonrpc.Error
	if resp.Error != nil && !errors.As(resp.Error, &wire) {
		// Not Memo's answer: the SDK reports that the stream it was
		// waiting on ended without one.
		call.sentOn = nil
		call.attempt++
		b.mu.Unlock()
		b.interrupted(call)
		return
	}
	if sc, ok := systemCall(call.req, resp); ok && b.cfg.RunSystem != nil {
		// Memo is done with it: a lost session must not end or repeat it.
		call.sentOn = nil
		call.attempt++
		b.mu.Unlock()
		go b.runSystemCall(call, sc)
		return
	}
	delete(b.calls, resp.ID)
	if call.req.Method == "tools/list" && resp.Error == nil {
		b.learnReadOnly(resp.Result)
	}
	b.mu.Unlock()
	b.toAgent(resp)
}

// learnReadOnly remembers which tools Memo marks read-only. Called with mu.
func (b *bridge) learnReadOnly(result json.RawMessage) {
	var list struct {
		Tools []struct {
			Name        string `json:"name"`
			Annotations struct {
				ReadOnlyHint bool `json:"readOnlyHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if json.Unmarshal(result, &list) != nil {
		return
	}
	for _, t := range list.Tools {
		b.readOnly[t.Name] = t.Annotations.ReadOnlyHint
	}
}

// askAgent passes on a request or notification from Memo.
func (b *bridge) askAgent(s *bridgeSession, req *jsonrpc.Request) {
	if !req.IsCall() {
		if req.Method == "notifications/cancelled" {
			if id, ok := cancelledID(req.Params); ok {
				b.takeBackAsk(s, id)
			}
			return
		}
		b.toAgent(req)
		return
	}
	b.mu.Lock()
	b.nextAsk++
	key := fmt.Sprintf("memo-%d", b.nextAsk)
	b.asks[key] = bridgeAsk{session: s, id: req.ID}
	b.mu.Unlock()
	id, err := jsonrpc.MakeID(key)
	if err != nil {
		return
	}
	b.toAgent(&jsonrpc.Request{ID: id, Method: req.Method, Params: req.Params})
}

func (b *bridge) takeBackAsk(s *bridgeSession, id jsonrpc.ID) {
	b.mu.Lock()
	found := ""
	for key, ask := range b.asks {
		if ask.session == s && ask.id == id {
			delete(b.asks, key)
			found = key
			break
		}
	}
	b.mu.Unlock()
	if found != "" {
		b.cancelAsk(found, "no longer needed")
	}
}

func (b *bridge) cancelAsk(key, reason string) {
	params, _ := json.Marshal(map[string]string{"requestId": key, "reason": reason})
	b.toAgent(&jsonrpc.Request{Method: "notifications/cancelled", Params: params})
}

// ── what went wrong ──────────────────────────────────────────────────────

// notDelivered: Memo has certainly not started on the request — nothing was
// listening, or it did not know the session.
func notDelivered(err error) bool {
	if errors.Is(err, mcp.ErrSessionMissing) {
		return true
	}
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// refusedByMemo: Memo runs and says no, so waiting does not help. The SDK
// keeps only the status text of an HTTP error.
func refusedByMemo(err error) bool {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable} {
		if strings.Contains(err.Error(), http.StatusText(status)) {
			return true
		}
	}
	return false
}

// explainBridgeError says what the user can do, in words an agent can pass
// on.
func explainBridgeError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, http.StatusText(http.StatusServiceUnavailable)):
		return "Memo's MCP server is turned off. The user can turn it on in Memo (Developer > Connect your agents) or with `memo mcp enable`; then call again."
	case strings.Contains(msg, http.StatusText(http.StatusUnauthorized)), strings.Contains(msg, http.StatusText(http.StatusForbidden)):
		return "Memo does not accept this connection: its client was deleted in Memo or the token is wrong. The user can connect this agent again in Memo (Developer > Connect your agents) or with `memo mcp install`."
	}
	return "Memo is not reachable yet (" + msg + "). Try again in a few seconds; if it stays like this, ask the user to open Memo."
}
