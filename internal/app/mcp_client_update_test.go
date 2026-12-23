// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"path/filepath"
	"slices"
	"testing"

	"memo/internal/config"
	"memo/internal/mcpserver"
	"memo/internal/remoteauth"
)

func newMCPUpdateTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("MEMO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	return &App{cfg: &config.AppConfig{}}
}

// A client's groups can be changed later without changing its token, so the
// agent's own config stays valid (here: the legacy memory_write alias).
func TestUpdateMCPClient_GrantsMemoryWriteAndKeepsTheToken(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	created, token, err := a.CreateMCPClient("claude-code", nil, "general")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(created.Groups, mcpserver.GroupMemory) {
		t.Fatalf("default groups must include memory, got %v", created.Groups)
	}

	groups := append(slices.Clone(created.Groups), mcpserver.GroupMemoryWrite)
	updated, err := a.UpdateMCPClient(created.ID, groups, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(updated.Groups, mcpserver.GroupMemoryWrite) || updated.MemoryScope != "general" {
		t.Fatalf("updated = %+v", updated)
	}
	if updated.TokenHash != created.TokenHash || !remoteauth.VerifyTokenHash(updated.TokenHash, token) {
		t.Fatal("the token must keep working after an update")
	}

	// Persisted, and Authenticate hands the new groups to the next session.
	saved, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.MCP.Clients) != 1 || !slices.Contains(saved.MCP.Clients[0].Groups, mcpserver.GroupMemoryWrite) {
		t.Fatalf("saved clients = %+v", saved.MCP.Clients)
	}
	c, ok := mcpBackend{a}.Authenticate(token)
	if !ok || !slices.Contains(c.Groups, mcpserver.GroupMemoryWrite) {
		t.Fatalf("Authenticate = %+v, %v", c, ok)
	}
}

func TestUpdateMCPClient_NilGroupsKeepsThemAndScopeChanges(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	created, _, err := a.CreateMCPClient("codex", []string{"web"}, "")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := a.UpdateMCPClient(created.ID, nil, mcpserver.MemoryScopeAll)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(updated.Groups, []string{"web"}) || updated.MemoryScope != mcpserver.MemoryScopeAll {
		t.Fatalf("updated = %+v", updated)
	}
	// What a connected session looks up before every call.
	if c, ok := (mcpBackend{a}).ClientByID(created.ID); !ok || !slices.Equal(c.Groups, []string{"web"}) || c.MemoryScope != mcpserver.MemoryScopeAll {
		t.Fatalf("ClientByID = %+v, %v", c, ok)
	}
	if err := a.DeleteMCPClient(created.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := (mcpBackend{a}).ClientByID(created.ID); ok {
		t.Fatal("a deleted client still has rights")
	}
}

// Choosing the least access must not give more than it says.
func TestCreateMCPClient_NothingChosenIsNotTheDefaults(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	if _, _, err := a.CreateMCPClient("agent", []string{}, ""); err == nil {
		t.Fatal("an empty list of groups was accepted")
	}
	if _, _, err := a.CreateMCPClient("agent", nil, mcpserver.MemoryScopeNone); err == nil {
		t.Fatal(`memory scope "none" was accepted although it opens the general memory`)
	}
	created, _, err := a.CreateMCPClient("agent", []string{"web"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.UpdateMCPClient(created.ID, nil, mcpserver.MemoryScopeNone); err == nil {
		t.Fatal(`"none" was accepted for an existing client`)
	}

	// A client from before the rule changed is listed with what it gets.
	a.cfg.MCP.Clients[0].MemoryScope = mcpserver.MemoryScopeNone
	if _, clients, _ := a.GetMCPStatus(); clients[0].MemoryScope != mcpserver.MemoryScopeGeneral {
		t.Fatalf("listed scope = %q", clients[0].MemoryScope)
	}
	if a.cfg.MCP.Clients[0].MemoryScope != mcpserver.MemoryScopeNone {
		t.Fatal("listing changed the stored client")
	}
}

func TestUpdateMCPClient_RejectsBadInputWithoutChangingAnything(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	created, _, err := a.CreateMCPClient("agy", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		id     string
		groups []string
		scope  string
	}{
		{"unknown group", created.ID, []string{"web", "nope"}, ""},
		{"empty groups", created.ID, []string{}, ""},
		{"unknown scope", created.ID, nil, "everything"},
		{"unknown client", "missing", []string{"web"}, ""},
	}
	for _, tc := range cases {
		if _, err := a.UpdateMCPClient(tc.id, tc.groups, tc.scope); err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}
	if got := a.cfg.MCP.Clients[0]; !slices.Equal(got.Groups, created.Groups) || got.MemoryScope != created.MemoryScope {
		t.Fatalf("client changed by a rejected update: %+v", got)
	}
}
