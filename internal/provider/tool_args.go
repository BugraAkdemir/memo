package provider

import (
	"bytes"
	"encoding/json"
	"strings"
)

// toolArgsObject returns a tool call's arguments as the JSON object that
// Anthropic and Gemini want when a call is replayed in the history. OpenAI's
// format carries the same object as text inside a JSON string, and that is
// how the developer gateway, and a chat that began on an OpenAI-compatible
// model, hand it over.
func toolArgsObject(raw json.RawMessage) json.RawMessage {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(strings.TrimSpace(text))
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage("{}")
	}
	return raw
}
