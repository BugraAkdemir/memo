package provider

import (
	"slices"
	"testing"
)

func TestChatModels_LeavesOutWhatCannotChat(t *testing.T) {
	got := ChatModels(ProviderOpenAI, []string{
		"text-embedding-3-small", "gpt-4o", "whisper-1", "tts-1-hd", "omni-moderation-latest",
		"gpt-4o-transcribe", "gpt-4o-realtime-preview", "davinci-002", "gpt-image-1", "",
	})
	if want := []string{"gpt-4o", "gpt-image-1"}; !slices.Equal(got, want) {
		t.Errorf("ChatModels = %v, want %v", got, want)
	}
	if got := ChatModels(ProviderGemini, []string{"models/gemini-2.5-flash", "models/gemini-embedding-001"}); !slices.Equal(got, []string{"gemini-2.5-flash"}) {
		t.Errorf("Gemini names = %v, want the plain id", got)
	}
	// Nothing looks like a chat model: the person decides.
	only := []string{"nomic-embed-text"}
	if got := ChatModels(ProviderOllama, only); !slices.Equal(got, only) {
		t.Errorf("ChatModels = %v, want the whole list", got)
	}
}

func TestChatModels_OpenCodeZenFreeModelsAreNotOffered(t *testing.T) {
	ids := []string{"deepseek-v4-flash-free", "claude-sonnet-5"}
	if got := ChatModels(ProviderOpenCodeZen, ids); !slices.Equal(got, []string{"claude-sonnet-5"}) {
		t.Errorf("ChatModels = %v", got)
	}
	if got := ChatModels(ProviderCustom, ids); !slices.Equal(got, ids) {
		t.Errorf("ChatModels for another gateway = %v, want both", got)
	}
}

func TestModelToStartWith(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  ProviderType
		ids  []string
		want string
	}{
		{"the built-in default while it is served", ProviderClaude, []string{"claude-opus-5-6", "claude-sonnet-5-6"}, "claude-sonnet-5-6"},
		{"the next sonnet once it is not", ProviderClaude, []string{"claude-opus-6", "claude-sonnet-6", "claude-sonnet-5-7"}, "claude-sonnet-6"},
		{"first suitable OpenAI model", ProviderOpenAI, []string{"text-embedding-4", "gpt-9-pro", "gpt-9-codex", "gpt-9-2027-01-01", "gpt-9", "gpt-4o"}, "gpt-9"},
		{"a dated one when nothing else fits", ProviderOpenAI, []string{"gpt-9-pro", "gpt-9-2027-01-01"}, "gpt-9-2027-01-01"},
		{"Gemini without its prefix", ProviderGemini, []string{"models/gemini-3-pro", "models/gemini-3-flash-preview", "models/gemini-3-flash"}, "gemini-3-flash"},
		{"a gateway keeps its own default", ProviderKilo, []string{"a/b", "kilo-auto/balanced"}, "kilo-auto/balanced"},
		{"an installed Ollama model", ProviderOllama, []string{"nomic-embed-text:latest", "qwen3:8b"}, "qwen3:8b"},
		{"whatever there is", ProviderCustom, []string{"only-preview"}, "only-preview"},
		{"nothing listed", ProviderOpenAI, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ModelToStartWith(tc.typ, tc.ids); got != tc.want {
				t.Errorf("ModelToStartWith(%v) = %q, want %q", tc.ids, got, tc.want)
			}
		})
	}
}
