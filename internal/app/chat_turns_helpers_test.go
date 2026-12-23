package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"memo/internal/config"
	"memo/internal/identity"
	"memo/internal/provider"
	"memo/internal/sessions"
)

// pausedProvider is a model that writes "first half", waits for finish() and
// then writes " second half".
type pausedProvider struct {
	*httptest.Server
	requests capturedRequests
	release  chan struct{}
	once     sync.Once
}

func (p *pausedProvider) finish() { p.once.Do(func() { close(p.release) }) }

func newPausedProvider(t *testing.T) *pausedProvider {
	t.Helper()
	p := &pausedProvider{release: make(chan struct{})}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.requests.add(string(body))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first half\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-p.release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" second half\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(p.Close)
	t.Cleanup(p.finish) // runs first: Close waits for open requests
	return p
}

// chatAppOn is an App with one saved chat that answers through url.
func chatAppOn(t *testing.T, url string) (*App, *sessions.Manager, string) {
	t.Helper()
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("sessions.NewManager: %v", err)
	}
	a := &App{
		cfg:      &config.AppConfig{},
		identity: identity.New("Test", "Memo", "casual", "", false),
		sessions: sm,
		providerRouter: provider.NewRouter([]provider.ProviderConfig{{
			Type: provider.ProviderCustom, Name: "test", BaseURL: url, Model: "test-model", Enabled: true,
		}}),
		activeProviderName: "test",
		events:             &eventRing{},
	}
	drainBackground(t, a)
	return a, sm, sm.NewChat()
}
