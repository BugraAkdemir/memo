package webserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/provider"
)

// providersBridge is the stub bridge with a real provider list.
type providersBridge struct {
	*swarmStubBridge
	list []provider.ProviderConfig
}

func (b *providersBridge) GetProviders() []provider.ProviderConfig { return b.list }

func restrictedBridge() *providersBridge {
	return &providersBridge{
		swarmStubBridge: &swarmStubBridge{
			sessionRole: func(token string) (string, bool) {
				if token == "admin-session" {
					return "admin", true
				}
				return "user", true
			},
			sessionPermissions: func(token string) (config.AccountPermissions, bool) {
				if token == "admin-session" {
					return config.AccountPermissions{Models: true}, true
				}
				return config.AccountPermissions{}, true // every box unchecked
			},
			devGatewayTokenValue: "memo-gateway-secret-123456",
		},
		list: []provider.ProviderConfig{{Name: "p", Type: provider.ProviderCustom, APIKey: "sk-live-SECRET-abcdef1234"}},
	}
}

func startRestricted(t *testing.T) string {
	t.Helper()
	port := freePort(t)
	s := New(restrictedBridge())
	if err := s.StartHTTPWithAddr(port, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Stop() })
	waitForListening(t, port)
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func do(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	// A live stream that answers after all never ends by itself.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	req.Header.Set("X-Memo-Token", token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestDestructiveEndpoints_AdminOnly was found live: a "user" account with
// every permission box unchecked shut the backend down with one POST, and
// could equally export a full backup (every chat, the memory DB, and
// providers.json together with the machine key that decrypts it), import
// over all data, wipe it, or uninstall Memo — none of these handlers
// checked anything.
func TestDestructiveEndpoints_AdminOnly(t *testing.T) {
	base := startRestricted(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/export"},
		{"POST", "/api/import"},
		{"POST", "/api/wipe"},
		{"POST", "/api/uninstall"},
		{"POST", "/api/shutdown"},
		// Any setting of config.yaml by name (memo config set).
		{"PUT", "/api/config/key"},
		{"POST", "/api/cli/remove"},
		{"POST", "/api/cli/reinstall"},
		{"POST", "/api/sync/pull"},
		{"POST", "/api/sync/now"},
		{"POST", "/api/sync/disconnect"},
		{"GET", "/api/sync/status"},
		{"GET", "/api/backups"},
		{"PUT", "/api/backups"},
		{"POST", "/api/backups/restore"},
		{"PUT", "/api/sync/settings"},
		{"POST", "/api/dev-gateway/token/rotate"},
		{"GET", "/api/dev-gateway/logs"},
		{"PUT", "/api/dev-gateway/config"},
		// Signing a vendor account in or out of the bundled CLIProxyAPI sidecar
		// is a state-changing admin write. Reading which accounts are signed in
		// needs the Models permission (see the list of an account without any).
		{"POST", "/api/subscriptions"},
		{"POST", "/api/v1/wipe"},
		// Starting an update replaces the program (and downloads and runs code):
		// reading the check/status is ambient, applying is an admin action.
		{"POST", "/api/update/apply"},
		// Answering the telemetry question, resetting its id and deleting the
		// server-side data change the whole install; reading the status is ambient.
		{"POST", "/api/telemetry/consent"},
		{"POST", "/api/telemetry/reset-id"},
		{"POST", "/api/telemetry/delete"},
		// Dismissing is written to the settings; reading the notices is ambient.
		{"POST", "/api/notices/dismiss"},
		{"PUT", "/api/privacy/only-this-computer"},
		{"PUT", "/api/pause"},
		{"GET", "/api/twin/events"},
		{"GET", "/api/v1/twin/events"},
		{"POST", "/api/twin/approve_action"},
		{"POST", "/api/v1/twin/approve_action"},
		{"POST", "/api/twin/hold_action"},
		{"POST", "/api/v1/twin/hold_action"},
		{"GET", "/api/message-reading"},
		{"PUT", "/api/message-reading"},
		{"POST", "/api/mail/security/check"},
		{"GET", "/api/mail/accounts"},
		{"DELETE", "/api/mail/accounts"},
		{"GET", "/api/mail/autodiscover"},
		{"POST", "/api/mail/oauth/start"},
		{"GET", "/api/mail/oauth/status"},
		{"POST", "/api/mail/oauth/manual"},
		{"POST", "/api/mail/accounts/password"},
		{"GET", "/api/mail/inbox"},
		{"GET", "/api/mail/message"},
		{"GET", "/api/mail/attachment"},
		{"GET", "/api/mail/search"},
		{"POST", "/api/mail/send"},
		{"POST", "/api/mail/draft"},
		{"POST", "/api/mail/sync"},
		{"PUT", "/api/mail/settings"},
		// These edit the agents' configuration of the person at this computer.
		{"GET", "/api/mcp/agents"},
		{"POST", "/api/mcp/agents/codex"},
		{"DELETE", "/api/mcp/agents/codex"},
		{"GET", "/api/mcp/check"},
		// What the owner told Memo about themselves, which mails came in, what
		// Memo noticed about their day, whose Google account holds the backup.
		{"GET", "/api/system-prompt"},
		{"GET", "/api/incognito-prompt"},
		{"GET", "/api/code-mode/prompt"},
		{"GET", "/api/sync/account"},
		{"GET", "/api/events"},
		{"GET", "/api/v1/events"},
		{"GET", "/api/proactive/pending"},
		{"GET", "/api/proactive/patterns"},
	} {
		if st, _ := do(t, c.method, base+c.path, "user-session", "{}"); st != http.StatusForbidden {
			t.Errorf("%s %s as a restricted user: status %d, want 403", c.method, c.path, st)
		}
	}
	// An admin session still gets through (the stub's wipe is a no-op).
	if st, body := do(t, "POST", base+"/api/wipe", "admin-session", "{}"); st != http.StatusOK {
		t.Errorf("POST /api/wipe as admin: status %d (%s), want 200", st, body)
	}
}

// TestSecretsAreRedactedForAccountsThatMayNotManageThem: the provider list
// is read by every client (the chat header's model picker), but it used to
// carry every API key in plaintext; the dev-gateway token likewise.
func TestSecretsAreRedactedForAccountsThatMayNotManageThem(t *testing.T) {
	base := startRestricted(t)

	_, body := do(t, "GET", base+"/api/providers", "user-session", "")
	if strings.Contains(body, "SECRET") {
		t.Errorf("restricted user got a plaintext API key: %s", body)
	}
	var list []map[string]any
	json.Unmarshal([]byte(body), &list)
	if len(list) != 1 || list[0]["api_key"] != "••••1234" {
		t.Errorf("restricted provider list = %s, want the key masked but present", body)
	}
	if _, body := do(t, "GET", base+"/api/providers", "admin-session", ""); !strings.Contains(body, "sk-live-SECRET-abcdef1234") {
		t.Errorf("admin should still get the real key to edit it: %s", body)
	}

	if _, body := do(t, "GET", base+"/api/dev-gateway/config", "user-session", ""); strings.Contains(body, "gateway-secret") {
		t.Errorf("restricted user got the dev-gateway token: %s", body)
	}
	if _, body := do(t, "GET", base+"/api/dev-gateway/config", "admin-session", ""); !strings.Contains(body, "memo-gateway-secret-123456") {
		t.Errorf("admin should get the dev-gateway token: %s", body)
	}
}

func TestRedactSecrets_NestedAndShortValues(t *testing.T) {
	in := map[string]any{"a": []any{map[string]any{"api_key": "abc", "token": "0123456789xyz"}}, "token_path": "/keep/me"}
	out, _ := json.Marshal(redactSecrets(in))
	got := string(out)
	for _, want := range []string{`"api_key":"••••"`, `"token":"••••9xyz"`, `"token_path":"/keep/me"`} {
		if !strings.Contains(got, want) {
			t.Errorf("redactSecrets = %s, missing %s", got, want)
		}
	}
}

// The model selector's endpoint spends a STORED provider key (it lists models
// and switches the model server-side), so it must be gated like the provider
// list itself — unlike /api/providers/models, which only uses a key the caller
// supplies.
func TestProviderModelEndpoint_NeedsTheModelsPermission(t *testing.T) {
	base := startRestricted(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/providers/model?name=p", ""},
		{"PUT", "/api/providers/model", `{"name":"p","model":"x"}`},
	} {
		if st, _ := do(t, c.method, base+c.path, "user-session", c.body); st != http.StatusForbidden {
			t.Errorf("%s %s without the models permission: status %d, want 403", c.method, c.path, st)
		}
	}
	if st, body := do(t, "GET", base+"/api/providers/model?name=p", "admin-session", ""); st != http.StatusOK {
		t.Errorf("GET as an account that has the permission: status %d (%s), want 200", st, body)
	}
	if st, _ := do(t, "GET", base+"/api/providers/model", "admin-session", ""); st != http.StatusBadRequest {
		t.Errorf("GET without ?name: status %d, want 400", st)
	}
	if st, _ := do(t, "PUT", base+"/api/providers/model", "admin-session", `{"name":"p"}`); st != http.StatusBadRequest {
		t.Errorf("PUT without a model: status %d, want 400", st)
	}
}

// TestAccountWithoutPermissionsCanOnlyChat: the account dialog promises "with
// nothing checked, the account can only chat". Such an account used to be able
// to start Self-Driving lists (tools run without asking), answer the questions
// another person's agent asked, rewrite the system prompt, remove skills and
// switch memory off for everybody. It could also read the calendar and what
// the owner had Memo do.
func TestAccountWithoutPermissionsCanOnlyChat(t *testing.T) {
	base := startRestricted(t)
	refused := []struct{ method, path string }{
		{"POST", "/api/tasklists"},
		{"POST", "/api/tasklists/x/start"},
		{"PUT", "/api/tasklists/x/plan"},
		{"DELETE", "/api/tasklists/x"},
		{"PUT", "/api/taskloop/settings"},
		{"POST", "/api/tasks/x/resume"},
		{"POST", "/api/v1/tasks/x/inject"},
		{"POST", "/api/agent/permission"},
		{"POST", "/api/v1/agent/permission"},
		{"GET", "/api/livemode/session"},
		{"PUT", "/api/livemode/active"},
		{"PUT", "/api/livemode/engines"},
		{"POST", "/api/send/cli-stream"},
		{"POST", "/api/chats/cli-provider"},
		{"POST", "/api/chats/cli-workdir"},
		{"POST", "/api/chats/cli-model"},
		{"POST", "/api/chats/code-mode"},
		{"POST", "/api/chats/code-submode"},
		{"PUT", "/api/system-prompt"},
		{"POST", "/api/system-prompt/reset"},
		{"PUT", "/api/system-prompt/ui-language"},
		{"PUT", "/api/system-prompt/minimal-mode"},
		{"PUT", "/api/system-prompt/minimal-mode/overrides"},
		{"PUT", "/api/incognito-prompt"},
		{"POST", "/api/code-mode/prompt"},
		{"POST", "/api/code-mode/prompt/reset"},
		{"PUT", "/api/memory/enabled"},
		{"PUT", "/api/whisper/enabled"},
		{"PUT", "/api/orchestra/config"},
		{"POST", "/api/websearch"},
		{"PUT", "/api/browser"},
		{"POST", "/api/browser/install"},
		{"PUT", "/api/proactive/settings"},
		{"POST", "/api/proactive/respond"},
		{"POST", "/api/proactive/patterns/forget"},
		{"POST", "/api/proactive/clear"},
		{"POST", "/api/skills/install"},
		{"DELETE", "/api/skills/remove/x"},
		{"PUT", "/api/mood/settings"},
		{"PUT", "/api/mood/self-interest"},
		{"PUT", "/api/mood/system-management"},
		{"POST", "/api/swarm/host/create"},
		{"POST", "/api/swarm/host/start"},
		{"POST", "/api/swarm/join"},
		{"PUT", "/api/tts/providers"},
		{"PUT", "/api/stt/providers"},
		{"DELETE", "/api/models/local"},
		{"DELETE", "/api/tts/voices"},
		{"POST", "/api/tts/voices/select"},
		{"GET", "/api/whatsapp/messages"},
		{"GET", "/api/whatsapp/chats"},
		{"GET", "/api/whatsapp/search"},
		{"GET", "/api/calendar/events"},
		{"GET", "/api/v1/calendar/events"},
		{"GET", "/api/calendar/events/x"},
		{"GET", "/api/calendar/changes"},
		{"GET", "/api/calendar/settings"},
		{"GET", "/api/calendar/reminders"},
		{"GET", "/api/calendar/notices"},
		{"GET", "/api/calendar/export.ics"},
		{"GET", "/api/tasklists"},
		{"GET", "/api/v1/tasklists"},
		{"GET", "/api/tasklists/x"},
		{"GET", "/api/tasklists/x/plan"},
		{"GET", "/api/taskloop/settings"},
		{"GET", "/api/tasks/running"},
		{"GET", "/api/tasks/events"},
		{"GET", "/api/agent/permissions"},
		{"GET", "/api/browser/session/status"},
		{"GET", "/api/subscriptions"},
		{"GET", "/api/routines"},
		{"GET", "/api/memory/known-facts"},
		{"GET", "/api/whatsapp/avatar?jid=905550000037@s.whatsapp.net"},
		// Memo's side of a chat is written by Memo.
		{"POST", "/api/messages/append"},
		// The address the caller names can be Memo's own, which trusts this computer.
		{"POST", "/api/providers/models"},
		{"POST", "/api/tts/providers/test"},
	}
	for _, c := range refused {
		if st, _ := do(t, c.method, base+c.path, "user-session", "{}"); st != http.StatusForbidden {
			t.Errorf("%s %s without permissions: status %d, want 403", c.method, c.path, st)
		}
	}
	// What the chat screen reads on its own must keep loading for it.
	for _, path := range []string{
		"/api/memory/enabled", "/api/websearch", "/api/orchestra/config",
		"/api/system-prompt/minimal-mode", "/api/livemode/active", "/api/system-prompt/ui-language",
		"/api/skills/list", "/api/chats/code-mode?id=x", "/api/whatsapp/status",
	} {
		if st, _ := do(t, "GET", base+path, "user-session", ""); st == http.StatusForbidden || st == http.StatusUnauthorized {
			t.Errorf("GET %s without permissions: status %d, want it readable", path, st)
		}
	}
}

// openRoutes are the routes registered without a gate: whatever can be done
// there, an account without a single permission can do too. A new route that
// shows up here failed to say who may use it — wrap it in adminOnly,
// adminWrites or requirePermission..., or add it with a reason.
var openRoutes = map[string]string{
	// chatting itself, the shared chat list included
	"/api/send": "chat", "/api/send/stream": "chat", "/api/send_file": "chat", "/api/send_file/stream": "chat",
	"/api/chats": "chat", "/api/chats/new": "chat", "/api/chats/switch": "chat", "/api/chats/delete": "chat",
	"/api/chats/rename": "chat", "/api/chats/active": "chat", "/api/chats/streaming": "chat",
	"/api/context": "chat", "/api/messages": "chat", "/api/messages/update": "chat",
	"/api/messages/delete": "chat", "/api/image": "chat",
	"/api/messages/truncate": "chat", "/api/chats/stop": "chat", "/api/chats/turn": "chat",
	"/api/chats/pin": "chat", "/api/chats/search": "chat",
	"/api/chat/export": "chat", "/api/chat/title": "chat", "/api/incognito": "chat",
	"/api/files/outbox/{token}": "chat, the token is the check", "/api/skills/active": "which skills this chat uses",
	"/api/transcribe": "voice input", "/api/tts/synthesize": "reading aloud", "/api/tts/filler": "reading aloud",
	"/api/onboarding": "which hints were shown",
	// sessions and connections
	"/api/clients/register": "presence", "/api/clients/heartbeat": "presence", "/api/clients/unregister": "presence",
	"/api/auth/login": "sign-in", "/api/setup/status": "sign-in",
	"/api/setup/create-admin": "checked in the handler", "/api/setup/create-device": "checked in the handler",
	"/api/setup/decline": "checked in the handler", "/api/remote-access": "checked in the handler",
	"/api/remote-access/devices": "checked in the handler", "/api/remote-access/devices/{id}": "checked in the handler",
	"/api/accounts": "checked in the handler", "/api/accounts/{id}": "checked in the handler",
	"/api/accounts/{id}/password": "checked in the handler", "/api/accounts/{id}/permissions": "checked in the handler",
	"/api/swarm/host/workers/add": "room id and secret",
	// read-only
	"/api/status": "read", "/api/swarm/status": "read", "/api/stats/usage": "read", "/api/version": "read",
	"/api/version/check": "read", "/api/update/check": "read", "/api/update/status": "read",
	"/api/telemetry/status": "read", "/api/telemetry/preview": "read",
	"/api/models/status": "read", "/api/models/embedding/status": "read", "/api/gpu": "read",
	"/api/models/search": "read", "/api/models/files": "read", "/api/models/download/progress": "read",
	"/api/models/llama/check": "read", "/api/cli/status": "read", "/api/cli/running": "read",
	"/api/cli/commands": "read", "/api/cli/model-options": "read",
	"/api/openrouter/models": "read", "/api/kilo/models": "read", "/api/opencode-zen/models": "read",
	"/api/cline/models": "read", "/api/mascot/activity": "read",
	"/api/whatsapp/status": "read", "/api/whatsapp/stats": "read",
	"/api/browser/install/progress": "read", "/api/telegram/status": "read", "/api/mail/stats": "read",
	"/api/skills/list": "read", "/api/skills/get/{name}": "read", "/api/skills/active-list": "read",
	"/api/dev-gateway/models": "read", "/api/mood/score": "read", "/api/os/status": "read",
	"/api/whisper/status": "read",
	"/api/notices":        "read, everybody should know that chats are not being saved",
	// only use the key the caller sends along
	"/api/tts/providers/models": "caller's own key", "/api/tts/providers/voices": "caller's own key",
	"/api/livemode/engines/models": "caller's own key",
}

func TestEveryUngatedRouteIsListed(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	bare := regexp.MustCompile(`(?m)^\s*route\("([^"]+)", s\.handle\w+\)`).FindAllStringSubmatch(string(src), -1)
	if len(bare) == 0 {
		t.Fatal("found no routes in server.go: did the registration change?")
	}
	seen := map[string]bool{}
	for _, m := range bare {
		seen[m[1]] = true
		if openRoutes[m[1]] == "" {
			t.Errorf("%s is open to every account: gate it or add it to openRoutes with a reason", m[1])
		}
	}
	for path := range openRoutes {
		if !seen[path] {
			t.Errorf("%s is no longer an open route: remove it from openRoutes", path)
		}
	}
}
