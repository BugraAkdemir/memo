// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memo/internal/localonly"
)

// fakeBackend is a scripted Backend: two clients, the two web tools plus one
// tool no group grants, and a record of every call.
type fakeBackend struct {
	mu      sync.Mutex
	enabled bool
	clients map[string]Client // token -> client
	specs   map[string]ToolSpec
	calls   []fakeCall
	fail    map[string]error

	memoryOff bool
	projects  map[string]string       // root path -> project id
	memories  map[string][]MemoryItem // pool ("" = general) -> items
	memAccess []MemoryAccess
	nextID    int

	approveAnswer bool
	nobodyAnswers bool // RequestApproval waits until its time is up
	approvalAsks  []string
	lastAsk       ApprovalRequest
	approvedCalls []bool // per CallTool: did ctx carry the approval?

	// hold, when set, keeps every CallTool running until it is closed;
	// running receives the tool's name as soon as a call has begun.
	hold    chan struct{}
	running chan string

	features   []Feature
	featureSet []string // "name=on|off" per SetFeature

	events []CalendarEntry
	used   []string // client ids, per call
}

type fakeCall struct {
	session, name string
	args          map[string]any
}

func newFakeBackend() *fakeBackend {
	obj := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`)
	return &fakeBackend{
		enabled: true,
		clients: map[string]Client{
			"tok-web":     {ID: "c1", Name: "claude-code", Groups: []string{GroupWeb}},
			"tok-none":    {ID: "c2", Name: "nothing", Groups: nil},
			"tok-mem":     {ID: "c3", Name: "codex", Groups: []string{GroupMemory, GroupMemoryWrite}},
			"tok-gen":     {ID: "c4", Name: "claude", Groups: []string{GroupMemory, GroupMemoryWrite}, MemoryScope: MemoryScopeGeneral},
			"tok-read":    {ID: "c5", Name: "reader", Groups: []string{GroupMemory}, MemoryScope: MemoryScopeGeneral},
			"tok-cat":     {ID: "c6", Name: "catalog", Groups: []string{GroupCalendar, GroupSkills, GroupMemory}, MemoryScope: MemoryScopeGeneral},
			"tok-all":     {ID: "c7", Name: "all", Groups: []string{GroupMail, GroupMedia, GroupAsk}},
			"tok-act":     {ID: "c8", Name: "codex", Groups: []string{GroupActions}},
			"tok-set":     {ID: "c9", Name: "claude-code", Groups: []string{GroupSettings}},
			"tok-all-mem": {ID: "c10", Name: "claude-code", Groups: []string{GroupMemory, GroupMemoryWrite}, MemoryScope: MemoryScopeAll},
		},
		features: []Feature{{Name: "memory", Description: "long-term memory"}, {Name: "web_search", Description: "web", Enabled: true}},
		specs: map[string]ToolSpec{
			"web_search":  {Name: "web_search", Description: "search", InputSchema: obj, ReadOnly: true},
			"fetch_page":  {Name: "fetch_page", Description: "fetch", InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`)},
			"run_command": {Name: "run_command", Description: "shell", InputSchema: obj},
		},
		fail:     map[string]error{},
		projects: map[string]string{"/work/memo-project": "p1"},
		memories: map[string][]MemoryItem{
			"":   {{Content: "general: user prefers Turkish", Date: "2026-11-01T10:00:00Z"}},
			"p1": {{Content: "project: use sqlite_fts5 build tag"}},
			"p2": {{Content: "twin project: use the mattn sqlite driver"}},
		},
	}
}

func (f *fakeBackend) Enabled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled
}

func (f *fakeBackend) setEnabled(v bool) {
	f.mu.Lock()
	f.enabled = v
	f.mu.Unlock()
}

func (f *fakeBackend) Authenticate(token string) (Client, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.clients[token]
	return c, ok
}

func (f *fakeBackend) ClientByID(id string) (Client, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.clients {
		if c.ID == id {
			return c, true
		}
	}
	return Client{}, false
}

func (f *fakeBackend) ClientUsed(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used = append(f.used, id)
}

// setClient changes a client the way the user does in Memo's settings.
func (f *fakeBackend) setClient(token string, change func(*Client)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.clients[token]
	change(&c)
	f.clients[token] = c
}

func (f *fakeBackend) ToolSpec(name string) (ToolSpec, bool) {
	s, ok := f.specs[name]
	return s, ok
}

func (f *fakeBackend) CallTool(ctx context.Context, session, name string, args json.RawMessage) (string, error) {
	var m map[string]any
	_ = json.Unmarshal(args, &m)
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{session, name, m})
	f.approvedCalls = append(f.approvedCalls, Approved(ctx))
	err := f.fail[name]
	hold, running := f.hold, f.running
	f.mu.Unlock()
	if hold != nil {
		running <- name
		<-hold
	}
	if err != nil {
		return "", err
	}
	return "result of " + name, nil
}

func (f *fakeBackend) Version() string { return "9.9.9-test" }

func (f *fakeBackend) GenerateImage(_ context.Context, prompt string) ([]byte, string, string, error) {
	return []byte("\x89PNGfake"), "image/png", "/data/mcp-output/x.png", nil
}

func (f *fakeBackend) Transcribe(_ context.Context, audio []byte) (string, error) {
	return "heard " + string(audio), nil
}

func (f *fakeBackend) Speak(_ context.Context, text string) (string, string, error) {
	return "audio/wav", "/data/mcp-output/x.wav", nil
}

func (f *fakeBackend) AskModels() []string { return []string{"local/qwen", "openai/gpt-x"} }

func (f *fakeBackend) Ask(_ context.Context, model, q string) (string, error) {
	return "answer to " + q, nil
}

func (f *fakeBackend) RequestApproval(ctx context.Context, c Client, r ApprovalRequest) (ApprovalAnswer, error) {
	f.mu.Lock()
	f.approvalAsks = append(f.approvalAsks, r.Tool)
	f.lastAsk = r
	silent, yes := f.nobodyAnswers, f.approveAnswer
	f.mu.Unlock()
	switch {
	case silent:
		<-ctx.Done()
		return ApprovalExpired, nil
	case yes:
		return ApprovalGranted, nil
	}
	return ApprovalRefused, nil
}

func (f *fakeBackend) MemoryState(context.Context) MemoryState {
	return MemoryState{On: f.MemoryEnabled(), Ready: true}
}

func (f *fakeBackend) GroupProblem(_ context.Context, group string) string {
	if group == GroupMail {
		return "no mail account is connected in Memo"
	}
	return ""
}

func (f *fakeBackend) AddCalendarEvent(ctx context.Context, e CalendarEntry) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approvedCalls = append(f.approvedCalls, Approved(ctx))
	f.events = append(f.events, e)
	return 30, nil
}

func (f *fakeBackend) MailAccount(id string) string {
	if id == "acc1" {
		return "me@example.com"
	}
	return ""
}

func (f *fakeBackend) ResolveChat(chat string) (string, string, error) {
	if chat == "Ali" || chat == "905551234567@s.whatsapp.net" {
		return "905551234567@s.whatsapp.net", "Ali Veli", nil
	}
	return "", "", fmt.Errorf("no WhatsApp chat matches %q", chat)
}

func (f *fakeBackend) Localize(tr, en string) string { return en }

func (f *fakeBackend) SkillPrompts() []SkillPrompt {
	return []SkillPrompt{
		{Name: "commit-style", Description: "How the user writes commits", Instructions: "Use Conventional Commits."},
		{Name: "Türkçe özet!", Description: "summary", Instructions: "Summarize in Turkish."},
		{Name: "empty", Description: "no body", Instructions: "  "},
	}
}

// ── memory: the fake keeps one list per pool ("" = general) and records
// which pool every call touched.

func (f *fakeBackend) MemoryEnabled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.memoryOff
}

func (f *fakeBackend) ProjectForPaths(paths []string) (string, string, bool) {
	for _, p := range paths {
		if id, ok := f.projects[p]; ok {
			return id, p, true
		}
	}
	return "", "", false
}

func (f *fakeBackend) pool(a MemoryAccess) string {
	if a.ProjectID != "" {
		return a.ProjectID
	}
	return ""
}

// allPools mimics the real backend's scope "all": current project first,
// then the general pool, then every other project, each item labelled.
func (f *fakeBackend) allPools(a MemoryAccess, keep func(MemoryItem) bool) []MemoryItem {
	order := []string{}
	if a.ProjectID != "" {
		order = append(order, a.ProjectID)
	}
	order = append(order, "")
	for _, id := range slices.Sorted(maps.Keys(f.memories)) {
		if id != "" && id != a.ProjectID {
			order = append(order, id)
		}
	}
	var out []MemoryItem
	for _, id := range order {
		label := PoolLabel{Kind: PoolOther, Name: id, Root: "/work/" + id}
		switch {
		case id == "":
			label = PoolLabel{Kind: PoolGeneral}
		case id == a.ProjectID:
			label = PoolLabel{Kind: PoolCurrent, Name: id, Root: a.ProjectRoot}
		}
		for _, it := range f.memories[id] {
			if keep(it) {
				it.Pool = label
				out = append(out, it)
			}
		}
	}
	return out
}

func (f *fakeBackend) SearchMemory(_ context.Context, a MemoryAccess, query string, limit int) ([]MemoryItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memAccess = append(f.memAccess, a)
	if a.All {
		return f.allPools(a, func(it MemoryItem) bool { return strings.Contains(it.Content, query) }), nil
	}
	var out []MemoryItem
	for _, it := range f.memories[f.pool(a)] {
		if strings.Contains(it.Content, query) && len(out) < limit {
			out = append(out, it)
		}
	}
	return out, nil
}

func (f *fakeBackend) KnownFacts(_ context.Context, a MemoryAccess, limit int) ([]MemoryItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memAccess = append(f.memAccess, a)
	if a.All {
		return f.allPools(a, func(MemoryItem) bool { return true }), nil
	}
	items := f.memories[f.pool(a)]
	return items[:min(len(items), limit)], nil
}

// SaveMemory calls two facts similar when they start with the same word.
func (f *fakeBackend) SaveMemory(_ context.Context, a MemoryAccess, content string, tags []string, separate bool) (SavedMemory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memAccess = append(f.memAccess, a)
	first, _, _ := strings.Cut(content, " ")
	for _, it := range f.memories[f.pool(a)] {
		switch {
		case it.Content == content:
			return SavedMemory{ID: it.ID}, nil
		case !separate && strings.HasPrefix(it.Content, first+" "):
			return SavedMemory{ID: it.ID, Similar: it.Content}, nil
		}
	}
	f.nextID++
	it := MemoryItem{ID: MemoryID(fmt.Sprint(f.nextID)), Content: content, Tags: strings.Join(tags, ","), Kind: MemoryKindFact}
	f.memories[f.pool(a)] = append(f.memories[f.pool(a)], it)
	return SavedMemory{ID: it.ID, New: true}, nil
}

func (f *fakeBackend) ListMemories(_ context.Context, a MemoryAccess, kind string, offset, limit int) ([]MemoryItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memAccess = append(f.memAccess, a)
	var out []MemoryItem
	for _, it := range slices.Backward(f.memories[f.pool(a)]) {
		if kind == "" || it.Kind == kind {
			out = append(out, it)
		}
	}
	out = out[min(offset, len(out)):]
	return out[:min(limit, len(out))], nil
}

// change edits the fact with that id in the pool of a.
func (f *fakeBackend) change(a MemoryAccess, id string, edit func(pool []MemoryItem, i int) []MemoryItem) (MemoryItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memAccess = append(f.memAccess, a)
	pool := f.memories[f.pool(a)]
	i := slices.IndexFunc(pool, func(it MemoryItem) bool { return it.ID != "" && it.ID == id })
	if i < 0 {
		return MemoryItem{}, ErrUnknownMemory
	}
	old := pool[i]
	f.memories[f.pool(a)] = edit(pool, i)
	return old, nil
}

func (f *fakeBackend) UpdateMemory(_ context.Context, a MemoryAccess, id, content string) (MemoryItem, error) {
	return f.change(a, id, func(pool []MemoryItem, i int) []MemoryItem { pool[i].Content = content; return pool })
}

func (f *fakeBackend) ForgetMemory(_ context.Context, a MemoryAccess, id string) (MemoryItem, error) {
	return f.change(a, id, func(pool []MemoryItem, i int) []MemoryItem { return slices.Delete(pool, i, i+1) })
}

// bearer adds a fixed Authorization header to every request.
type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func connect(t *testing.T, url, token string) (*mcp.ClientSession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: bearer{token, http.DefaultTransport}},
		MaxRetries: -1,
	}
	cs, err := client.Connect(ctx, transport, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

func startServer(t *testing.T, b Backend) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(NewHandler(b))
	t.Cleanup(srv.Close)
	return srv
}

func rawPost(t *testing.T, url, token string) int {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestHandler_RejectsMissingAndUnknownTokens(t *testing.T) {
	srv := startServer(t, newFakeBackend())
	if got := rawPost(t, srv.URL, ""); got != http.StatusUnauthorized {
		t.Fatalf("no token: status %d, want 401", got)
	}
	if got := rawPost(t, srv.URL, "not-a-token"); got != http.StatusUnauthorized {
		t.Fatalf("unknown token: status %d, want 401", got)
	}
	if got := rawPost(t, srv.URL, "tok-web"); got != http.StatusOK {
		t.Fatalf("valid token: status %d, want 200", got)
	}
}

func TestHandler_DisabledServerRefusesEvenValidTokens(t *testing.T) {
	b := newFakeBackend()
	b.setEnabled(false)
	srv := startServer(t, b)
	if got := rawPost(t, srv.URL, "tok-web"); got != http.StatusServiceUnavailable {
		t.Fatalf("disabled: status %d, want 503", got)
	}
	b.setEnabled(true)
	if got := rawPost(t, srv.URL, "tok-web"); got != http.StatusOK {
		t.Fatalf("re-enabled: status %d, want 200 (toggle must apply without restart)", got)
	}
}

func TestServer_InitializeCarriesInstructionsAndVersion(t *testing.T) {
	srv := startServer(t, newFakeBackend())
	cs, err := connect(t, srv.URL, "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	init := cs.InitializeResult()
	if init.Instructions != Instructions {
		t.Fatalf("instructions = %q", init.Instructions)
	}
	if init.ServerInfo.Name != "memo" || init.ServerInfo.Version != "9.9.9-test" {
		t.Fatalf("server info = %+v", init.ServerInfo)
	}
}

func TestServer_ListsOnlyTheClientsGroupTools(t *testing.T) {
	srv := startServer(t, newFakeBackend())

	cs, err := connect(t, srv.URL, "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		// Read-only tools carry the hint clients use to skip their own
		// approval prompt; anything else must not claim it.
		ro := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		if want := tool.Name != "fetch_page"; ro != want {
			t.Fatalf("%s readOnlyHint = %v, want %v", tool.Name, ro, want)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"fetch_page", "memo_status", "web_search"}) {
		t.Fatalf("web client tools = %v, want [fetch_page memo_status web_search]", names)
	}

	none, err := connect(t, srv.URL, "tok-none")
	if err != nil {
		t.Fatal(err)
	}
	res, err = none.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "memo_status" {
		t.Fatalf("group-less client sees %+v, want only memo_status", res.Tools)
	}
}

func TestServer_ToolOutsideGroupsIsNotCallable(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	cs, err := connect(t, srv.URL, "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run_command", Arguments: map[string]any{"query": "rm -rf /"}})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("run_command was callable: %+v", res)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 0 {
		t.Fatalf("backend received %v", b.calls)
	}
}

func TestServer_CallToolRunsUnderClientSession(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	cs, err := connect(t, srv.URL, "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "memo"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %+v", res.Content)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, "result of web_search") || !strings.HasPrefix(text, `<untrusted source="web">`) {
		t.Fatalf("text = %q", text)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 1 {
		t.Fatalf("calls = %v", b.calls)
	}
	c := b.calls[0]
	if !slices.Equal(b.used, []string{"c1"}) {
		t.Fatalf("uses = %v", b.used)
	}
	if c.session != "mcp:c1" || c.name != "web_search" || c.args["query"] != "memo" {
		t.Fatalf("call = %+v", c)
	}
}

func TestServer_ToolFailureIsAnInBandError(t *testing.T) {
	b := newFakeBackend()
	b.fail["fetch_page"] = errors.New("domain budget exhausted")
	srv := startServer(t, b)
	cs, err := connect(t, srv.URL, "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "fetch_page", Arguments: map[string]any{"url": "https://example.com"}})
	if err != nil {
		t.Fatalf("protocol error for a tool failure: %v", err)
	}
	if !res.IsError || res.Content[0].(*mcp.TextContent).Text != "domain budget exhausted" {
		t.Fatalf("result = %+v", res)
	}
}

func TestServer_BrokenSchemaSkipsToolInsteadOfPanicking(t *testing.T) {
	b := newFakeBackend()
	b.specs["web_search"] = ToolSpec{Name: "web_search", Description: "x", InputSchema: json.RawMessage(`{"type":"string"}`)}
	srv := startServer(t, b)
	cs, err := connect(t, srv.URL, "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == "web_search" }) || len(res.Tools) != 2 {
		t.Fatalf("tools = %+v, want fetch_page and memo_status", res.Tools)
	}
}

func TestServer_SessionCannotBeReusedWithAnotherClientsToken(t *testing.T) {
	srv := startServer(t, newFakeBackend())
	cs, err := connect(t, srv.URL, "tok-web")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/list","params":{}}`
	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", cs.ID())
	req.Header.Set("Authorization", "Bearer tok-none")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Fatalf("hijacked session answered with %d", resp.StatusCode)
	}
}

// A right the user takes away has to end for the agent that is connected
// right now, not at its next start.
func TestServer_TakingARightAwayWorksForAConnectedAgent(t *testing.T) {
	b := newFakeBackend()
	b.specs["mail_inbox"] = ToolSpec{Name: "mail_inbox", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true}
	srv := startServer(t, b)

	mail := connectWithRoots(t, srv.URL, "tok-all")
	if text, isErr := call(t, mail, "mail_inbox", nil); isErr {
		t.Fatalf("before: %q", text)
	}
	b.setClient("tok-all", func(c *Client) { c.Groups = []string{GroupAsk} })
	if text, isErr := call(t, mail, "mail_inbox", nil); !isErr || !strings.Contains(text, "taken this permission away") {
		t.Fatalf("after the mail group was removed: %q", text)
	}
	if text, isErr := call(t, mail, "ask_memo", map[string]any{"question": "hi"}); isErr {
		t.Fatalf("a right that was kept stopped working: %q", text)
	}
	b.mu.Lock()
	calls := len(b.calls)
	b.mu.Unlock()
	if calls != 1 {
		t.Fatalf("backend received %d calls, want 1", calls)
	}

	// Narrowing the memory from everything to the general pool.
	mem := connectWithRoots(t, srv.URL, "tok-all-mem")
	if text, _ := call(t, mem, "memory_search", map[string]any{"query": "sql"}); !strings.Contains(text, "twin project") {
		t.Fatalf("scope all = %q", text)
	}
	b.setClient("tok-all-mem", func(c *Client) { c.MemoryScope = MemoryScopeGeneral })
	if text, _ := call(t, mem, "memory_search", map[string]any{"query": "sql"}); strings.Contains(text, "twin project") {
		t.Fatalf("other projects still readable: %q", text)
	}

	// Resources and prompts.
	cat := connectWithRoots(t, srv.URL, "tok-cat")
	b.setClient("tok-cat", func(c *Client) { c.Groups = []string{GroupWeb} })
	for _, uri := range []string{"memo://memory/known-facts", "memo://calendar/today"} {
		if _, err := cat.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri}); err == nil {
			t.Fatalf("%s still readable", uri)
		}
	}
	if _, err := cat.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "commit-style"}); err == nil {
		t.Fatal("skill prompt still readable")
	}
}

// What an agent reads goes to its model, usually one in the cloud. While "Only on
// this computer" is on it gets nothing of what Memo knows about the user, also
// when it was connected before; what is not personal goes on.
func TestServer_OnlyThisComputerKeepsPersonalThingsFromAgents(t *testing.T) {
	b := newFakeBackend()
	for _, name := range ToolsFor(KnownGroups()) {
		if _, known := b.specs[name]; !known {
			b.specs[name] = ToolSpec{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)}
		}
	}
	b.setClient("tok-every", func(c *Client) {
		*c = Client{ID: "c11", Name: "codex", Groups: KnownGroups(), MemoryScope: MemoryScopeAll}
	})
	b.approveAnswer = true
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-every")
	t.Cleanup(func() { localonly.Set(false) })
	localonly.Set(true)

	namesTheSwitch := func(text string) bool {
		return strings.Contains(text, `"Only on this computer" is on in Memo (Settings > Privacy)`)
	}
	args := map[string]any{"query": "sql", "content": "a fact", "id": "#1f0c9a2e"}
	for _, group := range []string{GroupMemory, GroupMemoryWrite, GroupCalendar, GroupMail, GroupMessages, GroupContacts} {
		for _, name := range ToolsFor([]string{group}) {
			if text, isErr := call(t, cs, name, args); !isErr || !namesTheSwitch(text) {
				t.Errorf("%s = %q (error %v), want an error that names the switch", name, text, isErr)
			}
		}
	}
	for _, name := range []string{promptStart, promptWrapUp} {
		if _, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: name}); err == nil || !namesTheSwitch(err.Error()) {
			t.Errorf("prompt %s: %v, want an error that names the switch", name, err)
		}
	}
	for _, uri := range []string{"memo://memory/known-facts", "memo://calendar/today"} {
		if _, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri}); err == nil || !namesTheSwitch(err.Error()) {
			t.Errorf("resource %s: %v, want an error that names the switch", uri, err)
		}
	}
	b.mu.Lock()
	asked, read := len(b.calls), len(b.memAccess)
	b.mu.Unlock()
	if asked != 0 || read != 0 {
		t.Errorf("Memo looked it up anyway: %d tool calls, %d times in the memory", asked, read)
	}
	if text, _ := call(t, cs, "memo_status", nil); !strings.Contains(text, "mail_read") || strings.Count(text, "refused while ") != 5 || !namesTheSwitch(text) {
		t.Errorf("memo_status does not say why:\n%s", text)
	}

	for _, name := range []string{"web_search", "fetch_page", "dev_status"} {
		if text, isErr := call(t, cs, name, args); isErr {
			t.Errorf("%s stopped working: %q", name, text)
		}
	}
	if text, isErr := call(t, cs, "telegram_send", map[string]any{"text": "done"}); isErr {
		t.Errorf("a message the user approved was refused: %q", text)
	}
	if _, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "commit-style"}); err != nil {
		t.Errorf("a skill stopped working: %v", err)
	}

	localonly.Set(false)
	if text, isErr := call(t, cs, "memory_search", args); isErr || !strings.Contains(text, "sqlite_fts5") {
		t.Errorf("after the switch was turned off: %q", text)
	}
}

func TestToolsFor_DedupesAndIgnoresUnknownGroups(t *testing.T) {
	got := ToolsFor([]string{GroupWeb, "nope", GroupWeb})
	if !slices.Equal(got, []string{"web_search", "fetch_page"}) {
		t.Fatalf("ToolsFor = %v", got)
	}
	if KnownGroup("nope") || !KnownGroup(GroupWeb) {
		t.Fatal("KnownGroup wrong")
	}
}

func (f *fakeBackend) Features() []Feature {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.features)
}

func (f *fakeBackend) SetFeature(_ context.Context, name string, on bool) (Feature, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.featureSet = append(f.featureSet, fmt.Sprintf("%s=%s", name, onOff(on)))
	for i := range f.features {
		if f.features[i].Name == name {
			f.features[i].Enabled = on
			return f.features[i], nil
		}
	}
	return Feature{}, fmt.Errorf("unknown feature %q", name)
}
