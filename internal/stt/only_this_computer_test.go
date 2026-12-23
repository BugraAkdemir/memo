package stt

import (
	"context"
	"testing"

	"memo/internal/localonly"
)

func TestRouter_OnlyThisComputer(t *testing.T) {
	t.Cleanup(func() { localonly.Set(false) })
	localonly.Set(true)
	r := NewRouter(nil)
	service := &providerEntry{STTProvider: &mockProvider{}, cfg: ProviderConfig{Type: "elevenlabs", Enabled: true}}
	r.providers = []*providerEntry{service}
	if _, err := r.Transcribe(context.Background(), []byte("audio")); err == nil {
		t.Error("a voice service on the internet was used")
	}
	if service.failCount != 0 {
		t.Error("the refusal counted as a failure")
	}
	if _, err := NewProvider(ProviderConfig{Type: "elevenlabs", APIKey: "k"}); err == nil {
		t.Error("a provider for the service was made")
	}

	r.providers = []*providerEntry{{STTProvider: &mockProvider{}, cfg: ProviderConfig{Type: ProviderCustom, BaseURL: "http://127.0.0.1:9000/v1", Enabled: true}}}
	if _, err := r.Transcribe(context.Background(), []byte("audio")); err != nil {
		t.Errorf("a server on this computer: %v", err)
	}
}
