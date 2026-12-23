package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/localonly"
)

func TestNewTextMessage(t *testing.T) {
	msg := NewTextMessage("user", "hello")
	if msg.Role != "user" {
		t.Errorf("Role = %q, want user", msg.Role)
	}
	if msg.Content != "hello" {
		t.Errorf("Content = %v, want hello", msg.Content)
	}
}

func TestNewMultimodalMessage(t *testing.T) {
	msg := NewMultimodalMessage("user", "desc", "imgdata1", "imgdata2")
	if msg.Role != "user" {
		t.Errorf("Role = %q, want user", msg.Role)
	}
	parts, ok := msg.Content.([]ContentPart)
	if !ok {
		t.Fatalf("Content type = %T, want []ContentPart", msg.Content)
	}
	if len(parts) != 3 {
		t.Fatalf("len(parts) = %d, want 3", len(parts))
	}
	if parts[0].Type != "text" || parts[0].Text != "desc" {
		t.Errorf("parts[0] = %+v, want text desc", parts[0])
	}
	if parts[1].Type != "image_url" || parts[1].ImageURL.URL != "imgdata1" {
		t.Errorf("parts[1] = %+v, want image imgdata1", parts[1])
	}
}

func TestGetTextContentTextMessage(t *testing.T) {
	msg := NewTextMessage("user", "plain text")
	if got := msg.GetTextContent(); got != "plain text" {
		t.Errorf("GetTextContent() = %q, want %q", got, "plain text")
	}
}

func TestGetTextContentMultimodal(t *testing.T) {
	msg := NewMultimodalMessage("user", "text part", "img")
	if got := msg.GetTextContent(); got != "text part" {
		t.Errorf("GetTextContent() = %q, want %q", got, "text part")
	}
}

func TestGetTextContentInterfaceSlice(t *testing.T) {
	msg := Message{
		Role: "user",
		Content: []interface{}{
			map[string]interface{}{"type": "text", "text": "hello"},
		},
	}
	if got := msg.GetTextContent(); got != "hello" {
		t.Errorf("GetTextContent() = %q, want hello", got)
	}
}

func TestGetTextContentEmpty(t *testing.T) {
	var msg Message
	if got := msg.GetTextContent(); got != "" {
		t.Errorf("GetTextContent() = %q, want empty", got)
	}
}

func TestStreamChunkJSON(t *testing.T) {
	chunk := StreamChunk{Content: "hello", Done: true, FinishReason: "stop"}
	data, err := json.Marshal(chunk)
	if err != nil {
		t.Fatal(err)
	}
	var decoded StreamChunk
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Content != "hello" || !decoded.Done || decoded.FinishReason != "stop" {
		t.Errorf("round-trip failed: %+v", decoded)
	}
}

func TestChatCompletionRequestJSON(t *testing.T) {
	req := ChatCompletionRequest{
		Model:      "test-model",
		Messages:   []Message{NewTextMessage("user", "hi")},
		Stream:     true,
		ToolChoice: "none",
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ChatCompletionRequest
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Model != "test-model" {
		t.Errorf("Model = %q, want test-model", decoded.Model)
	}
	if len(decoded.Messages) != 1 {
		t.Errorf("len(Messages) = %d, want 1", len(decoded.Messages))
	}
	if decoded.ToolChoice != "none" {
		t.Errorf("ToolChoice = %q, want none", decoded.ToolChoice)
	}
}

func TestThinkingParser(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantReg  string
		wantThink string
	}{
		{"no tags", "hello world", "hello world", ""},
		{"full think", "A<think>hidden</think>B", "AB", "hidden"},
		{"think only", "<think>secret</think>", "", "secret"},
		{"multiple tags", "A<think>X</think>B<think>Y</think>C", "ABC", "XY"},
		{"unclosed tag", "A<think>open", "A", "open"},
		{"empty think", "<think></think>", "", ""},
		{"just text", "plain", "plain", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tp thinkingParser
			reg, think := tp.process(tt.input)
			if reg != tt.wantReg {
				t.Errorf("regular = %q, want %q", reg, tt.wantReg)
			}
			if think != tt.wantThink {
				t.Errorf("thinking = %q, want %q", think, tt.wantThink)
			}
		})
	}
}

func TestThinkingParserMultiCall(t *testing.T) {
	var tp thinkingParser
	reg, think := tp.process("A<think>")
	if reg != "A" || think != "" {
		t.Errorf("first call: reg=%q think=%q, want A / empty", reg, think)
	}
	reg, think = tp.process("hidden")
	if reg != "" || think != "hidden" {
		t.Errorf("second call: reg=%q think=%q, want empty / hidden", reg, think)
	}
	reg, think = tp.process("</think>B")
	if reg != "B" || think != "" {
		t.Errorf("third call: reg=%q think=%q, want B / empty", reg, think)
	}
}

func TestProcessSSEStreamBasic(t *testing.T) {
	input := "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n"
	body := io.NopCloser(strings.NewReader(input))
	ch := make(chan StreamChunk, 10)
	go processSSEStream(context.Background(), body, ch)

	var chunks []StreamChunk
	for c := range ch {
		chunks = append(chunks, c)
	}
	if len(chunks) != 2 {
		t.Fatalf("got %d chunks, want 2", len(chunks))
	}
	if chunks[0].Content != "hello" {
		t.Errorf("chunk[0].Content = %q, want hello", chunks[0].Content)
	}
	if !chunks[1].Done {
		t.Error("chunk[1] should be Done")
	}
	if chunks[1].FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", chunks[1].FinishReason)
	}
}

func TestProcessSSEStreamFinishReason(t *testing.T) {
	input := "data: {\"choices\":[{\"delta\":{\"content\":\"world\"},\"finish_reason\":\"length\"}]}\n\n"
	body := io.NopCloser(strings.NewReader(input))
	ch := make(chan StreamChunk, 10)
	go processSSEStream(context.Background(), body, ch)

	var chunks []StreamChunk
	for c := range ch {
		chunks = append(chunks, c)
	}
	if len(chunks) != 1 {
		t.Fatalf("got %d chunks, want 1", len(chunks))
	}
	if chunks[0].Content != "world" {
		t.Errorf("Content = %q, want world", chunks[0].Content)
	}
	if !chunks[0].Done {
		t.Error("should be Done")
	}
	if chunks[0].FinishReason != "length" {
		t.Errorf("FinishReason = %q, want length", chunks[0].FinishReason)
	}
}

func TestProcessSSEStreamErrorJSON(t *testing.T) {
	input := "data: {invalid json}\n\n"
	body := io.NopCloser(strings.NewReader(input))
	ch := make(chan StreamChunk, 10)
	go processSSEStream(context.Background(), body, ch)

	chunk := <-ch
	if !chunk.Done {
		t.Error("should be Done on parse error")
	}
	if chunk.Error == "" {
		t.Error("expected error message")
	}
}

func TestProcessSSEStreamSkipNonData(t *testing.T) {
	input := "ping\nevent: message\ndata: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"
	body := io.NopCloser(strings.NewReader(input))
	ch := make(chan StreamChunk, 10)
	go processSSEStream(context.Background(), body, ch)

	chunk := <-ch
	if chunk.Content != "ok" {
		t.Errorf("Content = %q, want ok", chunk.Content)
	}
}

func TestProcessSSEStreamContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r, w := io.Pipe()
	ch := make(chan StreamChunk, 10)

	go processSSEStream(ctx, r, ch)
	w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"))
	cancel()

	chunk := <-ch
	if chunk.Content != "partial" {
		t.Errorf("Content = %q, want partial", chunk.Content)
	}
	<-ch // context cancel closes the body, scanner stops, channel closes
}

func TestSetModel(t *testing.T) {
	c := NewClient("http://localhost:8081/v1", 30)
	if c.model != "local-model" {
		t.Errorf("default model = %q, want local-model", c.model)
	}
	c.SetModel("gpt-4")
	if c.model != "gpt-4" {
		t.Errorf("model after SetModel = %q, want gpt-4", c.model)
	}
	c.SetModel("")
	if c.model != "gpt-4" {
		t.Errorf("model should not change on empty SetModel")
	}
}

func TestNewClientWithKey(t *testing.T) {
	c := NewClientWithKey("http://test:8080/v1", "sk-test", 60)
	if c.baseURL != "http://test:8080/v1" {
		t.Errorf("baseURL = %q, want http://test:8080/v1", c.baseURL)
	}
	if c.apiKey != "sk-test" {
		t.Errorf("apiKey = %q, want sk-test", c.apiKey)
	}
}

func TestNewClientTrimsSlash(t *testing.T) {
	c := NewClient("http://test:8080/v1/", 30)
	if c.baseURL != "http://test:8080/v1" {
		t.Errorf("baseURL = %q, want http://test:8080/v1", c.baseURL)
	}
}

func TestNewClientZeroTimeout(t *testing.T) {
	c := NewClient("http://test:8080/v1", 0)
	if c.httpClient.Timeout != 0 {
		t.Errorf("Timeout = %v, want 0", c.httpClient.Timeout)
	}
}

// TestStreamClientHeaderTimeoutIsGenerous guards the fix for slow local
// llama-server first-token latency: the streaming transport must NOT inherit
// the non-stream client's short 30s ResponseHeaderTimeout, or a valid slow
// CPU generation aborts before the first token.
func TestStreamClientHeaderTimeoutIsGenerous(t *testing.T) {
	c := NewClient("http://localhost:8081/v1", 30)

	nonStream, ok := c.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("httpClient.Transport = %T, want *http.Transport", c.httpClient.Transport)
	}
	if nonStream.ResponseHeaderTimeout != 30*time.Second {
		t.Errorf("non-stream ResponseHeaderTimeout = %v, want 30s", nonStream.ResponseHeaderTimeout)
	}

	stream, ok := c.streamClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("streamClient.Transport = %T, want *http.Transport", c.streamClient.Transport)
	}
	if stream.ResponseHeaderTimeout == nonStream.ResponseHeaderTimeout {
		t.Errorf("streamClient shares the 30s header timeout — must have its own generous one")
	}
	if stream.ResponseHeaderTimeout < 120*time.Second {
		t.Errorf("stream ResponseHeaderTimeout = %v, want >= 120s", stream.ResponseHeaderTimeout)
	}
	if c.streamClient.Timeout != 0 {
		t.Errorf("streamClient.Timeout = %v, want 0 (context-bounded)", c.streamClient.Timeout)
	}
}

// TestExtractErrorMessage_UnwrapsOpenAIShape guards a real, live-reported
// bug: every error path in this file used to dump the *entire raw response
// body* into the returned error, so a context-overflow 400 from
// llama-server showed up completely verbatim in a chat bubble and a
// SnackBar — the exact body below, reported live — instead of the one
// clean sentence buried inside it.
func TestExtractErrorMessage_UnwrapsOpenAIShape(t *testing.T) {
	body := []byte(`{"error":{"code":400,"message":"request (18147 tokens) exceeds the available context size (4096 tokens), try increasing it","type":"exceed_context_size_error","n_prompt_tokens":18147,"n_ctx":4096}}`)
	got := extractErrorMessage(body)
	want := "request (18147 tokens) exceeds the available context size (4096 tokens), try increasing it"
	if got != want {
		t.Errorf("extractErrorMessage() = %q, want %q", got, want)
	}
}

// TestExtractErrorMessage_FallsBackToRawBody covers the "not this shape"
// case — a response that isn't the {"error":{"message":...}} JSON shape
// must still surface as something (the raw body), not be silently dropped.
func TestExtractErrorMessage_FallsBackToRawBody(t *testing.T) {
	for _, body := range [][]byte{
		[]byte("plain text error, not JSON at all"),
		[]byte(`{"error":"a bare string error, not an object"}`),
		[]byte(`{}`),
		nil,
	} {
		if got := extractErrorMessage(body); got != string(body) {
			t.Errorf("extractErrorMessage(%q) = %q, want the raw body unchanged", body, got)
		}
	}
}

// TestChatCompletionStream_ErrorSurfacesCleanMessage is the end-to-end
// version of the two unit tests above: a real ChatCompletionStream call
// against a server returning llama-server's exact context-overflow body
// must produce an error containing the clean message, not the raw JSON
// (checked by asserting a field name that only appears in the raw JSON,
// "n_prompt_tokens", is nowhere in the error).
func TestChatCompletionStream_ErrorSurfacesCleanMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"code":400,"message":"request (18147 tokens) exceeds the available context size (4096 tokens), try increasing it","type":"exceed_context_size_error","n_prompt_tokens":18147,"n_ctx":4096}}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 30)
	_, err := c.ChatCompletionStream(context.Background(), []Message{NewTextMessage("user", "selam")}, 0.2, 0.9, 512)
	if err == nil {
		t.Fatal("expected an error from the 400 response")
	}
	if strings.Contains(err.Error(), "n_prompt_tokens") {
		t.Errorf("error still contains the raw JSON body: %v", err)
	}
	if !strings.Contains(err.Error(), "exceeds the available context size") {
		t.Errorf("error lost the actual message: %v", err)
	}
}

// api.base_url can point at a server on another computer.
func TestClient_OnlyThisComputer(t *testing.T) {
	t.Cleanup(func() { localonly.Set(false) })
	localonly.Set(true)
	c := NewClient("http://llm.example.invalid/v1", 1)
	ctx := context.Background()
	msgs := []Message{NewTextMessage("user", "private")}
	var blocked *localonly.Error
	if _, err := c.ChatCompletion(ctx, msgs, 0, 1, 8); !errors.As(err, &blocked) {
		t.Errorf("ChatCompletion: %v", err)
	}
	if _, err := c.ChatCompletionStream(ctx, msgs, 0, 1, 8); !errors.As(err, &blocked) {
		t.Errorf("ChatCompletionStream: %v", err)
	}
	if _, err := c.CreateEmbedding(ctx, "m", "private"); !errors.As(err, &blocked) {
		t.Errorf("CreateEmbedding: %v", err)
	}
	if _, err := c.TranscribeAudio(ctx, []byte("private"), "a.wav"); !errors.As(err, &blocked) {
		t.Errorf("TranscribeAudio: %v", err)
	}
}

func TestProcessSSEStreamReasoningContent(t *testing.T) {
	input := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"adım 1 "}}]}`,
		`data: {"choices":[{"delta":{"reasoning":"adım 2"}}]}`,
		`data: {"choices":[{"delta":{"content":"cevap"},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	body := io.NopCloser(strings.NewReader(input))
	ch := make(chan StreamChunk, 10)
	go processSSEStream(context.Background(), body, ch)

	var chunks []StreamChunk
	for c := range ch {
		chunks = append(chunks, c)
	}
	if len(chunks) < 3 {
		t.Fatalf("got %d chunks, want >= 3", len(chunks))
	}
	if chunks[0].Thinking != "adım 1 " || chunks[0].Content != "" {
		t.Errorf("chunk[0] = %+v, want Thinking=%q", chunks[0], "adım 1 ")
	}
	if chunks[1].Thinking != "adım 2" || chunks[1].Content != "" {
		t.Errorf("chunk[1] = %+v, want Thinking=%q", chunks[1], "adım 2")
	}
	if chunks[2].Content != "cevap" || !chunks[2].Done {
		t.Errorf("chunk[2] = %+v, want Content=%q Done=true", chunks[2], "cevap")
	}
}
