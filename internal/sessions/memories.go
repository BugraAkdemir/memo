package sessions

import (
	"fmt"

	"memo/internal/logx"
)

// UsedMemory is one memory the model was given for an answer. The id leads to
// the memory as it is now, Text is the beginning of what it said then: a memory
// may be edited, merged with another one or deleted later.
type UsedMemory struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // "fact", "conversation" or "mail"
	Text string `json:"text,omitempty"`
	Date string `json:"date,omitempty"` // RFC3339, when it was saved
}

// SetLastMessageMemories records which memories went into the newest message of
// a chat, called right after the answer was added (see ChatMessage.MemoryUsed).
func (m *Manager) SetLastMessageMemories(sessionID string, used []UsedMemory) {
	if len(used) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sessionID]
	if s == nil || len(s.Messages) == 0 {
		return
	}
	last := &s.Messages[len(s.Messages)-1]
	last.MemoryUsed = len(used)
	last.Memories = append([]UsedMemory(nil), used...)
	if err := m.save(s); err != nil {
		logx.Printf("sessions: save the memories of an answer %s: %v", s.ID, err)
	}
}

// UsedMemoryIDs lists the memories of which an answer still keeps the text.
func (m *Manager) UsedMemoryIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := map[string]bool{}
	var ids []string
	for _, s := range m.sessions {
		for i := range s.Messages {
			for _, u := range s.Messages[i].Memories {
				if u.Text != "" && !seen[u.ID] {
					seen[u.ID] = true
					ids = append(ids, u.ID)
				}
			}
		}
	}
	return ids
}

// DropMemoryTexts removes the text of deleted memories from the answers they
// were used for, in every chat: what somebody deletes must not live on in a
// copy. all drops every text.
func (m *Manager) DropMemoryTexts(ids []string, all bool) {
	gone := make(map[string]bool, len(ids))
	for _, id := range ids {
		gone[id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		changed := false
		for i := range s.Messages {
			// A new slice: readers hold copies of the messages that share the old one.
			var kept []UsedMemory
			for j, u := range s.Messages[i].Memories {
				if u.Text == "" || !all && !gone[u.ID] {
					continue
				}
				if kept == nil {
					kept = append(kept, s.Messages[i].Memories...)
				}
				kept[j].Text = ""
			}
			if kept != nil {
				s.Messages[i].Memories = kept
				changed = true
			}
		}
		if changed {
			if err := m.save(s); err != nil {
				logx.Printf("sessions: forget a memory in %s: %v", s.ID, err)
			}
		}
	}
}

// TruncateFrom removes the message at index and everything after it, and returns
// what was removed. The pictures and files of those messages are the caller's
// business; their kept document texts are removed here.
func (m *Manager) TruncateFrom(id string, index int) ([]ChatMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil {
		return nil, fmt.Errorf("session not found: %s", id)
	}
	if index < 0 || index >= len(s.Messages) {
		return nil, fmt.Errorf("message index %d out of range", index)
	}
	// The chat got its name after its first answer. The next answer may be the
	// first one again, and must not rename it.
	if index < 2 && len(s.Messages) >= 2 {
		s.KeepTitle = true
	}
	before := s.Messages
	gone := append([]ChatMessage(nil), before[index:]...)
	s.Messages = append([]ChatMessage(nil), before[:index]...)
	m.touch(s)
	if err := m.save(s); err != nil {
		s.Messages = before // nothing was removed on the disk either
		return nil, err
	}
	for _, msg := range gone {
		m.removeFileText(id, msg)
	}
	return gone, nil
}

// KeepsTitle reports whether a chat already had a name when it was cut back to
// its beginning (TruncateFrom).
func (m *Manager) KeepsTitle(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[id]
	return s != nil && s.KeepTitle
}
