// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"path/filepath"
	"slices"

	"memo/internal/config"
	"memo/internal/mcpinstall"
	"memo/internal/mcpserver"
)

// "Connect your agents" in the app: the same code as `memo mcp install`, run
// by the backend. port is where this backend listens.

// newMCPInstaller is a variable so tests never touch the user's real agents.
var newMCPInstaller = func(a *App, port int) (*mcpinstall.Installer, error) {
	return mcpinstall.New(appMCPClients{a}, filepath.Join(config.ConfigDir(), "mcp-installs.json"), config.DataDir(), port)
}

// appMCPClients lets the installer manage clients without going over HTTP.
type appMCPClients struct{ a *App }

func (m appMCPClients) CreateClient(_ context.Context, name string, groups []string, scope string) (mcpinstall.Client, string, error) {
	c, token, err := m.a.CreateMCPClient(name, groups, scope)
	return mcpinstall.Client{ID: c.ID, Groups: c.Groups, Scope: c.MemoryScope}, token, err
}

func (m appMCPClients) DeleteClient(_ context.Context, id string) error {
	return m.a.DeleteMCPClient(id)
}

func (m appMCPClients) ClientByID(_ context.Context, id string) (mcpinstall.Client, bool, error) {
	_, clients, _ := m.a.GetMCPStatus()
	i := slices.IndexFunc(clients, func(c config.MCPClient) bool { return c.ID == id })
	if i < 0 {
		return mcpinstall.Client{}, false, nil
	}
	return mcpinstall.Client{ID: id, Groups: clients[i].Groups, Scope: clients[i].MemoryScope}, true, nil
}

// MCPAgents lists the agents found on this computer or connected
// ([]mcpinstall.State; any, like the other optional bridge methods).
func (a *App) MCPAgents(ctx context.Context, port int) (any, error) {
	in, err := newMCPInstaller(a, port)
	if err != nil {
		return nil, err
	}
	return in.States(ctx)
}

// ConnectMCPAgent connects one agent, or repairs its connection, and turns
// the MCP server on: the person has just asked for exactly that.
func (a *App) ConnectMCPAgent(ctx context.Context, name string, port int) (any, error) {
	a.mcpInstallMu.Lock()
	defer a.mcpInstallMu.Unlock()
	in, err := newMCPInstaller(a, port)
	if err != nil {
		return nil, err
	}
	res, err := in.Install(ctx, name, mcpinstall.Options{Skill: true})
	if err != nil {
		return nil, err
	}
	if enabled, _, _ := a.GetMCPStatus(); !enabled {
		if err := a.SetMCPEnabled(true); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// DisconnectMCPAgent undoes ConnectMCPAgent (or `memo mcp install`).
func (a *App) DisconnectMCPAgent(ctx context.Context, name string, port int) error {
	a.mcpInstallMu.Lock()
	defer a.mcpInstallMu.Unlock()
	in, err := newMCPInstaller(a, port)
	if err != nil {
		return err
	}
	removed, err := in.Uninstall(ctx, []string{name})
	for _, r := range removed {
		if r.Err != nil {
			return r.Err
		}
	}
	return err
}

// MCPSnippets is the setup to paste for a client made by hand
// ([]mcpinstall.Snippet).
func (a *App) MCPSnippets(token string, port int) any {
	in, err := newMCPInstaller(a, port)
	if err != nil {
		return []mcpinstall.Snippet{}
	}
	return in.Snippets(token)
}

// MCPCheck is what `memo mcp doctor` asks the backend.
type MCPCheck struct {
	Version     string                `json:"version"`
	Enabled     bool                  `json:"enabled"`
	Memory      mcpserver.MemoryState `json:"memory"`
	ProjectRoot string                `json:"project_root,omitempty"` // the Memo project folder is in
	// CannotBeProject says why folder can never be a Memo project.
	CannotBeProject string `json:"cannot_be_project,omitempty"`
}

// CheckMCP reports the state behind the tools, for an agent working in
// folder. It registers nothing.
func (a *App) CheckMCP(ctx context.Context, folder string) any {
	enabled, _, _ := a.GetMCPStatus()
	c := MCPCheck{Version: a.GetVersion(), Enabled: enabled, Memory: a.mcpMemoryState(ctx)}
	if folder == "" {
		return c
	}
	if _, root, ok := (mcpBackend{a}).ProjectForPaths([]string{folder}); ok {
		c.ProjectRoot = root
	} else if _, err := a.projectManager().Guard().Check(folder); err != nil {
		c.CannotBeProject = err.Error()
	}
	return c
}
