package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/anthropicapi"
	"memo/internal/config"
	"memo/internal/openaiapi"
	"memo/internal/provider"
)

// gatewayToolVendor is one provider type with the tool call its vendor answers
// and where the vendor expects the arguments of an earlier call.
type gatewayToolVendor struct {
	kind   provider.ProviderType
	answer string
	// echoed is how the first call's arguments must appear in the request of
	// the second turn, whitespace aside.
	echoed string
}

var gatewayToolVendors = []gatewayToolVendor{
	{
		kind: provider.ProviderOllama,
		answer: `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"",
			"tool_calls":[{"id":"c2","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b.go\"}"}}]}}]}`,
		echoed: `"arguments":"{\"path\":\"a.go\"}"`,
	},
	{
		kind: provider.ProviderClaude,
		answer: `{"id":"m","type":"message","role":"assistant","model":"m","stop_reason":"tool_use",
			"content":[{"type":"tool_use","id":"c2","name":"read_file","input":{"path":"b.go"}}]}`,
		echoed: `"input":{"path":"a.go"}`,
	},
	{
		// No id, as the Gemini API answers for many models.
		kind: provider.ProviderGemini,
		answer: `{"candidates":[{"finishReason":"STOP","content":{"role":"model",
			"parts":[{"functionCall":{"name":"read_file","args":{"path":"b.go"}}}]}}]}`,
		echoed: `"args":{"path":"a.go"}`,
	},
}

// newGatewayToolApp runs a fake vendor and returns an app that uses it, with
// the body of the last request the vendor received.
func newGatewayToolApp(t *testing.T, v gatewayToolVendor) (*App, *string) {
	t.Helper()
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		last = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, v.answer)
	}))
	t.Cleanup(srv.Close)
	cfgMgr := provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), make([]byte, 32))
	cfgMgr.Set(provider.ProviderConfig{Type: v.kind, Name: "fake", APIKey: "k", Model: "m", BaseURL: srv.URL, Enabled: true})
	return &App{cfg: &config.AppConfig{}, providerCfgMgr: cfgMgr}, &last
}

// Claude Code sends tools with every request, so it could not use a Claude,
// Gemini or Ollama model at all: the gateway refused them as unsupported.
func TestDevGateway_ToolRoundTripPerProvider_Anthropic(t *testing.T) {
	for _, v := range gatewayToolVendors {
		t.Run(string(v.kind), func(t *testing.T) {
			a, sent := newGatewayToolApp(t, v)
			req, err := anthropicapi.ParseRequest([]byte(`{"model":"x","max_tokens":100,
				"tools":[{"name":"read_file","description":"d","input_schema":{"$schema":"s","type":"object","additionalProperties":false,"properties":{"path":{"type":"string"}}}}],
				"messages":[
					{"role":"user","content":"read a.go, then b.go"},
					{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"read_file","input":{"path":"a.go"}}]},
					{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"package a"}]}]}`))
			if err != nil {
				t.Fatal(err)
			}
			resp, model, err := a.DevGatewayChat(context.Background(), string(v.kind)+"/m", anthropicapi.ToChatRequest(req))
			if err != nil {
				t.Fatalf("DevGatewayChat: %v", err)
			}
			checkEchoedCall(t, v, *sent)

			w := httptest.NewRecorder()
			if err := anthropicapi.WriteNonStream(w, model, *resp, ""); err != nil {
				t.Fatal(err)
			}
			var out struct {
				StopReason string `json:"stop_reason"`
				Content    []struct {
					Type  string            `json:"type"`
					ID    string            `json:"id"`
					Input map[string]string `json:"input"`
				} `json:"content"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("%v: %s", err, w.Body.String())
			}
			if out.StopReason != "tool_use" || len(out.Content) != 1 || out.Content[0].ID == "" || out.Content[0].Input["path"] != "b.go" {
				t.Errorf("answer = %s", w.Body.String())
			}
		})
	}
}

func TestDevGateway_ToolRoundTripPerProvider_OpenAI(t *testing.T) {
	for _, v := range gatewayToolVendors {
		t.Run(string(v.kind), func(t *testing.T) {
			a, sent := newGatewayToolApp(t, v)
			req, err := openaiapi.ParseRequest([]byte(`{"model":"x",
				"tools":[{"type":"function","function":{"name":"read_file","parameters":{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string"}}}}}],
				"messages":[
					{"role":"user","content":"read a.go, then b.go"},
					{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]},
					{"role":"tool","tool_call_id":"c1","content":"package a"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			resp, model, err := a.DevGatewayChat(context.Background(), string(v.kind)+"/m", openaiapi.ToChatRequest(req))
			if err != nil {
				t.Fatalf("DevGatewayChat: %v", err)
			}
			checkEchoedCall(t, v, *sent)

			w := httptest.NewRecorder()
			if err := openaiapi.WriteNonStream(w, model, *resp, ""); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(w.Body.String(), `"arguments":"{\"path\":\"b.go\"}"`) {
				t.Errorf("answer = %s, want the arguments as a JSON string", w.Body.String())
			}

			stream := httptest.NewRecorder()
			openaiapi.StreamSSEFromResponse(stream, stream, model, *resp, "")
			if !strings.Contains(stream.Body.String(), `"arguments":"{\"path\":\"b.go\"}"`) {
				t.Errorf("streamed answer = %s, want the arguments as a JSON string", stream.Body.String())
			}
		})
	}
}

func checkEchoedCall(t *testing.T, v gatewayToolVendor, sent string) {
	t.Helper()
	if !strings.Contains(strings.ReplaceAll(sent, " ", ""), v.echoed) {
		t.Errorf("the vendor did not get the earlier call back as %s:\n%s", v.echoed, sent)
	}
	if v.kind == provider.ProviderGemini && strings.Contains(sent, "additionalProperties") {
		t.Errorf("Gemini refuses additionalProperties:\n%s", sent)
	}
}
