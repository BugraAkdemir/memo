// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mdmirror keeps Memo's important memory (the pinned set) as
// linked Markdown notes the user can read and edit — one folder per memory
// pool, a hub note per folder — while SQLite stays the search index
// (docs/plans/PLAN_memory_markdown.md).
//
// The notes are the source of truth. A note is parsed into its lines; only
// top-level list items ("- …") are memories, everything else (headings,
// paragraphs, frontmatter, code) is kept byte for byte and never imported.
// Unchanged entries keep their original text too, so a parse → format round
// trip reproduces the file exactly and Memo never reflows what the user
// wrote.
package mdmirror

import (
	"regexp"
	"strings"
)

// Note is one Markdown file.
type Note struct {
	Name  string // file name without ".md"
	Lines []Line
	crlf  bool
	bom   bool
	final bool // the file ended with a newline
}

// Line is either a raw line (kept as is) or the first line of an entry.
type Line struct {
	Raw   string // raw text, for non-entry lines and unchanged entries
	Entry *Entry // set for a memory entry; Raw then holds its original lines
}

// Entry is one memory: a top-level list item, optionally continued on
// indented lines, ending with its ^m-id.
type Entry struct {
	Text  string // Markdown text without the bullet and the id; continuation lines joined with "\n"
	ID    string // "m-xxxxxx", "" for a line the user added
	dirty bool   // re-render instead of reusing Raw
}

var (
	bulletRe = regexp.MustCompile(`^[-*+] (.*)$`)
	idRe     = regexp.MustCompile(`\s*\^(m-[0-9a-f]{6})\s*$`)
)

// Parse reads a note's content.
func Parse(name, content string) *Note {
	n := &Note{Name: name}
	if strings.HasPrefix(content, "\uFEFF") {
		n.bom = true
		content = strings.TrimPrefix(content, "\uFEFF")
	}
	n.crlf = strings.Contains(content, "\r\n")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	n.final = strings.HasSuffix(content, "\n")
	content = strings.TrimSuffix(content, "\n")
	if content == "" && !n.final {
		return n
	}
	lines := strings.Split(content, "\n")

	inFront, inFence := false, false
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		fence := strings.HasPrefix(strings.TrimSpace(l), "```")
		switch {
		case i == 0 && l == "---":
			inFront = true
			n.Lines = append(n.Lines, Line{Raw: l})
			continue
		case inFront:
			if l == "---" {
				inFront = false
			}
			n.Lines = append(n.Lines, Line{Raw: l})
			continue
		case fence:
			inFence = !inFence
			n.Lines = append(n.Lines, Line{Raw: l})
			continue
		case inFence:
			n.Lines = append(n.Lines, Line{Raw: l})
			continue
		}
		m := bulletRe.FindStringSubmatch(l)
		if m == nil {
			n.Lines = append(n.Lines, Line{Raw: l})
			continue
		}
		// Continuation: following non-blank lines indented by at least two
		// spaces or a tab (a nested list counts as part of the entry).
		raw := []string{l}
		text := []string{m[1]}
		for i+1 < len(lines) && isContinuation(lines[i+1]) {
			i++
			raw = append(raw, lines[i])
			text = append(text, strings.TrimLeft(lines[i], " \t"))
		}
		e := &Entry{}
		last := text[len(text)-1]
		if id := idRe.FindStringSubmatch(last); id != nil {
			e.ID = id[1]
			text[len(text)-1] = idRe.ReplaceAllString(last, "")
		}
		e.Text = strings.Join(text, "\n")
		n.Lines = append(n.Lines, Line{Raw: strings.Join(raw, "\n"), Entry: e})
	}
	return n
}

func isContinuation(l string) bool {
	return strings.TrimSpace(l) != "" && (strings.HasPrefix(l, "  ") || strings.HasPrefix(l, "\t"))
}

// Format renders the note back to file content.
func (n *Note) Format() string {
	var b strings.Builder
	if n.bom {
		b.WriteString("\uFEFF")
	}
	for i, l := range n.Lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if l.Entry != nil && (l.Entry.dirty || l.Raw == "") {
			b.WriteString(renderEntry(l.Entry))
		} else {
			b.WriteString(l.Raw)
		}
	}
	if n.final || len(n.Lines) > 0 {
		b.WriteByte('\n')
	}
	out := b.String()
	if n.crlf {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return out
}

func renderEntry(e *Entry) string {
	parts := strings.Split(e.Text, "\n")
	for i := 1; i < len(parts); i++ {
		parts[i] = "  " + parts[i]
	}
	if e.ID != "" {
		parts[len(parts)-1] += " ^" + e.ID
	}
	return "- " + strings.Join(parts, "\n")
}

// Entries returns the note's entries in order.
func (n *Note) Entries() []*Entry {
	var out []*Entry
	for _, l := range n.Lines {
		if l.Entry != nil {
			out = append(out, l.Entry)
		}
	}
	return out
}

// find returns the first entry with this id ("" is a line without one) and text.
func (n *Note) find(id, text string) *Entry {
	for _, e := range n.Entries() {
		if e.ID == id && e.Text == text {
			return e
		}
	}
	return nil
}

// SetID gives an entry its id (an entry the user added without one).
func (e *Entry) SetID(id string) {
	e.ID = id
	e.dirty = true
}

// SetText replaces an entry's Markdown text.
func (e *Entry) SetText(text string) {
	e.Text = text
	e.dirty = true
}

// Append adds an entry right after the note's last entry, or at the end
// when it has none — so it lands in the list, not after a trailing
// paragraph.
func (n *Note) Append(e *Entry) {
	e.dirty = true
	at := len(n.Lines)
	for i := len(n.Lines) - 1; i >= 0; i-- {
		if n.Lines[i].Entry != nil {
			at = i + 1
			break
		}
	}
	n.Lines = append(n.Lines, Line{})
	copy(n.Lines[at+1:], n.Lines[at:])
	n.Lines[at] = Line{Entry: e}
}

// Remove drops the entry with id; it reports whether it was there.
func (n *Note) Remove(id string) bool {
	for i, l := range n.Lines {
		if l.Entry != nil && l.Entry.ID == id {
			n.Lines = append(n.Lines[:i], n.Lines[i+1:]...)
			return true
		}
	}
	return false
}

// Frontmatter returns the "key: value" pairs of the note's YAML
// frontmatter (flow-style lists are returned as written).
func (n *Note) Frontmatter() map[string]string {
	out := map[string]string{}
	if len(n.Lines) == 0 || n.Lines[0].Raw != "---" {
		return out
	}
	for _, l := range n.Lines[1:] {
		if l.Raw == "---" {
			break
		}
		if k, v, ok := strings.Cut(l.Raw, ":"); ok {
			out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return out
}
