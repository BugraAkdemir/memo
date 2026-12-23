package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A network error must never show the bot token: it is part of the URL of every
// Bot API call, and errors end up in Settings, the log and the chat.
func TestNetworkErrorsDoNotContainTheToken(t *testing.T) {
	const token = "123456:SECRET-token"
	srv := httptest.NewServer(http.NotFoundHandler())
	origin := srv.URL
	srv.Close() // nothing listens there any more
	t.Setenv(EnvAPIBase, origin)
	c := NewClient(token)
	ctx := context.Background()

	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, getMe := c.GetMe(ctx)
	_, updates := c.getUpdates(ctx)
	_, download := c.DownloadFile(ctx, "id")
	for name, err := range map[string]error{
		"getMe":        getMe,
		"getUpdates":   updates,
		"download":     download,
		"start":        c.Start(ctx),
		"sendMessage":  c.SendMessage(ctx, 1, "hi"),
		"sendDocument": c.SendDocument(ctx, 1, file, "a.txt"),
		"sendPhoto":    c.SendPhoto(ctx, 1, []byte("x"), "a.png", ""),
	} {
		if err == nil {
			t.Fatalf("%s: no error from an unreachable server", name)
		}
		if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s leaks the token: %v", name, err)
		}
		if got := ErrorCode(err); got != CodeOffline {
			t.Errorf("%s: code %q, want %q", name, got, CodeOffline)
		}
	}
}

// A base address that does not even parse fails before the request is made, and
// that error quotes the URL too.
func TestUnusableAddressDoesNotContainTheToken(t *testing.T) {
	t.Setenv(EnvAPIBase, "http://bad host:1")
	_, err := NewClient("123456:SECRET-token").GetMe(context.Background())
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err = %v", err)
	}
}

func TestErrorCodeTellsARefusedTokenFromAConflict(t *testing.T) {
	for code, want := range map[int]string{401: CodeInvalidToken, 404: CodeInvalidToken, 409: CodeConflict, 500: CodeOther} {
		if got := ErrorCode(&APIError{Method: "getUpdates", Code: code}); got != want {
			t.Errorf("%d = %q, want %q", code, got, want)
		}
	}
	if ErrorCode(nil) != "" {
		t.Error("no error has a code")
	}
}

// The error in Settings goes away when polling works again.
func TestPollLoopClearsTheErrorAfterASuccess(t *testing.T) {
	var polls atomic.Int32
	withFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if methodFromPath(r.URL.Path) == "getMe" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": BotInfo{ID: 1, Username: "b"}})
			return
		}
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 409, "description": "Conflict"})
			return
		}
		time.Sleep(10 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []tgUpdate{}})
	})
	c := NewClient("faketoken")
	if err := c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: error %q code %q", what, c.LastError(), c.LastErrorCode())
			}
		}
	}
	wait("conflict not reported", func() bool { return c.LastErrorCode() == CodeConflict })
	wait("error not cleared", func() bool { return c.LastError() == "" && c.LastErrorCode() == "" })
}
