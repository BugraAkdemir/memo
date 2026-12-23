// SPDX-License-Identifier: AGPL-3.0-or-later

package replcli

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// MCPClientInfo is one MCP client as /api/mcp lists it (never its token).
type MCPClientInfo struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Groups      []string  `json:"groups"`
	MemoryScope string    `json:"memory_scope"`
	CreatedAt   time.Time `json:"created_at"`
}

// MCPStatus is GET /api/mcp/config.
type MCPStatus struct {
	Enabled bool            `json:"enabled"`
	Clients []MCPClientInfo `json:"clients"`
	Groups  []string        `json:"groups"`
	URL     string          `json:"url"`
}

// GetMCPStatus returns the MCP server switch, its clients and endpoint.
func (c *Client) GetMCPStatus(ctx context.Context) (MCPStatus, error) {
	var st MCPStatus
	err := c.doJSON(ctx, http.MethodGet, "/api/mcp/config", nil, &st)
	return st, err
}

// SetMCPEnabled turns the MCP server on or off.
func (c *Client) SetMCPEnabled(ctx context.Context, enabled bool) error {
	return c.doJSON(ctx, http.MethodPut, "/api/mcp/config", map[string]bool{"enabled": enabled}, nil)
}

// CreateMCPClient registers a client and returns it with its one-time token
// and the endpoint URL.
func (c *Client) CreateMCPClient(ctx context.Context, name string, groups []string, memoryScope string) (MCPClientInfo, string, string, error) {
	var resp struct {
		Client MCPClientInfo `json:"client"`
		Token  string        `json:"token"`
		URL    string        `json:"url"`
	}
	body := map[string]any{"name": name, "groups": groups, "memory_scope": memoryScope}
	err := c.doJSON(ctx, http.MethodPost, "/api/mcp/clients", body, &resp)
	return resp.Client, resp.Token, resp.URL, err
}

// DeleteMCPClient revokes a client.
func (c *Client) DeleteMCPClient(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/mcp/clients/"+url.PathEscape(id), nil, nil)
}

// UpdateMCPClient changes a client's groups (nil keeps them) and memory
// scope ("" keeps it); its token stays the same.
func (c *Client) UpdateMCPClient(ctx context.Context, id string, groups []string, memoryScope string) (MCPClientInfo, error) {
	var resp struct {
		Client MCPClientInfo `json:"client"`
	}
	body := map[string]any{"memory_scope": memoryScope}
	if groups != nil {
		body["groups"] = groups
	}
	err := c.doJSON(ctx, http.MethodPatch, "/api/mcp/clients/"+url.PathEscape(id), body, &resp)
	return resp.Client, err
}

// MCPApproval is an MCP call waiting for the user's answer.
type MCPApproval struct {
	ID        string    `json:"id"`
	Client    string    `json:"client"`
	Tool      string    `json:"tool"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresIn int       `json:"expires_in"` // seconds left
}

// ListMCPApprovals returns the calls waiting for an answer.
func (c *Client) ListMCPApprovals(ctx context.Context) ([]MCPApproval, error) {
	var resp struct {
		Approvals []MCPApproval `json:"approvals"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/mcp/approvals", nil, &resp)
	return resp.Approvals, err
}

// ResolveMCPApproval approves or refuses a waiting call.
func (c *Client) ResolveMCPApproval(ctx context.Context, id string, approve bool) error {
	return c.doJSON(ctx, http.MethodPost, "/api/mcp/approvals/"+url.PathEscape(id), map[string]bool{"approve": approve}, nil)
}
