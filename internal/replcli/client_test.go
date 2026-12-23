package replcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/api"
)

func TestClient_Status_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if err := c.Status(context.Background()); err != nil {
		t.Fatalf("Status() error = %v", err)
	}
}

func TestClient_Status_Down(t *testing.T) {
	c := NewClient("http://127.0.0.1:1") // nothing listens here
	if err := c.Status(context.Background()); err == nil {
		t.Fatal("Status() expected error, got nil")
	}
}

func TestClient_NewAgentChat(t *testing.T) {
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/chat" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]string{"id": "chat-1"})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	id, err := c.NewAgentChat(context.Background(), "/home/user/project")
	if err != nil {
		t.Fatalf("NewAgentChat() error = %v", err)
	}
	if id != "chat-1" {
		t.Errorf("id = %q, want chat-1", id)
	}
	if gotBody["project_path"] != "/home/user/project" {
		t.Errorf("project_path = %q, want /home/user/project", gotBody["project_path"])
	}
}

func TestClient_SwitchChat(t *testing.T) {
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if err := c.SwitchChat(context.Background(), "chat-1"); err != nil {
		t.Fatalf("SwitchChat() error = %v", err)
	}
	if gotBody["id"] != "chat-1" {
		t.Errorf("id = %q, want chat-1", gotBody["id"])
	}
}

func TestClient_SetAgentEnabled(t *testing.T) {
	var gotMethod string
	var gotBody map[string]bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if err := c.SetAgentEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetAgentEnabled() error = %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Errorf("method = %s, want PUT", gotMethod)
	}
	if !gotBody["enabled"] {
		t.Errorf("enabled = %v, want true", gotBody["enabled"])
	}
}

func TestClient_SetWebSearchEnabled(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]bool{"enabled": true})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if err := c.SetWebSearchEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetWebSearchEnabled() error = %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %s, want POST", gotMethod)
	}
	if gotPath != "/api/websearch" {
		t.Errorf("path = %s, want /api/websearch", gotPath)
	}
	if !gotBody["enabled"] {
		t.Errorf("enabled = %v, want true", gotBody["enabled"])
	}
}

func TestClient_SendPermission(t *testing.T) {
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if err := c.SendPermission(context.Background(), "req-1", "allow_once"); err != nil {
		t.Fatalf("SendPermission() error = %v", err)
	}
	if gotBody["request_id"] != "req-1" || gotBody["policy"] != "allow_once" {
		t.Errorf("got %+v", gotBody)
	}
}

func TestClient_GetAgentAutoPermission(t *testing.T) {
	var gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		json.NewEncoder(w).Encode(map[string]bool{"enabled": true})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	enabled, err := c.GetAgentAutoPermission(context.Background())
	if err != nil {
		t.Fatalf("GetAgentAutoPermission() error = %v", err)
	}
	if !enabled {
		t.Error("enabled = false, want true")
	}
	if gotMethod != http.MethodGet {
		t.Errorf("method = %s, want GET", gotMethod)
	}
}

func TestClient_SetAgentAutoPermission(t *testing.T) {
	var gotMethod string
	var gotBody map[string]bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if err := c.SetAgentAutoPermission(context.Background(), true); err != nil {
		t.Fatalf("SetAgentAutoPermission() error = %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Errorf("method = %s, want PUT", gotMethod)
	}
	if !gotBody["enabled"] {
		t.Errorf("enabled = %v, want true", gotBody["enabled"])
	}
}

func TestClient_ErrorStatusCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad json", http.StatusBadRequest)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if _, err := c.NewAgentChat(context.Background(), "/tmp"); err == nil {
		t.Fatal("expected error on non-200 response, got nil")
	}
}

func TestClient_SendStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/send/stream" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"content\":\"Mer\",\"done\":false}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: {\"content\":\"haba\",\"done\":false}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: {\"content\":\"\",\"done\":true,\"finish_reason\":\"stop\"}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	var got []string
	err := c.SendStream(context.Background(), "", "selam", func(chunk api.StreamChunk) error {
		got = append(got, chunk.Content)
		return nil
	})
	if err != nil {
		t.Fatalf("SendStream() error = %v", err)
	}
	if len(got) != 3 || got[0] != "Mer" || got[1] != "haba" || got[2] != "" {
		t.Errorf("got chunks %v", got)
	}
}

// TestClient_SendStream_SendsChatID is the regression test for
// PLAN_chatid_refactor.md Faz 4 on the replcli side: the REPL always knows
// which chat it's talking to (session.chatID, set by startFreshChat/
// activateChat) but SendStream used to send only {"message"}, so the
// backend wrote into whichever chat it considered globally "active" —
// a hazard once a second client (the Flutter GUI) can switch chats on the
// same backend concurrently. A non-empty chatID must now be forwarded as
// chat_id.
func TestClient_SendStream_SendsChatID(t *testing.T) {
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"content\":\"\",\"done\":true}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	err := c.SendStream(context.Background(), "chat-A", "selam", func(chunk api.StreamChunk) error {
		return nil
	})
	if err != nil {
		t.Fatalf("SendStream() error = %v", err)
	}
	if gotBody["chat_id"] != "chat-A" {
		t.Errorf("chat_id = %q, want %q — body: %v", gotBody["chat_id"], "chat-A", gotBody)
	}
	if gotBody["message"] != "selam" {
		t.Errorf("message = %q, want %q", gotBody["message"], "selam")
	}
}

// TestClient_SendStream_OmitsChatIDWhenEmpty covers the backward-compatible
// half: an empty chatID (a caller with no specific chat in mind) must not
// send a chat_id field at all, matching the backend's own opt-in contract.
func TestClient_SendStream_OmitsChatIDWhenEmpty(t *testing.T) {
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"content\":\"\",\"done\":true}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	err := c.SendStream(context.Background(), "", "selam", func(chunk api.StreamChunk) error {
		return nil
	})
	if err != nil {
		t.Fatalf("SendStream() error = %v", err)
	}
	if _, ok := gotBody["chat_id"]; ok {
		t.Errorf("expected no chat_id field when chatID is empty, got body: %v", gotBody)
	}
}

// Esc and Ctrl+C cancel the request. A turn no longer ends with its connection,
// so the client has to say that it wants it stopped.
func TestClient_SendStream_CancelStopsTheTurnOnTheBackend(t *testing.T) {
	stopped := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/send/stream", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"content\":\"a\",\"done\":false}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("/api/chats/stop", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		stopped <- body["chat_id"]
		json.NewEncoder(w).Encode(map[string]bool{"stopped": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := NewClient(srv.URL).SendStream(ctx, "chat-A", "selam", func(api.StreamChunk) error {
		cancel()
		return nil
	})
	if err == nil {
		t.Error("a cancelled stream must report an error")
	}
	select {
	case id := <-stopped:
		if id != "chat-A" {
			t.Errorf("stopped chat %q, want chat-A", id)
		}
	default:
		t.Fatal("the backend was not told to stop the turn")
	}
}

func TestClient_SendStream_StopsOnCallbackError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"content\":\"a\",\"done\":false}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: {\"content\":\"b\",\"done\":false}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	callCount := 0
	boom := errors.New("boom")
	err := c.SendStream(context.Background(), "", "selam", func(chunk api.StreamChunk) error {
		callCount++
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if callCount != 1 {
		t.Errorf("callCount = %d, want 1 (should stop after first error)", callCount)
	}
}

// TestClient_ReadsTheTextOfAJSONError: some endpoints answer with
// {"error": ..., "code": ...}; the terminal shows the sentence, not the JSON.
func TestClient_ReadsTheTextOfAJSONError(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":"an account named \"bob\" already exists","code":"account_exists"}`: `(an account named "bob" already exists)`,
		"GET only\n": "(GET only)",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, body)
		}))
		err := NewClient(srv.URL).Status(context.Background())
		srv.Close()
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("error = %v, want it to end in %s", err, want)
		}
	}
}
