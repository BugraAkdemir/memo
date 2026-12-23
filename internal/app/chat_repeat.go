package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"memo/internal/logx"
	"memo/internal/sessions"
	"memo/internal/webserver"
)

var _ webserver.ChatRepeatBridge = (*App)(nil)

// TruncateChat cuts a chat back to before the person's message at index: that
// message and everything after it are removed, so that it can be asked again,
// as it was or edited. The picture or document it came with is returned, to be
// sent with it once more.
//
// Not for a chat that Claude Code or Codex answers: that program keeps a
// conversation of its own, which would still have the removed part.
func (a *App) TruncateChat(chatID string, index int) (removed int, att *webserver.RepeatAttachment, err error) {
	sm := a.getSessionManager()
	if sm == nil {
		return 0, nil, fmt.Errorf("no session manager")
	}
	if !sm.SessionExists(chatID) {
		return 0, nil, fmt.Errorf(a.t("sohbet bulunamadı: %s", "chat not found: %s"), chatID)
	}
	if sm.GetCLIProvider(chatID) != "" {
		return 0, nil, errors.New(a.t("Bu sohbeti Claude Code ya da Codex yanıtlıyor; burada tekrar denenemez.", "Claude Code or Codex answers this chat; it cannot be repeated here."))
	}
	// An answer that has just ended may still be saving itself.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release, ok := a.lockChatStreamWait(ctx, chatID)
	if !ok {
		return 0, nil, webserver.ErrChatBusy
	}
	defer release()

	msgs := sm.GetActiveMessagesForSession(chatID)
	if index < 0 || index >= len(msgs) || msgs[index].Role != "user" {
		return 0, nil, errors.New(a.t("Bu mesaj artık orada değil. Sohbeti yeniden aç.", "This message is no longer there. Open the chat again."))
	}
	// Before anything is removed: what cannot be sent again must not get lost.
	if att, err = a.attachmentOf(sm, chatID, msgs[index]); err != nil {
		return 0, nil, err
	}
	gone, err := sm.TruncateFrom(chatID, index)
	if err != nil {
		return 0, nil, err
	}
	a.removeAttachments(gone)
	logx.Printf("chat %s: %d messages removed to ask again", chatID, len(gone))
	return len(gone), att, nil
}

// attachmentOf reads what a message came with, nil for one without. Of a
// document its text is kept, which is all the model ever saw of it.
func (a *App) attachmentOf(sm *sessions.Manager, chatID string, msg sessions.ChatMessage) (*webserver.RepeatAttachment, error) {
	lost := func(why error) error {
		logx.Printf("the attachment of a message to repeat: %v", why)
		return errors.New(a.t("Bu mesajın eki artık yok. Dosyayı yeni bir mesajla tekrar ekle.", "What this message came with is gone. Attach it again to a new message."))
	}
	switch {
	case msg.ImagePath != "":
		path, inside := resolveInside(msg.ImagePath, imageStoreDirs())
		if !inside {
			return nil, lost(fmt.Errorf("no picture of ours at %s", msg.ImagePath))
		}
		data, err := readImageFile(path)
		if err != nil {
			return nil, lost(err)
		}
		return &webserver.RepeatAttachment{Name: filepath.Base(msg.ImagePath), Data: data}, nil
	case msg.FileName != "":
		text, err := sm.FileText(chatID, msg)
		if err != nil {
			return nil, lost(err)
		}
		return &webserver.RepeatAttachment{Name: msg.FileName, Data: []byte(text)}, nil
	}
	return nil, nil
}
