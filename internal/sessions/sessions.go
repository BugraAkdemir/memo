package sessions

import (
	"encoding/json"
	"fmt"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"memo/internal/truncate"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ChatMessage struct {
	Role        string        `json:"role"`
	Content     string        `json:"content"`
	ImagePath   string        `json:"image_path,omitempty"`
	FilePath    string        `json:"file_path,omitempty"`
	FileName    string        `json:"file_name,omitempty"`     // attached document, as the person called it
	FileText    string        `json:"file_text,omitempty"`     // where its text is kept, see files.go
	FileReadPct int           `json:"file_read_pct,omitempty"` // how much of it the model read, 0 = all
	Timestamp   string        `json:"timestamp"`
	SentAt      string        `json:"sent_at,omitempty"` // RFC3339 source time; legacy HH:MM is not a date.
	AgentEvents []interface{} `json:"agent_events,omitempty"`
	// Thinking is the model's extended-thinking / reasoning text for this
	// (assistant) message, set via SetLastMessageThinking right after
	// AddMessageToSession for the same reason MemoryUsed is (see its own
	// doc comment below) — the content only exists once the stream has
	// fully drained, after the message itself was already appended.
	Thinking string `json:"thinking,omitempty"`
	// MemoryUsed is how many memories were retrieved and injected into the
	// system prompt for the turn that produced this (assistant) message —
	// 0/omitted means either memory was off, or nothing relevant enough was
	// found. Set via SetLastMessageMemoryUsed right after the message is
	// added, not passed through AddMessageToSession itself: the count is
	// only known at buildMessagesForSession time (before the LLM call even
	// starts), while AddMessageToSession for the assistant reply happens
	// after it — see memoryUsedCtxKey in internal/app/llm.go for how it
	// travels between the two.
	MemoryUsed      int     `json:"memory_used,omitempty"`
	RouteProvider   string  `json:"route_provider,omitempty"`
	RouteModel      string  `json:"route_model,omitempty"`
	Tokens          int     `json:"tokens,omitempty"`
	DurationSecs    float64 `json:"duration_secs,omitempty"`
	TokensPerSecond float64 `json:"tokens_per_second,omitempty"`
}

type Session struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	CreatedAt   string        `json:"created_at"`
	UpdatedAt   string        `json:"updated_at"`
	Messages    []ChatMessage `json:"messages"`
	ProjectPath string        `json:"project_path,omitempty"`
	// WorkingDir is the session's active filesystem sandbox directory
	// (updated by change_directory), kept separate from ProjectPath so
	// switching folders in a normal, Telegram, or WhatsApp chat never flips
	// the session into an isolated Project/Code chat.
	WorkingDir string `json:"working_dir,omitempty"`
	// ProjectID is the stable id of the project ProjectPath belongs to (see
	// internal/project). It is what ties this chat to its project-scoped memory,
	// and it survives the folder being moved or renamed. Resolved lazily from
	// ProjectPath; cleared whenever ProjectPath changes.
	ProjectID string `json:"project_id,omitempty"`

	// seq orders sessions touched within the same minute: the timestamps above
	// only have minute resolution, so without it a chat created or messaged
	// after another one in the same minute could list below it (map iteration
	// order decided). In-memory only; sessions loaded from disk start at 0.
	seq int64

	// CLIProvider is this chat's own active provider (a provider.ProviderType
	// value, e.g. "claude-code-cli"), independent of the app-wide active
	// provider — each chat remembers its own, so switching provider in one
	// chat never affects another. Empty means this chat isn't CLI-backed and
	// uses the app-wide provider/local-model routing as before.
	CLIProvider string `json:"cli_provider,omitempty"`
	// CLISessionIDs maps a CLIProvider value to that CLI's own session id
	// for this chat (keyed by provider, not just one string, since a chat
	// could in principle be switched between claude-code-cli and codex-cli
	// and each needs its own continuity). Empty/missing means the next
	// message starts a fresh CLI session rather than resuming one.
	CLISessionIDs map[string]string `json:"cli_session_ids,omitempty"`
	// CLIWorkdir is the filesystem directory a CLI provider runs in for this
	// chat. Deliberately separate from ProjectPath (which already means
	// something else — "is this an agent chat" — elsewhere in this
	// codebase) so the two concepts don't get conflated.
	CLIWorkdir string `json:"cli_workdir,omitempty"`
	// CLIModel overrides which model the CLI itself uses for this chat (e.g.
	// "opus", "sonnet" for Claude Code; a model id for Codex). Empty means no
	// override is passed — the CLI uses its own configured default, exactly
	// as it did before this field existed.
	CLIModel string `json:"cli_model,omitempty"`
	// CodeMode is this chat's explicit Code Mode choice: nil = follow the
	// default (on for a project/agent chat, off otherwise), non-nil = the
	// user pinned it. Code Mode strips chat-oriented prompt blocks and
	// background LLM calls while keeping the agent tool loop — see
	// internal/app/agent_chat_context.go's withCodeMode.
	CodeMode *bool `json:"code_mode,omitempty"`
	// CodeSubMode is this chat's pinned Code Mode sub-mode: "" (follow the
	// default, "auto"), "plan", "auto", or "build". Only meaningful when
	// CodeMode itself resolves on for this chat — see
	// internal/app/agent_chat_context.go's resolveCodeSubMode.
	CodeSubMode string `json:"code_sub_mode,omitempty"`
	// AwaitingPlanDecision is set right after the save_code_plan tool
	// succeeds in "plan" sub-mode with global auto-permission off — the
	// model's own reply asks in plain chat text whether to move to build or
	// auto. The next user message in this chat gets a one-shot, non-LLM
	// keyword check (see app.classifyPlanDecisionReply) instead of routing
	// straight through, then this is cleared regardless of whether it
	// matched.
	AwaitingPlanDecision bool `json:"awaiting_plan_decision,omitempty"`
	// ActiveSkills is the set of skill names turned on for this chat —
	// nil/empty (the zero value, so a brand-new chat always starts with no
	// skills active) means none. Deliberately per-chat rather than a single
	// app-wide list: a skill's instructions and agent tools used to stay
	// active in every chat forever once turned on anywhere, which is what
	// let 5 simultaneously-active imported skills bloat every subsequent
	// chat's prompt regardless of relevance. See internal/agent/tools.go's
	// ToolDef.SkillOwner and internal/skill/manager.go's RegisterAllTools
	// for how this gates which skill tools a given chat's turns can
	// actually see/execute.
	ActiveSkills []string `json:"active_skills,omitempty"`
	// Pinned keeps the chat above the others in the app's chat list (SetPinned).
	// ListChats does not reorder for it: its first entry stays the latest chat.
	Pinned bool `json:"pinned,omitempty"`
}

type Manager struct {
	dir      string
	sessions map[string]*Session
	active   string
	mu       sync.RWMutex
	// seqCounter feeds Session.seq; guarded by mu.
	seqCounter int64

	// held counts the SaveOnce calls open per chat, unsaved marks the chats that
	// changed meanwhile, saveErr is why the last save failed (nil when it did
	// not), damaged are the chat files that could not be read. Guarded by mu.
	held    map[string]int
	unsaved map[string]bool
	saveErr error
	damaged []string
}

func NewManager(dir string) (*Manager, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("sessions: mkdir: %w", err)
	}

	m := &Manager{
		dir:      dir,
		sessions: make(map[string]*Session),
		held:     make(map[string]int),
		unsaved:  make(map[string]bool),
	}

	if err := m.loadAll(); err != nil {
		return nil, err
	}

	// Create default session if none exist
	if len(m.sessions) == 0 {
		s := m.newSession("New Chat")
		m.active = s.ID
	} else {
		// Set most recent as active
		list := m.sortedList()
		m.active = list[0].ID
	}

	return m, nil
}

// newSession creates a session in memory only — deliberately NOT persisted
// to disk here. Every caller used to save immediately on creation, so a chat
// that was opened and abandoned with zero messages (e.g. the CLI's
// startFreshChat, called unconditionally on every `memo` launch since
// 2026-07-12, or the GUI's "+ New Chat" button clicked and never used)
// still left a permanent, empty "Agent Chat"/"New Chat" entry cluttering
// every future chat list. AddMessage's own save (below) is what actually
// commits a session to disk, the first time it receives real content — an
// unused chat now simply vanishes if the process exits/restarts before
// that happens, instead of persisting forever with nothing in it.
func (m *Manager) newSession(title string) *Session {
	now := time.Now().Format("2006-01-02 15:04")
	s := &Session{
		ID:        uuid.New().String(),
		Title:     title,
		CreatedAt: now,
		UpdatedAt: now,
		Messages:  []ChatMessage{},
	}
	m.seqCounter++
	s.seq = m.seqCounter
	m.sessions[s.ID] = s
	return s
}

// touch marks a session as just used. Caller holds m.mu for writing.
func (m *Manager) touch(s *Session) {
	s.UpdatedAt = time.Now().Format("2006-01-02 15:04")
	m.seqCounter++
	s.seq = m.seqCounter
}

func (m *Manager) NewChat() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.newSession("New Chat")
	m.active = s.ID
	return s.ID
}

// NewOrReuseEmptyChat is what the "+ New Chat" button calls: when a plain,
// untouched chat (no messages, not an agent/CLI chat, still the default title)
// already exists, it becomes the active chat again instead of piling up a second
// blank entry. Pressing the button on an empty chat therefore changes nothing.
func (m *Manager) NewOrReuseEmptyChat() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Session
	for _, s := range m.sessions {
		if len(s.Messages) != 0 || s.ProjectPath != "" || s.CLIProvider != "" ||
			s.Title != "New Chat" {
			continue
		}
		if best == nil || s.seq > best.seq || (s.seq == best.seq && s.ID > best.ID) {
			best = s
		}
	}
	if best == nil {
		s := m.newSession("New Chat")
		m.active = s.ID
		return s.ID
	}
	m.touch(best)
	m.active = best.ID
	return best.ID
}

// NewBackgroundChat creates a new session without switching the active
// chat — for sessions a background process needs (like the WhatsApp
// self-chat bridge), where hijacking whatever chat the user currently has
// open in the UI would be a jarring, unrelated side effect of a message
// arriving on a completely different surface.
func (m *Manager) NewBackgroundChat(title string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.newSession(title)
	return s.ID
}

func (m *Manager) NewAgentChat(projectPath string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.newSession("Agent Chat")
	s.ProjectPath = projectPath
	m.active = s.ID
	return s.ID
}

// NewAgentChatNoActivate is NewAgentChat without making the new chat the active
// one. The active chat is global: a second client on the same backend (the
// terminal REPL next to the desktop app) that created its chat the ordinary way
// moved the other client's open chat out from under it.
func (m *Manager) NewAgentChatNoActivate(projectPath string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.newSession("Agent Chat")
	s.ProjectPath = projectPath
	return s.ID
}

// ErrChatNotEmpty is returned by SetChatProjectIfEmpty when the chat already has
// messages: what a chat IS (a plain conversation or a project/agent chat) is
// decided before its first message and never changes afterwards.
var ErrChatNotEmpty = fmt.Errorf("the chat already has messages")

// SetChatProjectIfEmpty turns an EMPTY chat into a project (agent) chat rooted at
// path, or back into a plain chat when path is "". The two default titles follow
// the kind ("New Chat" <-> "Agent Chat"); a title the person chose is left alone.
// The desktop app's new-chat screen uses this: it starts every chat as a plain
// one and lets the person pick Chat or Agent before typing.
func (m *Manager) SetChatProjectIfEmpty(id, path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	if len(s.Messages) > 0 {
		return ErrChatNotEmpty
	}
	if s.ProjectPath != path {
		s.ProjectID = ""
	}
	s.ProjectPath = path
	switch {
	case path != "" && s.Title == "New Chat":
		s.Title = "Agent Chat"
	case path == "" && s.Title == "Agent Chat":
		s.Title = "New Chat"
	}
	return m.save(s)
}

func (m *Manager) GetProjectPath(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return ""
	}
	return s.ProjectPath
}

// SetProjectPath updates a session's persisted working-directory override —
// the write-side counterpart to GetProjectPath. Used by the change_directory
// agent tool so a directory switch survives past the turn that made it,
// across every surface (Flutter chat, WhatsApp, Telegram) that later reads
// GetProjectPath before calling Executor.RunStream.
func (m *Manager) SetProjectPath(id, path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	if s.ProjectPath != path {
		s.ProjectID = ""
	}
	s.ProjectPath = path
	return m.save(s)
}

// GetWorkingDir returns the effective filesystem sandbox directory for chat
// id: explicit WorkingDir if set, otherwise ProjectPath, or "" when neither is
// set (meaning the caller should fall back to the default workspace).
func (m *Manager) GetWorkingDir(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return ""
	}
	if s.WorkingDir != "" {
		return s.WorkingDir
	}
	return s.ProjectPath
}

// SetWorkingDir updates a session's persisted WorkingDir without modifying
// ProjectPath or ProjectID, keeping normal/Telegram/WhatsApp chats out of
// project isolation when changing folders.
func (m *Manager) SetWorkingDir(id, path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.WorkingDir = path
	return m.save(s)
}

// GetProjectID returns the project id recorded for chat id ("" = none yet).
func (m *Manager) GetProjectID(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if s, ok := m.sessions[id]; ok {
		return s.ProjectID
	}
	return ""
}

// SetProjectID records the project id that chat id's ProjectPath resolved to.
// It is a no-op when the value is unchanged, so resolving once per turn does
// not rewrite the chat file every time.
func (m *Manager) SetProjectID(id, projectID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	if s.ProjectID == projectID {
		return nil
	}
	s.ProjectID = projectID
	return m.save(s)
}

// GetCodeMode returns id's explicit Code Mode choice (nil = follow the
// default). See Session.CodeMode.
func (m *Manager) GetCodeMode(id string) *bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil
	}
	return s.CodeMode
}

// SetCodeMode pins (v != nil) or clears (v == nil) a chat's Code Mode
// choice and persists it.
func (m *Manager) SetCodeMode(id string, v *bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.CodeMode = v
	return m.save(s)
}

// GetActiveSkills returns id's active skill names (nil = none). See
// Session.ActiveSkills.
func (m *Manager) GetActiveSkills(id string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil
	}
	return s.ActiveSkills
}

// SetActiveSkills replaces id's active skill list and persists it.
func (m *Manager) SetActiveSkills(id string, names []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.ActiveSkills = names
	return m.save(s)
}

// AddActiveSkills adds names to id's active skills (those already there stay)
// in one locked step, so two calls at once cannot lose an addition the way a
// Get-then-Set pair can.
func (m *Manager) AddActiveSkills(id string, names []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	have := make(map[string]bool, len(s.ActiveSkills))
	for _, n := range s.ActiveSkills {
		have[n] = true
	}
	next := append([]string(nil), s.ActiveSkills...)
	for _, n := range names {
		if !have[n] {
			have[n] = true
			next = append(next, n)
		}
	}
	if len(next) == len(s.ActiveSkills) {
		return nil
	}
	s.ActiveSkills = next
	return m.save(s)
}

// validCodeSubModes are the only values SetCodeSubMode accepts besides "".
var validCodeSubModes = map[string]bool{"plan": true, "auto": true, "build": true}

// GetCodeSubMode returns id's pinned Code Mode sub-mode ("" = follow the
// default, "auto"). See Session.CodeSubMode.
func (m *Manager) GetCodeSubMode(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return ""
	}
	return s.CodeSubMode
}

// SetCodeSubMode pins ("plan"/"auto"/"build") or clears ("") a chat's Code
// Mode sub-mode and persists it. Any other value is rejected rather than
// silently stored, since resolveCodeSubMode's callers trust this field to
// already be one of the three known values or empty.
func (m *Manager) SetCodeSubMode(id, mode string) error {
	if mode != "" && !validCodeSubModes[mode] {
		return fmt.Errorf("invalid code sub-mode: %q", mode)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.CodeSubMode = mode
	return m.save(s)
}

// GetAwaitingPlanDecision reports whether id's next user message should be
// checked for a plan-ready decision (build/auto/neither). See
// Session.AwaitingPlanDecision.
func (m *Manager) GetAwaitingPlanDecision(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return false
	}
	return s.AwaitingPlanDecision
}

// SetAwaitingPlanDecision sets or clears id's pending-plan-decision flag and persists it.
func (m *Manager) SetAwaitingPlanDecision(id string, v bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.AwaitingPlanDecision = v
	return m.save(s)
}

func (m *Manager) SwitchChat(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[id]; !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	m.active = id
	return nil
}

func (m *Manager) DeleteChat(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[id]; !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	// The file first: a chat that only left the list came back with the next
	// start, although the app had said it was deleted.
	if err := os.Remove(filepath.Join(m.dir, id+".json")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("sessions: delete %s: %w", id, err)
	}
	if err := os.RemoveAll(m.filesDir(id)); err != nil {
		logx.Printf("sessions: delete the attached files of %s: %v", id, err)
	}
	delete(m.sessions, id)
	delete(m.unsaved, id)

	if m.active == id {
		if len(m.sessions) == 0 {
			s := m.newSession("New Chat")
			m.active = s.ID
		} else {
			list := m.sortedList()
			m.active = list[0].ID
		}
	}
	return nil
}

func (m *Manager) RenameChat(id, title string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.Title = title
	return m.save(s)
}

// GetTitle returns id's current title ("" if there is no such chat).
func (m *Manager) GetTitle(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if s, ok := m.sessions[id]; ok {
		return s.Title
	}
	return ""
}

// RenameChatIfTitle renames id to title only if its title is still
// expected — a compare-and-swap for automatic titling, which works from a
// snapshot taken before a slow LLM call and must not overwrite a name the
// user chose in the meantime. Reports whether it renamed.
func (m *Manager) RenameChatIfTitle(id, expected, title string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return false, fmt.Errorf("session not found: %s", id)
	}
	if s.Title != expected {
		return false, nil
	}
	s.Title = title
	return true, m.save(s)
}

func (m *Manager) AddMessage(role, content, imagePath, filePath string, agentEvents ...[]interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[m.active]
	if s == nil {
		return
	}
	now := time.Now()
	msg := ChatMessage{
		SentAt:    now.Format(time.RFC3339),
		Role:      role,
		Content:   content,
		ImagePath: imagePath,
		FilePath:  filePath,
		Timestamp: now.Format("15:04"),
	}
	if len(agentEvents) > 0 && len(agentEvents[0]) > 0 {
		msg.AgentEvents = agentEvents[0]
	}
	m.appendMessage(s, msg)
}

// appendMessage adds msg to s and saves it. Caller holds m.mu for writing.
func (m *Manager) appendMessage(s *Session, msg ChatMessage) {
	s.Messages = append(s.Messages, msg)
	m.touch(s)

	// Auto-title from first user message, or from the document it came with.
	title := msg.Content
	if title == "" {
		title = msg.FileName
	}
	if s.Title == "New Chat" && msg.Role == "user" && title != "" {
		// Truncate by rune, not byte: a byte slice can split a multi-byte UTF-8
		// rune (e.g. Turkish ç/ş/ğ/ı), persisting a corrupted title.
		if r := []rune(title); len(r) > 40 {
			title = string(r[:40]) + "..."
		}
		s.Title = title
	}

	if err := m.save(s); err != nil {
		logx.Printf("sessions: save message %s: %v", s.ID, err)
	}
}

func (m *Manager) UpdateMessage(index int, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateMessageLocked(m.sessions[m.active], index, content)
}

// UpdateMessageInSession is UpdateMessage for a chat named by id rather than
// whichever chat is globally active.
func (m *Manager) UpdateMessageInSession(id string, index int, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateMessageLocked(m.sessions[id], index, content)
}

func (m *Manager) updateMessageLocked(s *Session, index int, content string) error {
	if s == nil {
		return fmt.Errorf("session not found")
	}
	if index < 0 || index >= len(s.Messages) {
		return fmt.Errorf("message index %d out of range", index)
	}
	s.Messages[index].Content = content
	now := time.Now()
	s.Messages[index].Timestamp = now.Format("15:04")
	s.Messages[index].SentAt = now.Format(time.RFC3339)
	m.touch(s)
	return m.save(s)
}

func (m *Manager) DeleteMessage(index int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteMessageLocked(m.sessions[m.active], index)
}

// DeleteMessageInSession is DeleteMessage for a chat named by id rather than
// whichever chat is globally active.
func (m *Manager) DeleteMessageInSession(id string, index int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteMessageLocked(m.sessions[id], index)
}

func (m *Manager) deleteMessageLocked(s *Session, index int) error {
	if s == nil {
		return fmt.Errorf("session not found")
	}
	if index < 0 || index >= len(s.Messages) {
		return fmt.Errorf("message index %d out of range", index)
	}
	gone := s.Messages[index]
	s.Messages = append(s.Messages[:index], s.Messages[index+1:]...)
	m.touch(s)
	if err := m.save(s); err != nil {
		return err
	}
	m.removeFileText(s.ID, gone)
	return nil
}

func (m *Manager) GetActiveMessages() []ChatMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[m.active]
	if s == nil {
		return nil
	}
	out := make([]ChatMessage, len(s.Messages))
	copy(out, s.Messages)
	return out
}

func (m *Manager) GetActiveID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active
}

// AddMessageToSession adds a message to a specific session by ID.
func (m *Manager) AddMessageToSession(sessionID, role, content, imagePath, filePath string, agentEvents ...[]interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sessionID]
	if s == nil {
		return
	}
	now := time.Now()
	msg := ChatMessage{
		SentAt:    now.Format(time.RFC3339),
		Role:      role,
		Content:   content,
		ImagePath: imagePath,
		FilePath:  filePath,
		Timestamp: now.Format("15:04"),
	}
	if len(agentEvents) > 0 && len(agentEvents[0]) > 0 {
		msg.AgentEvents = agentEvents[0]
	}
	m.appendMessage(s, msg)
}

// SetLastMessageMemoryUsed sets MemoryUsed on the most recently added
// message in sessionID. Meant to be called immediately after
// AddMessageToSession for the assistant reply it's annotating — see
// ChatMessage.MemoryUsed's doc comment for why this is a separate call
// instead of a parameter on AddMessageToSession itself. No-ops (including
// skipping the extra disk write) when count is 0, so a turn where memory
// contributed nothing costs nothing extra over today's behavior.
func (m *Manager) SetLastMessageMemoryUsed(sessionID string, count int) {
	if count <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sessionID]
	if s == nil || len(s.Messages) == 0 {
		return
	}
	s.Messages[len(s.Messages)-1].MemoryUsed = count
	if err := m.save(s); err != nil {
		logx.Printf("sessions: save memory-used %s: %v", s.ID, err)
	}
}

// SetLastMessageThinking sets Thinking on the most recently added message in
// sessionID — the same call-immediately-after-AddMessageToSession shape as
// SetLastMessageMemoryUsed, for the same reason (BUG-THINK1). No-ops when
// thinking is empty, so a turn without any (no effort level selected, or a
// provider that doesn't support it) costs nothing extra over today.
func (m *Manager) SetLastMessageThinking(sessionID, thinking string) {
	if thinking == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sessionID]
	if s == nil || len(s.Messages) == 0 {
		return
	}
	s.Messages[len(s.Messages)-1].Thinking = thinking
	if err := m.save(s); err != nil {
		logx.Printf("sessions: save thinking %s: %v", s.ID, err)
	}
}

// SetLastMessageStats records generation metrics (token count, duration in
// seconds, tokens/second) on the most recently added message in sessionID.
// If sessionID is empty, the active session is used. No-ops when all metrics
// are zero.
func (m *Manager) SetLastMessageStats(sessionID string, tokens int, durationSecs, tokensPerSecond float64) {
	if tokens <= 0 && durationSecs <= 0 && tokensPerSecond <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if sessionID == "" {
		sessionID = m.active
	}
	s := m.sessions[sessionID]
	if s == nil || len(s.Messages) == 0 {
		return
	}
	last := &s.Messages[len(s.Messages)-1]
	last.Tokens = tokens
	last.DurationSecs = durationSecs
	last.TokensPerSecond = tokensPerSecond
	if err := m.save(s); err != nil {
		logx.Printf("sessions: save message stats %s: %v", s.ID, err)
	}
}

// GetActiveMessagesForSession returns messages for a specific session.
func (m *Manager) GetActiveMessagesForSession(sessionID string) []ChatMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[sessionID]
	if s == nil {
		return nil
	}
	out := make([]ChatMessage, len(s.Messages))
	copy(out, s.Messages)
	return out
}

// SessionExists checks if a session exists.
func (m *Manager) SessionExists(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.sessions[id]
	return ok
}

// LastActivity returns the session's last-activity wall-clock time —
// Session.UpdatedAt ("2006-01-02 15:04", local), which newSession seeds and
// AddMessageToSession refreshes on every message — parsed as time.Time.
// Zero time when the session doesn't exist or UpdatedAt is empty or
// unparseable; callers treat that as "no signal", not an error (sole
// consumer today: timeContextBlockForChat in internal/app/helpers.go).
//
// ChatMessage.Timestamp can't serve this purpose: it stores only "15:04"
// (hour:minute, no date) for display rendering, so it cannot express
// "the last message was 3 days ago".
func (m *Manager) LastActivity(sessionID string) time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[sessionID]
	if s == nil || s.UpdatedAt == "" {
		return time.Time{}
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", s.UpdatedAt, time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

type SessionInfo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	MsgCount    int    `json:"msg_count"`
	ProjectPath string `json:"project_path,omitempty"`
	Pinned      bool   `json:"pinned,omitempty"`
}

func (m *Manager) IsAgentChat(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	return ok && s.ProjectPath != ""
}

// GetCLIProvider returns id's own active CLI provider (empty if this chat
// isn't CLI-backed, or id doesn't exist).
func (m *Manager) GetCLIProvider(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return ""
	}
	return s.CLIProvider
}

// SetCLIProvider sets id's own active CLI provider, independent of every
// other chat's provider (see Session.CLIProvider's doc comment). Passing ""
// clears it, returning the chat to normal app-wide provider/local-model
// routing.
func (m *Manager) SetCLIProvider(id, provider string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.CLIProvider = provider
	m.touch(s)
	return m.save(s)
}

// GetCLISessionID returns the CLI's own session id for id+cliProvider, or ""
// if none is recorded yet (the next message should start a fresh session
// rather than trying to resume one).
func (m *Manager) GetCLISessionID(id, cliProvider string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok || s.CLISessionIDs == nil {
		return ""
	}
	return s.CLISessionIDs[cliProvider]
}

// SetCLISessionID records the CLI's own session id for id+cliProvider, so
// the next message to this chat resumes it instead of starting fresh.
func (m *Manager) SetCLISessionID(id, cliProvider, cliSessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	if s.CLISessionIDs == nil {
		s.CLISessionIDs = make(map[string]string)
	}
	s.CLISessionIDs[cliProvider] = cliSessionID
	return m.save(s)
}

// GetCLIWorkdir returns id's CLI working directory, or "" if unset (the
// caller should prompt the user to pick one — see yapacam.md §3).
func (m *Manager) GetCLIWorkdir(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return ""
	}
	return s.CLIWorkdir
}

// SetCLIWorkdir sets id's CLI working directory, persisted so it's only
// ever asked once per chat.
func (m *Manager) SetCLIWorkdir(id, dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.CLIWorkdir = dir
	return m.save(s)
}

func (m *Manager) GetCLIModel(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return ""
	}
	return s.CLIModel
}

// SetCLIModel sets id's CLI model override, persisted like CLIWorkdir.
func (m *Manager) SetCLIModel(id, model string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	s.CLIModel = model
	return m.save(s)
}

func (m *Manager) ListChats() []SessionInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.sortedList()
	out := make([]SessionInfo, len(list))
	for i, s := range list {
		out[i] = SessionInfo{
			ID:          s.ID,
			Title:       s.Title,
			CreatedAt:   s.CreatedAt,
			UpdatedAt:   s.UpdatedAt,
			MsgCount:    len(s.Messages),
			ProjectPath: s.ProjectPath,
			Pinned:      s.Pinned,
		}
	}
	return out
}

func (m *Manager) sortedList() []*Session {
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		// A chat with nothing in it yet is the one the person just opened:
		// it stays on top until it gets a message, whatever the clock says.
		if ea, eb := len(a.Messages) == 0, len(b.Messages) == 0; ea != eb {
			return ea
		}
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		if a.seq != b.seq {
			return a.seq > b.seq
		}
		return a.ID > b.ID
	})
	return list
}

// GetHistoryForAPI returns the active session's history in api.Message
// compatible format, truncated by message count. Thin wrapper around
// GetHistoryForAPIForSession — see PLAN_chatid_refactor.md Phase 1.
func (m *Manager) GetHistoryForAPI(maxMessages int) []map[string]string {
	return m.GetHistoryForAPIForSession(m.GetActiveID(), maxMessages)
}

// GetHistoryForAPIForSession returns sessionID's history in api.Message
// compatible format, truncated by message count.
func (m *Manager) GetHistoryForAPIForSession(sessionID string, maxMessages int) []map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[sessionID]
	if s == nil {
		return nil
	}
	msgs := s.Messages
	if len(msgs) > maxMessages {
		msgs = msgs[len(msgs)-maxMessages:]
	}
	out := make([]map[string]string, len(msgs))
	for i, msg := range msgs {
		out[i] = map[string]string{"role": msg.Role, "content": msg.Content}
	}
	return out
}

// GetHistoryForAPITokenAware returns the active session's history truncated
// to fit within maxTokens. Thin wrapper around
// GetHistoryForAPITokenAwareForSession — see PLAN_chatid_refactor.md Phase 1.
func (m *Manager) GetHistoryForAPITokenAware(maxTokens int) []map[string]string {
	return m.GetHistoryForAPITokenAwareForSession(m.GetActiveID(), maxTokens)
}

// GetHistoryForAPITokenAwareForSession returns sessionID's history
// truncated to fit within maxTokens. Preserves system prompt, drops oldest
// messages first. More accurate than the message-count variant for long
// conversations with varying message sizes.
func (m *Manager) GetHistoryForAPITokenAwareForSession(sessionID string, maxTokens int) []map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[sessionID]
	if s == nil {
		return nil
	}

	msgs := s.Messages
	if len(msgs) == 0 {
		return nil
	}

	contents := m.withFileTexts(s.ID, msgs, maxTokens)
	truncMsgs := make([]truncate.Message, len(msgs))
	for i, msg := range msgs {
		truncMsgs[i] = truncate.Message{Role: msg.Role, Content: contents[i]}
	}

	truncMsgs = truncate.TruncateMessages(truncMsgs, maxTokens)

	out := make([]map[string]string, len(truncMsgs))
	for i, msg := range truncMsgs {
		out[i] = map[string]string{"role": msg.Role, "content": msg.Content}
	}
	return out
}

func (m *Manager) save(s *Session) error {
	if m.held[s.ID] > 0 {
		m.unsaved[s.ID] = true
		return nil
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(m.dir, s.ID+".json")
	if err := fileutil.AtomicWrite(path, data, 0600); err != nil {
		m.saveErr = err
		return fmt.Errorf("sessions: save %s: %w", s.ID, err)
	}
	m.saveErr = nil
	return nil
}

// SaveOnce runs change and writes chat id to disk once afterwards, however many
// setters change calls on it. A finished answer is saved together with its
// reasoning, its figures and its model instead of the whole file being written
// (and synced) for each of them.
func (m *Manager) SaveOnce(id string, change func()) {
	m.mu.Lock()
	m.held[id]++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.held[id]--; m.held[id] > 0 {
			return
		}
		delete(m.held, id)
		if !m.unsaved[id] {
			return
		}
		delete(m.unsaved, id)
		if s := m.sessions[id]; s != nil {
			if err := m.save(s); err != nil {
				logx.Printf("sessions: %v", err)
			}
		}
	}()
	change()
}

// SaveError is why the last attempt to write a chat to disk failed, or nil when
// it worked. The chat in memory looks normal then, and is gone after a restart.
func (m *Manager) SaveError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.saveErr
}

// damagedSuffix ends the name of a chat file that could not be read. It is kept,
// so that somebody can look at it, and no longer counts as a chat.
const damagedSuffix = ".broken"

// DamagedChats are the names of the chat files that could not be read, now or at
// an earlier start.
func (m *Manager) DamagedChats() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]string(nil), m.damaged...)
}

// Dir is the directory the chats are stored in.
func (m *Manager) Dir() string { return m.dir }

func (m *Manager) loadAll() error {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json"+damagedSuffix) {
			m.damaged = append(m.damaged, e.Name())
			continue
		}
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.dir, e.Name()))
		if err != nil {
			logx.Printf("sessions: read %s: %v", e.Name(), err)
			continue
		}
		var s Session
		if err := json.Unmarshal(data, &s); err != nil {
			logx.Printf("sessions: decode %s: %v", e.Name(), err)
			// Left in place it would look like a chat that vanished for no reason,
			// at every start.
			kept := e.Name() + damagedSuffix
			if err := os.Rename(filepath.Join(m.dir, e.Name()), filepath.Join(m.dir, kept)); err != nil {
				logx.Printf("sessions: keep damaged %s: %v", e.Name(), err)
				kept = e.Name()
			}
			m.damaged = append(m.damaged, kept)
			continue
		}
		m.sessions[s.ID] = &s
	}
	return nil
}

// SetLastMessageModelRoute stores attribution without altering shared history.
func (m *Manager) SetLastMessageModelRoute(id, provider, model string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil || len(s.Messages) == 0 {
		return
	}
	last := &s.Messages[len(s.Messages)-1]
	if last.Role != "assistant" {
		return
	}
	last.RouteProvider = provider
	last.RouteModel = model
	if err := m.save(s); err != nil {
		logx.Printf("sessions: save model route %s: %v", id, err)
	}
}

// GetDatedHistoryForAPIForSession anchors older messages in the model view.
// Current-day rows rely on the fresh clock block; older prefixes belong to
// each message and survive truncation without moving to a different message.
// Stored/UI text is untouched; legacy HH:MM-only rows remain explicitly unknown.
func (m *Manager) GetDatedHistoryForAPIForSession(sessionID string, maxTokens, maxMessages int, reference ...time.Time) []map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[sessionID]
	if s == nil {
		return nil
	}
	msgs := s.Messages
	if maxTokens <= 0 && maxMessages >= 0 && len(msgs) > maxMessages {
		msgs = msgs[len(msgs)-maxMessages:]
	}
	now := time.Now()
	if len(reference) > 0 {
		now = reference[0]
	}
	contents := m.withFileTexts(s.ID, msgs, maxTokens)
	dated := make([]truncate.Message, len(msgs))
	for i, msg := range msgs {
		stamp := "unknown"
		if sent, err := time.Parse(time.RFC3339, msg.SentAt); err == nil {
			stamp = sent.Format(time.RFC3339)
		}
		content := contents[i]
		// The current day's date is already in the volatile clock block. Only
		// past/other-zone/unknown sources need an anchor; don't bloat each fresh
		// turn or continually invalidate long-history compaction caches.
		if sent, err := time.Parse(time.RFC3339, stamp); err != nil || sent.Format("2006-01-02 -07:00") != now.Format("2006-01-02 -07:00") {
			content = "[sent_at=" + stamp + "]\n" + content
		}
		dated[i] = truncate.Message{Role: msg.Role, Content: content}
	}
	if maxTokens > 0 {
		dated = truncate.TruncateMessages(dated, maxTokens)
	}
	out := make([]map[string]string, len(dated))
	for i, msg := range dated {
		out[i] = map[string]string{"role": msg.Role, "content": msg.Content}
	}
	return out
}
