package provider

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestGeminiParameters_LeavesASupportedSchemaAlone(t *testing.T) {
	const own = `{"type": "object", "properties": {"path": {"type": "string", "description": "Path"}, "n": {"type": "integer", "minimum": 1}}, "required": ["path"]}`
	if got := geminiParameters(json.RawMessage(own)); string(got) != own {
		t.Errorf("schema changed to %s", got)
	}
	if got := geminiParameters(nil); got != nil {
		t.Errorf("no schema became %s", got)
	}
}

// The shape coding tools send: refused as a whole by Gemini before.
func TestGeminiParameters_DropsWhatGeminiRefuses(t *testing.T) {
	got := geminiParameters(json.RawMessage(`{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"type": "object",
		"additionalProperties": false,
		"required": ["url"],
		"properties": {
			"url": {"type": "string", "format": "uri"},
			"when": {"type": "string", "format": "date-time"},
			"limit": {"type": ["integer", "null"], "exclusiveMinimum": 0, "maximum": 2000},
			"mode": {"const": "fast"},
			"level": {"type": "integer", "enum": [1, 2]},
			"target": {"oneOf": [{"type": "string"}, {"type": "object", "additionalProperties": true}]},
			"edits": {"type": "array", "items": {"type": "object", "additionalProperties": false, "properties": {"old": {"type": "string"}}}}
		}
	}`))
	want := `{
		"type": "object",
		"required": ["url"],
		"properties": {
			"url": {"type": "string"},
			"when": {"type": "string", "format": "date-time"},
			"limit": {"type": "integer", "nullable": true, "maximum": 2000},
			"mode": {"enum": ["fast"]},
			"level": {"type": "integer"},
			"target": {"anyOf": [{"type": "string"}, {"type": "object"}]},
			"edits": {"type": "array", "items": {"type": "object", "properties": {"old": {"type": "string"}}}}
		}
	}`
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("not JSON: %v: %s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("schema = %s", got)
	}
}

func TestToolArgsObject(t *testing.T) {
	for raw, want := range map[string]string{
		`{"a":1}`:          `{"a":1}`,
		`"{\"a\":1}"`:      `{"a":1}`,
		`""`:               `{}`,
		``:                 `{}`,
		`null`:             `{}`,
		`"not an object"`:  `{}`,
		`"{\"half\": tru"`: `{}`,
	} {
		if got := string(toolArgsObject(json.RawMessage(raw))); got != want {
			t.Errorf("toolArgsObject(%s) = %s, want %s", raw, got, want)
		}
	}
}
