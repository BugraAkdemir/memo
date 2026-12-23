// SPDX-License-Identifier: AGPL-3.0-or-later
package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"memo/internal/config"
	"memo/internal/mcpserver"
)

// mcpBridge is the optional slice of the app the MCP endpoints need
// (internal/app/mcp.go). An optional interface, type-asserted on s.bridge,
// rather than new FullBridge methods, so the many test fakes implementing
// FullBridge stay untouched.
type mcpBridge interface {
	MCPHandler() http.Handler
	GetMCPStatus() (enabled bool, clients []config.MCPClient, groups []string)
	SetMCPEnabled(enabled bool) error
	CreateMCPClient(name string, groups []string, memoryScope string) (config.MCPClient, string, error)
	DeleteMCPClient(id string) error
	UpdateMCPClient(id string, groups []string, memoryScope string) (config.MCPClient, error)
}

// mcpApprovalBridge answers MCP calls waiting for the user
// (internal/app/mcp.go). Listing goes through MCPApprovalsJSON, typed as
// any, because this package cannot import app.
type mcpApprovalBridge interface {
	ResolveMCPApproval(id string, approve bool) error
}

// mcpAgentBridge connects the coding agents on this computer
// (internal/app/mcp_agents.go).
type mcpAgentBridge interface {
	MCPAgents(ctx context.Context, port int) (any, error)
	ConnectMCPAgent(ctx context.Context, name string, port int) (any, error)
	DisconnectMCPAgent(ctx context.Context, name string, port int) error
	MCPSnippets(token string, port int) any
	CheckMCP(ctx context.Context, folder string) any
}

func (s *Server) mcp() (mcpBridge, bool) {
	mb, ok := s.bridge.(mcpBridge)
	return mb, ok
}

// handleMCP serves the MCP Streamable HTTP endpoint. Loopback only for now
// (PLAN_mcp_server.md §8.5): a request from another machine, or one coming
// through a local reverse proxy/tunnel (isForwardedRequest), is refused even
// with a valid client token — remote MCP is a separate, explicit decision.
// Unlike the rest of the loopback API, being local is not enough either:
// mcpserver.NewHandler requires a client token on every request.
func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.mcp()
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if !fromThisComputer(r) {
		http.Error(w, "forbidden: Memo's MCP server only accepts connections from this machine", http.StatusForbidden)
		return
	}
	mb.MCPHandler().ServeHTTP(w, r)
}

// handleMCPConfig: GET returns the switch, the clients (no token hashes),
// the available groups and the endpoint URL; PUT {"enabled": bool} flips
// the switch.
func (s *Server) handleMCPConfig(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.mcp()
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		enabled, clients, groups := mb.GetMCPStatus()
		writeJSON(w, map[string]any{
			"enabled": enabled,
			"clients": clients,
			"groups":  groups,
			"url":     s.mcpURL(),
		})
	case http.MethodPut:
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := mb.SetMCPEnabled(body.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "GET or PUT only", http.StatusMethodNotAllowed)
	}
}

// handleMCPClients: POST {"name", "groups", "memory_scope"} creates a client
// and returns its token — the only time the token is ever shown.
func (s *Server) handleMCPClients(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.mcp()
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Name        string   `json:"name"`
		Groups      []string `json:"groups"`
		MemoryScope string   `json:"memory_scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	client, token, err := mb.CreateMCPClient(body.Name, body.Groups, body.MemoryScope)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	out := map[string]any{"client": client, "token": token, "url": s.mcpURL()}
	if ab, ok := s.bridge.(mcpAgentBridge); ok {
		out["snippets"] = ab.MCPSnippets(token, s.GetPort())
	}
	writeJSON(w, out)
}

// fromThisComputer: connecting an agent edits files of the person at this
// computer, so a phone or another PC may neither do nor see it.
func fromThisComputer(r *http.Request) bool {
	return isLoopbackIP(requestIP(r)) && !isForwardedRequest(r)
}

// handleMCPAgents: GET lists the coding agents found on this computer or
// connected, with "local": false and no agents for a caller elsewhere.
func (s *Server) handleMCPAgents(w http.ResponseWriter, r *http.Request) {
	ab, ok := s.bridge.(mcpAgentBridge)
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if !fromThisComputer(r) {
		writeJSON(w, map[string]any{"local": false, "agents": []any{}})
		return
	}
	agents, err := ab.MCPAgents(r.Context(), s.GetPort())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"local": true, "agents": agents})
}

// handleMCPAgent: POST /api/mcp/agents/{name} connects an agent (or repairs
// its connection) and turns the MCP server on, DELETE disconnects it.
func (s *Server) handleMCPAgent(w http.ResponseWriter, r *http.Request) {
	ab, ok := s.bridge.(mcpAgentBridge)
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if !fromThisComputer(r) {
		http.Error(w, "forbidden: agents can only be connected on the computer Memo runs on", http.StatusForbidden)
		return
	}
	// The browser on this computer is local too: a web page the person visits
	// must not be able to start an agent's command.
	if origin := r.Header.Get("Origin"); origin != "" && !isLoopbackOrigin(origin) {
		http.Error(w, "forbidden: not from another website", http.StatusForbidden)
		return
	}
	name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	switch r.Method {
	case http.MethodPost:
		res, err := ab.ConnectMCPAgent(r.Context(), name, s.GetPort())
		if err != nil {
			// As JSON: the app shows this text and hides any other body.
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, res)
	case http.MethodDelete:
		if err := ab.DisconnectMCPAgent(r.Context(), name, s.GetPort()); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "POST or DELETE only", http.StatusMethodNotAllowed)
	}
}

// handleMCPCheck: GET ?folder= is the backend's half of `memo mcp doctor`.
func (s *Server) handleMCPCheck(w http.ResponseWriter, r *http.Request) {
	ab, ok := s.bridge.(mcpAgentBridge)
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, ab.CheckMCP(r.Context(), r.URL.Query().Get("folder")))
}

// handleMCPClient: DELETE /api/mcp/clients/{id} revokes a client; PATCH
// {"groups"?, "memory_scope"?} changes what it may use, keeping its token.
func (s *Server) handleMCPClient(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.mcp()
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodDelete && r.Method != http.MethodPatch {
		http.Error(w, "DELETE or PATCH only", http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if id == "" {
		http.Error(w, "missing client id", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodPatch {
		var body struct {
			Groups      []string `json:"groups"` // absent: keep
			MemoryScope string   `json:"memory_scope"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		client, err := mb.UpdateMCPClient(id, body.Groups, body.MemoryScope)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"client": client})
		return
	}
	if err := mb.DeleteMCPClient(id); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) mcpURL() string {
	return "http://127.0.0.1:" + strconv.Itoa(s.GetPort()) + "/mcp"
}

// handleMCPApprovals: GET lists the MCP calls waiting for the user's
// answer (actions group, clients without elicitation).
func (s *Server) handleMCPApprovals(w http.ResponseWriter, r *http.Request) {
	lister, ok := s.bridge.(interface{ MCPApprovalsJSON() any })
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"approvals": lister.MCPApprovalsJSON()})
}

// handleMCPApproval: POST /api/mcp/approvals/{id} {"approve": bool}. 410 when
// the call has expired, 409 when it was answered already.
func (s *Server) handleMCPApproval(w http.ResponseWriter, r *http.Request) {
	ab, ok := s.bridge.(mcpApprovalBridge)
	if !ok {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Approve bool `json:"approve"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if err := ab.ResolveMCPApproval(id, body.Approve); err != nil {
		// The answer had no effect; the app tells the person which of the
		// two it was.
		status := http.StatusGone // expired
		if errors.Is(err, mcpserver.ErrApprovalAnswered) {
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
