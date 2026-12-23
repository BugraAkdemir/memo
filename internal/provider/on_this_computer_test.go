package provider

import (
	"context"
	"errors"
	"testing"

	"memo/internal/localonly"
)

func TestOnThisComputer(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  ProviderConfig
		want bool
	}{
		{"built-in engine", ProviderConfig{Type: ProviderLlamaCPP}, true},
		{"ollama here", ProviderConfig{Type: ProviderOllama, Model: "llama3"}, true},
		{"ollama passing on to its cloud", ProviderConfig{Type: ProviderOllama, Model: "gpt-oss:120b-cloud"}, false},
		{"ollama on another computer", ProviderConfig{Type: ProviderOllama, BaseURL: "http://192.168.1.5:11434/v1"}, false},
		{"own server here", ProviderConfig{Type: ProviderCustom, Name: "LM Studio", BaseURL: "http://localhost:1234/v1"}, true},
		{"own server elsewhere", ProviderConfig{Type: ProviderCustom, BaseURL: "https://llm.example.com/v1"}, false},
		{"subscriptions", ProviderConfig{Type: ProviderCustom, Name: SubscriptionsName, BaseURL: "http://127.0.0.1:8317/v1"}, false},
		{"vendor", ProviderConfig{Type: ProviderOpenAI}, false},
		{"vendor behind a proxy here", ProviderConfig{Type: ProviderClaude, BaseURL: "http://127.0.0.1:1"}, false},
		{"cli agent", ProviderConfig{Type: ProviderClaudeCodeCLI}, false},
		{"web chat", ProviderConfig{Type: ProviderWebChatGPT}, false},
	} {
		if got := OnThisComputer(tc.cfg); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The router outlives a change of the switch, so it has to ask before every
// request, and a refusal is not a failure of the provider.
func TestRouter_OnlyThisComputer(t *testing.T) {
	t.Cleanup(func() { localonly.Set(false) })
	r := NewRouter(nil)
	cloud := &providerEntry{Provider: &mockProvider{name: ProviderOpenAI}, cfg: ProviderConfig{Type: ProviderOpenAI, Name: "cloud", Model: "m", Enabled: true}}
	r.providers = []*providerEntry{cloud}
	req := ChatRequest{Messages: []Message{TextMessage("user", "x")}}

	localonly.Set(true)
	for i := 0; i < 4; i++ {
		_, err := r.ChatCompletion(context.Background(), req)
		var blocked *localonly.Error
		if !errors.As(err, &blocked) || blocked.To != "cloud" {
			t.Fatalf("ChatCompletion: %v", err)
		}
		if _, err := r.ChatCompletionStream(context.Background(), req); !errors.As(err, &blocked) {
			t.Fatalf("ChatCompletionStream: %v", err)
		}
	}
	if cloud.disabled || cloud.failCount != 0 {
		t.Error("the refusals counted as failures of the provider")
	}

	// A model on this computer may still answer.
	r.providers = append(r.providers, &providerEntry{Provider: &mockProvider{name: ProviderOllama}, cfg: ProviderConfig{Type: ProviderOllama, Name: "here", Model: "llama3", Enabled: true}})
	if _, err := r.ChatCompletion(context.Background(), req); err != nil {
		t.Errorf("the model on this computer: %v", err)
	}
	// ... but not with a model name that Ollama passes on.
	req.Model = "kimi-k2:1t-cloud"
	if _, err := r.ChatCompletion(context.Background(), req); err == nil {
		t.Error("a cloud model of Ollama was asked")
	}

	localonly.Set(false)
	r.providers = []*providerEntry{cloud}
	if _, err := r.ChatCompletion(context.Background(), req); err != nil {
		t.Errorf("switch off: %v", err)
	}
}

func TestNewProvider_OnlyThisComputer(t *testing.T) {
	t.Cleanup(func() { localonly.Set(false) })
	localonly.Set(true)
	if _, err := NewProvider(ProviderConfig{Type: ProviderOpenAI, APIKey: "k", Model: "m"}); err == nil {
		t.Error("a cloud provider was made")
	}
	if _, err := NewProvider(ProviderConfig{Type: ProviderOllama, Model: "llama3"}); err != nil {
		t.Errorf("ollama on this computer: %v", err)
	}
	// Built while the switch is on, used after it was turned off.
	r := NewRouter([]ProviderConfig{{Type: ProviderOpenAI, Name: "cloud", APIKey: "k", Model: "m", Enabled: true}})
	if !r.HasActiveProvider() {
		t.Error("the provider would be missing until the next restart")
	}
}
