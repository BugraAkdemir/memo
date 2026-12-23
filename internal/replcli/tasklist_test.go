package replcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTaskListShowAndRetry(tt *testing.T) {
	SetLanguage("en")
	defer SetLanguage("tr")
	var retried string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasklists/L1":
			json.NewEncoder(w).Encode(map[string]any{
				"id": "L1", "title": "Site", "status": "waiting-user", "note": "the key was refused",
				"items": []map[string]any{{"id": "i1", "text": "build page", "status": "pending"}},
			})
		case "/api/tasks/L1/retry":
			retried = r.Method
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]string{"error": "Nothing to try again."})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s, out := newTestSession(tt, srv)

	s.handleCommand("/tasklist show L1")
	if got := out.String(); !strings.Contains(got, "waiting for you") || !strings.Contains(got, "the key was refused") {
		tt.Errorf("show = %q, want the state and the reason in words", got)
	}

	s.handleCommand("/tasklist retry L1")
	got := out.String()
	if retried != http.MethodPost || !strings.Contains(got, "Nothing to try again.") || strings.Contains(got, `{"error"`) {
		tt.Errorf("retry (%q) = %q, want the backend's sentence", retried, got)
	}
}

func TestTaskStatusText_UnknownStateIsShownAsItIs(tt *testing.T) {
	if got := taskStatusText("something-new"); got != "something-new" {
		tt.Errorf("taskStatusText = %q", got)
	}
}
