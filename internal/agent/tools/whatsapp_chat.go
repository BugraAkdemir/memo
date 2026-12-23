package tools

import (
	"errors"
	"fmt"
	"strings"
)

// FindWhatsAppChat resolves a recipient the way whatsapp_send does (see
// resolveWhatsAppJID) and also returns the chat's name, so that a person can
// be asked about the chat the message really goes to: a partial name may
// match somebody else.
func FindWhatsAppChat(nameOrJID string) (jid, name string, err error) {
	if WhatsAppClient == nil {
		return "", "", errors.New(T("WhatsApp bağlı değil", "WhatsApp is not connected"))
	}
	jid = resolveWhatsAppJID(strings.TrimSpace(nameOrJID))
	if !strings.Contains(jid, "@") {
		return "", "", fmt.Errorf(T("%q ile eşleşen WhatsApp sohbeti yok; whatsapp_latest'teki jid'i kullan", "no WhatsApp chat matches %q; use a jid from whatsapp_latest"), nameOrJID)
	}
	chats, err := WhatsAppClient.GetChatList()
	if err != nil {
		return jid, "", nil // the id alone is enough to ask about
	}
	for _, c := range chats {
		if c.JID == jid && c.DisplayName != PartsBeforeAt(jid) {
			return jid, c.DisplayName, nil
		}
	}
	return jid, "", nil
}
