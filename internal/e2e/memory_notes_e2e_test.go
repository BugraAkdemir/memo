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

	"memo/internal/app"
)

func waitUntil(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, what)
}

func fileContains(path, s string) bool {
	data, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(data), s)
}

func knownFact(h *Harness, s string) bool {
	for _, f := range h.App.GetKnownFacts() {
		if strings.Contains(f.Content, s) {
			return true
		}
	}
	return false
}

// TestMemoryNotes_EndToEnd drives the real App: Memo's own saves appear in
// the notes, edits in the notes reach the facts and the MCP search, and a
// project's memory lives in that project's .memo/memory folder.
func TestMemoryNotes_EndToEnd(t *testing.T) {
	h, home, _ := projectHarness(t)
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	notes := app.GeneralMemoryNotesDir()
	facts := filepath.Join(notes, "Facts.md")

	// Memo saves a fact ("remember this"): it appears in the notes.
	if err := h.App.SaveExplicitMemory("My editor is Helix", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "export to the notes", 10*time.Second, func() bool { return fileContains(facts, "- My editor is Helix ^m-") })
	// The hub is written after the notes it links.
	waitUntil(t, "a link to the facts note in the hub", 10*time.Second, func() bool { return fileContains(filepath.Join(notes, "Memory.md"), "[[Facts]]") })

	// The user edits the note: the fact follows within seconds.
	data, _ := os.ReadFile(facts)
	if err := os.WriteFile(facts, []byte(strings.Replace(string(data), "My editor is Helix", "My editor is Zed", 1)+"- I drink tea, not coffee\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "note edit in the facts", 10*time.Second, func() bool { return knownFact(h, "My editor is Zed") && knownFact(h, "I drink tea") })
	if knownFact(h, "Helix") {
		t.Fatal("old text still a known fact")
	}
	waitUntil(t, "id written back for the new line", 10*time.Second, func() bool { return fileContains(facts, "- I drink tea, not coffee ^m-") })

	// The desktop's inline edit goes through the note: same line, new text.
	var uuid string
	for _, f := range h.App.GetKnownFacts() {
		if strings.Contains(f.Content, "Zed") {
			uuid = f.ID
		}
	}
	if err := h.App.UpdatePinnedFact(uuid, "My editor is Neovim", ""); err != nil {
		t.Fatal(err)
	}
	if !fileContains(facts, "- My editor is Neovim ^m-") || fileContains(facts, "Zed") || !knownFact(h, "Neovim") {
		data, _ := os.ReadFile(facts)
		t.Fatalf("inline edit:\n%s", data)
	}

	// A project's memory goes to its own folder, through MCP.
	proj := filepath.Join(home, "work", "shop")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := h.postStatus("/api/projects/setup", map[string]string{"path": proj}); code != http.StatusOK {
		t.Fatalf("project setup: %d", code)
	}
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	token := h.createMCPClient(t, map[string]any{"name": "claude", "groups": []string{"memory", "memory_write"}})
	cs := mcpConnectWithRoots(t, h.BaseURL+"/mcp", token, proj)
	if text, isErr := mcpCall(t, cs, "memory_save", map[string]any{"content": "Deploys only from main"}); isErr {
		t.Fatal(text)
	}
	projNote := filepath.Join(proj, ".memo", "memory", "shop - AI notes.md")
	waitUntil(t, "project export", 10*time.Second, func() bool { return fileContains(projNote, "(ai: ") && fileContains(projNote, "Deploys only from main") })
	if fileContains(facts, "Deploys only from main") {
		t.Fatal("project memory in the general notes")
	}

	// A rule the user types into the project's notes is searchable via MCP.
	rules := filepath.Join(proj, ".memo", "memory", "shop - Rules.md")
	if err := os.WriteFile(rules, []byte("- Never force-push to main #rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "user rule searchable", 10*time.Second, func() bool {
		text, _ := mcpCall(t, cs, "memory_search", map[string]any{"query": "force-push"})
		return strings.Contains(text, "Never force-push to main")
	})

	// Nothing left to sync.
	rep, err := h.App.SyncMemoryNotes(context.Background())
	if err != nil || rep.Changed() {
		t.Fatalf("not settled: %s %v", rep, err)
	}
}

// TestMemoryNotes_RelatedProjectsAreLabelled: a project linked in the
// memory notes comes back as "Related project", an unlinked one as
// "Another project", both apart from the current one.
func TestMemoryNotes_RelatedProjectsAreLabelled(t *testing.T) {
	h, home, _ := projectHarness(t)
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	all := h.createMCPClient(t, map[string]any{"name": "claude", "groups": []string{"memory", "memory_write"}, "memory_scope": "all"})
	dirs := map[string]string{}
	for _, name := range []string{"web", "api", "legacy"} {
		d := filepath.Join(home, "work", name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if code := h.postStatus("/api/projects/setup", map[string]string{"path": d}); code != http.StatusOK {
			t.Fatalf("setup %s: %d", name, code)
		}
		dirs[name] = d
		if text, isErr := mcpCall(t, mcpConnectWithRoots(t, h.BaseURL+"/mcp", all, d), "memory_save",
			map[string]any{"content": "Authprovider of " + name + " is Keycloak"}); isErr {
			t.Fatal(text)
		}
	}
	// The user links web → api in web's hub note.
	hub := filepath.Join(dirs["web"], ".memo", "memory", "web.md")
	waitUntil(t, "web hub", 10*time.Second, func() bool { return fileContains(hub, "memo: hub") })
	data, _ := os.ReadFile(hub)
	if err := os.WriteFile(hub, []byte(strings.Replace(string(data), "related: []", `related: ["[[api]]"]`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}

	text, isErr := mcpCall(t, mcpConnectWithRoots(t, h.BaseURL+"/mcp", all, dirs["web"]), "memory_search", map[string]any{"query": "Authprovider"})
	if isErr {
		t.Fatal(text)
	}
	if !strings.Contains(text, "## This project: web") || !strings.Contains(text, "## Related project: api") ||
		!strings.Contains(text, "## Another project: legacy") {
		t.Fatalf("labels:\n%s", text)
	}
	// From api's side the link counts too.
	text, _ = mcpCall(t, mcpConnectWithRoots(t, h.BaseURL+"/mcp", all, dirs["api"]), "memory_search", map[string]any{"query": "Authprovider"})
	if !strings.Contains(text, "## Related project: web") || !strings.Contains(text, "## Another project: legacy") {
		t.Fatalf("reverse labels:\n%s", text)
	}
}

func TestMemoryNotes_APIListsSyncsAndLinksAVault(t *testing.T) {
	h, _, _ := projectHarness(t)
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := h.App.SaveExplicitMemory("Prefers short answers", "rule"); err != nil {
		t.Fatal(err)
	}
	var pools struct {
		Pools []struct{ Name, Dir string }
	}
	decodeInto(t, h.getJSON("/api/memory/notes"), &pools)
	if len(pools.Pools) == 0 || pools.Pools[0].Dir != app.GeneralMemoryNotesDir() {
		t.Fatalf("pools = %+v", pools)
	}
	var rep map[string]any
	decodeInto(t, h.postJSON("/api/memory/notes/sync", map[string]any{}), &rep)
	if rep == nil {
		t.Fatal("no sync report")
	}
	vault := t.TempDir()
	var links struct {
		Links []struct{ Pool, Link, Status string }
	}
	decodeInto(t, h.postJSON("/api/memory/notes/vault", map[string]string{"vault": vault}), &links)
	if len(links.Links) == 0 || links.Links[0].Status != "created" {
		t.Fatalf("links = %+v", links)
	}
	if !fileContains(filepath.Join(links.Links[0].Link, "Rules.md"), "Prefers short answers #rule") {
		t.Fatal("note not reachable through the vault link")
	}
	if code := h.postStatus("/api/memory/notes/vault", map[string]string{"vault": "relative"}); code != http.StatusBadRequest {
		t.Fatalf("relative vault: %d", code)
	}
}

func TestMemoryNotes_MCPSourcesAndRulesLandInTheirNotes(t *testing.T) {
	h, home, _ := projectHarness(t)
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "work", "memo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := h.postStatus("/api/projects/setup", map[string]string{"path": proj}); code != http.StatusOK {
		t.Fatalf("setup: %d", code)
	}
	resp := h.putJSON("/api/mcp/config", map[string]any{"enabled": true})
	resp.Body.Close()
	token := h.createMCPClient(t, map[string]any{"name": "claude-code", "groups": []string{"memory", "memory_write"}})
	cs := mcpConnectWithRoots(t, h.BaseURL+"/mcp", token, proj)
	if text, isErr := mcpCall(t, cs, "memory_save", map[string]any{"content": "MCP roots are deprecated", "kind": "source", "url": "https://github.com/modelcontextprotocol/go-sdk/releases"}); isErr {
		t.Fatal(text)
	}
	if text, isErr := mcpCall(t, cs, "memory_save", map[string]any{"content": "Commit straight to main", "kind": "rule"}); isErr {
		t.Fatal(text)
	}
	dir := filepath.Join(proj, ".memo", "memory")
	waitUntil(t, "source note", 10*time.Second, func() bool {
		return fileContains(filepath.Join(dir, "memo - Sources.md"), "(ai: claude-code · ") &&
			fileContains(filepath.Join(dir, "memo - Sources.md"), "MCP roots are deprecated — https://github.com/modelcontextprotocol/go-sdk/releases #source ^m-")
	})
	waitUntil(t, "rule note", 10*time.Second, func() bool {
		return fileContains(filepath.Join(dir, "memo - Rules.md"), "Commit straight to main #rule ^m-")
	})
	if rep, err := h.App.SyncMemoryNotes(context.Background()); err != nil || rep.Changed() {
		t.Fatalf("not settled: %s %v", rep, err)
	}
}
