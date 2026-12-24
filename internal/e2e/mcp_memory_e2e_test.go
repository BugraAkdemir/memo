// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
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

// mcpCall tries again while the memory is still being opened: that happens in
// the background at the start, and the answer tells an agent to do the same.
func mcpCall(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, "memory is not ready yet") || time.Now().After(deadline) {
			return text, res.IsError
		}
	}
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

	// The default client reads the general memory outside projects (no
	// scope ever refuses) but only its project's memory inside one.
	dcs := mcpConnectWithRoots(t, mcpURL, deflt, plain)
	if text, isErr := mcpCall(t, dcs, "memory_search", map[string]any{"query": "Helixeditor"}); isErr || !strings.Contains(text, "Helixeditor") {
		t.Fatalf("default client outside projects = %q", text)
	}
	dpcs := mcpConnectWithRoots(t, mcpURL, deflt, proj)
	if text, _ := mcpCall(t, dpcs, "memory_search", map[string]any{"query": "pnpmonly"}); !strings.Contains(text, "pnpmonly") {
		t.Fatalf("default client inside project = %q", text)
	}

	// Correcting and removing a saved fact by its id, with the memory notes
	// running next to it as in the real app.
	text, _ = mcpCall(t, cs, "memory_search", map[string]any{"query": "Helixeditor"})
	id := regexp.MustCompile(`#[0-9a-f]{8}`).FindString(text)
	if id == "" || !strings.Contains(text, "saved in this folder") {
		t.Fatalf("no id or origin in %q", text)
	}
	if text, isErr := mcpCall(t, pcs, "memory_forget", map[string]any{"id": id}); !isErr {
		t.Fatalf("general fact removed from inside a project: %q", text)
	}
	if text, isErr := mcpCall(t, cs, "memory_update", map[string]any{"id": id, "content": "The user's favourite editor is Zededitor"}); isErr {
		t.Fatalf("update: %s", text)
	}
	if text, _ := mcpCall(t, cs, "memory_list", nil); !strings.Contains(text, "Zededitor") || strings.Contains(text, "Helixeditor") {
		t.Fatalf("after the update = %q", text)
	}
	if text, isErr := mcpCall(t, cs, "memory_forget", map[string]any{"id": id}); isErr {
		t.Fatalf("forget: %s", text)
	}
	if text, _ := mcpCall(t, cs, "memory_search", map[string]any{"query": "Zededitor"}); strings.Contains(text, "Zededitor") {
		t.Fatalf("after forgetting = %q", text)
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

// TestMCPServer_AskMemoNeverCarriesMemory: ask_memo goes to the user's real
// provider, but unlike the Dev Gateway it must never add the general memory
// — even with the gateway's use_memory switch on — or a client confined to
// a project (or to no memory at all) could read it through the model.
// Mail output, from the same opt-in batch, arrives fenced as untrusted.
func TestMCPServer_AskMemoNeverCarriesMemory(t *testing.T) {
	h := NewHarness(t)
	var raws []string
	var mu sync.Mutex
	h.Fake.Script = func(_ int, req FakeChatRequest) FakeChatResponse {
		mu.Lock()
		raws = append(raws, string(req.Raw))
		mu.Unlock()
		return FakeChatResponse{Text: "four"}
	}
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := h.App.SaveExplicitMemory("The secret codename is BLUEHERON", "x"); err != nil {
		t.Fatal(err)
	}
	if err := h.App.SetDevGatewayConfig(false, true, ""); err != nil {
		t.Fatal(err)
	}
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	tok := h.createMCPClient(t, map[string]any{"name": "asker", "groups": []string{"ask", "mail"}})
	cs := mcpConnectWithRoots(t, h.BaseURL+"/mcp", tok)

	text, isErr := mcpCall(t, cs, "ask_memo", map[string]any{"question": "What is the secret codename?", "model": "custom/fake-model"})
	if isErr || !strings.Contains(text, "four") || !strings.HasPrefix(text, "[custom/fake-model]") {
		t.Fatalf("ask_memo = %q", text)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(raws) == 0 {
		t.Fatal("provider never called")
	}
	for _, r := range raws {
		if strings.Contains(r, "BLUEHERON") {
			t.Fatalf("general memory reached the provider: %s", r)
		}
	}

	if text, _ := mcpCall(t, cs, "mail_accounts", map[string]any{}); !strings.HasPrefix(text, `<untrusted source="mail">`) {
		t.Fatalf("mail_accounts not fenced: %q", text)
	}
}

// TestMCPServer_ActionsWaitForApprovalInMemo: a write tool from the actions
// group waits in Memo's approval queue — even with Memo's own automatic
// permission switched on — and runs only once the user answers.
func TestMCPServer_ActionsWaitForApprovalInMemo(t *testing.T) {
	h := NewHarness(t)
	h.SetAutoPermission(true) // must not let MCP calls through
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	tok := h.createMCPClient(t, map[string]any{"name": "codex", "groups": []string{"actions"}})
	cs := mcpConnectWithRoots(t, h.BaseURL+"/mcp", tok)

	answer := func(approve bool) <-chan string {
		done := make(chan string, 1)
		go func() {
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				var list struct {
					Approvals []struct {
						ID      string `json:"id"`
						Tool    string `json:"tool"`
						Message string `json:"message"`
					} `json:"approvals"`
				}
				r := h.getJSON("/api/mcp/approvals")
				_ = json.NewDecoder(r.Body).Decode(&list)
				r.Body.Close()
				if len(list.Approvals) > 0 {
					ap := list.Approvals[0]
					rr := h.postJSON("/api/mcp/approvals/"+ap.ID, map[string]any{"approve": approve})
					rr.Body.Close()
					done <- ap.Tool + "|" + ap.Message
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
			done <- ""
		}()
		return done
	}

	draft := map[string]any{"account_id": "nope", "to": []string{"x@example.com"}, "subject": "s", "body": "b"}

	seen := answer(false)
	text, isErr := mcpCall(t, cs, "mail_save_draft", draft)
	if got := <-seen; !strings.HasPrefix(got, "mail_save_draft|") || !strings.Contains(got, "x@example.com") {
		t.Fatalf("approval queue showed %q", got)
	}
	if !isErr || !strings.Contains(text, "did not approve") {
		t.Fatalf("denied = %q", text)
	}

	seen = answer(true)
	text, isErr = mcpCall(t, cs, "mail_save_draft", draft)
	if got := <-seen; got == "" {
		t.Fatal("second call did not wait for approval")
	}
	// Approved: it reached the real mail tool, which fails only because
	// the account does not exist.
	if strings.Contains(text, "did not approve") || strings.Contains(text, "approval") || !strings.Contains(text, "nope") {
		t.Fatalf("approved call = %q (err=%v)", text, isErr)
	}
	t.Logf("approved call reached the mail tool: %s", text)

	seen = answer(true)
	text, isErr = mcpCall(t, cs, "add_calendar_event", map[string]any{"title": "Review the PR", "start": "2027-01-08T10:00"})
	if got := <-seen; isErr || !strings.HasPrefix(got, "add_calendar_event|") || !strings.Contains(got, "2027-01-08 10:00") {
		t.Fatalf("event = %q, question %q", text, got)
	}
	from := time.Date(2027, 1, 8, 0, 0, 0, 0, time.Local)
	events, err := h.App.ListCalendarEvents(from, from.AddDate(0, 0, 1))
	if err != nil || len(events) != 1 || events[0].Title != "Review the PR" {
		t.Fatalf("calendar = %+v, %v", events, err)
	}
}

// TestMCPServer_AllScopeLabelsProjectsApart is the "two near-identical
// projects" case: with memory scope all the agent reads every pool, and a
// note from the twin project comes back labelled as another project, never
// mixed into the current one.
func TestMCPServer_AllScopeLabelsProjectsApart(t *testing.T) {
	h, home, _ := projectHarness(t)
	mcpURL := h.BaseURL + "/mcp"
	shop := filepath.Join(home, "work", "shop")
	twin := filepath.Join(home, "work", "shop-twin")
	for _, d := range []string{shop, twin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if code := h.postStatus("/api/projects/setup", map[string]string{"path": d}); code != http.StatusOK {
			t.Fatalf("project setup %s: %d", d, code)
		}
	}
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	all := h.createMCPClient(t, map[string]any{"name": "claude", "groups": []string{"memory", "memory_write"}, "memory_scope": "all"})

	if text, isErr := mcpCall(t, mcpConnectWithRoots(t, mcpURL, all, twin), "memory_save", map[string]any{"content": "Databasechoice for this shop: MySQL"}); isErr ||
		!strings.Contains(text, twin) {
		t.Fatalf("twin save = %q", text)
	}
	shopCS := mcpConnectWithRoots(t, mcpURL, all, shop)
	if text, isErr := mcpCall(t, shopCS, "memory_save", map[string]any{"content": "Databasechoice for this shop: Postgres"}); isErr || !strings.Contains(text, shop) {
		t.Fatalf("shop save = %q", text)
	}
	if text, isErr := mcpCall(t, mcpConnectWithRoots(t, mcpURL, all), "memory_save", map[string]any{"content": "Databasechoice in general: whatever the project uses"}); isErr ||
		!strings.HasPrefix(text, "Saved to general memory as #") {
		t.Fatalf("general save = %q", text)
	}

	text, isErr := mcpCall(t, shopCS, "memory_search", map[string]any{"query": "Databasechoice"})
	if isErr {
		t.Fatal(text)
	}
	cur := strings.Index(text, "## This project: shop ("+shop+")")
	gen := strings.Index(text, "## General memory")
	other := strings.Index(text, "## Another project: shop-twin ("+twin+") — NOT the current project")
	if cur < 0 || gen < 0 || other < 0 || !(cur < gen && gen < other) {
		t.Fatalf("sections missing or out of order:\n%s", text)
	}
	// Each fact sits under its own project's heading.
	if p := strings.Index(text, "Postgres"); p < cur || p > gen {
		t.Fatalf("Postgres not under this project:\n%s", text)
	}
	if m := strings.Index(text, "MySQL"); m < other {
		t.Fatalf("MySQL not under the twin project:\n%s", text)
	}
}
