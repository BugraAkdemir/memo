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
	"memo/internal/replcli"
)

// installEnv isolates an install test: its own data/config dir, a fake
// home, a fake backend for /api/mcp/clients and a recorder in place of the
// real claude/codex CLIs — nothing here may touch the user's setup.
type installEnv struct {
	root    string
	home    string
	client  *replcli.Client
	mu      sync.Mutex
	cli     [][]string
	deleted []string
	cliErr  error
}

func newInstallEnv(t *testing.T) *installEnv {
	t.Helper()
	root := t.TempDir()
	t.Setenv("MEMO_DATA_DIR", filepath.Join(root, "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)

	e := &installEnv{root: root, home: filepath.Join(root, "home")}
	if err := os.MkdirAll(e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	oldHome, oldRun := mcpHome, runAgentCLI
	mcpHome = func() (string, error) { return e.home, nil }
	runAgentCLI = func(name string, args ...string) ([]byte, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.cli = append(e.cli, append([]string{name}, args...))
		return nil, e.cliErr
	}
	t.Cleanup(func() { mcpHome, runAgentCLI = oldHome, oldRun })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/mcp/clients":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client": map[string]any{"id": body.Name + "-id", "name": body.Name, "groups": []string{"web", "memory"}},
				"token":  "memo-mcp-tok-" + body.Name,
				"url":    "http://127.0.0.1:8090/mcp",
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/mcp/clients/"):
			e.deleted = append(e.deleted, strings.TrimPrefix(r.URL.Path, "/api/mcp/clients/"))
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	e.client = replcli.NewClient(srv.URL)
	return e
}

func TestMCPInstall_ClaudeCodeRegistersStdioAndWritesTheSkill(t *testing.T) {
	e := newInstallEnv(t)
	var out bytes.Buffer
	if err := mcpInstall(context.Background(), e.client, "claude-code", 8090, nil, "none", true, &out); err != nil {
		t.Fatal(err)
	}
	if len(e.cli) != 1 {
		t.Fatalf("cli calls = %v", e.cli)
	}
	call := e.cli[0]
	if !slices.Equal(call[:6], []string{"claude", "mcp", "add-json", "--scope", "user", "memo"}) {
		t.Fatalf("claude call = %v", call)
	}
	var spec struct {
		Type    string            `json:"type"`
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(call[6]), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Type != "stdio" || !slices.Equal(spec.Args, []string{"mcp"}) || spec.Env["MEMO_MCP_TOKEN"] != "memo-mcp-tok-claude-code" || spec.Command == "" ||
		spec.Env["MEMO_DATA_DIR"] != filepath.Join(e.root, "data") {
		t.Fatalf("spec = %+v", spec)
	}
	skill := filepath.Join(e.home, ".claude", "skills", "memo", "SKILL.md")
	if data, err := os.ReadFile(skill); err != nil || !strings.Contains(string(data), skillMarker) {
		t.Fatalf("skill not written: %v", err)
	}

	// A second install of the same agent is refused.
	if err := mcpInstall(context.Background(), e.client, "claude-code", 8090, nil, "none", true, &out); err == nil || !strings.Contains(err.Error(), "already connected") {
		t.Fatalf("second install = %v", err)
	}

	// Uninstall undoes exactly that: the CLI entry, the skill, the client.
	if err := mcpUninstall(context.Background(), e.client, nil, &out); err != nil {
		t.Fatal(err)
	}
	last := e.cli[len(e.cli)-1]
	if !slices.Equal(last, []string{"claude", "mcp", "remove", "memo", "--scope", "user"}) {
		t.Fatalf("remove call = %v", last)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatal("skill left behind")
	}
	if !slices.Equal(e.deleted, []string{"claude-code-id"}) {
		t.Fatalf("deleted clients = %v", e.deleted)
	}
	if recs, _ := loadMCPInstalls(); len(recs) != 0 {
		t.Fatalf("records left: %+v", recs)
	}
}

func TestMCPInstall_CodexPassesTokenThroughEnvAndCustomPort(t *testing.T) {
	e := newInstallEnv(t)
	var out bytes.Buffer
	if err := mcpInstall(context.Background(), e.client, "codex", 18090, nil, "general", false, &out); err != nil {
		t.Fatal(err)
	}
	call := e.cli[0]
	want := []string{"codex", "mcp", "add", "memo", "--env", "MEMO_DATA_DIR=" + filepath.Join(e.root, "data"), "--env", "MEMO_MCP_TOKEN=memo-mcp-tok-codex", "--"}
	if !slices.Equal(call[:len(want)], want) {
		t.Fatalf("codex call = %v", call)
	}
	if !slices.Equal(call[len(call)-3:], []string{"mcp", "--port", "18090"}) {
		t.Fatalf("bridge args = %v", call)
	}
	// --no-skill: nothing written.
	if _, err := os.Stat(filepath.Join(e.home, ".agents", "skills", "memo")); !os.IsNotExist(err) {
		t.Fatal("skill written although not asked")
	}
}

func TestMCPInstall_FailedRegistrationRollsTheClientBack(t *testing.T) {
	e := newInstallEnv(t)
	e.cliErr = errors.New("exit status 1")
	var out bytes.Buffer
	if err := mcpInstall(context.Background(), e.client, "codex", 8090, nil, "none", true, &out); err == nil {
		t.Fatal("install succeeded although the agent CLI failed")
	}
	if !slices.Equal(e.deleted, []string{"codex-id"}) {
		t.Fatalf("client not rolled back: %v", e.deleted)
	}
	if recs, _ := loadMCPInstalls(); len(recs) != 0 {
		t.Fatalf("record kept: %+v", recs)
	}
}

func TestMCPInstall_AntigravityMergesAndUninstallKeepsOtherServers(t *testing.T) {
	e := newInstallEnv(t)
	cfgPath := filepath.Join(e.home, ".gemini", "config", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"mcpServers":{"github":{"serverUrl":"https://example.com/mcp"}},"other":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := mcpInstall(context.Background(), e.client, "agy", 8090, nil, "none", true, &out); err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	data, _ := os.ReadFile(cfgPath)
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	servers := cfg["mcpServers"].(map[string]any)
	memo := servers["memo"].(map[string]any)
	if servers["github"] == nil || cfg["other"] == nil || memo["env"].(map[string]any)["MEMO_MCP_TOKEN"] != "memo-mcp-tok-agy" {
		t.Fatalf("merged config = %s", data)
	}
	if len(e.cli) != 0 {
		t.Fatalf("agy must not run a CLI: %v", e.cli)
	}

	if err := mcpUninstall(context.Background(), e.client, []string{"agy"}, &out); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(data), `"memo"`) || !strings.Contains(string(data), "github") {
		t.Fatalf("after uninstall = %s", data)
	}
}

// The agent starts the bridge from any folder; a relative data directory
// would then be resolved against that folder instead of the one install
// used, so the pinned path must be absolute.
func TestBridgeEnv_PinsAnAbsoluteDataDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("MEMO_DATA_DIR", "data")
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	env := bridgeEnv("tok")
	if env["MEMO_MCP_TOKEN"] != "tok" {
		t.Fatalf("env = %v", env)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(wd, "data"); env["MEMO_DATA_DIR"] != want {
		t.Fatalf("MEMO_DATA_DIR = %q, want %q", env["MEMO_DATA_DIR"], want)
	}
}

func TestWriteSkill_NeverOverwritesAForeignMemoSkill(t *testing.T) {
	dir := t.TempDir()
	foreign := filepath.Join(dir, "memo", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(foreign), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreign, []byte("---\nname: someone-else\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSkill(dir); err == nil {
		t.Fatal("foreign skill overwritten")
	}
	if data, _ := os.ReadFile(foreign); !strings.Contains(string(data), "someone-else") {
		t.Fatal("foreign skill changed")
	}
}
