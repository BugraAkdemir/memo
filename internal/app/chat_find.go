package app

import (
	"fmt"

	"memo/internal/sessions"
	"memo/internal/webserver"
)

var _ webserver.ChatFinderBridge = (*App)(nil)

// SetChatPinned keeps a chat at the top of the chat list, or lets it go.
func (a *App) SetChatPinned(id string, pinned bool) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return sm.SetPinned(id, pinned)
}

// SearchChats finds the chats that contain query in one of their messages.
func (a *App) SearchChats(query string) []sessions.SearchHit {
	sm := a.getSessionManager()
	if sm == nil {
		return []sessions.SearchHit{}
	}
	return sm.SearchMessages(query)
}
