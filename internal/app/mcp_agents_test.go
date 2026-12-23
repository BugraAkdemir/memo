// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/mcpinstall"
)

// useFakeAgents gives the installer a home folder of its own, in which only
// Cursor is in use.
func useFakeAgents(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := newMCPInstaller
	newMCPInstaller = func(a *App, port int) (*mcpinstall.Installer, error) {
		return &mcpinstall.Installer{
			Home: home, ConfigHome: filepath.Join(home, ".config"), GOOS: "linux",
			LookPath: func(string) (string, error) { return "", errors.New("not found") },
			Run:      func(string, ...string) ([]byte, error) { return nil, errors.New("no agent runs in a test") },
			Clients:  appMCPClients{a}, Records: filepath.Join(config.ConfigDir(), "mcp-installs.json"),
			Command: "memo", Port: port, DataDir: config.DataDir(),
		}, nil
	}
	t.Cleanup(func() { newMCPInstaller = old })
	return home
}

func TestMCPAgents_ConnectChangeRepairDisconnect(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	home := useFakeAgents(t)
	ctx := context.Background()
	state := func() mcpinstall.State {
		t.Helper()
		got, err := a.MCPAgents(ctx, 8090)
		if err != nil {
			t.Fatal(err)
		}
		states := got.([]mcpinstall.State)
		if len(states) != 1 {
			t.Fatalf("states = %+v", states)
		}
		return states[0]
	}
	if st := state(); st.Agent != "cursor" || st.Connected {
		t.Fatalf("before = %+v", st)
	}

	if _, err := a.ConnectMCPAgent(ctx, "cursor", 8090); err != nil {
		t.Fatal(err)
	}
	enabled, clients, _ := a.GetMCPStatus()
	if st := state(); !enabled || len(clients) != 1 || !st.Connected || st.ClientID != clients[0].ID || st.Problem != "" {
		t.Fatalf("connected: %+v, server on %v, clients %+v", st, enabled, clients)
	}
	data, err := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Split(strings.SplitN(string(data), `"MEMO_MCP_TOKEN": "`, 2)[1], `"`)[0]
	if _, ok := (mcpBackend{a}).Authenticate(token); !ok {
		t.Fatal("the token in Cursor's file does not work")
	}

	// Less access, then a repair: what the person chose stays.
	if _, err := a.UpdateMCPClient(clients[0].ID, []string{"web"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectMCPAgent(ctx, "cursor", 8090); err != nil {
		t.Fatal(err)
	}
	if _, clients, _ = a.GetMCPStatus(); len(clients) != 1 || !slices.Equal(clients[0].Groups, []string{"web"}) {
		t.Fatalf("after a repair: %+v", clients)
	}

	if err := a.DisconnectMCPAgent(ctx, "cursor", 8090); err != nil {
		t.Fatal(err)
	}
	if _, clients, _ = a.GetMCPStatus(); len(clients) != 0 || state().Connected {
		t.Fatalf("after disconnecting: %+v", clients)
	}
	if _, err := a.ConnectMCPAgent(ctx, "codex", 8090); err == nil {
		t.Fatal("connected an agent that is not installed")
	}
}

func TestMCPUsage_IsListedAndSurvivesARestart(t *testing.T) {
	a := newMCPUpdateTestApp(t)
	c, _, err := a.CreateMCPClient("codex", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, clients, _ := a.GetMCPStatus(); clients[0].LastUsedAt != nil {
		t.Fatal("never used, but has a time")
	}
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	a.mcpUsed.note(c.ID, at)
	a.mcpUsed.note(c.ID, at.Add(time.Minute)) // not written yet
	if _, clients, _ := a.GetMCPStatus(); clients[0].LastUsedAt == nil || !clients[0].LastUsedAt.Equal(at.Add(time.Minute)) {
		t.Fatalf("last used = %v", clients[0].LastUsedAt)
	}
	var next mcpUsage
	if got := next.last(c.ID); got == nil || !got.Equal(at) {
		t.Fatalf("after a restart = %v", got)
	}
}
