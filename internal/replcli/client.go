package replcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"memo/internal/api"
	"memo/internal/localkey"
	"memo/internal/logx"
)

// Client is a minimal HTTP client for the subset of the Memo REST API the
// terminal REPL needs. It talks to the exact same endpoints the Flutter
// desktop app uses — no new backend surface.
type Client struct {
	baseURL    string
	httpClient *http.Client // short timeout, for plain JSON calls
	streamHTTP *http.Client // no timeout — SSE responses can run for minutes
	longOpHTTP *http.Client // no timeout — long-running ops (model load) bounded by the caller's context instead
	// token is attached as X-Memo-Token on every request once set via
	// SetToken. Empty by default — every existing caller talks to a
	// 127.0.0.1-bound backend, which never requires one; only needed for
	// `memo remote` (cli_remote.go) against a backend running with --lan
	// (0.0.0.0 bind requires a credential on every non-loopback request —
	// see remoteAuthOK in internal/webserver).
	token string
}

func NewClient(baseURL string) *Client {
	withKey := localkey.Transport{} // where the Memo of this computer asks for one
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Transport: withKey, Timeout: 10 * time.Second},
		streamHTTP: &http.Client{Transport: withKey}, // caller controls duration via ctx
		longOpHTTP: &http.Client{Transport: withKey}, // caller controls duration via ctx
	}
}

// SetToken attaches token as X-Memo-Token on every subsequent request.
func (c *Client) SetToken(token string) { c.token = token }

// doJSON makes a plain request/response JSON call with the default 10s
// timeout — the right choice for anything the backend answers quickly.
func (c *Client) doJSON(ctx context.Context, method, path string, reqBody, respBody any) error {
	return c.doJSONWith(ctx, c.httpClient, method, path, reqBody, respBody)
}

// doJSONWith is doJSON with the HTTP client made explicit, so a call whose
// backend handler can legitimately run far longer than 10s (model loading)
// can use a client with no fixed timeout and rely purely on ctx instead.
func (c *Client) doJSONWith(ctx context.Context, httpClient *http.Client, method, path string, reqBody, respBody any) error {
	var buf bytes.Buffer
	if reqBody != nil {
		if err := json.NewEncoder(&buf).Encode(reqBody); err != nil {
			return err
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("X-Memo-Token", c.token)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s %s: %s (%s)", method, path, resp.Status, errorText(body))
	}

	if respBody != nil {
		return json.NewDecoder(resp.Body).Decode(respBody)
	}
	return nil
}

// errorText is the readable part of an error answer: the "error" field of a
// JSON one, the trimmed text of a plain one.
func errorText(body []byte) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Error != "" {
		return parsed.Error
	}
	return strings.TrimSpace(string(body))
}

// Status checks whether a Memo backend is reachable at baseURL.
func (c *Client) Status(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodGet, "/api/status", nil, nil)
}

// Shutdown asks the backend to stop itself — the same POST /api/shutdown the
// Flutter GUI uses. Expect a transport error on success as often as not: the
// backend exits while answering, so the connection drops before a response
// arrives, which is indistinguishable from a genuine failure. Callers should
// confirm by polling Status rather than trusting the error here.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/shutdown", nil, nil)
}

// CheckVersionUpdate reports the latest available version, or "" if this
// build is already current. Mirrors the Flutter GUI's own update check
// (GET /api/version/check, already wired to app.CheckLatestVersion — an
// external network call server-side, capped at 10s there). The caller
// should pass a short-deadline ctx: this is a best-effort startup nicety,
// not something worth stalling the welcome panel over on a slow or absent
// connection.
func (c *Client) CheckVersionUpdate(ctx context.Context) (latest string, err error) {
	var resp struct {
		Latest string `json:"latest"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/version/check", nil, &resp); err != nil {
		return "", err
	}
	return resp.Latest, nil
}

// GetUILanguage returns the GUI's last-known display language ("tr"/"en",
// or "" if never set) so the CLI's own text can follow it — see
// internal/config's Identity.UILanguage and replcli's SetLanguage.
func (c *Client) GetUILanguage(ctx context.Context) (string, error) {
	var resp struct {
		Language string `json:"language"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/system-prompt/ui-language", nil, &resp); err != nil {
		return "", err
	}
	return resp.Language, nil
}

// SetUILanguage records lang ("tr" or "en") as the language Memo speaks.
func (c *Client) SetUILanguage(ctx context.Context, lang string) error {
	return c.doJSON(ctx, http.MethodPut, "/api/system-prompt/ui-language", map[string]string{"language": lang}, nil)
}

// SetConfigKey changes one setting by its config.yaml name and returns the
// value the backend stored.
func (c *Client) SetConfigKey(ctx context.Context, key, value string) (string, error) {
	var resp struct {
		Value string `json:"value"`
	}
	if err := c.doJSON(ctx, http.MethodPut, "/api/config/key", map[string]string{"key": key, "value": value}, &resp); err != nil {
		return "", err
	}
	return resp.Value, nil
}

// Version returns the connected backend's version string (e.g. "3.1.2"),
// shown in the welcome panel's title line.
func (c *Client) Version(ctx context.Context) (string, error) {
	var resp struct {
		Version string `json:"version"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/version", nil, &resp); err != nil {
		return "", err
	}
	return resp.Version, nil
}

// NewAgentChat creates a fresh agent-mode chat rooted at projectPath and
// returns its chat ID.
func (c *Client) NewAgentChat(ctx context.Context, projectPath string) (string, error) {
	var resp struct {
		ID string `json:"id"`
	}
	// activate=false: the backend's active chat is global, and making this chat
	// the active one would move a desktop app on the same backend to it. (An
	// older backend ignores the field and activates as before.)
	if err := c.doJSON(ctx, http.MethodPost, "/api/agent/chat",
		map[string]any{"project_path": projectPath, "activate": false}, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

// SwitchChat makes id the backend's active chat.
func (c *Client) SwitchChat(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/chats/switch", map[string]string{"id": id}, nil)
}

// SetAgentEnabled turns agent (tool-use) mode on or off for the active chat.
func (c *Client) SetAgentEnabled(ctx context.Context, enabled bool) error {
	return c.doJSON(ctx, http.MethodPut, "/api/agent/enabled", map[string]bool{"enabled": enabled}, nil)
}

// SetWebSearchEnabled turns web-search mode on or off — the same global
// toggle the Flutter GUI's chat top-bar web-search pill drives
// (POST /api/websearch, internal/app/settings.go's UpdateWebSearchConfig).
func (c *Client) SetWebSearchEnabled(ctx context.Context, enabled bool) error {
	return c.doJSON(ctx, http.MethodPost, "/api/websearch", map[string]bool{"enabled": enabled}, nil)
}

// GetWebSearchEnabled reports whether web search is currently on — backs
// /web's bare (no-argument) status report.
func (c *Client) GetWebSearchEnabled(ctx context.Context) (bool, error) {
	var resp struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/websearch", nil, &resp); err != nil {
		return false, err
	}
	return resp.Enabled, nil
}

// StopChat ends whatever is running in chatID. Closing the stream alone does
// not: a turn belongs to its chat and goes on when its client leaves.
func (c *Client) StopChat(ctx context.Context, chatID string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/chats/stop", map[string]string{"chat_id": chatID}, nil)
}

// SendPermission answers a pending tool permission request with policy
// "allow_once", "allow_session", "allow_forever" or "deny_once".
func (c *Client) SendPermission(ctx context.Context, requestID, policy string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/agent/permission",
		map[string]string{"request_id": requestID, "policy": policy}, nil)
}

// PermissionSeen tells the backend that a person has the question in front of
// them, so that it waits longer than for a client nobody watches.
func (c *Client) PermissionSeen(ctx context.Context, requestID string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/agent/permission/seen",
		map[string]any{"request_id": requestID, "visible": true}, nil)
}

// GetAgentAutoPermission reports whether Shift+Tab auto-permission mode
// (internal/agent/pipeline.go's autoPermission flag — every tool call
// auto-approved, no permission_request event ever emitted) is currently on.
// Same endpoint the Flutter GUI's Shift+Tab shortcut uses.
func (c *Client) GetAgentAutoPermission(ctx context.Context) (bool, error) {
	var resp struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/agent/auto-permission", nil, &resp); err != nil {
		return false, err
	}
	return resp.Enabled, nil
}

// SetAgentAutoPermission turns Shift+Tab auto-permission mode on or off.
func (c *Client) SetAgentAutoPermission(ctx context.Context, enabled bool) error {
	return c.doJSON(ctx, http.MethodPut, "/api/agent/auto-permission", map[string]bool{"enabled": enabled}, nil)
}

// SendStream POSTs message to /api/send/stream and invokes onChunk once per
// parsed SSE chunk, in order. It stops when the backend sends done:true, when
// onChunk returns an error, or when ctx is cancelled.
//
// chatID, when non-empty, is sent as chat_id (PLAN_chatid_refactor.md Faz 4)
// so the backend writes into that exact chat instead of whichever one it
// considers globally "active" at the moment the request is handled — the
// REPL always has one (its own session.chatID), so this should be passed on
// every call; an empty chatID exists only for backward-compatible callers
// (e.g. tests exercising the pre-Faz-4 behavior).
func (c *Client) SendStream(ctx context.Context, chatID, message string, onChunk func(api.StreamChunk) error) error {
	return c.SendStreamWith(ctx, chatID, message, SendOptions{}, onChunk)
}

// SendOptions are this client's own settings for one request. They travel WITH
// the request and never change a backend-wide flag, so a REPL and a desktop app
// sharing one backend cannot disturb each other (internal/agent.ClientOptions).
// A nil field means "follow the backend", exactly like a client that sends none.
type SendOptions struct {
	AutoPermission *bool
	WebTools       *bool
}

func (o SendOptions) isZero() bool { return o.AutoPermission == nil && o.WebTools == nil }

// SendStreamWith is SendStream with per-request options.
//
// Cancelling ctx (Esc, Ctrl+C) means "stop this answer", so it also tells the
// backend: closing the connection alone would leave the turn running.
func (c *Client) SendStreamWith(ctx context.Context, chatID, message string, opts SendOptions, onChunk func(api.StreamChunk) error) error {
	err := c.stream(ctx, chatID, message, opts, onChunk)
	if ctx.Err() != nil && chatID != "" {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if stopErr := c.StopChat(stopCtx, chatID); stopErr != nil {
			logx.Printf("REPL: could not stop the turn of chat %s: %v", chatID, stopErr)
		}
	}
	return err
}

func (c *Client) stream(ctx context.Context, chatID, message string, opts SendOptions, onChunk func(api.StreamChunk) error) error {
	body := map[string]any{"message": message}
	if chatID != "" {
		body["chat_id"] = chatID
	}
	if !opts.isZero() {
		o := map[string]any{}
		if opts.AutoPermission != nil {
			o["auto_permission"] = *opts.AutoPermission
		}
		if opts.WebTools != nil {
			o["web_tools"] = *opts.WebTools
		}
		body["options"] = o
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/send/stream", &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.streamHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("POST /api/send/stream: %s (%s)", resp.Status, strings.TrimSpace(string(body)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		chunk, ok := ParseSSELine(scanner.Text())
		if !ok {
			continue
		}
		if err := onChunk(chunk); err != nil {
			return err
		}
		if chunk.Done {
			return nil
		}
	}
	return scanner.Err()
}
