package replcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// previewValueMax is how much of an argument that is not in fullPreviewKeys
// (a file's new content, a long message) the permission question shows. What
// is left out is always counted on screen, never dropped silently.
const previewValueMax = 200

// fullPreviewKeys are the arguments a person approves a call by: what runs and
// where it acts. They come first, in this order, and are never shortened.
var fullPreviewKeys = []string{"command", "cwd", "path", "dest", "url", "query", "pattern"}

// describeToolCall is what the permission question shows of a tool call: the
// backend's own preview when the tool has one (internal/agent/tools.go's
// PreviewFn), otherwise the arguments themselves, one per line. A command and
// a path are shown whole however long they are: the terminal wraps and scrolls
// them, and the end of a command is where the dangerous part can hide.
func describeToolCall(ev AgentEvent) string {
	if ev.Preview != "" {
		preview := visibleText(ev.Preview)
		if ev.Tool == "run_command" {
			return preview // what runs is never cut
		}
		return cutPreview(preview)
	}
	if len(ev.Args) == 0 {
		return ""
	}
	args, ok := decodeToolArgs(ev.Args)
	if !ok {
		return visibleText(shortenPreview(string(ev.Args)))
	}

	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := previewRank(keys[i]), previewRank(keys[j])
		if a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})

	var b strings.Builder
	for _, k := range keys {
		value := toolArgText(args[k])
		if previewRank(k) == len(fullPreviewKeys) {
			value = shortenPreview(value)
		}
		// Continuation lines are indented deeper than the names, so a line break
		// inside a value cannot pose as another argument.
		value = strings.ReplaceAll(visibleText(value), "\n", "\n      ")
		if strings.EqualFold(k, "command") {
			b.WriteString("\n  $ " + value)
		} else {
			b.WriteString("\n  " + visibleText(k) + ": " + value)
		}
	}
	return b.String()
}

// cutPreview keeps a long diff from pushing the question off the screen, and
// says how much is missing.
func cutPreview(preview string) string {
	const max = 60
	lines := strings.Split(preview, "\n")
	if len(lines) <= max {
		return preview
	}
	return strings.Join(lines[:max], "\n") + "\n" + fmt.Sprintf(t("permission_preview_cut"), len(lines)-max)
}

// previewRank is the place of an argument in fullPreviewKeys, or the length of
// that list for every other one. Case is ignored because the tools decode
// their arguments that way too: "Command" next to "command" is what would run.
func previewRank(key string) int {
	if i := slices.Index(fullPreviewKeys, strings.ToLower(key)); i >= 0 {
		return i
	}
	return len(fullPreviewKeys)
}

// decodeToolArgs reads a tool call's arguments as an object. Some providers
// send them as a string that holds the object.
func decodeToolArgs(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var args map[string]json.RawMessage
	if json.Unmarshal(raw, &args) == nil {
		return args, true
	}
	var asString string
	if json.Unmarshal(raw, &asString) != nil || json.Unmarshal([]byte(asString), &args) != nil {
		return nil, false
	}
	return args, true
}

// toolArgText is one argument's value as a person reads it: a string without
// its JSON quoting, anything else as compact JSON.
func toolArgText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

// shortenPreview keeps the first previewValueMax characters and says how many
// it left out.
func shortenPreview(s string) string {
	r := []rune(s)
	if len(r) <= previewValueMax {
		return s
	}
	return string(r[:previewValueMax]) + fmt.Sprintf(t("args_hidden_chars"), len(r)-previewValueMax)
}

// visibleText makes text that came from the model safe to print: control and
// invisible formatting characters appear as their code instead of acting on
// the terminal, so a command cannot erase, recolor or reorder the line the
// person is deciding on. Line breaks and tabs stay.
func visibleText(s string) string {
	const emojiJoiner = 0x200d // joins the parts of one emoji
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t' || r == emojiJoiner:
			b.WriteRune(r)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, "\\x%02x", r)
		case unicode.Is(unicode.Cf, r):
			fmt.Fprintf(&b, "<U+%04X>", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
