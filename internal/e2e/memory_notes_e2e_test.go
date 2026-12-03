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
	facts := filepath.Join(notes, "General memory · Facts.md")

	// Memo saves a fact ("remember this"): it appears in the notes.
	if err := h.App.SaveExplicitMemory("My editor is Helix", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "export to the notes", 10*time.Second, func() bool { return fileContains(facts, "- My editor is Helix ^m-") })
	if !fileContains(filepath.Join(notes, "General memory.md"), "[[General memory · Facts]]") {
		t.Fatal("hub does not link the facts note")
	}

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
	projNote := filepath.Join(proj, ".memo", "memory", "shop · AI notes.md")
	waitUntil(t, "project export", 10*time.Second, func() bool { return fileContains(projNote, "(ai: ") && fileContains(projNote, "Deploys only from main") })
	if fileContains(facts, "Deploys only from main") {
		t.Fatal("project memory in the general notes")
	}

	// A rule the user types into the project's notes is searchable via MCP.
	rules := filepath.Join(proj, ".memo", "memory", "shop · Rules.md")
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
