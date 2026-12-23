// SPDX-License-Identifier: AGPL-3.0-or-later

// Package memcmd reads the memory commands a person types into a chat
// (/remember, /forget, /unforget and their Turkish names) and holds the word
// matching they use. It has no dependencies, so the terminal client can use
// the same parser as the backend.
package memcmd

import (
	"strings"
	"unicode"
)

// Command names.
const (
	Remember = "remember"
	Forget   = "forget"
	Undo     = "unforget"
)

// Command is one parsed memory command.
type Command struct {
	Name    string
	Confirm bool   // "/forget! …": delete what "/forget …" lists
	Chats   bool   // "+chats": look in old chat messages too, not only facts
	Text    string // what to remember, or the words to look for
}

var names = map[string]string{
	"/remember": Remember, "/hatirla": Remember,
	"/forget": Forget, "/unut": Forget,
	"/unforget": Undo, "/geri-getir": Undo,
}

var chatFlags = map[string]bool{"+chats": true, "+chat": true, "+sohbet": true, "+sohbetler": true}

// Parse reads msg as a memory command; ok is false for anything else.
func Parse(msg string) (cmd Command, ok bool) {
	msg = strings.TrimSpace(msg)
	if !strings.HasPrefix(msg, "/") {
		return Command{}, false
	}
	head, rest := msg, ""
	if i := strings.IndexFunc(msg, unicode.IsSpace); i > 0 {
		head, rest = msg[:i], strings.TrimSpace(msg[i:])
	}
	// Telegram adds the bot's name to a command picked from its menu.
	if i := strings.Index(head, "@"); i > 0 {
		head = head[:i]
	}
	head = Fold(head)
	bare := strings.TrimSuffix(head, "!")
	name, known := names[bare]
	if !known || (bare != head && name != Forget) {
		return Command{}, false
	}
	cmd = Command{Name: name, Confirm: bare != head, Text: rest}
	if name == Forget {
		var words []string
		for _, w := range strings.Fields(rest) {
			if chatFlags[Fold(w)] {
				cmd.Chats = true
				continue
			}
			words = append(words, w)
		}
		cmd.Text = strings.Join(words, " ")
	}
	return cmd, true
}

// Fold lowercases s so that every Turkish i (I, İ, ı, i) is the same letter:
// what is typed as "istanbul", "İstanbul" or "ISTANBUL" is one word.
func Fold(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case 'I', 'İ', 'ı':
			return 'i'
		case '\u0307': // the dot a decomposed "İ" leaves behind
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// Words splits s into its folded words. An apostrophe ends a word, so
// "Ali'nin" contains the word "ali"; "kaliteli" does not.
func Words(s string) []string {
	return strings.FieldsFunc(Fold(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}

// HasWords reports whether every word of need is a whole word of text.
func HasWords(text string, need []string) bool {
	if len(need) == 0 {
		return false
	}
	have := map[string]bool{}
	for _, w := range Words(text) {
		have[w] = true
	}
	for _, w := range need {
		if !have[w] {
			return false
		}
	}
	return true
}
