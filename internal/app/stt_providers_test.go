package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"memo/internal/config"
	"memo/internal/stt"
)

func newSpeechApp(providers ...stt.ProviderConfig) *App {
	return &App{
		cfg:       &config.AppConfig{LiveMode: config.LiveModeConfig{ActiveEngine: "local"}},
		sttRouter: stt.NewRouter(providers),
	}
}

func speechServer(t *testing.T, status *atomic.Int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if code := int(status.Load()); code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		_, _ = w.Write([]byte(`{"text":"merhaba"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// The bug: a provider with a paid key was saved, listed as enabled and never
// asked. Voice input on this computer is off here, so only the provider answers.
func TestTranscribeAudio_UsesTheProviderThePersonAdded(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusOK)
	srv, calls := speechServer(t, &status)
	a := newSpeechApp(stt.ProviderConfig{Type: stt.ProviderCustom, Name: "mine", BaseURL: srv.URL, Enabled: true})

	if !a.HasSTTProvider() {
		t.Error("HasSTTProvider = false with an enabled provider")
	}
	text, err := a.TranscribeAudio([]byte("audio"))
	if err != nil {
		t.Fatalf("TranscribeAudio: %v", err)
	}
	if text != "merhaba" || calls.Load() != 1 {
		t.Errorf("text = %q after %d calls, want the provider's answer after one", text, calls.Load())
	}
}

// A provider that was unreachable for a while is asked again: nothing else ever
// brought it back before a restart.
func TestTranscribeAudio_AProviderComesBackAfterFailures(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusBadGateway)
	srv, _ := speechServer(t, &status)
	a := newSpeechApp(stt.ProviderConfig{Type: stt.ProviderCustom, Name: "mine", BaseURL: srv.URL, Enabled: true})

	for range 4 {
		_, err := a.TranscribeAudio([]byte("audio"))
		var worded *WordedError
		if !errors.As(err, &worded) || worded.ErrorCode() != "speech_provider_failed" {
			t.Fatalf("err = %v, want the sentence about the provider", err)
		}
	}
	status.Store(http.StatusOK)
	if text, err := a.TranscribeAudio([]byte("audio")); err != nil || text != "merhaba" {
		t.Errorf("after the provider is back: %q, %v; want its answer", text, err)
	}
}

func TestTranscribeAudio_SaysThatNothingIsSwitchedOn(t *testing.T) {
	a := newSpeechApp() // the router only ever gets the enabled providers
	if a.HasSTTProvider() {
		t.Error("HasSTTProvider = true with nothing enabled")
	}
	_, err := a.TranscribeAudio([]byte("audio"))
	if err == nil || !strings.Contains(err.Error(), "Voice input is not ready") {
		t.Errorf("err = %v, want the sentence that voice input is not ready", err)
	}
}
