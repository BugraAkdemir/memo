package webserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/provider"
)

// savedProviderBridge keeps what was saved, like the app does.
type savedProviderBridge struct {
	*swarmStubBridge
	saved []provider.ProviderConfig
}

func (b *savedProviderBridge) GetProviders() []provider.ProviderConfig { return b.saved }
func (b *savedProviderBridge) UpdateProvider(cfg provider.ProviderConfig) error {
	b.saved = []provider.ProviderConfig{cfg}
	return nil
}

// The model list and the context window of the "add provider" dialog were read
// by nobody: the request struct had no field for them.
func TestProviderSave_KeepsModelsAndContextWindow(t *testing.T) {
	b := &savedProviderBridge{swarmStubBridge: &swarmStubBridge{}}
	s := New(b)
	put := func(body string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.handleProviders(w, httptest.NewRequest(http.MethodPut, "/api/providers", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("PUT status = %d: %s", w.Code, w.Body.String())
		}
	}

	put(`{"type":"custom","name":"mine","base_url":"http://x","model":"b","models":[{"id":"a"},{"id":"b"}],"context_tokens":32000}`)
	w := httptest.NewRecorder()
	s.handleProviders(w, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	var got []provider.ProviderConfig
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Models) != 2 || got[0].Models[0].ID != "a" || got[0].ContextTokens != 32000 {
		t.Fatalf("read back %+v, want both models and the context window", got)
	}

	// A client that knows neither field (the terminal) keeps the window, and
	// says nothing about the models.
	put(`{"type":"custom","name":"mine","base_url":"http://x","model":"b"}`)
	if b.saved[0].ContextTokens != 32000 || b.saved[0].Models != nil {
		t.Errorf("an old client saved %+v", b.saved[0])
	}
	// An emptied field means "find it out yourself" again.
	put(`{"type":"custom","name":"mine","base_url":"http://x","model":"b","context_tokens":0}`)
	if b.saved[0].ContextTokens != 0 {
		t.Errorf("context window = %d after it was emptied", b.saved[0].ContextTokens)
	}
}

// renamingBridge is an app that can rename.
type renamingBridge struct {
	*savedProviderBridge
	from string
	err  error
}

func (b *renamingBridge) RenameProvider(oldName string, cfg provider.ProviderConfig) error {
	b.from = oldName
	b.saved = []provider.ProviderConfig{cfg}
	return b.err
}

func TestProviderSave_ANewNameIsARenameNotACopy(t *testing.T) {
	b := &renamingBridge{savedProviderBridge: &savedProviderBridge{swarmStubBridge: &swarmStubBridge{}}}
	b.saved = []provider.ProviderConfig{{Name: "old", ContextTokens: 8000}}
	s := New(b)
	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleProviders(w, httptest.NewRequest(http.MethodPut, "/api/providers", strings.NewReader(body)))
		return w
	}

	if w := put(`{"type":"custom","name":"new","original_name":"old","model":"m"}`); w.Code != http.StatusOK {
		t.Fatalf("PUT status = %d: %s", w.Code, w.Body.String())
	}
	if b.from != "old" || b.saved[0].Name != "new" || b.saved[0].ContextTokens != 8000 {
		t.Errorf("renamed from %q to %+v", b.from, b.saved[0])
	}

	b.from = ""
	put(`{"type":"custom","name":"new","original_name":"new","model":"m"}`)
	if b.from != "" {
		t.Error("an unchanged name went through the rename")
	}

	b.err = errors.New("taken")
	w := put(`{"type":"custom","name":"x","original_name":"new","model":"m"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"error":"taken"`) {
		t.Errorf("refused rename = %d %s", w.Code, w.Body.String())
	}
}
