package provider

import (
	"regexp"
	"slices"
	"strings"
)

// Vendors list everything they serve under /models. These two helpers turn that
// into something a person can choose from: the models that can hold a chat, and
// a sensible one to start with. Both go by the words in the model id, since most
// vendors publish nothing else.

var modelIDSeparators = regexp.MustCompile(`[-_/.: ]+`)

// notForChat marks models that cannot answer a chat message at all.
var notForChat = []string{
	"embed", "embedding", "embeddings", "rerank", "reranker", "moderation", "guard",
	"whisper", "transcribe", "tts", "speech", "audio", "realtime", "orpheus", "playai",
	"babbage", "davinci", "aqa",
}

// notToStartWith marks models that work in a chat, or draw pictures, but are a
// bad first choice: unfinished, far more expensive, or made for one purpose.
var notToStartWith = []string{
	"image", "imagen", "dall", "sora", "veo", "preview", "exp", "experimental", "beta",
	"pro", "lite", "nano", "ft", "instruct", "code", "coder", "codex", "vision", "search",
	"research", "robotics",
}

var datedModelID = regexp.MustCompile(`-(\d{8}|\d{4}-\d{2}-\d{2}|\d{4})$`)

func hasModelWord(id string, words []string) bool {
	for _, w := range modelIDSeparators.Split(strings.ToLower(id), -1) {
		if slices.Contains(words, w) {
			return true
		}
	}
	return false
}

// ChatModels returns the ids a person can pick as a chat model, in the vendor's
// order. A list in which nothing looks like a chat model comes back whole.
func ChatModels(t ProviderType, ids []string) []string {
	all := make([]string, 0, len(ids))
	chat := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimPrefix(id, "models/") // Gemini's spelling
		if id == "" || (t == ProviderOpenCodeZen && OpenCodeAppOnly(id)) {
			continue
		}
		all = append(all, id)
		if !hasModelWord(id, notForChat) {
			chat = append(chat, id)
		}
	}
	if len(chat) == 0 {
		return all
	}
	return chat
}

// OpenCodeAppOnly reports whether an OpenCode Zen model answers only inside the
// OpenCode app: the "-free" ones refuse every other client with a 403
// FreeTierError, whatever the key, so offering them here only leads to an error.
func OpenCodeAppOnly(id string) bool {
	return strings.HasSuffix(strings.ToLower(id), "-free")
}

// ModelToStartWith picks the model a new provider starts with from the ids its
// vendor really serves, "" for an empty list. The built-in default wins while the
// vendor lists it; the ones for OpenAI, Gemini and Grok are old, so those start
// with the first suitable model of the list instead.
func ModelToStartWith(t ProviderType, ids []string) string {
	ids = ChatModels(t, ids)
	if len(ids) == 0 {
		return ""
	}
	if t != ProviderOpenAI && t != ProviderGemini && t != ProviderGrok {
		if def := DefaultModels[t]; def != "" && slices.Contains(ids, def) {
			return def
		}
	}
	suits := func(id string) bool { return !hasModelWord(id, notToStartWith) }
	if t == ProviderClaude {
		for _, id := range ids {
			if hasModelWord(id, []string{"sonnet"}) {
				return id
			}
		}
	}
	// An id with a date in it is one frozen version; its plain name moves along
	// with the vendor's updates.
	for _, id := range ids {
		if suits(id) && !datedModelID.MatchString(id) {
			return id
		}
	}
	for _, id := range ids {
		if suits(id) {
			return id
		}
	}
	return ids[0]
}
