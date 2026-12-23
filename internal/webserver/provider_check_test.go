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

// wordingBridge words failures like the app does and fails every test call.
type wordingBridge struct {
	*swarmStubBridge
	testErr error
}

func (b *wordingBridge) TestProviderConnection(provider.ProviderConfig) error { return b.testErr }
func (b *wordingBridge) ProviderProblem(raw string) (string, string) {
	if strings.Contains(raw, "401") || strings.Contains(raw, "invalid api key") {
		return "key", "This key was not accepted."
	}
	return "other", "Something else."
}

type checkResult struct {
	Status     string   `json:"status"`
	Models     []string `json:"models"`
	Default    string   `json:"default"`
	KeyChecked bool     `json:"key_checked"`
	Code       string   `json:"code"`
	Error      string   `json:"error"`
	Detail     string   `json:"detail"`
	Connected  bool     `json:"connected"`
}

func postCheck(t *testing.T, h http.HandlerFunc, body string) (res checkResult) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

// vendor serves /models to one key only, like the real ones.
func vendor(t *testing.T, key string, ids ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key != "" && r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"message":"Incorrect API key provided"}}`))
			return
		}
		data := []map[string]string{}
		for _, id := range ids {
			data = append(data, map[string]string{"id": id})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProviderModels_AGoodKeyGivesTheListAndAModelToStartWith(t *testing.T) {
	srv := vendor(t, "good", "text-embedding-3-small", "gpt-9-pro", "gpt-9")
	s := New(&wordingBridge{swarmStubBridge: &swarmStubBridge{}})
	res := postCheck(t, s.handleProviderModels, `{"type":"openai","api_key":"good","base_url":"`+srv.URL+`"}`)
	if res.Status != "ok" || len(res.Models) != 2 || res.Default != "gpt-9" || !res.KeyChecked {
		t.Errorf("result = %+v, want two chat models, gpt-9 to start with and a proven key", res)
	}
}

func TestProviderModels_AWrongKeyIsSaidInWords(t *testing.T) {
	srv := vendor(t, "good", "gpt-9")
	s := New(&wordingBridge{swarmStubBridge: &swarmStubBridge{}})
	res := postCheck(t, s.handleProviderModels, `{"type":"openai","api_key":"bad","base_url":"`+srv.URL+`"}`)
	if res.Status != "error" || res.Code != "key" || res.Error != "This key was not accepted." {
		t.Errorf("result = %+v", res)
	}
	if !strings.Contains(res.Detail, "Incorrect API key") {
		t.Errorf("detail = %q, want the vendor's own words kept", res.Detail)
	}
}

// OpenRouter shows its model list to everybody, so the list proves nothing.
func TestProviderModels_OpenRouterChecksTheKeyItself(t *testing.T) {
	list := vendor(t, "", "openai/gpt-4o", "other/model")
	keys := vendor(t, "good")
	orig := openRouterKeyURL
	openRouterKeyURL = keys.URL
	defer func() { openRouterKeyURL = orig }()

	s := New(&wordingBridge{swarmStubBridge: &swarmStubBridge{}})
	body := func(key string) string {
		return `{"type":"openrouter","api_key":"` + key + `","base_url":"` + list.URL + `"}`
	}
	if res := postCheck(t, s.handleProviderModels, body("bad")); res.Status != "error" || res.Code != "key" {
		t.Errorf("a wrong key gave %+v", res)
	}
	if res := postCheck(t, s.handleProviderModels, body("good")); res.Status != "ok" || !res.KeyChecked || res.Default != "openai/gpt-4o" {
		t.Errorf("a good key gave %+v", res)
	}
}

func TestProviderModels_APublicListDoesNotProveTheKey(t *testing.T) {
	srv := vendor(t, "", "a/b")
	s := New(&wordingBridge{swarmStubBridge: &swarmStubBridge{}})
	res := postCheck(t, s.handleProviderModels, `{"type":"kilo","api_key":"anything","base_url":"`+srv.URL+`"}`)
	if res.Status != "ok" || res.KeyChecked {
		t.Errorf("result = %+v, want the list without a claim about the key", res)
	}
}

func TestProviderTest_SaysWhatIsWrong(t *testing.T) {
	b := &wordingBridge{swarmStubBridge: &swarmStubBridge{}, testErr: errors.New("[openai] status 401: nope")}
	s := New(b)
	res := postCheck(t, s.handleProviderTest, `{"type":"openai","model":"m"}`)
	if res.Connected || res.Code != "key" || res.Error != "This key was not accepted." || res.Detail != "[openai] status 401: nope" {
		t.Errorf("result = %+v", res)
	}
	b.testErr = nil
	if res := postCheck(t, s.handleProviderTest, `{"type":"openai","model":"m"}`); !res.Connected || res.Error != "" {
		t.Errorf("result = %+v after a success", res)
	}
}
