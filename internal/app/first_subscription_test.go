// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/cliproxy"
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

func TestServiceOf_ClaudeUsesSubscriptionsProvider(t *testing.T) {
	subscriptionHome(t)
	if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	c := chosenService{Service: cliproxy.ProviderClaude, Shown: true}
	if err := c.save(); err != nil {
		t.Fatal(err)
	}
	subs := provider.ProviderConfig{Type: provider.ProviderCustom, Name: subsProviderName, Enabled: true}
	if got := serviceOf(subs); got != cliproxy.ProviderClaude {
		t.Errorf("serviceOf(Subscriptions) = %q, want %q", got, cliproxy.ProviderClaude)
	}
	cli := provider.ProviderConfig{Type: provider.ProviderClaudeCodeCLI, Name: "Claude Code", Enabled: true}
	if got := serviceOf(cli); got != "" {
		t.Errorf("serviceOf(ClaudeCodeCLI) = %q, want empty", got)
	}
}

func TestSignedIn_ClaudeChecksCliproxyAccounts(t *testing.T) {
	subscriptionHome(t)
	a, _ := newTestAppForCLI(t)
	if a.signedIn(cliproxy.ProviderClaude) {
		t.Fatal("signedIn(claude) = true before adding a cliproxy credential")
	}
	if err := a.subsManager().AddCredential("claude-deniz@example.org.json", []byte(`{"type":"claude","email":"deniz@example.org"}`)); err != nil {
		t.Fatal(err)
	}
	if !a.signedIn(cliproxy.ProviderClaude) {
		t.Fatal("signedIn(claude) = false after adding a cliproxy credential")
	}
}
