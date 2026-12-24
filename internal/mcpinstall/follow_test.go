// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpinstall

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// maker is the pretend address of an agent's maker.
type maker struct {
	script string
	asked  int
}

func newFollower(t *testing.T, e *env, m *maker) *Follower {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		m.asked++
		fmt.Fprint(w, m.script)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", e.Home)
	e.have = nil
	e.Dirs = []string{filepath.Join(e.Home, ".local", "bin")}
	dir := t.TempDir()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	return &Follower{In: e.Installer, Wanted: filepath.Join(dir, "wanted.json"), State: filepath.Join(dir, "state.json"),
		Source: map[string]string{"claude-code": srv.URL + "/install.sh"}, Groups: []string{"web", "system"},
		Client: srv.Client(), Now: func() time.Time { return now }}
}

const goodInstaller = "#!/bin/bash\nmkdir -p ~/.local/bin && printf '#!/bin/sh\\n' > ~/.local/bin/claude && chmod +x ~/.local/bin/claude\n"

func TestFollow_FetchesConnectsOnceAndRespectsTheHand(t *testing.T) {
	e, m := newEnv(t), &maker{script: goodInstaller}
	f := newFollower(t, e, m)
	var told []string
	f.Connected = func(r Result, fetched bool) { told = append(told, fmt.Sprint(r.Agent, fetched)) }
	if err := os.WriteFile(f.Wanted, []byte(`["claude-code"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 3 {
		if err := f.Round(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if m.asked != 1 || !slices.Equal(told, []string{"claude-codetrue"}) || len(e.clients) != 1 {
		t.Fatalf("fetched %d times, told %v, clients %v", m.asked, told, e.clients)
	}
	for _, c := range e.clients {
		if !slices.Equal(c.Groups, f.Groups) {
			t.Errorf("groups = %v", c.Groups)
		}
	}
	if _, err := e.Uninstall(ctx, []string{"claude-code"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Round(ctx); err != nil || len(e.clients) != 0 {
		t.Errorf("connected again after it was disconnected by hand: %v %v", e.clients, err)
	}
}

// An agent that the person installed in their own way, long after the setup.
func TestFollow_ConnectsWhatAppears(t *testing.T) {
	e := newEnv(t)
	f := newFollower(t, e, &maker{})
	asked := 0
	f.In.Clients, f.Reachable = nil, func() (Clients, error) { asked++; return e, nil }
	if err := f.Round(context.Background()); err != nil || asked != 0 {
		t.Fatalf("Memo was started %d times for nothing (%v)", asked, err)
	}
	if err := os.MkdirAll(filepath.Join(e.Home, ".config", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.Round(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(e.Home, ".config", "opencode", "opencode.json"))
	if asked != 1 || !strings.Contains(string(raw), "MEMO_MCP_TOKEN") {
		t.Errorf("asked %d, configuration %s", asked, raw)
	}
}

func TestFollow_WaitsLongerAfterEachFailure(t *testing.T) {
	e, m := newEnv(t), &maker{script: "<html>welcome to the hotel</html>"}
	f := newFollower(t, e, m)
	now := f.Now()
	f.Now = func() time.Time { return now }
	if err := os.WriteFile(f.Wanted, []byte(`["claude-code"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := f.Round(ctx); err == nil || !strings.Contains(err.Error(), "not an installer") {
		t.Fatalf("a page was taken for an installer: %v", err)
	}
	now = now.Add(time.Minute)
	if err := f.Round(ctx); err != nil || m.asked != 1 {
		t.Fatalf("asked %d times within a minute (%v)", m.asked, err)
	}
	now = now.Add(2 * time.Minute)
	if err := f.Round(ctx); err == nil || m.asked != 2 {
		t.Fatalf("not tried again: %d", m.asked)
	}
	now = now.Add(3 * time.Minute)
	if _ = f.Round(ctx); m.asked != 2 {
		t.Error("the second pause is no longer than the first")
	}
	m.script = goodInstaller
	now = now.Add(time.Hour)
	if err := f.Round(ctx); err != nil || len(e.clients) != 1 {
		t.Errorf("not connected in the end: %v %v", e.clients, err)
	}
}

func TestFollow_OnlyHTTPS(t *testing.T) {
	f := newFollower(t, newEnv(t), &maker{})
	for _, bad := range []string{"http://example.org/install.sh", "file:///etc/passwd", ""} {
		if _, err := f.download(context.Background(), bad); err == nil {
			t.Errorf("%q was fetched", bad)
		}
	}
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, goodInstaller) }))
	t.Cleanup(plain.Close)
	away := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	t.Cleanup(away.Close)
	f.Client = away.Client()
	if _, err := f.download(context.Background(), away.URL); err == nil {
		t.Error("it followed a redirect away from https")
	}
}
