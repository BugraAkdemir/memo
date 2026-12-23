package provider

import (
	"context"
	"testing"
)

type optInStub struct{ calls *int }

func (s optInStub) Name() ProviderType  { return ProviderWebClaude }
func (s optInStub) DisplayName() string { return "stub" }
func (s optInStub) ListModels(context.Context) ([]string, error) {
	return []string{"m"}, nil
}
func (s optInStub) ChatCompletion(context.Context, ChatRequest) (*ChatResponse, error) {
	*s.calls++
	return &ChatResponse{Content: "web"}, nil
}
func (s optInStub) ChatCompletionStream(context.Context, ChatRequest) (<-chan StreamChunk, error) {
	*s.calls++
	ch := make(chan StreamChunk, 1)
	ch <- StreamChunk{Done: true}
	close(ch)
	return ch, nil
}

// An opt-in-only provider (a web chat) must not be picked up as a silent
// fallback when no provider is pinned, but must work when pinned by name.
func TestRouter_OptInOnlyProviderIsUsedOnlyWhenPinned(t *testing.T) {
	calls := 0
	old := externalConstructors[ProviderWebClaude]
	RegisterConstructor(ProviderWebClaude, func(ProviderConfig) (Provider, error) { return optInStub{&calls}, nil })
	t.Cleanup(func() {
		if old != nil {
			externalConstructors[ProviderWebClaude] = old
		} else {
			delete(externalConstructors, ProviderWebClaude)
		}
	})

	r := NewRouter([]ProviderConfig{{Name: "web", Type: ProviderWebClaude, Model: "m", Enabled: true}})
	req := ChatRequest{Messages: []Message{TextMessage("user", "hi")}}

	if _, err := r.ChatCompletion(context.Background(), req); err == nil {
		t.Fatal("an unpinned router served a request from an opt-in-only provider")
	}
	if calls != 0 {
		t.Fatalf("opt-in-only provider was called %d time(s) without being pinned", calls)
	}
	r.SetActiveProvider("web")
	if _, err := r.ChatCompletion(context.Background(), req); err != nil {
		t.Fatalf("pinned call failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("pinned call count = %d, want 1", calls)
	}
}

// A CLI agent runs on the person's files with its own permissions: next to other
// providers it is never what an unpinned router walks on to.
func TestRouter_CLIAgentIsNeverAFallback(t *testing.T) {
	calls := 0
	old := externalConstructors[ProviderCodexCLI]
	RegisterConstructor(ProviderCodexCLI, func(ProviderConfig) (Provider, error) { return optInStub{&calls}, nil })
	t.Cleanup(func() {
		if old != nil {
			externalConstructors[ProviderCodexCLI] = old
		} else {
			delete(externalConstructors, ProviderCodexCLI)
		}
	})
	cli := ProviderConfig{Name: "codex", Type: ProviderCodexCLI, Model: "m", Enabled: true}
	dead := ProviderConfig{Name: "dead", Type: ProviderCustom, BaseURL: "http://127.0.0.1:1", Model: "m", Enabled: true}
	req := ChatRequest{Messages: []Message{TextMessage("user", "hi")}}

	if _, err := NewRouter([]ProviderConfig{dead, cli}).ChatCompletion(context.Background(), req); err == nil {
		t.Error("the router answered although the only API provider is down")
	}
	if calls != 0 {
		t.Fatalf("the CLI agent was started %d time(s) as a fallback", calls)
	}
	// A router made for it alone is a direct choice.
	if _, err := NewRouter([]ProviderConfig{cli}).ChatCompletion(context.Background(), req); err != nil || calls != 1 {
		t.Errorf("own router: err=%v calls=%d, want one answered call", err, calls)
	}
}

// "Test connection" sends a real message. For a web chat that is a real
// conversation in the person's account, so it must not send anything.
func TestTestConnection_SendsNothingToAnOptInOnlyProvider(t *testing.T) {
	calls := 0
	old := externalConstructors[ProviderWebClaude]
	RegisterConstructor(ProviderWebClaude, func(ProviderConfig) (Provider, error) { return optInStub{&calls}, nil })
	t.Cleanup(func() {
		if old != nil {
			externalConstructors[ProviderWebClaude] = old
		} else {
			delete(externalConstructors, ProviderWebClaude)
		}
	})
	cm := &ConfigManager{}
	if err := cm.TestConnection(&ProviderConfig{Type: ProviderWebClaude, Name: "w", Model: "m"}); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	if calls != 0 {
		t.Fatalf("TestConnection sent %d message(s) to a web chat", calls)
	}
}
