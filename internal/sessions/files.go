package sessions

import (
	"fmt"
	"memo/internal/doctext"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"memo/internal/truncate"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

// The text of an attached document belongs to its chat: a second question about
// the document needs it again. It is kept next to the chat file (and so in every
// backup), not inside it, because the chat file is written again with every
// message. It is removed with the message or the chat.

// maxFileText bounds what is kept of one document.
const maxFileText = 2 << 20

// AttachedFile is a document somebody sent with a message.
type AttachedFile struct {
	Name string
	Text string // what was read out of it; empty when only Path is known
	Path string // the file itself, when a CLI provider was given it
	// ReadPct is how much of the text fitted into the model's window, in percent;
	// 0 means all of it.
	ReadPct int
}

// AddFileMessageToSession adds a person's message that came with a document.
func (m *Manager) AddFileMessageToSession(sessionID, content string, file AttachedFile) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sessionID]
	if s == nil {
		return
	}
	now := time.Now()
	msg := ChatMessage{
		SentAt:      now.Format(time.RFC3339),
		Timestamp:   now.Format("15:04"),
		Role:        "user",
		Content:     content,
		FilePath:    file.Path,
		FileName:    file.Name,
		FileReadPct: file.ReadPct,
	}
	if file.Text != "" {
		id := uuid.New().String() + ".txt"
		if err := m.saveFileText(sessionID, id, file.Text); err != nil {
			logx.Printf("sessions: keep the text of an attached file: %v", err)
			m.saveErr = err
		} else {
			msg.FileText = id
		}
	}
	m.appendMessage(s, msg)
}

func (m *Manager) filesDir(sessionID string) string { return filepath.Join(m.dir, "files", sessionID) }

func (m *Manager) saveFileText(sessionID, id, text string) error {
	if err := os.MkdirAll(m.filesDir(sessionID), 0o700); err != nil {
		return err
	}
	text, _ = doctext.Cut(text, maxFileText)
	return fileutil.AtomicWrite(filepath.Join(m.filesDir(sessionID), id), []byte(text), 0o600)
}

// FileText returns the kept text of the document a message came with.
func (m *Manager) FileText(sessionID string, msg ChatMessage) (string, error) {
	if msg.FileText == "" {
		return "", fmt.Errorf("sessions: no text is kept of %q", msg.FileName)
	}
	data, err := os.ReadFile(filepath.Join(m.filesDir(sessionID), filepath.Base(msg.FileText)))
	return string(data), err
}

func (m *Manager) removeFileText(sessionID string, msg ChatMessage) {
	if msg.FileText == "" {
		return
	}
	if err := os.Remove(filepath.Join(m.filesDir(sessionID), filepath.Base(msg.FileText))); err != nil && !os.IsNotExist(err) {
		logx.Printf("sessions: remove the text of a deleted message's file: %v", err)
	}
}

// FileBlock is how the model sees a document. percent is how much of it text is.
func FileBlock(name, text string, percent int) string {
	block := fmt.Sprintf("--- File: %s ---\n%s\n--- End of file ---", name, text)
	if percent < 100 {
		block = fmt.Sprintf("--- File: %s ---\n%s\n--- The file goes on, only the first %d%% fit here. Say so when the answer may be in the rest. ---", name, text, percent)
	}
	return block
}

// WithFile joins what the person wrote and the document they sent with it.
func WithFile(content, block string) string {
	if content == "" {
		return block
	}
	return content + "\n\n" + block
}

// withFileTexts returns the contents of msgs with the documents that belong to
// them. All documents together get half of maxTokens, the newest first; the rest
// is for the conversation. Without a limit (maxTokens <= 0) the caller wants the
// words of the conversation, not the documents.
func (m *Manager) withFileTexts(sessionID string, msgs []ChatMessage, maxTokens int) []string {
	out := make([]string, len(msgs))
	room := maxTokens / 2
	if room > 4096 {
		// In steps, so that a cut document does not end somewhere else in every
		// turn: a changed message makes the server read everything after it again.
		room -= room % 2048
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		out[i] = msg.Content
		if msg.FileName == "" || maxTokens <= 0 {
			continue
		}
		if msg.FileText != "" && room >= 128 {
			data, err := os.ReadFile(filepath.Join(m.filesDir(sessionID), filepath.Base(msg.FileText)))
			if err == nil {
				text, percent := doctext.Cut(string(data), room*truncate.CharsPerTokenEstimate)
				room -= truncate.EstimateTokens(text)
				out[i] = WithFile(msg.Content, FileBlock(msg.FileName, text, percent))
				continue
			}
			logx.Printf("sessions: read the text of an attached file: %v", err)
		}
		out[i] = WithFile(msg.Content, fmt.Sprintf("[The file %s was attached here. Its text is no longer available; ask for it again if you need it.]", msg.FileName))
	}
	return out
}

// FilesInUse returns the paths of all pictures and files the chats refer to.
func (m *Manager) FilesInUse() map[string]bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	used := map[string]bool{}
	for _, s := range m.sessions {
		for _, msg := range s.Messages {
			if msg.ImagePath != "" {
				used[msg.ImagePath] = true
			}
			if msg.FilePath != "" {
				used[msg.FilePath] = true
			}
		}
	}
	return used
}
