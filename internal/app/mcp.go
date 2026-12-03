// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/config"
	"memo/internal/mcpserver"
	"memo/internal/remoteauth"
)

// mcpBackend adapts App to mcpserver.Backend. A separate type rather than
// methods on App so the MCP-facing names (Enabled, CallTool…) do not leak
// into App's already very wide method set.
type mcpBackend struct{ a *App }

var _ mcpserver.Backend = mcpBackend{}

// MCPHandler returns the http.Handler for /mcp, built once. The webserver
// mounts it behind a loopback-only gate (handlers_mcp.go).
func (a *App) MCPHandler() http.Handler {
	a.mcpOnce.Do(func() {
		a.mcpHandler = mcpserver.NewHandler(mcpBackend{a})
	})
	return a.mcpHandler
}

func (b mcpBackend) Enabled() bool {
	b.a.cfgMu.RLock()
	defer b.a.cfgMu.RUnlock()
	return b.a.cfg.MCP.Enabled
}

func (b mcpBackend) Authenticate(token string) (mcpserver.Client, bool) {
	b.a.cfgMu.RLock()
	defer b.a.cfgMu.RUnlock()
	for _, c := range b.a.cfg.MCP.Clients {
		if remoteauth.VerifyTokenHash(c.TokenHash, token) {
			return mcpserver.Client{ID: c.ID, Name: c.Name, Groups: slices.Clone(c.Groups)}, true
		}
	}
	return mcpserver.Client{}, false
}

func (b mcpBackend) ToolSpec(name string) (mcpserver.ToolSpec, bool) {
	if b.a.agentExecutor == nil {
		return mcpserver.ToolSpec{}, false
	}
	def, ok := b.a.agentExecutor.Registry().Get(name)
	if !ok || def.SkillOwner != "" {
		return mcpserver.ToolSpec{}, false
	}
	return mcpserver.ToolSpec{
		Name:        def.Name,
		Description: def.Description,
		InputSchema: def.Parameters,
		ReadOnly:    def.DangerLevel == agent.Safe,
	}, true
}

// errMCPToolNotSafe guards the step-by-step rollout: until Memo-side
// approval for MCP sessions exists (PLAN_mcp_server.md Adım 6), only tools
// that never prompt may run, whatever the groups say.
var errMCPToolNotSafe = errors.New("this Memo tool needs an approval flow that the MCP server does not support yet")

func (b mcpBackend) CallTool(ctx context.Context, sessionID, name string, args json.RawMessage) (string, error) {
	ex := b.a.agentExecutor
	if ex == nil {
		return "", errors.New("Memo's agent is not ready yet")
	}
	def, ok := ex.Registry().Get(name)
	if !ok {
		return "", fmt.Errorf("unknown tool: %s", name)
	}
	if def.DangerLevel != agent.Safe {
		return "", errMCPToolNotSafe
	}
	b.a.noteFeature("mcp_server")
	return ex.ExecuteToolCall(ctx, sessionID, name, args, nil)
}

func (b mcpBackend) Version() string { return b.a.GetVersion() }

// GetMCPStatus returns the MCP server's switch, its clients (token hashes
// never leave the backend: MCPClient.TokenHash is json:"-") and the tool
// groups a client can be given.
func (a *App) GetMCPStatus() (enabled bool, clients []config.MCPClient, groups []string) {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	clients = slices.Clone(a.cfg.MCP.Clients)
	if clients == nil {
		clients = []config.MCPClient{}
	}
	return a.cfg.MCP.Enabled, clients, mcpserver.KnownGroups()
}

// SetMCPEnabled turns the MCP server on or off and persists the choice.
func (a *App) SetMCPEnabled(enabled bool) error {
	a.cfgMu.Lock()
	a.cfg.MCP.Enabled = enabled
	cfg := a.cfg
	a.cfgMu.Unlock()
	return config.Save(cfg)
}

// CreateMCPClient registers a new MCP client and returns its token. The
// token is shown this once; only its hash is persisted. An empty groups
// list means mcpserver.DefaultGroups.
func (a *App) CreateMCPClient(name string, groups []string) (config.MCPClient, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return config.MCPClient{}, "", errors.New("client name is required")
	}
	if len(groups) == 0 {
		groups = slices.Clone(mcpserver.DefaultGroups)
	}
	for _, g := range groups {
		if !mcpserver.KnownGroup(g) {
			return config.MCPClient{}, "", fmt.Errorf("unknown tool group %q", g)
		}
	}
	token := "memo-mcp-" + strings.TrimPrefix(remoteauth.GenerateDeviceToken(), "memo-")
	client := config.MCPClient{
		ID:        remoteauth.GenerateDeviceID(),
		Name:      name,
		TokenHash: remoteauth.HashToken(token),
		Groups:    slices.Compact(slices.Sorted(slices.Values(groups))),
		CreatedAt: time.Now().UTC().Truncate(time.Second),
	}
	a.cfgMu.Lock()
	a.cfg.MCP.Clients = append(a.cfg.MCP.Clients, client)
	cfg := a.cfg
	a.cfgMu.Unlock()
	if err := config.Save(cfg); err != nil {
		return config.MCPClient{}, "", err
	}
	return client, token, nil
}

// DeleteMCPClient revokes a client; its token stops working immediately.
func (a *App) DeleteMCPClient(id string) error {
	a.cfgMu.Lock()
	before := len(a.cfg.MCP.Clients)
	a.cfg.MCP.Clients = slices.DeleteFunc(a.cfg.MCP.Clients, func(c config.MCPClient) bool { return c.ID == id })
	removed := len(a.cfg.MCP.Clients) != before
	cfg := a.cfg
	a.cfgMu.Unlock()
	if !removed {
		return fmt.Errorf("no MCP client with id %q", id)
	}
	return config.Save(cfg)
}
