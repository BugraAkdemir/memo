// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/provider"
	"memo/internal/signin"
)

func subscriptionHome(t *testing.T) SetupCatalogue {
	t.Helper()
	c := setupHome(t)
	err := json.Unmarshal([]byte(`{"services":[{"id":"codex","during_install":true},{"id":"claude","agent":"claude-code"}],
		"agents":[{"id":"claude-code"},{"id":"opencode"}]}`), &c)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func agentsToFetch(t *testing.T) (list []string) {
	t.Helper()
	raw, err := os.ReadFile(AgentsToFetchPath())
	if err == nil {
		err = json.Unmarshal(raw, &list)
	}
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return list
}

func TestSetUp_SubscriptionWaitsForTheSignIn(t *testing.T) {
	c := subscriptionHome(t)
	res := SetUp(context.Background(), c, SetupChoice{Mode: "subscription", Service: "claude", Agents: []string{"opencode"}})
	if !res.OK || !res.Configured || res.Pending != "sign_in" {
		t.Fatalf("result = %+v", res)
	}
	if got := strings.Join(agentsToFetch(t), " "); got != "claude-code opencode" {
		t.Errorf("agents = %s", got)
	}
	if st := SetupStatus(c); st.Mode != "subscription" || st.Provider != "claude" || st.Pending != "sign_in" || !st.Configured {
		t.Errorf("status = %+v", st)
	}
	for _, choice := range []SetupChoice{{Mode: "subscription"}, {Mode: "subscription", Service: "antigravity"}, {Mode: "free", Agents: []string{"curl"}}, {Mode: "agents"}} {
		if res := CheckSetup(context.Background(), c, choice); res.OK || res.Problem == nil {
			t.Errorf("%+v was accepted", choice)
		}
	}
}

func TestSetUp_SignedInWhileInstalling(t *testing.T) {
	c := subscriptionHome(t)
	state := &signin.State{Service: "codex", File: "codex-deniz@example.org.json", Credential: json.RawMessage(`{"type":"codex","email":"deniz@example.org"}`)}
	res := SetUp(context.Background(), c, SetupChoice{Mode: "subscription", Service: "codex", State: state})
	if !res.OK || res.Pending != "" {
		t.Fatalf("result = %+v", res)
	}
	info, err := os.Stat(filepath.Join(config.DataPath("cliproxy"), "auth", state.File))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("credential: %v %v", info, err)
	}
	if st := SetupStatus(c); st.Pending != "" || st.Provider != "codex" {
		t.Errorf("status = %+v", st)
	}
	// A broken one leads to the sign-in page and does not lose the choice.
	state.File = "../codex.json"
	if res := CheckSetup(context.Background(), c, SetupChoice{Mode: "subscription", Service: "codex", State: state}); !res.OK || res.Pending != "sign_in" {
		t.Errorf("a broken sign-in: %+v", res)
	}
}

func TestSetUp_AgentsOnly(t *testing.T) {
	c := subscriptionHome(t)
	if res := SetUp(context.Background(), c, SetupChoice{Mode: "agents", Agents: []string{"claude-code"}}); !res.OK || res.Configured {
		t.Fatalf("result = %+v", res)
	}
	config.ResetForTests()
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.MCP.Enabled || !cfg.Onboarding.Completed || cfg.ActiveProvider != "" {
		t.Errorf("mcp %v, wizard done %v, provider %q", cfg.MCP.Enabled, cfg.Onboarding.Completed, cfg.ActiveProvider)
	}
	if st := SetupStatus(c); st.Configured || st.Mode != "agents" {
		t.Errorf("status = %+v", st)
	}
}

// pretendClaude is Claude Code as far as signing in goes.
func pretendClaude(t *testing.T) *App {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MEMO_DATA_DIR", filepath.Join(home, "data"))
	t.Setenv("PATH", "/usr/bin:/bin")
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$1 $2" in
"auth status") [ -f ~/in ] && echo '{"loggedIn":true,"email":"deniz@example.org"}' && exit 0; echo '{"loggedIn":false}'; exit 1 ;;
"auth login") xdg-open 'https://claude.example/authorize?x=1'; touch ~/in ;;
"auth logout") rm -f ~/in ;;
*) echo '{"type":"assistant","message":{"content":[{"type":"text","text":"'"$*"'"}]}}'; echo '{"type":"result","session_id":"s","result":"ok"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	only, open := claudeCodeOnly, openClaudePage
	claudeCodeOnly, openClaudePage = func() bool { return true }, func(string) error { return nil }
	t.Cleanup(func() { claudeCodeOnly, openClaudePage = only, open })
	a, _ := newTestAppForCLI(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a.lifecycleCtx = ctx
	return a
}

func TestClaude_SignsInToClaudeCodeItself(t *testing.T) {
	a := pretendClaude(t)
	url, err := a.StartSubscriptionLogin("claude")
	if err != nil || url != "https://claude.example/authorize?x=1" {
		t.Fatalf("page = %q, %v", url, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.answerWithClaudeCode(a.sessions.NewChat()); len(a.providerCfgMgr.GetEnabled()) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Claude Code was not added")
		}
	}
	st := a.SubscriptionsState(context.Background())
	if len(st.Accounts) != 1 || st.Accounts[0].Email != "deniz@example.org" {
		t.Errorf("accounts = %+v", st.Accounts)
	}
	if a.cfg.ActiveProvider != "" {
		t.Error("Memo's own questions would go to Claude Code")
	}
	chat := a.NewChatNoActivate()
	if got := a.GetChatCLIProvider(chat); got != string(provider.ProviderClaudeCodeCLI) {
		t.Errorf("a new chat is answered by %q", got)
	}
	answer := ""
	for chunk := range a.SendMessageStreamTo(context.Background(), chat, "hello") {
		answer += chunk.Content + chunk.Error
	}
	if !strings.Contains(answer, "hello") {
		t.Errorf("the desktop's way of asking got %q", answer)
	}
	if err := a.LogoutSubscription("claude"); err != nil {
		t.Fatal(err)
	}
	if n := len(a.providerCfgMgr.GetEnabled()); n != 0 || a.signedIn("claude") {
		t.Errorf("still there after signing out: %d", n)
	}
}

func TestClaude_IsFetchedFirstWhenMissing(t *testing.T) {
	a := pretendClaude(t)
	if err := os.Rename(filepath.Join(os.Getenv("HOME"), ".local"), filepath.Join(os.Getenv("HOME"), "away")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartSubscriptionLogin("claude"); err == nil || !strings.Contains(err.Error(), "being fetched") {
		t.Errorf("error = %v", err)
	}
	if got := agentsToFetch(t); len(got) != 1 || got[0] != "claude-code" {
		t.Errorf("to fetch = %v", got)
	}
}
