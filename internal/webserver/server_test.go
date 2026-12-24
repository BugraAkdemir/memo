package webserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/shutdown"
)

var errChatNotFound = errors.New("chat not found")
var errTranscribeFail = errors.New("transcription failed")

// ─── Mock Bridge ──────────────────────────────────────────────────

type mockBridge struct {
	sendMsg     func(msg string) string
	chats       func() interface{}
	newChat     func() string
	switchChat  func(id string) error
	deleteChat  func(id string) error
	renameChat  func(id, title string) error
	activeChat  func() string
	messages    func() interface{}
	updateMsg   func(index int, content string) error
	deleteMsg   func(index int) error
	appendMsg   func(role, content string) error
	status      func() interface{}
	toggleIncog func(enabled bool)
	incog       bool
	memoryCount func() int
	transcribe  func(audio []byte) (string, error)

	registerClient   func() string
	heartbeatClient  func(clientID string) error
	unregisterClient func(clientID string)
}

func (m *mockBridge) SendMessage(userMsg string) string {
	if m.sendMsg != nil {
		return m.sendMsg(userMsg)
	}
	return "mock reply"
}
func (m *mockBridge) SendMessageWithImage(userMsg, imagePath string) string {
	return m.SendMessage(userMsg)
}
func (m *mockBridge) SendMessageWithFile(userMsg, filePath string) string {
	return m.SendMessage(userMsg)
}
func (m *mockBridge) NewChat() string                   { return m.newChat() }
func (m *mockBridge) WebListChats() interface{}         { return m.chats() }
func (m *mockBridge) SwitchChat(id string) error        { return m.switchChat(id) }
func (m *mockBridge) DeleteChat(id string) error        { return m.deleteChat(id) }
func (m *mockBridge) RenameChat(id, title string) error { return m.renameChat(id, title) }
func (m *mockBridge) WebGetActiveMessages() interface{} { return m.messages() }
func (m *mockBridge) GetActiveChatID() string           { return m.activeChat() }
func (m *mockBridge) WebCheckConnection() interface{}   { return m.status() }
func (m *mockBridge) GetMemoryCount() int               { return m.memoryCount() }
func (m *mockBridge) ToggleIncognito(enabled bool)      { m.toggleIncog(enabled) }
func (m *mockBridge) GetIncognito() bool                { return m.incog }
func (m *mockBridge) TranscribeAudio(audioData []byte) (string, error) {
	return m.transcribe(audioData)
}
func (m *mockBridge) UpdateMessage(index int, content string) error {
	return m.updateMsg(index, content)
}
func (m *mockBridge) DeleteMessage(index int) error { return m.deleteMsg(index) }
func (m *mockBridge) AppendMessage(role, content string) error {
	if m.appendMsg != nil {
		return m.appendMsg(role, content)
	}
	return nil
}
func (m *mockBridge) RegisterClient() string {
	if m.registerClient != nil {
		return m.registerClient()
	}
	return "mock-client"
}
func (m *mockBridge) HeartbeatClient(clientID string) error {
	if m.heartbeatClient != nil {
		return m.heartbeatClient(clientID)
	}
	return nil
}
func (m *mockBridge) UnregisterClient(clientID string) {
	if m.unregisterClient != nil {
		m.unregisterClient(clientID)
	}
}

func newMockServer(m *mockBridge) *Server {
	s := New(m)
	s.port = 8090
	s.listenAddr = "127.0.0.1"
	return s
}

// ─── Handler Tests ────────────────────────────────────────────────

func TestHandleSend(t *testing.T) {
	m := &mockBridge{sendMsg: func(msg string) string { return "hello " + msg }}
	s := newMockServer(m)

	body := `{"message":"world"}`
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handleSend(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	var resp map[string]string
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["reply"] != "hello world" {
		t.Errorf("got reply %q, want %q", resp["reply"], "hello world")
	}
}

func TestHandleSend_MethodNotAllowed(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodGet, "/api/send", nil)
	w := httptest.NewRecorder()
	s.handleSend(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("got status %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
}

func TestHandleSend_BadJSON(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`not json`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleSend(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleChats(t *testing.T) {
	expected := []map[string]string{{"id": "abc", "title": "Test"}}
	m := &mockBridge{chats: func() interface{} { return expected }}
	s := newMockServer(m)

	req := httptest.NewRequest(http.MethodGet, "/api/chats", nil)
	w := httptest.NewRecorder()
	s.handleChats(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	var got []map[string]string
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0]["id"] != "abc" {
		t.Errorf("got %+v, want %+v", got, expected)
	}
}

func TestHandleNewChat(t *testing.T) {
	m := &mockBridge{newChat: func() string { return "chat-42" }}
	s := newMockServer(m)

	req := httptest.NewRequest(http.MethodPost, "/api/chats/new", nil)
	w := httptest.NewRecorder()
	s.handleNewChat(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	var resp map[string]string
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["id"] != "chat-42" {
		t.Errorf("got id %q, want %q", resp["id"], "chat-42")
	}
}

func TestHandleNewChat_MethodNotAllowed(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodGet, "/api/chats/new", nil)
	w := httptest.NewRecorder()
	s.handleNewChat(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("got status %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
}

func TestHandleSwitchChat(t *testing.T) {
	var switched string
	m := &mockBridge{switchChat: func(id string) error { switched = id; return nil }}
	s := newMockServer(m)

	body := `{"id":"chat-99"}`
	req := httptest.NewRequest(http.MethodPost, "/api/chats/switch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleSwitchChat(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if switched != "chat-99" {
		t.Errorf("got switched %q, want %q", switched, "chat-99")
	}
}

func TestHandleSwitchChat_Error(t *testing.T) {
	m := &mockBridge{switchChat: func(id string) error { return errChatNotFound }}
	s := newMockServer(m)

	body := `{"id":"missing"}`
	req := httptest.NewRequest(http.MethodPost, "/api/chats/switch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleSwitchChat(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("got status %d, want %d", w.Code, http.StatusInternalServerError)
	}
}

func TestHandleDeleteChat(t *testing.T) {
	var deleted string
	m := &mockBridge{deleteChat: func(id string) error { deleted = id; return nil }}
	s := newMockServer(m)

	body := `{"id":"chat-77"}`
	req := httptest.NewRequest(http.MethodPost, "/api/chats/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleDeleteChat(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if deleted != "chat-77" {
		t.Errorf("got deleted %q, want %q", deleted, "chat-77")
	}
}

func TestHandleDeleteChat_Error(t *testing.T) {
	m := &mockBridge{deleteChat: func(id string) error { return errChatNotFound }}
	s := newMockServer(m)
	body := `{"id":"missing"}`
	req := httptest.NewRequest(http.MethodPost, "/api/chats/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleDeleteChat(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("got status %d, want %d", w.Code, http.StatusInternalServerError)
	}
}

func TestHandleRenameChat(t *testing.T) {
	var renamedID, renamedTitle string
	m := &mockBridge{renameChat: func(id, title string) error {
		renamedID = id
		renamedTitle = title
		return nil
	}}
	s := newMockServer(m)

	body := `{"id":"c1","title":"New Title"}`
	req := httptest.NewRequest(http.MethodPost, "/api/chats/rename", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleRenameChat(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if renamedID != "c1" || renamedTitle != "New Title" {
		t.Errorf("got (%q, %q), want (c1, New Title)", renamedID, renamedTitle)
	}
}

func TestHandleActiveChat(t *testing.T) {
	m := &mockBridge{activeChat: func() string { return "chat-1" }}
	s := newMockServer(m)

	req := httptest.NewRequest(http.MethodGet, "/api/chats/active", nil)
	w := httptest.NewRecorder()
	s.handleActiveChat(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	var resp map[string]string
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["id"] != "chat-1" {
		t.Errorf("got id %q, want %q", resp["id"], "chat-1")
	}
}

func TestHandleMessages(t *testing.T) {
	expected := []map[string]string{{"role": "user", "content": "hi"}}
	m := &mockBridge{messages: func() interface{} { return expected }}
	s := newMockServer(m)

	req := httptest.NewRequest(http.MethodGet, "/api/messages", nil)
	w := httptest.NewRecorder()
	s.handleMessages(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	var got []map[string]string
	json.NewDecoder(w.Body).Decode(&got)
	if len(got) != 1 || got[0]["role"] != "user" {
		t.Errorf("got %+v, want %+v", got, expected)
	}
}

func TestHandleUpdateMessage(t *testing.T) {
	var updatedIdx int
	var updatedContent string
	m := &mockBridge{updateMsg: func(index int, content string) error {
		updatedIdx = index
		updatedContent = content
		return nil
	}}
	s := newMockServer(m)

	body := `{"index":2,"content":"edited"}`
	req := httptest.NewRequest(http.MethodPost, "/api/messages/update", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleUpdateMessage(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if updatedIdx != 2 || updatedContent != "edited" {
		t.Errorf("got (%d, %q), want (2, edited)", updatedIdx, updatedContent)
	}
}

func TestHandleDeleteMessage(t *testing.T) {
	var deletedIdx int
	m := &mockBridge{deleteMsg: func(index int) error { deletedIdx = index; return nil }}
	s := newMockServer(m)

	body := `{"index":3}`
	req := httptest.NewRequest(http.MethodPost, "/api/messages/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleDeleteMessage(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if deletedIdx != 3 {
		t.Errorf("got index %d, want %d", deletedIdx, 3)
	}
}

func TestHandleAppendMessage(t *testing.T) {
	var gotRole, gotContent string
	m := &mockBridge{appendMsg: func(role, content string) error {
		gotRole = role
		gotContent = content
		return nil
	}}
	s := newMockServer(m)

	body := `{"role":"user","content":"Merhaba!"}`
	req := httptest.NewRequest(http.MethodPost, "/api/messages/append", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleAppendMessage(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if gotRole != "user" || gotContent != "Merhaba!" {
		t.Errorf("got (%q, %q), want (user, Merhaba!)", gotRole, gotContent)
	}
}

func TestHandleAppendMessage_RejectsInvalidRole(t *testing.T) {
	s := newMockServer(&mockBridge{})

	body := `{"role":"system","content":"whatever"}`
	req := httptest.NewRequest(http.MethodPost, "/api/messages/append", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleAppendMessage(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d for an invalid role", w.Code, http.StatusBadRequest)
	}
}

func TestHandleStatus(t *testing.T) {
	m := &mockBridge{
		status:      func() interface{} { return map[string]string{"ok": "true"} },
		memoryCount: func() int { return 42 },
	}
	s := newMockServer(m)

	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	w := httptest.NewRecorder()
	s.handleStatus(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	var resp map[string]interface{}
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["memory_count"] != float64(42) {
		t.Errorf("got memory_count %v, want 42", resp["memory_count"])
	}
	if resp["port"] != float64(8090) {
		t.Errorf("got port %v, want 8090", resp["port"])
	}
}

func TestHandleIncognito(t *testing.T) {
	var toggled bool
	m := &mockBridge{toggleIncog: func(enabled bool) { toggled = enabled }}
	s := newMockServer(m)

	body := `{"enabled":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/incognito", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleIncognito(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if !toggled {
		t.Error("expected incognito to be toggled on")
	}
}

func TestHandleIncognito_BadJSON(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/incognito", strings.NewReader(`bad`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleIncognito(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleTranscribe(t *testing.T) {
	m := &mockBridge{transcribe: func(audio []byte) (string, error) {
		return "transcribed text", nil
	}}
	s := newMockServer(m)

	body := strings.NewReader("fake-audio-data")
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", body)
	w := httptest.NewRecorder()
	s.handleTranscribe(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	var resp map[string]string
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["text"] != "transcribed text" {
		t.Errorf("got text %q, want %q", resp["text"], "transcribed text")
	}
}

func TestHandleTranscribe_Error(t *testing.T) {
	m := &mockBridge{transcribe: func(audio []byte) (string, error) {
		return "", errTranscribeFail
	}}
	s := newMockServer(m)

	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", strings.NewReader("data"))
	w := httptest.NewRecorder()
	s.handleTranscribe(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("got status %d, want %d", w.Code, http.StatusInternalServerError)
	}
}

// ─── Middleware Tests ─────────────────────────────────────────────

func TestCorsMiddleware_LoopbackOrigins(t *testing.T) {
	tests := []struct {
		origin  string
		allowed bool
	}{
		{"http://localhost:8090", true},
		{"http://127.0.0.1:8090", true},
		{"http://[::1]:8090", true},
		{"http://localhost", true},
		{"", true},
		{"http://evil.com", false},
		{"https://malicious.site", false},
		// Regression: strings.HasPrefix(origin, "http://localhost") used to
		// accept any of these — an attacker-registered subdomain of a
		// domain they own, which is a textbook CORS bypass (CWE-346).
		// isLoopbackOrigin must parse the URL and check the hostname
		// exactly instead.
		{"http://localhost.attacker.com", false},
		{"http://localhost.attacker.com:8090", false},
		{"http://127.0.0.1.attacker.com", false},
		{"http://[::1].attacker.com", false},
		{"http://localhostattacker.com", false},
		// https on a loopback host must also be rejected — this server
		// only ever serves plain HTTP, so a real browser page reaching it
		// would never present an https:// origin; accepting one here would
		// just be an unnecessary extra surface.
		{"https://localhost", false},
		{"not a url at all", false},
	}

	for _, tt := range tests {
		t.Run(tt.origin, func(t *testing.T) {
			handler := New(&swarmStubBridge{}).corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)

			origin := w.Header().Get("Access-Control-Allow-Origin")
			if tt.allowed && origin == "" {
				t.Error("expected CORS origin header, got empty")
			}
			if !tt.allowed && origin != "" {
				t.Errorf("expected no CORS origin header, got %q", origin)
			}
		})
	}
}

func TestCorsMiddleware_Methods(t *testing.T) {
	handler := New(&swarmStubBridge{}).corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodOptions, "/", nil)
	req.Header.Set("Origin", "http://localhost")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("OPTIONS got status %d, want %d", w.Code, http.StatusOK)
	}
	methods := w.Header().Get("Access-Control-Allow-Methods")
	if methods == "" {
		t.Error("expected Access-Control-Allow-Methods header")
	}
}

// TestCorsMiddleware_SameHostOrigin is the remote-web-UI regression guard:
// a browser page loaded from http://192.168.1.106:8090/ (the backend's own
// embedded web app, opened via its LAN address) talks to the API on the
// same address — the request's Origin equals its own Host header, which is
// neither loopback (so the old middleware refused it, producing exactly the
// user-reported wall of "Cross-Origin Request Blocked ... 127.0.0.1") nor
// arbitrary. That origin must be reflected so the page's API calls are
// readable by the browser. An attacker's page can never reproduce this:
// its Origin is browser-set to the attacker's origin, which cannot equal
// the Host of a request addressed to Memo.
func TestCorsMiddleware_SameHostOrigin(t *testing.T) {
	handler := New(&swarmStubBridge{}).corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name      string
		origin    string
		requestTo string // URL; its host becomes the Host header
		want      string // expected Access-Control-Allow-Origin value ("" = must be absent)
	}{
		{"page at LAN IP calling same LAN IP", "http://192.168.1.106:8090", "http://192.168.1.106:8090/api/version", "http://192.168.1.106:8090"},
		{"page at LAN IP calling same LAN IP (no port in origin)", "http://192.168.1.106", "http://192.168.1.106/api/version", "http://192.168.1.106"},
		{"hostname alias page", "http://memo.local:8090", "http://memo.local:8090/api/chats", "http://memo.local:8090"},
		{"attacker page calling Memo's LAN IP", "http://evil.com", "http://192.168.1.106:8090/api/chats", ""},
		{"attacker page calling loopback", "http://evil.com", "http://127.0.0.1:8090/api/wipe", ""},
		{"same host different port", "http://192.168.1.106:9000", "http://192.168.1.106:8090/api/chats", ""},
		{"origin matching a different hostname value", "http://memo.local", "http://192.168.1.106:8090/api/chats", ""},
		{"no origin at all", "", "http://192.168.1.106:8090/api/version", "http://localhost"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.requestTo, nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)

			got := w.Header().Get("Access-Control-Allow-Origin")
			if got != tc.want {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCorsMiddleware_OPTIONSPreflightFromSameHost ensures a browser
// preflight (OPTIONS) from a LAN-served page gets the headers it needs to
// proceed with the actual JSON POST — the login POST from the remote web
// UI depends on this exact exchange.
func TestCorsMiddleware_OPTIONSPreflightFromSameHost(t *testing.T) {
	handler := New(&swarmStubBridge{}).corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next handler must not run for OPTIONS")
	}))

	req := httptest.NewRequest(http.MethodOptions, "http://192.168.1.106:8090/api/auth/login", nil)
	req.Header.Set("Origin", "http://192.168.1.106:8090")
	req.Header.Set("Access-Control-Request-Method", "POST")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("OPTIONS got status %d, want %d", w.Code, http.StatusOK)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "http://192.168.1.106:8090" {
		t.Errorf("Access-Control-Allow-Origin = %q, want the page's LAN origin", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "X-Memo-Token") {
		t.Errorf("Access-Control-Allow-Headers = %q, must include X-Memo-Token (the credential header)", got)
	}
}

func TestLimitBodyMiddleware(t *testing.T) {
	t.Run("backup_import_allows_archive_body", func(t *testing.T) {
		handler := limitBodyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := io.ReadAll(r.Body); err != nil {
				http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			}
		}), 10)
		req := httptest.NewRequest(http.MethodPost, "/api/import", strings.NewReader(strings.Repeat("x", 20)))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("backup import got %d, want %d", w.Code, http.StatusOK)
		}
	})
	t.Run("small_body_passes", func(t *testing.T) {
		handler := limitBodyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Write(data)
		}), 50)

		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("small"))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
		}
	})

	t.Run("large_body_errors", func(t *testing.T) {
		handler := limitBodyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
				return
			}
			w.WriteHeader(http.StatusOK)
		}), 10)

		bigBody := strings.Repeat("x", 20)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(bigBody))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("got status %d, want %d", w.Code, http.StatusRequestEntityTooLarge)
		}
	})
}

// ─── Utility Tests ────────────────────────────────────────────────

func TestWriteJSON(t *testing.T) {
	w := httptest.NewRecorder()
	data := map[string]string{"key": "value"}
	writeJSON(w, data)

	if w.Code != http.StatusOK {
		t.Errorf("got status %d, want %d", w.Code, http.StatusOK)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("got Content-Type %q, want application/json", ct)
	}
	var decoded map[string]string
	if err := json.NewDecoder(w.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded["key"] != "value" {
		t.Errorf("got key=%q, want value", decoded["key"])
	}
}

func TestHandleRenameChat_BadJSON(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/chats/rename", strings.NewReader(`bad`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleRenameChat(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleSwitchChat_BadJSON(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/chats/switch", strings.NewReader(`bad`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleSwitchChat(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleDeleteChat_BadJSON(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/chats/delete", strings.NewReader(`bad`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleDeleteChat(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleUpdateMessage_BadJSON(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/messages/update", strings.NewReader(`bad`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleUpdateMessage(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandleDeleteMessage_BadJSON(t *testing.T) {
	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/messages/delete", strings.NewReader(`bad`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleDeleteMessage(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("got status %d, want %d", w.Code, http.StatusBadRequest)
	}
}

// TestHandleShutdown_MethodNotAllowed is a regression test for BUG-QH1:
// handleShutdown had no method check at all, so any HTTP verb (GET, DELETE,
// OPTIONS) from anyone reachable on the LAN (e.g. remote_access in "lan"
// tunnel mode binds 0.0.0.0) shut the whole app down.
func TestHandleShutdown_MethodNotAllowed(t *testing.T) {
	s := newMockServer(&mockBridge{})
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodOptions, http.MethodPut} {
		req := httptest.NewRequest(method, "/api/shutdown", nil)
		w := httptest.NewRecorder()
		s.handleShutdown(w, req)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("method %s: status = %d, want %d", method, w.Code, http.StatusMethodNotAllowed)
		}
	}
}

// TestHandleShutdown_Success_RequestsShutdown is a regression test for
// BUG-H3: handleShutdown used to self-deliver os.Interrupt via
// os.Process.Signal, a silent no-op on Windows (Go only implements
// Process.Signal for os.Kill there) — POST /api/shutdown never actually
// stopped a Windows-hosted backend. Now that it goes through
// internal/shutdown (a plain channel send), the POST success path is also
// safe to exercise directly in this test binary — it no longer delivers a
// real OS signal to the test process.
func TestHandleShutdown_Success_RequestsShutdown(t *testing.T) {
	select {
	case <-shutdown.Requested():
	default:
	}

	s := newMockServer(&mockBridge{})
	req := httptest.NewRequest(http.MethodPost, "/api/shutdown", nil)
	w := httptest.NewRecorder()
	s.handleShutdown(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	select {
	case <-shutdown.Requested():
	case <-time.After(time.Second):
		t.Fatal("handleShutdown did not request a shutdown via internal/shutdown")
	}
}

// TestHandleWebUIAssets_NoStore is the regression case for a bug found on
// a real device: a user re-ran the install script, CI confirmed the new
// binary (with a genuinely updated embedded webui) was running, and they
// still saw the old page — because plain http.FileServer sent no caching
// headers at all, so the browser just kept serving its own stale cached
// copy without ever asking the server again. Every response from this
// handler must carry Cache-Control: no-store so that can't happen again.
func TestHandleWebUIAssets_NoStore(t *testing.T) {
	s := newMockServer(&mockBridge{})

	// "/index.html" is deliberately excluded: http.FileServer 301-redirects
	// the named index file to its directory ("/") as standard behavior,
	// nothing to do with this fix — asserted separately below, since the
	// header must still be present on that redirect response too. Only
	// "/" is checked in the main loop (not e.g. "/main.dart.js") since the
	// real Flutter web build's asset filenames aren't present in a
	// go test run — webapp/ only ever has the local-dev placeholder
	// index.html unless someone ran `flutter build web` first.
	for _, path := range []string{"/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		s.handleWebUIAssets(w, req)

		if w.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want %d", path, w.Code, http.StatusOK)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want %q", path, got, "no-store")
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/index.html", nil)
	w := httptest.NewRecorder()
	s.handleWebUIAssets(w, req)
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("/index.html (redirect): Cache-Control = %q, want %q", got, "no-store")
	}
}

// TestGetAddresses_OfTheNetworkOfNow: Memo can be listening since before the
// Wi-Fi was there, and a laptop is taken into other networks. The code that a
// phone scans has to lead to the address of now.
func TestGetAddresses_OfTheNetworkOfNow(t *testing.T) {
	var now []string
	lanIPs = func() []string { return now }
	t.Cleanup(func() { lanIPs = getLocalIPs })
	s := New(nil)
	if err := s.StartHTTPWithAddr(0, "0.0.0.0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	for _, ip := range []string{"192.168.1.20", "10.0.0.7"} {
		now = []string{ip}
		if got, want := s.GetAddresses(), fmt.Sprintf("http://%s:%d", ip, s.GetPort()); len(got) != 1 || got[0] != want {
			t.Errorf("addresses %v, want %s", got, want)
		}
	}
}

// TestStop_BeforeServeHasTheListener: two that switch the network at the same
// moment stop a server in the instant it started. Its port stayed taken, the next
// start failed, and Memo could not be reached at all until it was restarted.
func TestStop_BeforeServeHasTheListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	s := New(nil)
	s.srv, s.listener, s.port, s.running = &http.Server{}, ln, port, true
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := s.StartHTTPWithAddr(port, "127.0.0.1"); err != nil {
		t.Fatalf("the next start: %v", err)
	}
	_ = s.Stop()
}

// TestIsVirtualNetworkInterface guards BUG-ONB1: getLocalIPs (LAN-address
// display for Settings, `memo remote status`, and the self-hosted install
// scripts) must exclude container/VPN bridge interfaces, or a Docker host
// shows the user several confusing, unreachable "LAN address available"
// entries alongside the one real physical-LAN IP.
func TestIsVirtualNetworkInterface(t *testing.T) {
	virtual := []string{"docker0", "br-4f2a9c1d3e5b", "veth3a1b2c4", "virbr0", "tun0", "tap0", "podman0", "cni0", "flannel.1", "kube-bridge", "cali1234abcd"}
	for _, name := range virtual {
		if !isVirtualNetworkInterface(name) {
			t.Errorf("isVirtualNetworkInterface(%q) = false, want true", name)
		}
	}

	real := []string{"eth0", "wlan0", "enp3s0", "wlp2s0", "en0"}
	for _, name := range real {
		if isVirtualNetworkInterface(name) {
			t.Errorf("isVirtualNetworkInterface(%q) = true, want false", name)
		}
	}
}
