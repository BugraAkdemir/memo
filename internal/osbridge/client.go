package osbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

// DefaultSocketPath is where Hale's system service listens. KORTEKS_SYSD_SOCKET
// overrides it (tests, and memo.service names it explicitly).
const DefaultSocketPath = "/run/hale/sysd.sock"

// What the service answers to an action. Every decision comes back with HTTP 200;
// 4xx only means the request itself was malformed.
const (
	StatusOK              = "ok"
	StatusFailed          = "failed"
	StatusDenied          = "denied"           // refused by the person or by the rules of the computer
	StatusPendingApproval = "pending_approval" // nobody has decided yet; the same request again waits on
	StatusRunning         = "running"          // approved, not finished; the same request again waits on
)

// ErrUnreachable means the service is not there, so nothing was done.
var ErrUnreachable = errors.New("the system service does not answer")

// maxAnswer bounds what is read from the socket (service logs can be long).
const maxAnswer = 4 << 20

// ActionRequest is the body of POST /v1/execute. There is no way to approve an
// action from here: only the approval screen can.
type ActionRequest struct {
	Tool         string            `json:"tool"`
	Action       string            `json:"action"`
	TargetSubvol string            `json:"target_subvol,omitempty"`
	Args         map[string]string `json:"args,omitempty"`
	// Reason is what the person asked for, in their own words. The approval
	// screen shows it as a quote.
	Reason string `json:"reason,omitempty"`
}

// ActionResult is what the service answered.
type ActionResult struct {
	Status        string `json:"status"`
	Ring          int    `json:"ring"`
	SnapshotID    string `json:"snapshot_id,omitempty"`
	Output        string `json:"output,omitempty"`
	Reason        string `json:"reason,omitempty"`
	UndoAvailable bool   `json:"undo_available"`
	// Text says it in words for the person, by language ("tr", "en").
	Text map[string]string `json:"text,omitempty"`
}

// Client talks to the system service over its Unix socket.
type Client struct {
	SocketPath string
	HTTP       *http.Client
}

// NewClient creates an osbridge client pointing to socketPath (or DefaultSocketPath).
func NewClient(socketPath string) *Client {
	if socketPath == "" {
		if env := os.Getenv("KORTEKS_SYSD_SOCKET"); env != "" {
			socketPath = env
		} else {
			socketPath = DefaultSocketPath
		}
	}
	return &Client{
		SocketPath: socketPath,
		HTTP: &http.Client{
			// A request that needs approval is held for up to 45 seconds.
			Timeout: 60 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
				},
			},
		},
	}
}

// Execute asks the service for one action and returns its decision.
func (c *Client) Execute(ctx context.Context, req ActionRequest) (*ActionResult, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/v1/execute", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("the system service did not understand the request (%d): %s", resp.StatusCode, string(body))
	}
	var out ActionResult
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("unreadable answer from the system service: %w", err)
	}
	return &out, nil
}

// Health returns what the service says about itself.
func (c *Client) Health(ctx context.Context) (string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/v1/health", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("system service health check failed (%d): %s", resp.StatusCode, string(body))
	}
	return string(body), nil
}

// Rollback undoes an earlier action by its event id.
func (c *Client) Rollback(ctx context.Context, snapshotID string) (string, error) {
	raw, _ := json.Marshal(map[string]string{"snapshot_id": snapshotID})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/v1/rollback", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("undo failed (%d): %s", resp.StatusCode, string(body))
	}
	return string(body), nil
}

// SetMode changes how much the assistant may do alone ("locked", "hybrid",
// "autonomous"). Raising it needs approval like any other action.
func (c *Client) SetMode(ctx context.Context, mode string) (string, error) {
	raw, _ := json.Marshal(map[string]string{"mode": mode})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/v1/mode", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("changing the mode failed (%d): %s", resp.StatusCode, string(body))
	}
	return string(body), nil
}
