// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"memo/internal/config"
	"memo/internal/mcpinstall"
	"memo/internal/replcli"
)

// installEnv isolates an install test: its own data and config folder, a fake
// home, a fake backend and a recorder in place of the agents' real commands.
// How each agent is configured is tested in internal/mcpinstall.
type installEnv struct {
	home    string
	client  *replcli.Client
	mu      sync.Mutex
	have    []string // agent commands that exist
	cli     [][]string
	enabled bool
	clients []replcli.MCPClientInfo
}

func newInstallEnv(t *testing.T) *installEnv {
	t.Helper()
	root := t.TempDir()
	t.Setenv("MEMO_DATA_DIR", filepath.Join(root, "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)

	e := &installEnv{home: filepath.Join(root, "home"), have: []string{"claude"}}
	if err := os.MkdirAll(e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	old := newMCPInstaller
	newMCPInstaller = func(c *replcli.Client, port int) (*mcpinstall.Installer, error) {
		return &mcpinstall.Installer{
			Home: e.home, ConfigHome: filepath.Join(e.home, ".config"), GOOS: "linux",
			LookPath: func(name string) (string, error) {
				if slices.Contains(e.have, name) {
					return name, nil
				}
				return "", errors.New("not found")
			},
			Run: func(name string, args ...string) ([]byte, error) {
				e.cli = append(e.cli, append([]string{name}, args...))
				return nil, nil
			},
			Clients: cliClients{c}, Records: mcpInstallsPath(), Command: "memo", Port: port, DataDir: config.DataDir(),
		}, nil
	}
	t.Cleanup(func() { newMCPInstaller = old })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/mcp/clients":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			cl := replcli.MCPClientInfo{ID: body.Name + "-id", Name: body.Name, Groups: []string{"web", "memory"}, MemoryScope: "general"}
			e.clients = append(e.clients, cl)
			_ = json.NewEncoder(w).Encode(map[string]any{"client": cl, "token": "memo-mcp-tok-" + body.Name, "url": "http://127.0.0.1:8090/mcp"})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/mcp/clients/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/mcp/clients/")
			e.clients = slices.DeleteFunc(e.clients, func(c replcli.MCPClientInfo) bool { return c.ID == id })
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.URL.Path == "/api/mcp/config" && r.Method == http.MethodPut:
			e.enabled = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.URL.Path == "/api/mcp/config":
			_ = json.NewEncoder(w).Encode(replcli.MCPStatus{Enabled: e.enabled, Clients: e.clients})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	e.client = replcli.NewClient(srv.URL)
	return e
}

// One agent that is not there used to leave the server off for the one that
// was connected, and every call of it failed.
func TestMCPInstall_OneFailureDoesNotLeaveTheServerOff(t *testing.T) {
	e := newInstallEnv(t)
	var out bytes.Buffer
	code := mcpInstallCmd(context.Background(), e.client, 8090, []string{"claude-code", "codex"}, mcpinstall.Options{Skill: true}, &out)
	if code != 1 || !e.enabled || len(e.clients) != 1 {
		t.Fatalf("exit %d, server on %v, clients %v\n%s", code, e.enabled, e.clients, out.String())
	}
	if !strings.Contains(out.String(), "✓ Claude Code") || !strings.Contains(out.String(), "✗ codex") {
		t.Fatalf("output: %s", out.String())
	}

	e.enabled = false
	if code := mcpInstallCmd(context.Background(), e.client, 8090, []string{"codex"}, mcpinstall.Options{}, &out); code != 1 || e.enabled {
		t.Fatalf("nothing connected: exit %d, server on %v", code, e.enabled)
	}

	out.Reset()
	if code := mcpUninstallCmd(context.Background(), e.client, 8090, nil, &out); code != 0 || len(e.clients) != 0 || !strings.Contains(out.String(), "disconnected") {
		t.Fatalf("uninstall: exit %d, clients %v\n%s", code, e.clients, out.String())
	}
	out.Reset()
	if code := mcpUninstallCmd(context.Background(), e.client, 8090, []string{"claude-code"}, &out); code != 0 || !strings.Contains(out.String(), "nothing to remove") {
		t.Fatalf("uninstall again: exit %d\n%s", code, out.String())
	}
}

func TestMCPSetup_ASecondRunChangesNothing(t *testing.T) {
	e := newInstallEnv(t)
	var out bytes.Buffer
	if code := mcpSetupWith(context.Background(), e.client, 8090, true, strings.NewReader(""), &out); code != 0 || len(e.clients) != 1 || !e.enabled {
		t.Fatalf("exit %d, clients %v\n%s", code, e.clients, out.String())
	}
	if !strings.Contains(out.String(), "read and add to your general memory") {
		t.Fatalf("setup does not say what an agent may do:\n%s", out.String())
	}
	calls := len(e.cli)
	out.Reset()
	if code := mcpSetupWith(context.Background(), e.client, 8090, true, strings.NewReader(""), &out); code != 0 || len(e.cli) != calls || !strings.Contains(out.String(), "already connected") {
		t.Fatalf("second run: exit %d, calls %v\n%s", code, e.cli[calls:], out.String())
	}
}

func TestMCPSetup_WithoutAnAnswerNothingIsConnected(t *testing.T) {
	e := newInstallEnv(t)
	var out bytes.Buffer
	if code := mcpSetupWith(context.Background(), e.client, 8090, false, strings.NewReader(""), &out); code != 0 || len(e.clients) != 0 || !strings.Contains(out.String(), "--yes") {
		t.Fatalf("exit %d, clients %v\n%s", code, e.clients, out.String())
	}
	out.Reset()
	if code := mcpSetupWith(context.Background(), e.client, 8090, false, strings.NewReader("\nn\n"), &out); code != 0 || len(e.clients) != 1 {
		t.Fatalf("Enter means yes: exit %d, clients %v\n%s", code, e.clients, out.String())
	}
	if _, err := os.Stat(filepath.Join(e.home, ".claude", "skills", "memo", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("skill installed although refused")
	}
}
