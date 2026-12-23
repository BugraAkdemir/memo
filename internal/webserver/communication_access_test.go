package webserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/config"
)

func TestCommunicationRoleSurvivesStreamingAndSynchronousChat(t *testing.T) {
	for _, path := range []string{"/api/send", "/api/send/stream"} {
		for _, token := range []string{"user-session", "admin-session"} {
			t.Run(path+token, func(t *testing.T) {
				b := restrictedBridge()
				seen := false
				b.sendMessageStream = func(ctx context.Context, _ string) <-chan api.StreamChunk {
					seen = true
					if got, want := tools.CommunicationAllowed(ctx), token == "admin-session"; got != want {
						t.Errorf("private tool access=%v want=%v", got, want)
					}
					ch := make(chan api.StreamChunk, 2)
					ch <- api.StreamChunk{FinishReason: "agent_event", Content: "private metadata"}
					ch <- api.StreamChunk{Content: "reply", Done: true}
					close(ch)
					return ch
				}
				s := New(b)
				s.fullBridge = b
				s.listenAddr = "127.0.0.1"
				handler := http.HandlerFunc(s.handleSend)
				if path == "/api/send/stream" {
					handler = s.handleSendStream
				}
				req := httptest.NewRequest("POST", "http://127.0.0.1:8090"+path, strings.NewReader(`{"message":"hello"}`))
				req.Header.Set("X-Memo-Token", token)
				w := httptest.NewRecorder()
				s.remoteAuthMiddleware(handler).ServeHTTP(w, req)
				if w.Code != 200 || !seen {
					t.Fatalf("request failed: %d %s", w.Code, w.Body.String())
				}
				if path == "/api/send" && strings.Contains(w.Body.String(), "private metadata") {
					t.Fatal("SSE marker leaked into synchronous reply")
				}
			})
		}
	}
}

// What an account may do goes along with its message: Memo asks it before it
// adds the memory or the calendar to the request, and before it hands out tools.
func TestChatCarriesThePermissionsOfTheAccount(t *testing.T) {
	perms := map[string]config.AccountPermissions{
		"nothing": {}, "memory": {Memory: true}, "calendar": {Calendar: true}, "agent": {Agent: true},
	}
	for _, path := range []string{"/api/send", "/api/send/stream"} {
		for _, token := range []string{"nothing", "memory", "calendar", "agent", ""} {
			b := restrictedBridge()
			b.sessionPermissions = func(token string) (config.AccountPermissions, bool) {
				p, ok := perms[token]
				return p, ok
			}
			seen := false
			b.sendMessageStream = func(ctx context.Context, _ string) <-chan api.StreamChunk {
				seen = true
				for what, got := range map[string]bool{
					"memory": tools.MemoryAllowed(ctx), "calendar": tools.CalendarAllowed(ctx), "agent": tools.AgentAllowed(ctx),
				} {
					if want := token == what || token == ""; got != want {
						t.Errorf("%s as %q: %s allowed = %v, want %v", path, token, what, got, want)
					}
				}
				ch := make(chan api.StreamChunk, 1)
				ch <- api.StreamChunk{Content: "reply", Done: true}
				close(ch)
				return ch
			}
			s := New(b)
			s.fullBridge = b
			s.listenAddr = "127.0.0.1"
			handler := http.HandlerFunc(s.handleSend)
			if path == "/api/send/stream" {
				handler = s.handleSendStream
			}
			req := httptest.NewRequest("POST", "http://127.0.0.1:8090"+path, strings.NewReader(`{"message":"hello"}`))
			req.Header.Set("X-Memo-Token", token)
			w := httptest.NewRecorder()
			s.remoteAuthMiddleware(handler).ServeHTTP(w, req)
			if w.Code != http.StatusOK || !seen {
				t.Errorf("%s as %q: %d %s", path, token, w.Code, w.Body.String())
			}
		}
	}
}
