package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLastResult_OnlyForExactlyWhatWasCalled(t *testing.T) {
	cfg := ProviderConfig{Type: ProviderOpenAI, APIKey: "k-last-result", Model: "m"}
	if _, known := LastResult(cfg); known {
		t.Fatal("a result is known before any call")
	}
	NoteResult(cfg, errors.New("status 401"))
	if text, known := LastResult(cfg); !known || text != "status 401" {
		t.Errorf("LastResult = %q, %v", text, known)
	}
	// The same address written out is the same provider; another key is not.
	same := cfg
	same.BaseURL, same.Name, same.Enabled = DefaultBaseURL(ProviderOpenAI), "renamed", true
	if _, known := LastResult(same); !known {
		t.Error("renaming or spelling out the default address lost the result")
	}
	for _, changed := range []ProviderConfig{
		{Type: ProviderOpenAI, APIKey: "k-new", Model: "m"},
		{Type: ProviderOpenAI, APIKey: "k-last-result", Model: "other"},
	} {
		if _, known := LastResult(changed); known {
			t.Errorf("a result is claimed for %+v, which was never called", changed)
		}
	}
	NoteResult(cfg, nil)
	if text, known := LastResult(cfg); !known || text != "" {
		t.Errorf("after a success: %q, %v", text, known)
	}
}

func TestRouter_RemembersHowTheLastCallEnded(t *testing.T) {
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "bad key"}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": "hi"}}}})
	}))
	defer srv.Close()
	cfg := ProviderConfig{Name: "p", Type: ProviderCustom, BaseURL: srv.URL, Model: "m", Enabled: true}
	req := ChatRequest{Messages: []Message{TextMessage("user", "hi")}}

	_, _ = NewRouter([]ProviderConfig{cfg}).ChatCompletion(context.Background(), req)
	if text, known := LastResult(cfg); !known || !strings.Contains(text, "401") {
		t.Errorf("after a refused key: %q, %v", text, known)
	}
	fail = false
	if _, err := NewRouter([]ProviderConfig{cfg}).ChatCompletion(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if text, known := LastResult(cfg); !known || text != "" {
		t.Errorf("after an answer: %q, %v", text, known)
	}
}

// Google answers a wrong key with a well-formed JSON error, which read as an
// empty model list.
func TestGeminiProvider_ListModels_WrongKeyIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "API key not valid. Please pass a valid API key."}})
	}))
	defer srv.Close()
	models, err := newTestGeminiProvider(t, srv, "m").ListModels(context.Background())
	if err == nil || !strings.Contains(err.Error(), "API key not valid") {
		t.Errorf("ListModels = %v, %v; want the vendor's refusal", models, err)
	}
}

func TestGeminiProvider_ListModels_SkipsWhatItCannotCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{
			{"name": "models/veo", "supportedGenerationMethods": []string{"predictLongRunning"}},
			{"name": "models/gemini-3-flash", "supportedGenerationMethods": []string{"generateContent", "countTokens"}},
		}})
	}))
	defer srv.Close()
	models, err := newTestGeminiProvider(t, srv, "m").ListModels(context.Background())
	if err != nil || len(models) != 1 || models[0] != "models/gemini-3-flash" {
		t.Errorf("ListModels = %v, %v", models, err)
	}
}

func TestOpenAIProvider_ListModels_NewestFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
			{"id": "old", "created": 100}, {"id": "undated"}, {"id": "new", "created": 300}, {"id": "odd", "created": "2025-01-01"},
		}})
	}))
	defer srv.Close()
	models, err := newTestOpenAIProvider(t, srv).ListModels(context.Background())
	if err != nil || strings.Join(models, " ") != "new old undated odd" {
		t.Errorf("ListModels = %v, %v", models, err)
	}
}
