package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"
)

// Pausing the bot used to wait for the running poll (up to 30 seconds), and a
// message that arrived in that time was still answered.
func TestStop_EndsTheRunningPollAtOnce(t *testing.T) {
	polling := make(chan struct{}, 8)
	withFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if methodFromPath(r.URL.Path) == "getUpdates" {
			// The server only notices a caller that left once the body is read.
			_, _ = io.Copy(io.Discard, r.Body)
			polling <- struct{}{}
			select { // a long poll without news
			case <-r.Context().Done():
			case <-time.After(20 * time.Second):
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": BotInfo{ID: 1, Username: "b"}})
	})
	c := NewClient("faketoken")
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-polling
	c.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for c.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("the poll went on after Stop")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c.LastError() != "" {
		t.Errorf("stopping was reported as an error: %s", c.LastError())
	}
}
