// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"memo/internal/provider"
)

// The list that comes with a save is the list: a removed model stays removed.
func TestUpdateProvider_ExplicitModelListReplacesTheSavedOne(t *testing.T) {
	a := newSendMessageTestApp(t, &capturedRequests{})
	ctx, cancel := context.WithCancel(context.Background())
	a.lifecycleCtx = ctx
	t.Cleanup(cancel)

	ids := func() (out []string) {
		cfg, _ := a.providerConfigByName("mine")
		for _, m := range cfg.Models {
			out = append(out, m.ID)
		}
		return out
	}
	cfg := provider.ProviderConfig{
		Type: provider.ProviderCustom, Name: "mine", BaseURL: "http://127.0.0.1:1", Model: "a", ContextTokens: 1000,
		Models: []provider.ConfiguredModel{{ID: "a"}, {ID: "b"}, {ID: "c"}},
	}
	if err := a.UpdateProvider(cfg); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("models = %v", got)
	}
	cfg.Models = []provider.ConfiguredModel{{ID: "a"}}
	if err := a.UpdateProvider(cfg); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("models = %v after b and c were removed", got)
	}
	// The model in use belongs to the list, whatever the client sent.
	cfg.Model = "d"
	if err := a.UpdateProvider(cfg); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !slices.Equal(got, []string{"a", "d"}) {
		t.Errorf("models = %v, want the one in use added", got)
	}
	// An empty list is what a client sends for a provider that never had one.
	cfg.Models = []provider.ConfiguredModel{}
	if err := a.UpdateProvider(cfg); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !slices.Equal(got, []string{"a", "d"}) {
		t.Errorf("models = %v, an empty list must not wipe the saved choices", got)
	}
}

// The card said "Connected" for every enabled provider that had not failed three
// times in a row, a wrong key included.
func TestGetProviders_ConnectedOnlyAfterARealAnswer(t *testing.T) {
	a := newSendMessageTestApp(t, &capturedRequests{})
	get := func() provider.ProviderConfig {
		for _, p := range a.GetProviders() {
			if p.Name == "test" {
				return p
			}
		}
		t.Fatal("provider not listed")
		return provider.ProviderConfig{}
	}
	cfg := get()
	cfg.Model = "asked-only-here" // results are kept per address, key and model
	if err := a.providerCfgMgr.Set(cfg); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.Connected || p.Error != "" {
		t.Errorf("before any call: connected=%v error=%q, want no claim", p.Connected, p.Error)
	}
	provider.NoteResult(cfg, errors.New("[custom] status 401: bad key"))
	if p := get(); p.Connected || !strings.Contains(p.Error, "not accepted") {
		t.Errorf("after a refused key: connected=%v error=%q", p.Connected, p.Error)
	}
	if err := a.TestProviderConnection(cfg); err != nil {
		t.Fatal(err)
	}
	if p := get(); !p.Connected || p.Error != "" {
		t.Errorf("after a successful test: connected=%v error=%q", p.Connected, p.Error)
	}
}

// TestIsSessionProviderName covers the check reinitProviderAndOrchestra uses
// to stop a previously-active per-session provider (Claude Code CLI / Codex
// CLI / Subscriptions) from being silently restored across an app restart —
// see BUG_REPORT: after using a CLI provider, closing and reopening Memo
// kept routing every new chat through the same CLI subprocess instead of
// defaulting back to the local model / no active provider. Subscriptions is
// deliberately NOT session: the model picked in the top-bar selector must
// survive a restart.
func TestIsSessionProviderName(t *testing.T) {
	configs := []provider.ProviderConfig{
		{Name: "Claude Code", Type: provider.ProviderClaudeCodeCLI},
		{Name: "Codex", Type: provider.ProviderCodexCLI},
		{Name: "My OpenAI", Type: provider.ProviderOpenAI},
		// The Subscriptions provider is a plain custom type, told apart by
		// name — and it is sticky, like any custom provider.
		{Name: subsProviderName, Type: provider.ProviderCustom},
		{Name: "My Own Endpoint", Type: provider.ProviderCustom},
	}

	tests := []struct {
		name string
		want bool
	}{
		{"Claude Code", true},
		{"Codex", true},
		{"My OpenAI", false},
		{subsProviderName, false},
		{"My Own Endpoint", false},
		{"unknown-provider", false},
		{"", false},
	}

	for _, tt := range tests {
		got := isSessionProviderName(tt.name, configs)
		if got != tt.want {
			t.Errorf("isSessionProviderName(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}
