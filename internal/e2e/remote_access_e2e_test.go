// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"memo/internal/app"
	"memo/internal/config"
)

// restart closes Memo and starts it again with the same data.
func (h *Harness) restart() {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	h.App.Shutdown(ctx)
	config.ResetForTests()

	a := app.NewApp(emptyBinaries, "e2e-test")
	a.Startup(h.t.Context())
	h.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		a.Shutdown(ctx)
	})
	if err := a.StartWebServerHTTP(0); err != nil {
		h.t.Fatalf("StartWebServerHTTP: %v", err)
	}
	waitForListening(h.t, a.WebServerPort())
	h.App, h.BaseURL = a, fmt.Sprintf("http://127.0.0.1:%d", a.WebServerPort())
}

// TestRemoteAccess_SurvivesARestart: a person opens Memo to the network, as the
// app does when a phone is paired. Restarting the computer must not lock the
// phone out.
func TestRemoteAccess_SurvivesARestart(t *testing.T) {
	h := NewHarness(t)
	reach := func() string {
		t.Helper()
		var status struct {
			Reach string `json:"reach"`
		}
		decodeInto(t, h.getJSON("/api/remote-access"), &status)
		return status.Reach
	}
	if got := reach(); got != "local" {
		t.Fatalf("a fresh installation is reachable from %q", got)
	}
	resp := h.putJSON("/api/remote-access", map[string]any{"enabled": true, "port": 0})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || reach() != "network" {
		t.Fatalf("opening the network: status %d, reachable from %q", resp.StatusCode, reach())
	}
	h.restart()
	if got := reach(); got != "network" {
		t.Errorf("after the restart Memo is reachable from %q, want the network", got)
	}
}
