// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/mcpserver"
	"memo/internal/replcli"
)

// `memo mcp install|uninstall|setup` (PLAN_mcp_server.md §10): connect an
// agent to Memo in one step. Each install creates the agent's own client
// (token), registers `memo mcp` as a stdio server with the agent's own
// tooling, optionally writes the "using Memo" skill, and records exactly
// what it did in <config>/mcp-installs.json so uninstall removes those
// things and nothing else.

// mcpInstallRecord is one installed agent.
type mcpInstallRecord struct {
	Agent      string    `json:"agent"`
	ClientID   string    `json:"client_id"`
	ConfigFile string    `json:"config_file,omitempty"` // a file Memo edited (Antigravity)
	SkillFile  string    `json:"skill_file,omitempty"`  // the SKILL.md Memo wrote
	At         time.Time `json:"at"`
}

// runAgentCLI runs an agent's own CLI; a variable so tests never touch the
// user's real Claude Code or Codex configuration.
var runAgentCLI = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// mcpHome is where per-user agent configuration lives; a variable for tests.
var mcpHome = os.UserHomeDir

type agentKind struct {
	name     string
	label    string
	skillDir func(home string) string // "" when the agent has no skills folder
	detect   func(home string) bool
}

var mcpAgents = []agentKind{
	{
		name:     "claude-code",
		label:    "Claude Code",
		skillDir: func(h string) string { return filepath.Join(h, ".claude", "skills") },
		detect:   func(string) bool { _, err := exec.LookPath("claude"); return err == nil },
	},
	{
		name:  "codex",
		label: "Codex",
		// The shared agent-skills folder: newer Codex reads it, and so does pi.
		skillDir: func(h string) string { return filepath.Join(h, ".agents", "skills") },
		detect:   func(string) bool { _, err := exec.LookPath("codex"); return err == nil },
	},
	{
		name:     "agy",
		label:    "Antigravity",
		skillDir: func(string) string { return "" },
		detect: func(h string) bool {
			_, err := os.Stat(filepath.Join(h, ".gemini"))
			return err == nil
		},
	},
}

func findAgent(name string) (agentKind, bool) {
	for _, a := range mcpAgents {
		if a.name == name {
			return a, true
		}
	}
	return agentKind{}, false
}

func mcpInstallsPath() string { return filepath.Join(config.ConfigDir(), "mcp-installs.json") }

func loadMCPInstalls() ([]mcpInstallRecord, error) {
	data, err := os.ReadFile(mcpInstallsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []mcpInstallRecord
	return recs, json.Unmarshal(data, &recs)
}

func saveMCPInstalls(recs []mcpInstallRecord) error {
	if err := os.MkdirAll(config.ConfigDir(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.AtomicWrite(mcpInstallsPath(), data, 0o600)
}

// bridgeCommand is how the agent will start Memo: this very binary.
func bridgeCommand(port int) (string, []string) {
	exe, err := os.Executable()
	if err != nil {
		exe = "memo"
	}
	args := []string{"mcp"}
	if port != 8090 {
		args = append(args, "--port", fmt.Sprint(port))
	}
	return exe, args
}

// skillMarker is how uninstall recognises a SKILL.md it wrote.
const skillMarker = "\nname: memo\n"

// writeSkill writes the embedded skill into dir/memo/SKILL.md, refusing to
// overwrite a different skill that happens to be called memo.
func writeSkill(dir string) (string, error) {
	path := filepath.Join(dir, "memo", "SKILL.md")
	if old, err := os.ReadFile(path); err == nil && !strings.Contains(string(old), skillMarker) {
		return "", fmt.Errorf("%s exists and is not Memo's skill; left as it is", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return path, fileutil.AtomicWrite(path, []byte(mcpserver.AgentSkill), 0o644)
}

// bridgeEnv is the environment the agent starts `memo mcp` with. Besides
// the token it pins MEMO_DATA_DIR to the data directory this install ran
// against, as an absolute path: the agent starts the bridge (and the
// bridge may start the backend) from whatever folder it happens to be in,
// and on Linux/macOS an unset MEMO_DATA_DIR means "./data" relative to
// that folder, so every project the agent opened would get an empty
// Memo data directory of its own. os.Executable() also resolves past the
// ~/.local/bin/memo wrapper that normally sets the variable.
func bridgeEnv(token string) map[string]string {
	env := map[string]string{"MEMO_MCP_TOKEN": token}
	if dir, err := filepath.Abs(config.DataDir()); err == nil {
		env["MEMO_DATA_DIR"] = dir
	}
	return env
}

// registerWithAgent adds `memo mcp` to the agent's MCP configuration.
func registerWithAgent(a agentKind, home, exe string, args []string, token string) (configFile string, err error) {
	env := bridgeEnv(token)
	switch a.name {
	case "claude-code":
		spec, _ := json.Marshal(map[string]any{"type": "stdio", "command": exe, "args": args, "env": env})
		out, err := runAgentCLI("claude", "mcp", "add-json", "--scope", "user", "memo", string(spec))
		if err != nil {
			return "", fmt.Errorf("claude mcp add-json: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return "", nil
	case "codex":
		cli := []string{"mcp", "add", "memo"}
		for _, k := range slices.Sorted(maps.Keys(env)) {
			cli = append(cli, "--env", k+"="+env[k])
		}
		cli = append(append(cli, "--", exe), args...)
		out, err := runAgentCLI("codex", cli...)
		if err != nil {
			return "", fmt.Errorf("codex mcp add: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return "", nil
	case "agy":
		path := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		cfg := map[string]any{}
		if data, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(data, &cfg); err != nil {
				return "", fmt.Errorf("%s is not valid JSON; not touching it: %v", path, err)
			}
		}
		servers, _ := cfg["mcpServers"].(map[string]any)
		if servers == nil {
			servers = map[string]any{}
		}
		if _, exists := servers["memo"]; exists {
			return "", fmt.Errorf("%s already has a \"memo\" server; remove it first", path)
		}
		servers["memo"] = map[string]any{"command": exe, "args": args, "env": env}
		cfg["mcpServers"] = servers
		data, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		return path, fileutil.AtomicWrite(path, data, 0o600)
	}
	return "", fmt.Errorf("unknown agent %q", a.name)
}

func unregisterFromAgent(rec mcpInstallRecord) error {
	switch rec.Agent {
	case "claude-code":
		out, err := runAgentCLI("claude", "mcp", "remove", "memo", "--scope", "user")
		if err != nil {
			return fmt.Errorf("claude mcp remove: %v: %s", err, strings.TrimSpace(string(out)))
		}
	case "codex":
		out, err := runAgentCLI("codex", "mcp", "remove", "memo")
		if err != nil {
			return fmt.Errorf("codex mcp remove: %v: %s", err, strings.TrimSpace(string(out)))
		}
	case "agy":
		data, err := os.ReadFile(rec.ConfigFile)
		if err != nil {
			return nil // already gone
		}
		cfg := map[string]any{}
		if json.Unmarshal(data, &cfg) != nil {
			return fmt.Errorf("%s is no longer valid JSON; remove the memo entry by hand", rec.ConfigFile)
		}
		if servers, ok := cfg["mcpServers"].(map[string]any); ok {
			delete(servers, "memo")
		}
		out, _ := json.MarshalIndent(cfg, "", "  ")
		return fileutil.AtomicWrite(rec.ConfigFile, out, 0o600)
	}
	return nil
}

// mcpInstall connects one agent. withSkill also writes the agent skill.
func mcpInstall(ctx context.Context, c *replcli.Client, agentName string, port int, groups []string, memoryScope string, withSkill bool, out io.Writer) error {
	a, ok := findAgent(agentName)
	if !ok {
		return fmt.Errorf("unknown agent %q (claude-code, codex, agy)", agentName)
	}
	recs, err := loadMCPInstalls()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(recs, func(r mcpInstallRecord) bool { return r.Agent == a.name }) {
		return fmt.Errorf("%s is already connected; run `memo mcp uninstall %s` first", a.label, a.name)
	}
	home, err := mcpHome()
	if err != nil {
		return err
	}
	client, token, _, err := c.CreateMCPClient(ctx, a.name, groups, memoryScope)
	if err != nil {
		return err
	}
	exe, args := bridgeCommand(port)
	rec := mcpInstallRecord{Agent: a.name, ClientID: client.ID, At: time.Now().UTC()}
	rec.ConfigFile, err = registerWithAgent(a, home, exe, args, token)
	if err != nil {
		// Do not leave a client behind whose token was never handed over.
		_ = c.DeleteMCPClient(ctx, client.ID)
		return err
	}
	if withSkill {
		if dir := a.skillDir(home); dir != "" {
			if path, err := writeSkill(dir); err != nil {
				fmt.Fprintln(out, "  skill:", err)
			} else {
				rec.SkillFile = path
			}
		}
	}
	if err := saveMCPInstalls(append(recs, rec)); err != nil {
		return err
	}
	fmt.Fprintf(out, "✓ %s → memo (%s) [%s]", a.label, client.ID, strings.Join(client.Groups, ","))
	if rec.SkillFile != "" {
		fmt.Fprintf(out, " + skill %s", rec.SkillFile)
	}
	fmt.Fprintln(out)
	return nil
}

// mcpUninstall disconnects the named agents (all when names is empty).
func mcpUninstall(ctx context.Context, c *replcli.Client, names []string, out io.Writer) error {
	recs, err := loadMCPInstalls()
	if err != nil {
		return err
	}
	var keep []mcpInstallRecord
	var errs []error
	for _, r := range recs {
		if len(names) > 0 && !slices.Contains(names, r.Agent) {
			keep = append(keep, r)
			continue
		}
		if err := unregisterFromAgent(r); err != nil {
			errs = append(errs, err)
			keep = append(keep, r)
			continue
		}
		if r.SkillFile != "" {
			if data, err := os.ReadFile(r.SkillFile); err == nil && strings.Contains(string(data), skillMarker) {
				_ = os.Remove(r.SkillFile)
				_ = os.Remove(filepath.Dir(r.SkillFile)) // only if empty
			}
		}
		if err := c.DeleteMCPClient(ctx, r.ClientID); err != nil {
			fmt.Fprintf(out, "  %s: client %s: %v\n", r.Agent, r.ClientID, err)
		}
		fmt.Fprintf(out, "✓ %s disconnected\n", r.Agent)
	}
	if err := saveMCPInstalls(keep); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// mcpSetup is the terminal wizard for people who use Memo only through
// their agents (§10.6): turn MCP on, pick agents and memory scope, connect.
func mcpSetup(port int, assumeYes bool, in io.Reader, out io.Writer) int {
	home, err := mcpHome()
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	client, err := ensureBackendRunning(port)
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// Attach for the duration of the wizard so a backend it started goes
	// away on its own afterwards (see mcpServeCmd).
	if id, err := client.RegisterClient(ctx); err == nil {
		defer func() { _ = client.UnregisterClient(context.Background(), id) }()
	}

	r := bufio.NewReader(in)
	ask := func(q string, def bool) bool {
		if assumeYes {
			return def
		}
		hint := "[Y/n]"
		if !def {
			hint = "[y/N]"
		}
		fmt.Fprintf(out, "%s %s ", q, hint)
		line, _ := r.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "":
			return def
		case "y", "yes", "e", "evet":
			return true
		}
		return false
	}

	fmt.Fprintln(out, "Memo MCP kurulumu / setup")
	if err := client.SetMCPEnabled(ctx, true); err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	fmt.Fprintln(out, "✓ MCP sunucusu açık / MCP server on")

	memory := mcpserver.MemoryScopeNone
	if ask("Memo projesi dışında genel hafızan paylaşılsın mı? / Share your general memory outside Memo projects?", false) {
		memory = mcpserver.MemoryScopeGeneral
	}
	// memory_write stays out of DefaultGroups (reading and writing are
	// separate grants), so the wizard asks for it explicitly: without it an
	// agent has no memory_save tool at all.
	var groups []string
	if ask("Ajanlar Memo hafızasına bilgi kaydedebilsin mi? (mcp etiketiyle) / May agents save facts to Memo's memory? (tagged mcp)", false) {
		groups = append(slices.Clone(mcpserver.DefaultGroups), mcpserver.GroupMemoryWrite)
	}
	withSkill := ask("Ajanlara 'Memo kullanma' skill'i kurulsun mu? / Install the 'using Memo' skill for agents?", true)

	installed, failed := 0, 0
	for _, a := range mcpAgents {
		if !a.detect(home) {
			continue
		}
		if !ask(fmt.Sprintf("%s bağlansın mı? / Connect %s?", a.label, a.label), true) {
			continue
		}
		if err := mcpInstall(ctx, client, a.name, port, groups, memory, withSkill, out); err != nil {
			fmt.Fprintf(out, "✗ %s: %v\n", a.label, err)
			failed++
			continue
		}
		installed++
	}
	if installed == 0 && failed == 0 {
		fmt.Fprintln(out, "Bağlanacak ajan bulunamadı / no agent found. Elle / by hand: memo mcp client create <name>")
	}
	if failed > 0 {
		return 1
	}
	return 0
}
