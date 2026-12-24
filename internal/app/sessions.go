package app

import (
	"context"
	"fmt"
	"memo/internal/logx"
	"strings"
	"time"

	"memo/internal/api"
	"memo/internal/sessions"
)

func (a *App) getSessionManager() *sessions.Manager {
	a.sessionsMu.RLock()
	defer a.sessionsMu.RUnlock()
	return a.sessions
}

// NewChat creates a new chat session.
func (a *App) NewChat() string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	return a.answerWithClaudeCode(sm.NewChat())
}

// NewOrReuseEmptyChat is the desktop "+ New Chat" button: it goes back to an
// untouched blank chat when one exists instead of adding another empty entry.
func (a *App) NewOrReuseEmptyChat() string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	return a.answerWithClaudeCode(sm.NewOrReuseEmptyChat())
}

// NewChatNoActivate creates a chat without switching the globally active one,
// for a client that must not move the chat the person has open in the app.
func (a *App) NewChatNoActivate() string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	return a.answerWithClaudeCode(sm.NewBackgroundChat("New Chat"))
}

// NewAgentChat creates a new agent chat session tied to a project path.
func (a *App) NewAgentChat(projectPath string) string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	return sm.NewAgentChat(projectPath)
}

// NewAgentChatNoActivate creates an agent chat without switching the globally
// active chat (see sessions.Manager.NewAgentChatNoActivate).
func (a *App) NewAgentChatNoActivate(projectPath string) string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	return sm.NewAgentChatNoActivate(projectPath)
}

// SetChatProject makes an empty chat a project (agent) chat, or a plain one again
// with path "" — only before its first message (sessions.ErrChatNotEmpty).
func (a *App) SetChatProject(chatID, path string) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return sm.SetChatProjectIfEmpty(chatID, path)
}

// nameCodeChat titles a Code Mode (agent) chat from the person's own first words.
// The ordinary title is an LLM call, and Code Mode promises no Memo-initiated
// side calls (they compete with the turn for the model, and cost subscription
// quota), so an agent chat used to keep "Agent Chat" forever and the chat list
// became a column of identical names. First words cost nothing; leading @file
// mentions are dropped when there is other text, since "@AGENTS.md" is not a
// name for a conversation.
func (a *App) nameCodeChat(sessionID string) {
	sm := a.getSessionManager()
	if sm == nil || sessionID == "" {
		return
	}
	msgs := sm.GetActiveMessagesForSession(sessionID)
	if len(msgs) == 0 {
		return
	}
	title := firstWordsTitle(withoutMentions(msgs[0].Content))
	runes := []rune(title)
	if len(runes) > 60 {
		title = string(runes[:60])
	}
	if strings.TrimSpace(title) == "" {
		return
	}
	// Only replaces the placeholder: a name the person already gave stays.
	if _, err := sm.RenameChatIfTitle(sessionID, "Agent Chat", title); err != nil {
		logx.Printf("code-chat title: %v", err)
	}
}

// withoutMentions drops "@file" words from s unless that would leave nothing.
func withoutMentions(s string) string {
	var kept []string
	for _, w := range strings.Fields(s) {
		if !strings.HasPrefix(w, "@") {
			kept = append(kept, w)
		}
	}
	if len(kept) == 0 {
		return s
	}
	return strings.Join(kept, " ")
}

// ListChats returns a list of all sessions.
func (a *App) ListChats() []sessions.SessionInfo {
	sm := a.getSessionManager()
	if sm == nil {
		return nil
	}
	return sm.ListChats()
}

// SwitchChat switches the active session.
func (a *App) SwitchChat(id string) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return sm.SwitchChat(id)
}

// DeleteChat removes a session.
func (a *App) DeleteChat(id string) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	// An agent must not go on changing files for a chat nobody can open any more.
	a.StopChatTurn(id)
	a.clearWorkingSet(id)
	msgs := sm.GetActiveMessagesForSession(id)
	if err := sm.DeleteChat(id); err != nil {
		return err
	}
	a.removeAttachments(msgs)
	return nil
}

// RenameChat changes the title of a session.
func (a *App) RenameChat(id, title string) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return sm.RenameChat(id, title)
}

// UpdateMessage edits a message in the active session.
func (a *App) UpdateMessage(index int, content string) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return sm.UpdateMessage(index, content)
}

// GetMessagesForChat returns chatID's messages; ok is false when no such
// chat exists (e.g. another device deleted it).
func (a *App) GetMessagesForChat(chatID string) (msgs []sessions.ChatMessage, ok bool) {
	sm := a.getSessionManager()
	if sm == nil || !sm.SessionExists(chatID) {
		return nil, false
	}
	return withoutMemories(sm.GetActiveMessagesForSession(chatID)), true
}

// UpdateMessageInChat is UpdateMessage for an explicit chat.
func (a *App) UpdateMessageInChat(chatID string, index int, content string) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return sm.UpdateMessageInSession(chatID, index, content)
}

// DeleteMessageInChat is DeleteMessage for an explicit chat.
func (a *App) DeleteMessageInChat(chatID string, index int) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	msgs := sm.GetActiveMessagesForSession(chatID)
	if err := sm.DeleteMessageInSession(chatID, index); err != nil {
		return err
	}
	if index < len(msgs) {
		a.removeAttachments(msgs[index : index+1])
	}
	return nil
}

// DeleteMessage removes a message from the active session.
func (a *App) DeleteMessage(index int) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return a.DeleteMessageInChat(sm.GetActiveID(), index)
}

// AppendMessage appends role/content to the active session's history and
// persists it, without triggering any LLM turn — the raw primitive Live
// Mode's transcript display needs (frontend/lib/providers/
// live_realtime_session_provider.dart's _handleControlFrame): reported
// live, transcript bubbles added via the Flutter-only
// messagesProvider.addMessage() looked permanent but actually lived only
// in that session's in-memory client state — switching chats and back, or
// restarting the app, re-fetched from the backend and the transcript was
// simply gone, since nothing had ever told the backend about it. role
// should be "user" or "assistant" (mirrors sessions.ChatMessage.Role,
// same as every other message).
func (a *App) AppendMessage(role, content string) error {
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	return a.AppendMessageInChat(sm.GetActiveID(), role, content)
}

// AppendMessageInChat is AppendMessage for an explicit chat: a live conversation
// belongs to the chat it was started in, whatever another device opens
// meanwhile. In Incognito nothing is stored; the transcript used to be written
// to the open chat although only the memory save was meant to be left out.
func (a *App) AppendMessageInChat(chatID, role, content string) error {
	if a.GetIncognito() {
		return nil
	}
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("no session manager")
	}
	if !sm.SessionExists(chatID) {
		return fmt.Errorf("chat not found: %s", chatID)
	}
	sm.AddMessageToSession(chatID, role, content, "", "")

	// A Live Mode conversation is a real conversation — it should feed
	// long-term (RAG) memory the same way a typed chat turn does, not just
	// sit in the session transcript. The frontend appends the user's
	// transcript bubble and then the model's; on the model's, pair it with
	// the most recent user utterance and hand the turn to saveMemoryAsync.
	// That path already drops empty/error replies, respects MemoryEnabled,
	// filters pure acks/greetings (BUG-L1 IsLowValueTurn), and skips
	// near-duplicates — so no extra gating is needed here.
	if role == "assistant" && content != "" {
		if userMsg := lastUserMessage(sm.GetActiveMessagesForSession(chatID)); userMsg != "" {
			if sc, ok := a.memoryScopeForChat(chatID); ok {
				a.saveMemoryAsync(sc.InChat(chatID), userMsg, content)
			}
		}
	}
	return nil
}

// lastUserMessage returns the content of the most recent "user" message in
// msgs, or "" if there is none. Used to pair a just-appended assistant
// transcript with the user utterance it answered.
func lastUserMessage(msgs []sessions.ChatMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

// GetActiveMessages returns messages in the current session.
func (a *App) GetActiveMessages() []sessions.ChatMessage {
	sm := a.getSessionManager()
	if sm == nil {
		return nil
	}
	return sm.GetActiveMessages()
}

// GetActiveChatID returns the ID of the current session.
func (a *App) GetActiveChatID() string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	return sm.GetActiveID()
}

// ExportChat returns the active chat as a Markdown string.
func (a *App) ExportChat() string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	msgs := sm.GetActiveMessages()
	if len(msgs) == 0 {
		return ""
	}

	var sb strings.Builder
	chatID := sm.GetActiveID()
	title := "Memo Chat"
	for _, s := range sm.ListChats() {
		if s.ID == chatID {
			title = s.Title
			break
		}
	}
	sb.WriteString("# " + title + "\n\n")
	sb.WriteString("_Exported from Memo — " + time.Now().Format("2006-01-02 15:04") + "_\n\n---\n\n")

	for _, m := range msgs {
		switch m.Role {
		case "user":
			sb.WriteString("**You** · " + m.Timestamp + "\n\n")
		case "assistant":
			sb.WriteString("**Memo** · " + m.Timestamp + "\n\n")
		}
		sb.WriteString(m.Content + "\n\n---\n\n")
	}
	return sb.String()
}

// GenerateChatTitle asks the LLM to produce a short title from the first
// exchange of the currently active chat. Exposed to the frontend as a
// manual "regenerate title" action, where "whatever chat the user is
// currently viewing" is exactly the right target.
func (a *App) GenerateChatTitle() string {
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	return a.generateChatTitleForSession(sm.GetActiveID())
}

// generateChatTitleForSession is like GenerateChatTitle but names a specific
// session rather than whatever happens to be active. finishStream calls this
// with the session ID the stream actually wrote to — which is not
// necessarily the session the user is currently viewing (e.g. a background
// or task-loop stream running against a non-active chat). Calling
// GenerateChatTitle() there would title whatever chat is active *right now*
// instead of the one the stream was actually for.
func (a *App) generateChatTitleForSession(sessionID string) string {
	sm := a.getSessionManager()
	if sm == nil || sessionID == "" {
		return ""
	}
	msgs := sm.GetActiveMessagesForSession(sessionID)
	if len(msgs) < 2 {
		return ""
	}
	// Snapshot before the (possibly multi-second) LLM call — see the
	// compare-and-swap below.
	titleBefore := sm.GetTitle(sessionID)

	first := msgs[0].Content
	if len(first) > 300 {
		first = first[:300]
	}
	second := msgs[1].Content
	if len(second) > 300 {
		second = second[:300]
	}

	prompt := []api.Message{
		api.NewTextMessage("user", fmt.Sprintf(
			"Based on this conversation excerpt, generate a very short chat title (3–6 words max, no quotes, no punctuation at end):\n\nUser: %s\nAssistant: %s\n\nTitle:",
			first, second,
		)),
	}

	// Tied to the app's lifecycle, not Background(): a title is nobody's reply,
	// so it should stop with the app instead of holding shutdown (or a test's
	// teardown) for a full provider timeout.
	ctx := a.lifecycleCtx
	if ctx == nil {
		ctx = context.Background()
	}
	var title string
	if a.providerNameIsOptInOnly(a.GetActiveProvider()) || a.localCompactActive() {
		// No helper call may reach a web chat (see callLLM), and a small local
		// model has one slot, minutes per request on a CPU (compact_mode.go):
		// name the chat from the person's own first words instead.
		title = firstWordsTitle(msgs[0].Content)
	} else {
		title = strings.TrimSpace(a.callLLM(ctx, prompt, categoryTitle))
	}
	if title == "" || strings.HasPrefix(title, "⚠️") {
		return ""
	}
	title = strings.Trim(title, `"'`)
	runes := []rune(title)
	if len(runes) > 60 {
		title = string(runes[:60])
	}

	// Only if nobody renamed the chat while the title was being generated.
	// This used to be an unconditional RenameChat: a user who named a new
	// chat right after its first reply — while the title request was still
	// in flight — had their name silently replaced by the generated one a
	// moment later (found live against a fake provider).
	renamed, err := sm.RenameChatIfTitle(sessionID, titleBefore, title)
	if err != nil {
		logx.Printf("auto-title rename: %v", err)
		return ""
	}
	if !renamed {
		logx.Printf("auto-title: chat %s was renamed meanwhile, keeping the user's title", sessionID)
		return ""
	}
	return title
}

// ClearHistory deletes the active chat session.
func (a *App) ClearHistory() {
	sm := a.getSessionManager()
	if sm != nil {
		if err := a.DeleteChat(sm.GetActiveID()); err != nil {
			logx.Printf("clear history: %v", err)
		}
	}
}

// firstWordsTitle shortens a message to a chat title: its first six words, no
// trailing punctuation.
func firstWordsTitle(s string) string {
	words := strings.Fields(s)
	if len(words) > 6 {
		words = words[:6]
	}
	return strings.TrimRight(strings.Join(words, " "), ".,;:!?…")
}
