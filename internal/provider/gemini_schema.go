package provider

import (
	"bytes"
	"encoding/json"
)

// geminiSchemaKeys are the fields of Gemini's Schema object. It is a subset of
// JSON Schema, and any other name makes the API refuse the whole request.
var geminiSchemaKeys = map[string]bool{
	"type": true, "format": true, "title": true, "description": true, "nullable": true,
	"enum": true, "items": true, "minItems": true, "maxItems": true,
	"properties": true, "required": true, "minProperties": true, "maxProperties": true,
	"minLength": true, "maxLength": true, "pattern": true, "example": true,
	"anyOf": true, "propertyOrdering": true, "default": true, "minimum": true, "maximum": true,
}

// geminiSchemaFormats are the values of "format" Gemini knows.
var geminiSchemaFormats = map[string]bool{
	"enum": true, "date-time": true, "int32": true, "int64": true, "float": true, "double": true,
}

// geminiParameters fits a tool's parameter schema to what Gemini accepts.
// Memo's own tools stay inside the subset and pass through byte for byte. The
// tools of another program do not: every one of Claude Code's carries
// "$schema" and "additionalProperties". What Gemini cannot express is left
// out, which makes the schema looser and never wrong.
func geminiParameters(raw json.RawMessage) json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var schema map[string]any
	if dec.Decode(&schema) != nil {
		return raw
	}
	cleaned, changed := cleanGeminiSchema(schema)
	if !changed {
		return raw
	}
	out, err := json.Marshal(cleaned)
	if err != nil {
		return raw
	}
	return out
}

func cleanGeminiSchema(schema map[string]any) (map[string]any, bool) {
	out := make(map[string]any, len(schema))
	changed := false
	for key, value := range schema {
		switch key {
		case "properties":
			props, ok := value.(map[string]any)
			if !ok {
				changed = true
				continue
			}
			cleanProps := make(map[string]any, len(props))
			for name, prop := range props {
				sub, ok := prop.(map[string]any)
				if !ok { // "true": anything goes
					cleanProps[name], changed = map[string]any{}, true
					continue
				}
				cleanSub, c := cleanGeminiSchema(sub)
				cleanProps[name] = cleanSub
				changed = changed || c
			}
			out[key] = cleanProps
		case "items":
			sub, ok := value.(map[string]any)
			if !ok {
				changed = true
				continue
			}
			cleanSub, c := cleanGeminiSchema(sub)
			out[key] = cleanSub
			changed = changed || c
		case "anyOf", "oneOf":
			list, _ := value.([]any)
			var options []any
			for _, option := range list {
				if sub, ok := option.(map[string]any); ok {
					cleanSub, c := cleanGeminiSchema(sub)
					options = append(options, cleanSub)
					changed = changed || c
				}
			}
			if key == "oneOf" || len(options) != len(list) {
				changed = true
			}
			if len(options) > 0 {
				out["anyOf"] = options
			}
		case "type":
			list, ok := value.([]any) // ["string", "null"]
			if !ok {
				out[key] = value
				continue
			}
			changed = true
			for _, entry := range list {
				if entry == "null" {
					out["nullable"] = true
				} else if out[key] == nil {
					out[key] = entry
				}
			}
		case "const":
			changed = true
			if s, ok := value.(string); ok {
				out["enum"] = []any{s}
			}
		case "enum":
			if allStrings(value) {
				out[key] = value
			} else {
				changed = true
			}
		case "format":
			if s, ok := value.(string); ok && geminiSchemaFormats[s] {
				out[key] = value
			} else {
				changed = true
			}
		default:
			if geminiSchemaKeys[key] {
				out[key] = value
			} else {
				changed = true
			}
		}
	}
	return out, changed
}

func allStrings(value any) bool {
	list, ok := value.([]any)
	if !ok {
		return false
	}
	for _, entry := range list {
		if _, ok := entry.(string); !ok {
			return false
		}
	}
	return true
}
