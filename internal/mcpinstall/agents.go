// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpinstall

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

// Agent is a coding agent Memo knows how to connect.
type Agent struct {
	Name  string // what the user types: memo mcp install <name>
	Label string
	// aliases are older or shorter names; "agy" is in the records of
	// existing installs.
	aliases []string
	// command is the agent's own program, "" when it has none that helps.
	command string
	// addArgs and removeArgs are set for an agent that manages its MCP
	// servers with its own command; Memo never edits its files then.
	addArgs    func(s server) []string
	removeArgs []string
	// config finds the file to edit, for all others. ok is false when the
	// vendor's documentation does not say where that is.
	config func(in *Installer) (f configFile, ok bool)
	// marks are files or folders that only exist when the agent is in use.
	marks func(in *Installer) []string
	// skillDir is the agent's folder for skills, nil when it has none.
	skillDir func(home string) string
}

// server is how an agent starts Memo.
type server struct {
	Command string
	Args    []string
	Env     map[string]string
}

// configFile is one agent's JSON configuration.
type configFile struct {
	path    string
	parents []string // keys above the server's own, outermost first
	entry   func(s server) any
}

// The entry shapes. Formats checked against each vendor's documentation on
// 2026-12-23 (addresses at the agents below).
type stdioEntry struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

func plainEntry(s server) any { return stdioEntry{Command: s.Command, Args: s.Args, Env: s.Env} }

func typedEntry(s server) any {
	return stdioEntry{Type: "stdio", Command: s.Command, Args: s.Args, Env: s.Env}
}

type opencodeEntry struct {
	Type        string            `json:"type"`
	Command     []string          `json:"command"`
	Environment map[string]string `json:"environment"`
	Enabled     bool              `json:"enabled,omitempty"`
	Timeout     int               `json:"timeout,omitempty"` // ms, for listing the tools
}

var agents = []Agent{
	{
		// https://code.claude.com/docs/en/mcp
		Name: "claude-code", Label: "Claude Code", command: "claude",
		addArgs: func(s server) []string {
			spec, _ := json.Marshal(typedEntry(s))
			return []string{"mcp", "add-json", "--scope", "user", "memo", string(spec)}
		},
		removeArgs: []string{"mcp", "remove", "memo", "--scope", "user"},
		skillDir:   func(home string) string { return filepath.Join(home, ".claude", "skills") },
	},
	{
		// https://learn.chatgpt.com/docs/extend/mcp
		Name: "codex", Label: "Codex", command: "codex",
		addArgs: func(s server) []string {
			args := []string{"mcp", "add", "memo"}
			for _, k := range sortedKeys(s.Env) {
				args = append(args, "--env", k+"="+s.Env[k])
			}
			return append(append(args, "--", s.Command), s.Args...)
		},
		removeArgs: []string{"mcp", "remove", "memo"},
		// The shared agent-skills folder: newer Codex reads it, and so does pi.
		skillDir: func(home string) string { return filepath.Join(home, ".agents", "skills") },
	},
	{
		// https://antigravity.google/docs/mcp/
		Name: "antigravity", Label: "Antigravity", aliases: []string{"agy"}, command: "agy",
		config: func(in *Installer) (configFile, bool) {
			return configFile{filepath.Join(in.Home, ".gemini", "config", "mcp_config.json"), []string{"mcpServers"}, plainEntry}, true
		},
		// Not ~/.gemini itself: that is Gemini CLI's folder too.
		marks: func(in *Installer) []string {
			return []string{filepath.Join(in.Home, ".gemini", "config"), filepath.Join(in.Home, ".gemini", "antigravity")}
		},
	},
	{
		// https://docs.grok.com/build/agents-window/mcp (where cursor.com/docs/context/mcp leads)
		Name: "cursor", Label: "Cursor", command: "cursor",
		config: func(in *Installer) (configFile, bool) {
			return configFile{filepath.Join(in.Home, ".cursor", "mcp.json"), []string{"mcpServers"}, typedEntry}, true
		},
		marks: func(in *Installer) []string { return []string{filepath.Join(in.Home, ".cursor")} },
	},
	{
		// https://code.visualstudio.com/docs/copilot/reference/mcp-configuration,
		// the folder: https://code.visualstudio.com/docs/configure/settings
		Name: "vscode", Label: "VS Code", aliases: []string{"code"},
		config: func(in *Installer) (configFile, bool) {
			return configFile{filepath.Join(in.ConfigHome, "Code", "User", "mcp.json"), []string{"servers"}, typedEntry}, true
		},
		marks: func(in *Installer) []string { return []string{filepath.Join(in.ConfigHome, "Code", "User")} },
	},
	{
		// https://geminicli.com/docs/tools/mcp-server/
		Name: "gemini", Label: "Gemini CLI", aliases: []string{"gemini-cli"}, command: "gemini",
		config: func(in *Installer) (configFile, bool) {
			return configFile{filepath.Join(in.Home, ".gemini", "settings.json"), []string{"mcpServers"}, plainEntry}, true
		},
		marks: func(in *Installer) []string { return []string{filepath.Join(in.Home, ".gemini", "settings.json")} },
	},
	{
		// Windsurf became Devin Desktop; only the new folder is documented:
		// https://docs.devin.ai/cli/extensibility/mcp/configuration.md
		Name: "windsurf", Label: "Windsurf (Devin)", aliases: []string{"devin"},
		config: func(in *Installer) (configFile, bool) {
			dir, known := in.devinDir(), true
			if !isDir(dir) {
				dir, known = in.windsurfDir(), false
			}
			return configFile{filepath.Join(dir, "mcp_config.json"), []string{"mcpServers"}, plainEntry}, known
		},
		marks: func(in *Installer) []string {
			return []string{in.devinDir(), in.windsurfDir()}
		},
	},
	{
		// https://opencode.ai/docs/mcp-servers/ and /docs/migrate-v1/:
		// version 2 keeps servers under mcp.servers and still reads the
		// older form, version 1 knows only that one.
		Name: "opencode", Label: "opencode", command: "opencode",
		config: func(in *Installer) (configFile, bool) {
			dir := filepath.Join(in.Home, ".config", "opencode")
			path := filepath.Join(dir, "opencode.json")
			if jsonc := filepath.Join(dir, "opencode.jsonc"); !exists(path) && exists(jsonc) {
				path = jsonc
			}
			if hasObject(path, "mcp", "servers") {
				return configFile{path, []string{"mcp", "servers"}, func(s server) any {
					return opencodeEntry{Type: "local", Command: append([]string{s.Command}, s.Args...), Environment: s.Env}
				}}, true
			}
			return configFile{path, []string{"mcp"}, func(s server) any {
				return opencodeEntry{Type: "local", Command: append([]string{s.Command}, s.Args...), Environment: s.Env, Enabled: true, Timeout: 60000}
			}}, true
		},
		marks: func(in *Installer) []string { return []string{filepath.Join(in.Home, ".config", "opencode")} },
	},
	{
		// https://zed.dev/docs/ai/mcp, the folder: crates/paths in Zed's source
		Name: "zed", Label: "Zed", command: "zed",
		config: func(in *Installer) (configFile, bool) {
			return configFile{filepath.Join(in.zedDir(), "settings.json"), []string{"context_servers"}, plainEntry}, true
		},
		marks: func(in *Installer) []string { return []string{in.zedDir()} },
	},
}

func (in *Installer) devinDir() string {
	if in.GOOS == "windows" {
		return filepath.Join(in.ConfigHome, "devin")
	}
	return filepath.Join(in.Home, ".config", "devin")
}

// windsurfDir is where Windsurf kept its settings before the rename.
func (in *Installer) windsurfDir() string { return filepath.Join(in.Home, ".codeium", "windsurf") }

func (in *Installer) zedDir() string {
	switch in.GOOS {
	case "windows":
		return filepath.Join(in.ConfigHome, "Zed")
	case "darwin":
		return filepath.Join(in.Home, ".config", "zed")
	}
	return filepath.Join(in.ConfigHome, "zed")
}

// Names lists the agents `memo mcp install` accepts.
func Names() []string {
	out := make([]string, len(agents))
	for i, a := range agents {
		out[i] = a.Name
	}
	return out
}

// Find looks an agent up by its name or an older one.
func Find(name string) (Agent, bool) {
	i := slices.IndexFunc(agents, func(a Agent) bool { return a.Name == name || slices.Contains(a.aliases, name) })
	if i < 0 {
		return Agent{}, false
	}
	return agents[i], true
}

// found reports whether the agent is in use on this computer.
func (in *Installer) found(a Agent) bool {
	if a.command != "" {
		if _, ok := in.find(a.command); ok {
			return true
		}
	}
	return a.marks != nil && slices.ContainsFunc(a.marks(in), exists)
}

// commandDirs are the usual places for commands besides PATH: an app started
// from a menu has a shorter PATH than a terminal. (Windows has one PATH.)
func commandDirs(home, goos string) []string {
	if goos == "windows" {
		return nil
	}
	nvm, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin"))
	slices.Reverse(nvm) // the newest first
	return append([]string{
		filepath.Join(home, ".local", "bin"), filepath.Join(home, ".claude", "local"), filepath.Join(home, ".npm-global", "bin"),
		filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".opencode", "bin"), filepath.Join(home, ".volta", "bin"), "/opt/homebrew/bin", "/usr/local/bin",
	}, nvm...)
}

// find locates an agent's command.
func (in *Installer) find(command string) (string, bool) {
	if path, err := in.LookPath(command); err == nil {
		return path, true
	}
	for _, dir := range in.Dirs {
		path := filepath.Join(dir, command)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return path, true
		}
	}
	return "", false
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}
