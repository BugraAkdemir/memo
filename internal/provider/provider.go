package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ProviderType enumerates supported LLM providers.
type ProviderType string

const (
	ProviderOpenAI     ProviderType = "openai"
	ProviderGemini     ProviderType = "gemini"
	ProviderGrok       ProviderType = "grok"
	ProviderGroq       ProviderType = "groq"
	ProviderClaude     ProviderType = "claude"
	ProviderOpenRouter ProviderType = "openrouter"
	ProviderOllama     ProviderType = "ollama"
	ProviderLlamaCPP   ProviderType = "llama.cpp"
	// ProviderOpenCodeZen is opencode.ai's pay-as-you-go model gateway (some
	// models are free). ProviderOpenCodeGo is their subscription-based gateway.
	// Both are OpenAI-compatible endpoints, so models are listed dynamically
	// via ListModels rather than typed in by hand.
	ProviderOpenCodeZen ProviderType = "opencode-zen"
	ProviderOpenCodeGo  ProviderType = "opencode-go"
	// ProviderKilo is Kilo Code's AI Gateway (api.kilo.ai) — an OpenAI-
	// compatible, OpenRouter-shaped catalog of hundreds of models across
	// vendors, several genuinely free (id suffixed ":free", or the
	// isFree:true field the dedicated /api/kilo/models fetch surfaces to
	// the UI — see internal/webserver/handlers_oauth.go's fetchKiloModels).
	// Models are listed dynamically, never hand-typed, same reasoning as
	// OpenCode Zen/Go above.
	ProviderKilo ProviderType = "kilo"
	// ProviderCline is Cline's own hosted API gateway (api.cline.bot) — an
	// OpenAI-compatible, OpenRouter-shaped catalog (444 models observed live,
	// provider/model-name ids, several ":free" suffixed) behind a plain
	// dashboard-issued API key, no OAuth. GET {base}/models needs no auth at
	// all (verified live via an unauthenticated curl), so models are listed
	// dynamically the same way as OpenCode Zen/Go, not hand-typed.
	ProviderCline ProviderType = "cline"
	// ProviderClaudeCodeCLI shells out to the user's locally installed Claude
	// Code CLI (`claude`) instead of making an HTTP call — implemented in
	// internal/agentcli, not this package (see RegisterConstructor below for
	// why). Unlike every ProviderType above, this is a real coding agent with
	// its own file/shell execution, not a stateless chat-completion API.
	ProviderClaudeCodeCLI ProviderType = "claude-code-cli"
	// ProviderCodexCLI is the same idea as ProviderClaudeCodeCLI but for
	// OpenAI's `codex` CLI — implemented in internal/agentcli.
	ProviderCodexCLI ProviderType = "codex-cli"
	// ProviderWebChatGPT and ProviderWebClaude answer from the person's own
	// chatgpt.com / claude.ai conversation, driven through a real browser
	// window (internal/webchat) — plain text only, no tool calling, Beta.
	// Implemented in internal/webchat and registered from its init().
	ProviderWebChatGPT ProviderType = "web-chatgpt"
	ProviderWebClaude  ProviderType = "web-claude"
	// ProviderCustom is any OpenAI-compatible endpoint the user points at via a
	// custom Base URL (self-hosted, proxies, providers we don't list natively).
	ProviderCustom ProviderType = "custom"
	// ProviderCustomAnthropic is ProviderCustom's Anthropic-shaped sibling: any
	// endpoint speaking Anthropic's own Messages API wire format (POST
	// {base_url}/messages, x-api-key auth, {tools:[{name,description,
	// input_schema}]}) rather than OpenAI's chat/completions shape. Exists
	// because a proxy that only speaks OpenAI's tool-calling shape can — and,
	// found live, does — silently mishandle tools when the model behind it is
	// actually Claude reached through a wrapper that only forwards Anthropic's
	// native format; pointing Memo's own Anthropic-shaped client at such a
	// proxy sidesteps that translation entirely. Backed by claudeProvider
	// (custom_anthropic.go), which already accepts an arbitrary BaseURL.
	ProviderCustomAnthropic ProviderType = "custom-anthropic"
)

// IsOptInOnly reports whether a provider type must never be used implicitly —
// as a fallback or an automatic route — only when the person selected it.
func IsOptInOnly(t ProviderType) bool {
	return t == ProviderWebChatGPT || t == ProviderWebClaude
}

// AllowedAsFallback reports whether a provider type may stand in for another
// one that failed. A web chat writes in the person's own account and a CLI
// agent works on their files with its own permissions: both answer only when
// they were picked, never because something else did not work.
func AllowedAsFallback(t ProviderType) bool {
	return !IsOptInOnly(t) && t != ProviderClaudeCodeCLI && t != ProviderCodexCLI
}

// Provider is the common interface all LLM providers must implement.
type Provider interface {
	Name() ProviderType
	DisplayName() string
	ChatCompletion(ctx context.Context, req ChatRequest) (*ChatResponse, error)
	ChatCompletionStream(ctx context.Context, req ChatRequest) (<-chan StreamChunk, error)
	ListModels(ctx context.Context) ([]string, error)
}

// ChatRequest consolidates all parameters for a chat completion call.
type ChatRequest struct {
	Model       string
	Messages    []Message
	Tools       []ToolDefinition
	Temperature float64
	TopP        float64
	MaxTokens   int
	Stream      bool

	// ResumeSessionID and WorkDir are consumed only by CLI-backed providers
	// (internal/agentcli) that shell out to an external coding agent instead
	// of making an HTTP call — every other provider ignores them. A CLI
	// agent keeps its own multi-turn history keyed by ResumeSessionID, so
	// callers send just the latest message rather than the full transcript
	// this struct's Messages field carries for HTTP providers.
	ResumeSessionID string
	WorkDir         string

	// EffortLevel is the caller's resolved copy of the active
	// ProviderConfig.EffortLevel for this call — see that field's doc
	// comment. Threaded through ChatRequest (rather than each provider
	// reading app-level config directly) so this package stays free of
	// any dependency on internal/app/internal/config.
	EffortLevel string
}

// Message represents a single message in a conversation.
type Message struct {
	Role       string      `json:"role"`
	Content    interface{} `json:"content"`
	ToolCallID string      `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall  `json:"tool_calls,omitempty"`
	// Native carries a provider's own verbatim representation of an
	// assistant turn it produced (ChatResponse.Native), for the provider
	// to replay unchanged when the conversation continues. Opaque to
	// everything else and never serialized: a provider that doesn't
	// recognize the concrete type ignores it and rebuilds the turn from
	// Content/ToolCalls as always. See claude.go for the one user today.
	Native any `json:"-"`
}

func TextMessage(role, text string) Message {
	return Message{Role: role, Content: text}
}

// ContentPart supports multimodal content (text + images).
type ContentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

type ImageURL struct {
	URL string `json:"url"`
}

// ToolDefinition is a tool that the LLM may call, defined in JSON Schema format
// (OpenAI tool calling standard). This struct is marshaled verbatim into the
// "tools" array of the actual request sent to the provider's API — it must
// only ever contain fields from that standard, nothing app-internal.
type ToolDefinition struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type ToolCallFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ChatResponse is the non-streaming response from a provider.
type ChatResponse struct {
	Content   string
	Thinking  string
	ToolCalls []ToolCall
	Usage     *Usage
	Model     string
	// Native is the provider's verbatim form of this turn, set only when
	// replaying Content/ToolCalls alone would lose something the provider
	// requires back. Callers that append this turn to history must copy it
	// onto the assistant Message's Native field.
	Native any
}

// Usage is one call's token accounting, normalized across every provider.
//
// PromptTokens is always the FULL input size — fresh plus cached. Providers
// disagree on this: OpenAI-compatible APIs report cached tokens as a subset
// of prompt_tokens (prompt_tokens_details.cached_tokens), while Anthropic
// reports cache_read_input_tokens / cache_creation_input_tokens *alongside*
// (not inside) input_tokens. Each parser normalizes to the OpenAI reading —
// the Anthropic one adds the cache figures back into PromptTokens — so a
// caller can always compare PromptTokens across providers, and
// `PromptTokens - CachedPromptTokens - CacheWriteTokens` is the number of
// tokens that were actually paid for at full input price.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// CachedPromptTokens is the part of PromptTokens that was served from
	// the provider's prompt cache — billed at a large discount (Anthropic
	// 0.1x, OpenAI/Gemini typically 0.25x) and processed without a prefill.
	// Zero when the provider reports no cache figure, which is not the same
	// as "no cache happened": a provider with automatic caching and no usage
	// reporting on the path in question is indistinguishable from a miss.
	CachedPromptTokens int `json:"cached_prompt_tokens,omitempty"`
	// CacheWriteTokens is the part of PromptTokens that was written INTO the
	// cache by this call (Anthropic's cache_creation_input_tokens, billed at
	// a 1.25x premium). Only Anthropic's explicit cache_control breakpoints
	// produce this; providers with automatic caching never charge or report a
	// write, so it stays 0 there.
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
}

// FreshPromptTokens is the part of the input that was neither served from
// cache nor written to it — the tokens billed at plain input price.
// Defensive against a provider reporting cache figures that exceed the
// input it also reported (never observed, but a negative "fresh" count
// displayed to the user would be worse than a clamped zero).
func (u Usage) FreshPromptTokens() int {
	fresh := u.PromptTokens - u.CachedPromptTokens - u.CacheWriteTokens
	if fresh < 0 {
		return 0
	}
	return fresh
}

// StreamChunk is a single chunk in a streaming response.
type StreamChunk struct {
	Content      string `json:"content"`
	Thinking     string `json:"thinking,omitempty"`
	Done         bool   `json:"done"`
	Error        string `json:"error,omitempty"`
	FinishReason string `json:"finish_reason,omitempty"`

	// CLISessionID is set by CLI-backed providers (internal/agentcli) once
	// the underlying process reports its own session id — the caller
	// persists it (per Memo chat) to pass back as ChatRequest.ResumeSessionID
	// on the next message. Empty for every HTTP provider.
	CLISessionID string `json:"cli_session_id,omitempty"`

	// ToolCalls are the tool calls the model made in this stream, complete
	// (arguments fully assembled), carried on the terminal chunk only. A
	// provider that streams tool-call fragments assembles them itself, so a
	// consumer never sees a half-built call. Plain chat requests carry no tools
	// and never get any; the agent pipeline reads them to run its loop live.
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`

	// Native is ChatResponse.Native for a streamed turn (Claude's signed
	// thinking blocks), carried on the terminal chunk next to ToolCalls.
	Native any `json:"-"`

	// Usage, when non-nil, carries a token accounting for the stream that just
	// finished, and is only ever set on a terminal (Done or Error) chunk —
	// every consumer stops reading at the first Done, so a usage-only chunk
	// sent afterwards would be thrown away.
	//
	// Two independent producers set it. The agent pipeline
	// (internal/agent/pipeline.go) attaches it to its terminal chunk, summed
	// across every non-streaming ChatCompletion iteration the turn made. The
	// HTTP providers now also attach their own: OpenAI-compatible endpoints via
	// the trailing chunk that stream_options.include_usage produces, Anthropic
	// from message_start (input + cache figures) plus message_delta (running
	// output), and Gemini from the usageMetadata it repeats on every chunk.
	// Before that, a streaming plain-chat turn reported nothing and its stats
	// row was a len/3 estimate — which by construction could not carry a
	// prompt-cache split, so caching was unmeasurable outside agent mode.
	//
	// Still nil for a provider or endpoint that reports no usage at all; a
	// caller must keep its estimate fallback rather than reading nil as zero.
	Usage *Usage `json:"usage,omitempty"`
}

// trySend delivers chunk to ch, preferring the send over ctx cancellation. A
// plain `select { case ch <- chunk: case <-ctx.Done(): }` lets Go's random
// tie-breaking between simultaneously-ready select cases silently drop the
// chunk — including the final Done:true one — if ctx becomes Done at the
// exact moment ch's reader is also ready to receive. Every processSSE-style
// producer in this package creates ch with a generous buffer (128), so the
// non-blocking attempt below succeeds immediately in the overwhelming
// majority of real cases, sidestepping the race entirely; the ctx-aware
// fallback only matters once that buffer is genuinely full, which itself
// means the reader already stopped consuming. Mirrors trySend in
// internal/app/llm.go, one layer further upstream in the same pipeline.
func trySend(ctx context.Context, ch chan<- StreamChunk, chunk StreamChunk) {
	select {
	case ch <- chunk:
		return
	default:
	}
	select {
	case ch <- chunk:
	case <-ctx.Done():
	}
}

// ProviderConfig holds configuration for a single provider instance.
// ConfiguredModel stores a saved model ID. Kind is retained for old files only.
type ConfiguredModel struct {
	ID   string `json:"id"`
	Kind string `json:"kind,omitempty"` // Deprecated; no selection restrictions.
}

type ProviderConfig struct {
	Models      []ConfiguredModel `json:"models,omitempty"`
	Type        ProviderType      `json:"type"`
	Name        string            `json:"name"`
	APIKey      string            `json:"api_key,omitempty"`
	BaseURL     string            `json:"base_url,omitempty"`
	Model       string            `json:"model"`
	Enabled     bool              `json:"enabled"`
	Priority    int               `json:"priority"`
	Temperature float64           `json:"temperature,omitempty"`
	TopP        float64           `json:"top_p,omitempty"`
	MaxTokens   int               `json:"max_tokens,omitempty"`
	// EffortLevel controls reasoning/thinking depth on models that support
	// it — deliberately per-provider, not a single global setting like
	// Temperature/TopP effectively are today (see effort.go's package doc
	// comment): the valid values and even the request shape differ by
	// vendor, so a value picked for one provider is often meaningless or
	// invalid for another. Empty means "don't send anything, let the
	// provider/model use its own default." See EffortLevelsForType.
	EffortLevel string `json:"effort_level,omitempty"`
	// ContextTokens is the model's context-window size, used to budget how much
	// chat history is packed into each request. 0 = use a sensible default.
	ContextTokens int `json:"context_tokens,omitempty"`

	// Connection check result (not persisted)
	Connected bool   `json:"connected,omitempty"`
	Error     string `json:"error,omitempty"`
	// OnThisComputer is filled in for the app (see the function of that name):
	// what is sent to this provider does not leave the computer. Not persisted.
	OnThisComputer bool `json:"on_this_computer,omitempty"`
}

func (c ProviderConfig) ModelKind(id string) string {
	for _, m := range c.Models {
		if m.ID == id {
			return "chat"
		}
	}
	if len(c.Models) == 0 && id == c.Model {
		return "chat"
	}
	return ""
}
func (c ProviderConfig) HasChatModel() bool { return strings.TrimSpace(c.Model) != "" }

func (c ProviderConfig) Validate() error {
	seen := map[string]bool{}
	for _, m := range c.Models {
		if strings.TrimSpace(m.ID) == "" || seen[m.ID] {
			return fmt.Errorf("models require unique, non-empty IDs")
		}
		seen[m.ID] = true
	}
	if len(c.Models) > 0 && !seen[c.Model] {
		return fmt.Errorf("active model must be registered")
	}

	if c.Type == "" {
		return fmt.Errorf("provider type is required")
	}
	if c.Model == "" {
		return fmt.Errorf("model is required for %s", c.Type)
	}
	// A custom provider has no default endpoint — without a Base URL its requests
	// would go nowhere and fail with an opaque "unsupported protocol scheme".
	if (c.Type == ProviderCustom || c.Type == ProviderCustomAnthropic) && strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("base URL is required for a custom provider")
	}
	return nil
}

// ErrProviderNotAvailable is returned when no provider is configured/enabled.
var ErrProviderNotAvailable = fmt.Errorf("no provider configured or all providers failed")

// ErrRateLimited is returned when a provider returns a rate limit error.
var ErrRateLimited = fmt.Errorf("provider rate limited")

// ErrTimeout is returned when a provider request times out.
var ErrTimeout = fmt.Errorf("provider request timed out")

// ProviderError wraps provider-specific errors with context.
type ProviderError struct {
	Provider ProviderType
	Err      error
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("[%s] %v", e.Provider, e.Err)
}

func (e *ProviderError) Unwrap() error {
	return e.Err
}

// ExtractErrorMessage pulls the human-readable message out of a provider's
// JSON error body — {"error": {"message": "...", ...}}, the shape OpenAI-
// compatible APIs, Claude, and Gemini all use — falling back to the raw body
// if it isn't in that shape or the message field is empty. Without this, a
// failed request surfaced its entire raw JSON error body (nested braces,
// "param":null, duplicate "type"/"code" fields) straight through
// Router.ChatCompletionStream's "all providers failed: %w" wrapping and
// into the chat UI verbatim — unreadable to a non-technical user trying to
// tell what actually went wrong.
func ExtractErrorMessage(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
			// A usage-limit refusal says when the allowance is back (Codex:
			// resets_at as unix seconds, resets_in_seconds). Keeping it is what
			// lets the app offer to continue by itself at that moment.
			ResetsAt        float64 `json:"resets_at"`
			ResetsInSeconds float64 `json:"resets_in_seconds"`
		} `json:"error"`
		ResetsAt        float64 `json:"resets_at"`
		ResetsInSeconds float64 `json:"resets_in_seconds"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Error.Message != "" {
		in, at := parsed.Error.ResetsInSeconds, parsed.Error.ResetsAt
		if in <= 0 {
			in = parsed.ResetsInSeconds
		}
		if at <= 0 {
			at = parsed.ResetsAt
		}
		switch {
		case in > 0:
			return parsed.Error.Message + " (resets in " + (time.Duration(in) * time.Second).String() + ")"
		case at > 1e9:
			return parsed.Error.Message + " (resets at " + time.Unix(int64(at), 0).UTC().Format(time.RFC3339) + ")"
		}
		return parsed.Error.Message
	}
	return string(body)
}

// DefaultBaseURLs returns default base URLs for known provider types.
func DefaultBaseURL(p ProviderType) string {
	switch p {
	case ProviderOpenAI:
		return "https://api.openai.com/v1"
	case ProviderGemini:
		return "https://generativelanguage.googleapis.com/v1beta"
	case ProviderGrok:
		return "https://api.x.ai/v1"
	case ProviderGroq:
		return "https://api.groq.com/openai/v1"
	case ProviderClaude:
		return "https://api.anthropic.com/v1"
	case ProviderOpenRouter:
		return "https://openrouter.ai/api/v1"
	case ProviderOllama:
		return "http://127.0.0.1:11434/v1"
	case ProviderLlamaCPP:
		return "http://127.0.0.1:8081/v1"
	case ProviderOpenCodeZen:
		return "https://opencode.ai/zen/v1"
	case ProviderOpenCodeGo:
		return "https://opencode.ai/zen/go/v1"
	case ProviderKilo:
		return "https://api.kilo.ai/api/gateway"
	case ProviderCline:
		return "https://api.cline.bot/api/v1"
	default:
		return ""
	}
}

var DefaultModels = map[ProviderType]string{
	ProviderOpenAI:        "gpt-4o",
	ProviderGemini:        "gemini-2.0-flash",
	ProviderGrok:          "grok-2",
	ProviderGroq:          "openai/gpt-oss-20b",
	ProviderClaude:        "claude-sonnet-5-6",
	ProviderOpenRouter:    "openai/gpt-4o",
	ProviderOllama:        "llama3",
	ProviderLlamaCPP:      "local-model",
	ProviderClaudeCodeCLI: "claude-code",
	ProviderCodexCLI:      "codex",
	ProviderWebChatGPT:    "chatgpt-web",
	ProviderWebClaude:     "claude-web",
	// kilo-auto/balanced auto-routes to a capable model per request — a
	// reasonable default that works immediately without the user having to
	// already know a specific Kilo model id (see kilo.ai/docs/gateway).
	ProviderKilo: "kilo-auto/balanced",
	// Verified present in the live catalog at implementation time (see
	// ProviderCline's doc comment) — just a starting suggestion, since
	// ProviderDefaults.hasModelBrowser lets the user pick from the real
	// list instead of typing one in.
	ProviderCline: "anthropic/claude-opus-5",
}

func init() {
	// Validate that DefaultBaseURL returns a value for all known types
	for _, pt := range []ProviderType{ProviderOpenAI, ProviderGemini, ProviderGrok, ProviderGroq, ProviderClaude, ProviderOpenRouter, ProviderOllama, ProviderLlamaCPP, ProviderOpenCodeZen, ProviderOpenCodeGo, ProviderKilo, ProviderCline} {
		if DefaultBaseURL(pt) == "" {
			panic(fmt.Sprintf("missing default base URL for %s", pt))
		}
	}
}

// ConstructorFunc builds a Provider for one ProviderType. Used by
// RegisterConstructor below for provider implementations that would
// otherwise create an import cycle with this package.
type ConstructorFunc func(ProviderConfig) (Provider, error)

var externalConstructors = map[ProviderType]ConstructorFunc{}

// RegisterConstructor makes NewProvider able to build the given provider
// type via fn. Exists for provider implementations that need types from
// this package (Provider, ChatRequest, StreamChunk, ...) but can't be
// imported directly from here without an import cycle — internal/agentcli
// (CLI-backed providers: ClaudeCodeCLI) is the reference user, registering
// itself from its own init(). Call from an init() in the implementing
// package; Go guarantees that runs before any NewProvider call reaches this
// map, for any package actually linked in (a blank import is enough).
func RegisterConstructor(pt ProviderType, fn ConstructorFunc) {
	externalConstructors[pt] = fn
}

// NewProvider creates a provider by type. While "Only on this computer" is on it
// refuses one that would send something away (see Allowed).
func NewProvider(cfg ProviderConfig) (Provider, error) {
	if err := Allowed(cfg, cfg.Model); err != nil {
		return nil, err
	}
	return newProvider(cfg)
}

func newProvider(cfg ProviderConfig) (Provider, error) {
	switch cfg.Type {
	case ProviderOpenAI, ProviderCustom:
		return newOpenAIProvider(cfg)
	case ProviderGemini:
		return newGeminiProvider(cfg)
	case ProviderGrok:
		return newGrokProvider(cfg)
	case ProviderGroq:
		return newGroqProvider(cfg)
	case ProviderClaude:
		return newClaudeProvider(cfg)
	case ProviderOpenRouter:
		return newOpenRouterProvider(cfg)
	case ProviderOllama:
		return newOllamaProvider(cfg)
	case ProviderLlamaCPP:
		return newLlamaCPPProvider(cfg)
	case ProviderOpenCodeZen:
		return newOpenCodeZenProvider(cfg)
	case ProviderOpenCodeGo:
		return newOpenCodeGoProvider(cfg)
	case ProviderKilo:
		return newKiloProvider(cfg)
	case ProviderCline:
		return newClineProvider(cfg)
	case ProviderCustomAnthropic:
		return newCustomAnthropicProvider(cfg)
	default:
		if fn, ok := externalConstructors[cfg.Type]; ok {
			return fn(cfg)
		}
		return nil, fmt.Errorf("unsupported provider type: %s", cfg.Type)
	}
}
