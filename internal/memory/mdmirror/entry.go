// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Kind is what an entry is; it decides its default note and its tag.
type Kind string

const (
	KindRule     Kind = "rule"
	KindDecision Kind = "decision"
	KindFact     Kind = "fact"
	KindAI       Kind = "ai"
	KindSource   Kind = "source"
)

// Kinds in the order their notes are listed in a hub.
var Kinds = []Kind{KindRule, KindDecision, KindFact, KindAI, KindSource}

// Lang holds the words Memo writes. Parsing accepts every language, so a
// user switching Memo's language keeps working notes.
type Lang struct {
	General string // name of the general pool's hub note
	Titles  map[Kind]string
	Tags    map[Kind]string // hashtag without '#'
	Related string          // frontmatter key for related projects
	Parent  string          // frontmatter key for a note's hub
	Intro   string          // hub note intro, %s = general hub link
	Comment string          // explanation at the top of a new note
	Vault   string          // folder the notes appear under in an Obsidian vault
}

var langs = map[string]Lang{
	"tr": {
		General: "Hafıza",
		Titles:  map[Kind]string{KindRule: "Kurallar", KindDecision: "Kararlar", KindFact: "Bilgiler", KindAI: "AI notları", KindSource: "Kaynaklar"},
		Tags:    map[Kind]string{KindRule: "kural", KindDecision: "karar", KindAI: "ai", KindSource: "kaynak"},
		Related: "ilişkili",
		Parent:  "üst",
		Intro:   "Memo hafızası. Genel hafıza: %s",
		Vault:   "Memo hafızası",
		Comment: "<!-- Memo bu notu okur ve yazar. Her madde (- …) bir hafızadır; sondaki ^m-… kimliğidir, silme. Madde ekleyebilir, değiştirebilir, silebilirsin; birkaç saniyede aramaya yansır. Madde olmayan satırlar yalnız nottur. -->",
	},
	"en": {
		General: "Memory",
		Titles:  map[Kind]string{KindRule: "Rules", KindDecision: "Decisions", KindFact: "Facts", KindAI: "AI notes", KindSource: "Sources"},
		Tags:    map[Kind]string{KindRule: "rule", KindDecision: "decision", KindAI: "ai", KindSource: "source"},
		Related: "related",
		Parent:  "parent",
		Intro:   "Memo memory. General memory: %s",
		Vault:   "Memo memory",
		Comment: "<!-- Memo reads and writes this note. Each list item (- …) is one memory; the ^m-… at its end is its id, keep it. Add, change or delete items; search picks it up within seconds. Lines that are not list items are just notes. -->",
	},
}

// LangFor returns Memo's words for a UI language code. With no code (the
// GUI never wrote one) the system locale decides; English otherwise.
func LangFor(code string) Lang {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" {
		code = systemLang()
	}
	if l, ok := langs[code]; ok {
		return l
	}
	if i := strings.IndexAny(code, "-_"); i > 0 {
		if l, ok := langs[code[:i]]; ok {
			return l
		}
	}
	return langs["en"]
}

// systemLang is the language part of the POSIX locale ("tr" of
// "tr_TR.UTF-8"), "" when unset.
func systemLang() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := strings.ToLower(os.Getenv(k)); v != "" && v != "c" && v != "posix" {
			if i := strings.IndexAny(v, "_.@-"); i > 0 {
				v = v[:i]
			}
			return v
		}
	}
	return ""
}

// NoteSep joins a project name and a topic in note names: "memo - Kurallar".
// The general pool's topic notes carry no prefix at all: "Kurallar".
const NoteSep = " - "

// legacyNoteSep is the separator earlier versions used ("General memory ·
// Decisions"); such notes are still read and renamed on the next sync.
const legacyNoteSep = " · "

// legacyGeneral are the general hub names Memo may have written: earlier
// versions' and every language's current one, so switching the interface
// language renames the hub too.
var legacyGeneral = func() map[string]bool {
	m := map[string]bool{"General memory": true, "Genel hafıza": true}
	for _, l := range langs {
		m[l.General] = true
	}
	return m
}()

var (
	aiPrefixRe = regexp.MustCompile(`^\(ai(?::\s*([^·)]+?))?\s*(?:·\s*([^)]*?))?\s*\)\s*`)
	hashtagRe  = regexp.MustCompile(`(^|\s)#([\p{L}\p{N}_/-]+)`)
	wikiRe     = regexp.MustCompile(`\[\[([^\]|#]*)(?:#[^\]|]*)?(?:\|([^\]]*))?\]\]`)
	spaceRe    = regexp.MustCompile(`[ \t]+`)
)

// tagKinds maps every language's kind tag to its kind.
var tagKinds = func() map[string]Kind {
	m := map[string]Kind{}
	for _, l := range langs {
		for k, t := range l.Tags {
			m[t] = k
		}
	}
	return m
}()

// titleKinds maps every language's note title to its kind.
var titleKinds = func() map[string]Kind {
	m := map[string]Kind{}
	for _, l := range langs {
		for k, t := range l.Titles {
			m[strings.ToLower(t)] = k
		}
	}
	return m
}()

// NoteKind is the kind a note stands for by its name ("Kurallar", "memo -
// Kurallar" or the older "memo · Kurallar" → rule); "" for the hub and for
// the user's own topic notes.
func NoteKind(note string) Kind {
	topic := note
	for _, sep := range []string{NoteSep, legacyNoteSep} {
		if i := strings.LastIndex(note, sep); i >= 0 {
			topic = note[i+len(sep):]
			break
		}
	}
	return titleKinds[strings.ToLower(strings.TrimSpace(topic))]
}

// Meaning is what an entry says, independent of Markdown decoration.
type Meaning struct {
	Plain string // searchable text: no AI prefix, no kind tags, links as their text
	Kind  Kind
	AI    bool
	Agent string // "claude-code" in "(ai: claude-code · …)"
}

// Interpret reads an entry's text in the note it sits in.
func Interpret(text, note string) Meaning {
	var m Meaning
	t := strings.TrimSpace(text)
	if p := aiPrefixRe.FindStringSubmatch(t); p != nil {
		m.AI = true
		m.Agent = strings.TrimSpace(p[1])
		t = t[len(p[0]):]
	}
	t = hashtagRe.ReplaceAllStringFunc(t, func(s string) string {
		g := hashtagRe.FindStringSubmatch(s)
		if k, ok := tagKinds[strings.ToLower(g[2])]; ok {
			if k == KindAI {
				m.AI = true
			} else if m.Kind == "" {
				m.Kind = k
			}
			return g[1] // keep the leading space; the tag itself is decoration
		}
		return s
	})
	t = wikiRe.ReplaceAllStringFunc(t, func(s string) string {
		g := wikiRe.FindStringSubmatch(s)
		if g[2] != "" {
			return g[2]
		}
		return g[1]
	})
	lines := strings.Split(t, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(spaceRe.ReplaceAllString(l, " "))
	}
	m.Plain = strings.TrimSpace(strings.Join(lines, "\n"))
	if m.Kind == "" {
		m.Kind = NoteKind(note)
	}
	if m.Kind == "" || (m.Kind == KindAI && !m.AI) {
		m.Kind = KindFact
	}
	if m.Kind == KindFact && m.AI {
		m.Kind = KindAI
	}
	return m
}

// Hash fingerprints a meaning: links and decoration do not count, so
// adding [[…]] around a word or moving an entry between notes of the same
// kind is not an edit.
func (m Meaning) Hash() string {
	sum := sha256.Sum256([]byte(string(m.Kind) + "\x00" + boolStr(m.AI) + "\x00" + m.Plain))
	return hex.EncodeToString(sum[:])
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// originTags are the store tags that say where a row came from; they are
// not shown in the notes and survive every edit there.
func originTags(tags string) []string {
	var out []string
	for _, t := range splitTags(tags) {
		if t == "auto-extracted" || t == "imported" || t == "explicit" || t == "dream" || t == "ai" ||
			t == "mcp" || strings.HasPrefix(t, "mcp:") || strings.HasPrefix(t, "agent:") || strings.HasPrefix(t, "source:") ||
			strings.HasPrefix(t, "dir:") { // the folder an agent saved it from
			out = append(out, t)
		}
	}
	return out
}

func splitTags(tags string) []string {
	var out []string
	for _, t := range strings.Split(tags, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// StoreTags are the store tags for an entry: its origin tags plus its
// kind ("rule", "decision", "source"; facts and AI notes carry none).
func StoreTags(m Meaning, oldTags string) string {
	tags := originTags(oldTags)
	if m.AI && len(tags) == 0 {
		tags = append(tags, "ai")
	}
	switch m.Kind {
	case KindRule, KindDecision, KindSource:
		tags = append(tags, string(m.Kind))
	}
	slices.Sort(tags)
	return strings.Join(slices.Compact(tags), ",")
}

// KindFromStore classifies an existing row for its first export.
func KindFromStore(tags string) (Kind, bool) {
	ai := false
	kind := KindFact
	for _, t := range splitTags(tags) {
		switch {
		case t == "rule" || t == "kural":
			kind = KindRule
		case t == "decision" || t == "karar":
			kind = KindDecision
		case t == "source" || strings.HasPrefix(t, "source:"):
			kind = KindSource
		case t == "auto-extracted" || t == "explicit" || t == "dream" || t == "ai" || t == "mcp" || strings.HasPrefix(t, "mcp:"):
			ai = true
		}
	}
	if kind == KindFact && ai {
		kind = KindAI
	}
	return kind, ai
}

// agentFromStore is the name of the agent a row came from ("agent:<name>",
// written by the MCP server), "" otherwise. The "mcp:<id>" tag is a client
// id, not something to show.
func agentFromStore(tags string) string {
	for _, t := range splitTags(tags) {
		if strings.HasPrefix(t, "agent:") {
			return strings.TrimPrefix(t, "agent:")
		}
	}
	return ""
}

// RenderText is how Memo writes an entry it creates: AI prefix, the text,
// the kind tag.
func RenderText(l Lang, plain string, kind Kind, ai bool, agent, date string) string {
	var b strings.Builder
	if ai {
		b.WriteString("(ai")
		if agent != "" {
			b.WriteString(": " + agent)
		}
		if date != "" {
			b.WriteString(" · " + date)
		}
		b.WriteString(") ")
	}
	b.WriteString(plain)
	if tag := l.Tags[kind]; tag != "" && !(kind == KindAI && ai) {
		b.WriteString(" #" + tag)
	}
	return b.String()
}

// NewID returns a fresh "m-xxxxxx" not in taken.
func NewID(taken map[string]bool) string {
	for {
		var b [3]byte
		_, _ = rand.Read(b[:])
		id := "m-" + hex.EncodeToString(b[:])
		if !taken[id] {
			taken[id] = true
			return id
		}
	}
}
