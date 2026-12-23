package sessions

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What SearchMessages gives back at most, and how much text is around the match.
const (
	maxSearchHits     = 50
	minSearchLetters  = 2
	snippetBefore     = 30
	snippetAfter      = 90
	maxSearchLetters  = 200
	snippetScanBefore = 4 * snippetBefore // blanks are squeezed, so read a bit more
	snippetScanAfter  = 4 * snippetAfter
)

// SearchHit is a chat with a message that contains the searched text.
type SearchHit struct {
	ChatID       string `json:"chat_id"`
	Title        string `json:"title"`
	UpdatedAt    string `json:"updated_at"`
	MessageIndex int    `json:"message_index"` // the latest message that matches
	Snippet      string `json:"snippet"`
}

// SetPinned keeps a chat at the top of the list, or lets it go. It does not count
// as using the chat: its date stays.
func (m *Manager) SetPinned(id string, pinned bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	if s.Pinned == pinned {
		return nil
	}
	s.Pinned = pinned
	return m.save(s)
}

// SearchMessages finds the chats in which the person or Memo wrote query, in the
// order of the chat list. Capitals and Turkish letters do not matter ("sifre"
// finds "Şifre"). A query of one letter finds nothing.
func (m *Manager) SearchMessages(query string) []SearchHit {
	hits := []SearchHit{}
	needle := foldText(strings.Join(strings.Fields(query), " "))
	if n := utf8.RuneCountInString(needle); n < minSearchLetters || n > maxSearchLetters {
		return hits
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.sortedList() {
		for i := len(s.Messages) - 1; i >= 0; i-- {
			msg := &s.Messages[i]
			if msg.Role != "user" && msg.Role != "assistant" {
				continue
			}
			folded := foldText(msg.Content)
			at := strings.Index(folded, needle)
			if at < 0 {
				continue
			}
			hits = append(hits, SearchHit{
				ChatID:       s.ID,
				Title:        s.Title,
				UpdatedAt:    s.UpdatedAt,
				MessageIndex: i,
				Snippet: snippet(msg.Content, utf8.RuneCountInString(folded[:at]),
					utf8.RuneCountInString(needle)),
			})
			break
		}
		if len(hits) == maxSearchHits {
			break
		}
	}
	return hits
}

// foldText makes letters comparable. Every rune becomes exactly one rune, so a
// position in the result is the same position in the original. The app does the
// same with titles (frontend/lib/core/text_fold.dart).
func foldText(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case 'İ', 'I', 'ı':
			return 'i'
		case 'ş', 'Ş':
			return 's'
		case 'ğ', 'Ğ':
			return 'g'
		case 'ü', 'Ü':
			return 'u'
		case 'ö', 'Ö':
			return 'o'
		case 'ç', 'Ç':
			return 'c'
		case '\n', '\r', '\t':
			return ' '
		}
		return unicode.ToLower(r)
	}, s)
}

// snippet is one line of text around the match that starts at rune start and is
// length runes long.
func snippet(text string, start, length int) string {
	from := max(0, start-snippetScanBefore)
	to := start + length + snippetScanAfter
	var before, after []rune // the match itself is the start of after
	i := 0
	for _, r := range text {
		if i >= to {
			break
		}
		if i >= from && i < start {
			before = append(before, r)
		} else if i >= start {
			after = append(after, r)
		}
		i++
	}
	cut := to < utf8.RuneCountInString(text)
	head := squeeze(before)
	if n := len(head); n > snippetBefore {
		head = head[n-snippetBefore:]
		from = 1
	}
	tail := squeeze(after)
	if len(tail) > length+snippetAfter {
		tail = tail[:length+snippetAfter]
		cut = true
	}
	out := strings.TrimSpace(string(head) + string(tail))
	if from > 0 {
		out = "…" + out
	}
	if cut {
		out = strings.TrimSpace(out) + "…"
	}
	return out
}

// squeeze turns every run of blanks into one space.
func squeeze(in []rune) []rune {
	out := make([]rune, 0, len(in))
	blank := false
	for _, r := range in {
		if unicode.IsSpace(r) {
			if !blank {
				out = append(out, ' ')
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, r)
	}
	return out
}
