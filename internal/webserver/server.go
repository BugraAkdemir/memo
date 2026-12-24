package webserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/logx"
	"memo/internal/sessions"
)

// AppBridge defines the interface that the main App must implement
// for the web server to call its methods.
type AppBridge interface {
	SendMessage(userMsg string) string
	SendMessageWithImage(userMsg string, imagePath string) string
	SendMessageWithFile(userMsg string, filePath string) string
	NewChat() string
	WebListChats() interface{}
	SwitchChat(id string) error
	DeleteChat(id string) error
	RenameChat(id, title string) error
	UpdateMessage(index int, content string) error
	DeleteMessage(index int) error
	AppendMessage(role, content string) error
	WebGetActiveMessages() interface{}
	GetActiveChatID() string
	WebCheckConnection() interface{}
	GetMemoryCount() int
	GetIncognito() bool
	ToggleIncognito(enabled bool)
	TranscribeAudio(audioData []byte) (string, error)

	// Client tracking (see internal/app/clients.go) — lets a backend spawned
	// on demand for a terminal session know when the last attached CLI/GUI
	// client has gone, so it can shut itself down instead of staying tied
	// to whichever process happened to start it.
	RegisterClient() string
	HeartbeatClient(clientID string) error
	UnregisterClient(clientID string)
}

type Server struct {
	mu          sync.Mutex
	srv         *http.Server
	bridge      AppBridge
	fullBridge  FullBridge
	assets      fs.FS
	running     bool
	port        int
	listenAddr  string
	stopCleaner chan struct{}
	devices     otherDevices
	listener    net.Listener
	localKey    string   // see RequireLocalKey
	patterns    []string // what the server answers to
}

func New(bridge AppBridge) *Server {
	// fs.Sub can only fail if "webapp" isn't a valid subtree of the embedded
	// FS — a build-time mistake (a typo in the //go:embed directive or a
	// missing file), not a runtime condition, so panicking here rather than
	// threading an error through New()'s (currently error-free) signature
	// is the right failure mode.
	webAssets, err := fs.Sub(webAppFS, "webapp")
	if err != nil {
		panic(fmt.Sprintf("webserver: embedded web app assets: %v", err))
	}
	s := &Server{
		bridge: bridge,
		assets: webAssets,
	}
	if fb, ok := bridge.(FullBridge); ok {
		s.fullBridge = fb
	}
	return s
}

func (s *Server) Start(port int) error {
	return s.StartHTTPWithAddr(port, "127.0.0.1")
}

// StartHTTP starts a plain HTTP server (no TLS) for local Flutter desktop communication.
func (s *Server) StartHTTP(port int) error {
	return s.StartHTTPWithAddr(port, "127.0.0.1")
}

// StartHTTPWithAddr starts HTTP server on the given address and port.
// addr: "127.0.0.1" for local-only, "0.0.0.0" for LAN access.
func (s *Server) StartHTTPWithAddr(port int, addr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		return fmt.Errorf("server already running on port %d", s.port)
	}

	mux := &recordingMux{ServeMux: http.NewServeMux()}

	// route registers handler at pattern (e.g. "/api/foo") and, if pattern
	// starts with "/api/", also under an "/api/v1/" alias (e.g.
	// "/api/v1/foo") — the actual API versioning strategy TD-2
	// (BUG_REPORT.md) asked for. /api/ itself keeps meaning "whatever the
	// latest stable version is" and every existing client (Flutter desktop,
	// mobile, the Go CLI) keeps working completely unchanged; new clients,
	// or a client that wants to pin against breaking changes, can start
	// using /api/v1/ today. A future breaking change gets its own
	// /api/v2/... routes registered the same way, with /api/ (unversioned)
	// re-pointed at v2's handlers and /api/v1/ kept serving the old
	// behavior for as long as it's supported.
	route := func(pattern string, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, handler)
		if rest, ok := strings.CutPrefix(pattern, "/api/"); ok {
			mux.HandleFunc("/api/v1/"+rest, handler)
		}
	}

	// API endpoints (original)
	route("/api/send", s.handleSend)
	route("/api/chats", s.handleChats)
	route("/api/chats/new", s.handleNewChat)
	route("/api/chats/switch", s.handleSwitchChat)
	route("/api/chats/delete", s.handleDeleteChat)
	route("/api/chats/rename", s.handleRenameChat)
	route("/api/chats/active", s.handleActiveChat)
	route("/api/chats/streaming", s.handleStreamingChats)
	// Stopping has the same access as sending (ungated), reading the state the
	// same as the list above.
	route("/api/chats/stop", s.handleStopChat)
	route("/api/chats/turn", s.handleChatTurn)
	// Pinning has the same access as renaming (ungated), searching the same as
	// listing the chats and reading them.
	route("/api/chats/pin", s.handlePinChat)
	route("/api/chats/search", s.handleSearchChats)
	route("/api/context", s.handleContext)
	route("/api/messages", s.handleMessages)
	route("/api/messages/update", s.handleUpdateMessage)
	route("/api/messages/delete", s.handleDeleteMessage)
	// Live Mode writes down what was said in it. Anybody else who could write
	// here would put words in Memo's mouth, and into its memory.
	route("/api/messages/append", s.requirePermission(s.handleAppendMessage, hasAgentPerm))
	// Cutting a chat back has the same access as deleting its messages (ungated).
	// What the memories of an answer say is memory content: strict, see below.
	route("/api/messages/truncate", s.handleTruncateMessages)
	route("/api/messages/memories", s.requirePermissionStrict(s.handleMessageMemories, hasMemoryPerm))
	route("/api/status", s.handleStatus)
	route("/api/incognito", s.handleIncognito)
	route("/api/onboarding", s.handleOnboarding)
	route("/api/transcribe", s.handleTranscribe)
	route("/api/whisper/enabled", s.adminWrites(s.handleWhisperEnabled))
	// Read-only and without secrets: shown next to the switch.
	route("/api/whisper/status", s.handleWhisperStatus)
	route("/api/send_file", s.handleSendFile)
	route("/api/send_file/stream", s.handleSendFileStream)

	// Flutter-specific endpoints
	route("/api/send/stream", s.handleSendStream)
	// How Memo behaves and which language the backend speaks is one setting
	// for everybody who uses this Memo, so only an admin changes it. What the
	// owner wrote there is about the owner: read by an admin only as well.
	route("/api/system-prompt", s.adminOnly(s.handleSystemPrompt))
	route("/api/system-prompt/reset", s.adminOnly(s.handleResetSystemPrompt))
	route("/api/system-prompt/ui-language", s.adminWrites(s.handleUILanguage))
	route("/api/config/key", s.adminOnly(s.handleConfigKey))
	route("/api/system-prompt/minimal-mode", s.adminWrites(s.handleMinimalMode))
	route("/api/system-prompt/minimal-mode/overrides", s.adminWrites(s.handleMinimalModeOverrides))
	route("/api/incognito-prompt", s.adminOnly(s.handleIncognitoPrompt))
	route("/api/code-mode/prompt", s.adminOnly(s.handleCodeSubModePrompt))
	route("/api/code-mode/prompt/reset", s.adminOnly(s.handleResetCodeSubModePrompt))
	// Memory permission (Faz 5.1.1, yapacam.md): strict-gated (reads
	// included, not just writes — the point of denying it is that a
	// restricted account can't see memory *content* at all) on every
	// content-bearing endpoint below. Reading /api/memory/enabled stays
	// open: EngineStrip polls it on every chat screen (app_shell.dart), so
	// refusing it would break plain chat for a restricted account instead of
	// just the tab this permission is meant to hide. Changing it switches
	// memory for everybody and needs the permission, like
	// /api/memory/settings and /api/memory/dream/settings: toggles, not
	// content, hence the lenient (mutations-only) gate.
	route("/api/memory/files", s.requirePermissionStrict(s.handleMemoryFiles, hasMemoryPerm))
	route("/api/memory/clear", s.requirePermissionStrict(s.handleMemoryClear, hasMemoryPerm))
	route("/api/memory/settings", s.requirePermission(s.handleMemorySettings, hasMemoryPerm))
	route("/api/memory/enabled", s.requirePermission(s.handleMemoryEnabled, hasMemoryPerm))
	route("/api/memory/dream/settings", s.requirePermission(s.handleMemoryDreamSettings, hasMemoryPerm))
	route("/api/memory/dream/run", s.requirePermissionStrict(s.handleMemoryDreamRun, hasMemoryPerm))
	route("/api/memory/dream/runs", s.requirePermissionStrict(s.handleMemoryDreamRuns, hasMemoryPerm))
	route("/api/memory/dream/undo", s.requirePermissionStrict(s.handleMemoryDreamUndo, hasMemoryPerm))
	route("/api/memory/debug-search", s.requirePermissionStrict(s.handleMemoryDebugSearch, hasMemoryPerm))
	route("/api/memory/known-facts", s.requirePermissionStrict(s.handleMemoryKnownFacts, hasMemoryPerm))
	route("/api/memory/conversation", s.requirePermissionStrict(s.handleMemoryConversation, hasMemoryPerm))
	route("/api/memory/delete-by-ids", s.requirePermissionStrict(s.handleMemoryDeleteByIDs, hasMemoryPerm))
	route("/api/memory/forget/search", s.requirePermissionStrict(s.handleMemoryForgetSearch, hasMemoryPerm))
	route("/api/memory/deleted", s.requirePermissionStrict(s.handleMemoryDeleted, hasMemoryPerm))
	route("/api/memory/deleted/restore", s.requirePermissionStrict(s.handleMemoryRestore, hasMemoryPerm))
	route("/api/memory/deleted/purge", s.requirePermissionStrict(s.handleMemoryPurge, hasMemoryPerm))
	route("/api/memory/pinned/update", s.requirePermissionStrict(s.handleMemoryPinnedUpdate, hasMemoryPerm))
	route("/api/memory/from-chat", s.requirePermissionStrict(s.handleMemoryFromChat, hasMemoryPerm))
	route("/api/memory/learned", s.requirePermissionStrict(s.handleMemoryLearned, hasMemoryPerm))
	route("/api/memory/learned/undo", s.requirePermissionStrict(s.handleMemoryLearnedUndo, hasMemoryPerm))
	route("/api/memory/explicit/save", s.requirePermissionStrict(s.handleMemoryExplicitSave, hasMemoryPerm))
	route("/api/memory/explicit/delete", s.requirePermissionStrict(s.handleMemoryExplicitDelete, hasMemoryPerm))
	route("/api/memory/import-text", s.requirePermissionStrict(s.handleMemoryImportText, hasMemoryPerm))
	route("/api/tts/synthesize", s.handleTTSSynthesize)
	route("/api/tts/filler", s.handleTTSFiller)
	route("/api/memory/insight", s.requirePermissionStrict(s.handleMemoryInsight, hasMemoryPerm))
	// Swarm (Memo Swarm — multi-machine llama.cpp RPC; Beta-gated in App).
	// workers/add is the one a joining machine calls without an account: the
	// room id and secret it brings are the check (isSwarmWorkerAddPath).
	route("/api/swarm/status", s.handleSwarmStatus)
	route("/api/swarm/host/create", s.adminOnly(s.handleSwarmHostCreate))
	route("/api/swarm/host/workers/add", s.handleSwarmAddWorker)
	route("/api/swarm/host/workers/remove", s.adminOnly(s.handleSwarmRemoveWorker))
	route("/api/swarm/host/workers/reorder", s.adminOnly(s.handleSwarmReorderWorkers))
	route("/api/swarm/host/workers/share", s.adminOnly(s.handleSwarmSetShare))
	route("/api/swarm/host/start", s.adminOnly(s.handleSwarmStart))
	route("/api/swarm/host/stop", s.adminOnly(s.handleSwarmStop))
	route("/api/swarm/host/close", s.adminOnly(s.handleSwarmClose))
	route("/api/swarm/join", s.adminOnly(s.handleSwarmJoin))
	route("/api/swarm/leave", s.adminOnly(s.handleSwarmLeave))
	route("/api/memory/export", s.requirePermissionStrict(s.handleMemoryExport, hasMemoryPerm))
	route("/api/memory/import", s.requirePermissionStrict(s.handleMemoryImport, hasMemoryPerm))
	route("/api/memory/stats", s.requirePermissionStrict(s.handleMemoryStats, hasMemoryPerm))
	route("/api/memory/search", s.requirePermissionStrict(s.handleMemoryFilteredSearch, hasMemoryPerm))
	route("/api/stats/usage", s.handleUsageStats)
	route("/api/version", s.handleVersion)
	route("/api/version/check", s.handleVersionCheck)
	// In-app update. Reading what is available and how far an update got is
	// ambient (the update dialog polls it); STARTING one replaces the program,
	// so it is admin-only like the other actions that change the install.
	route("/api/update/check", s.handleUpdateCheck)
	route("/api/update/status", s.handleUpdateStatus)
	route("/api/update/apply", s.adminOnly(s.handleUpdateApply))
	// Optional anonymous daily summary (docs/TELEMETRY.md). Reading the status and
	// the preview is ambient (like /api/stats/usage); answering, resetting the id
	// and deleting the server-side data change the whole install: admin-only.
	route("/api/telemetry/status", s.handleTelemetryStatus)
	route("/api/telemetry/preview", s.handleTelemetryPreview)
	route("/api/telemetry/consent", s.adminOnly(s.handleTelemetryConsent))
	route("/api/telemetry/reset-id", s.adminOnly(s.handleTelemetryResetID))
	route("/api/telemetry/delete", s.adminOnly(s.handleTelemetryDelete))
	// "Only on this computer": the chat's privacy badge reads it for everybody,
	// only an admin turns it.
	route("/api/privacy/only-this-computer", s.adminWrites(s.handleOnlyThisComputer))
	route("/api/image", s.handleImage)
	route("/api/chat/export", s.handleExportChat)
	route("/api/chat/title", s.handleGenerateTitle)
	// Models permission (Faz 5.1.1, yapacam.md): lenient-gated (GET/HEAD
	// always pass — see requirePermission's own doc comment) on every
	// action that actually changes something, DELETE on /api/models/local
	// (removes a model file) included. Pure status/browse endpoints
	// (status/embedding-status/gpu/search/files/download-progress)
	// are left ungated even for POST-shaped browsing like search, since
	// they don't change server state and are also the kind of thing an
	// ambient status strip can poll.
	route("/api/models/local", s.requirePermission(s.handleLocalModels, hasModelsPerm))
	route("/api/models/import", s.requirePermission(s.handleModelImport, hasModelsPerm))
	route("/api/models/start", s.requirePermission(s.handleModelStart, hasModelsPerm))
	route("/api/models/stop", s.requirePermission(s.handleModelStop, hasModelsPerm))
	route("/api/models/status", s.handleModelStatus)
	route("/api/models/embedding/start", s.requirePermission(s.handleEmbeddingStart, hasModelsPerm))
	route("/api/models/embedding/stop", s.requirePermission(s.handleEmbeddingStop, hasModelsPerm))
	route("/api/models/embedding/status", s.handleEmbeddingStatus)
	route("/api/gpu", s.handleGPU)
	route("/api/models/search", s.handleModelSearch)
	route("/api/models/files", s.handleModelFiles)
	route("/api/models/download", s.requirePermission(s.handleModelDownload, hasModelsPerm))
	route("/api/models/download/progress", s.handleDownloadProgress)
	route("/api/models/download/cancel", s.requirePermission(s.handleDownloadCancel, hasModelsPerm))
	route("/api/models/llama/check", s.handleLlamaCheck)
	route("/api/models/llama/install", s.requirePermission(s.handleLlamaInstall, hasModelsPerm))
	route("/api/models/llama/install/status", s.requirePermission(s.handleLlamaInstallStatus, hasModelsPerm))
	route("/api/models/llama/skip", s.requirePermission(s.handleLlamaSkip, hasModelsPerm))
	route("/api/models/config", s.requirePermission(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			s.handleLlamaConfigGet(w, r)
		} else if r.Method == http.MethodPut {
			s.handleLlamaConfigUpdate(w, r)
		} else {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		}
	}, hasModelsPerm))
	route("/api/remote-access", s.handleRemoteAccess)
	route("/api/remote-access/devices", s.handleRemoteDevices)
	route("/api/remote-access/devices/{id}", s.handleRemoteDeviceByID)
	route("/api/auth/login", s.handleRemoteLogin)

	// Multi-account / role model (Faz 5.1, yapacam.md)
	route("/api/setup/status", s.handleSetupStatus)
	route("/api/setup/create-admin", s.handleSetupCreateAdmin)
	route("/api/setup/create-device", s.handleSetupCreateDevice)
	route("/api/setup/decline", s.handleSetupDecline)
	route("/api/accounts", s.handleAccounts)
	route("/api/accounts/{id}", s.handleAccountByID)
	route("/api/accounts/{id}/password", s.handleAccountByID)
	route("/api/accounts/{id}/permissions", s.handleAccountPermissions)
	route("/api/cli/status", s.handleCLIStatus)
	route("/api/cli/running", s.handleCLIRunning)
	route("/api/cli/commands", s.handleCLICommands)
	// requirePermissionStrict (not requirePermission — reads must be gated
	// too, same reasoning as memory): both handlers walk whatever path/root
	// the caller supplies with no boundary check, so without this a
	// restricted "user"-role remote account could browse or search any
	// absolute path on the server (e.g. /etc, ~/.ssh), not just its own
	// chat/agent working directory. Gated on Models because that's the
	// existing permission that already implies "may point the backend at
	// an arbitrary local path" (importing a local model file via
	// my_models_tab.dart's own ServerFileBrowserDialog use). Fails open for
	// admin/local-desktop sessions and any pre-Faz-5.1.1 install — see
	// callerHasPermission's doc comment.
	route("/api/files/mentions", s.requirePermissionStrict(s.handleFileMentions, hasModelsPerm))
	route("/api/files/browse", s.requirePermissionStrict(s.handleFileBrowse, hasModelsPerm))
	// Same gate as browse: creating a folder is a write at an arbitrary path
	// the caller names, so it must not be open to an account that may not
	// even look at the disk. Models is the narrowest permission that already
	// implies "may point the backend at an arbitrary local path".
	route("/api/files/mkdir", s.requirePermissionStrict(s.handleFileMkdir, hasModelsPerm))
	route("/api/files/outbox/{token}", s.handleOutboxDownload)
	// A chat bound to a command-line agent, and Code Mode, run programs and
	// edit files on this computer: the same permission as agent chats.
	route("/api/chats/cli-provider", s.requirePermission(s.handleChatCLIProvider, hasAgentPerm))
	route("/api/chats/cli-workdir", s.requirePermission(s.handleChatCLIWorkdir, hasAgentPerm))
	route("/api/chats/cli-model", s.requirePermission(s.handleChatCLIModel, hasAgentPerm))
	route("/api/chats/code-mode", s.requirePermission(s.handleChatCodeMode, hasAgentPerm))
	route("/api/chats/code-submode", s.requirePermission(s.handleChatCodeSubMode, hasAgentPerm))
	route("/api/cli/model-options", s.handleCLIModelOptions)
	route("/api/send/cli-stream", s.requirePermission(s.handleSendCLIStream, hasAgentPerm))
	route("/api/sync/settings", s.adminWrites(s.handleSyncSettings))
	route("/api/sync/auth", s.adminOnly(s.handleSyncAuth))
	route("/api/sync/account", s.adminOnly(s.handleSyncAccount))
	route("/api/sync/trigger", s.adminOnly(s.handleSyncTrigger))
	route("/api/sync/pull", s.adminOnly(s.handleSyncPull))
	route("/api/sync/now", s.adminOnly(s.handleSyncNow))
	route("/api/sync/disconnect", s.adminOnly(s.handleSyncDisconnect))
	route("/api/sync/status", s.adminOnly(s.handleSyncStatus))
	// Who wrote a mail and about what, titles of events, Memo's suggestions.
	route("/api/events", s.adminOnly(s.handleEvents))
	// Trouble with the settings file or the chat files. Everybody who can chat may
	// read it; dismissing is written to the settings: admin-only.
	route("/api/notices", s.handleNotices)
	route("/api/notices/dismiss", s.adminOnly(s.handleDismissNotice))

	// Shutdown via HTTP
	route("/api/shutdown", s.adminOnly(s.handleShutdown))

	// Client tracking (auto-shutdown when no CLI/GUI clients remain)
	route("/api/clients/register", s.handleClientRegister)
	route("/api/clients/heartbeat", s.handleClientHeartbeat)
	route("/api/clients/unregister", s.handleClientUnregister)

	// Provider management — Models permission (Faz 5.1.1, yapacam.md),
	// lenient-gated (GET, e.g. reading the active provider for the chat
	// header, always passes).
	route("/api/providers", s.requirePermission(s.handleProviders, hasModelsPerm))
	route("/api/providers/test", s.requirePermission(s.handleProviderTest, hasModelsPerm))
	// Asks an address that the caller names, as tts/providers/test does. That
	// request comes from this computer, where Memo's own API takes everybody for
	// the owner: an account without any permission could empty the memory with it.
	route("/api/providers/models", s.requirePermission(s.handleProviderModels, hasModelsPerm))
	// Strict (GET too): listing models spends the provider's STORED key.
	route("/api/providers/model", s.requirePermissionStrict(s.handleProviderModel, hasModelsPerm))
	route("/api/providers/active", s.requirePermission(s.handleActiveProvider, hasModelsPerm))
	route("/api/providers/effort-levels", s.requirePermission(s.handleProviderEffortLevels, hasModelsPerm))

	// TTS provider management (Faz 2). Changing a provider, a voice or the Live
	// Mode engine is like changing the chat model: Models permission. The
	// lists stay readable (keys masked), and models/voices only use the key the
	// caller sends.
	route("/api/tts/providers", s.requirePermission(s.handleTTSProviders, hasModelsPerm))
	route("/api/tts/providers/test", s.requirePermission(s.handleTTSProviderTest, hasModelsPerm))
	route("/api/tts/providers/models", s.handleTTSProviderModels)
	route("/api/tts/providers/voices", s.handleTTSProviderVoices)

	// STT provider management (Live Mode v2, see PLAN_live_mode_v2.md §2)
	route("/api/stt/providers", s.requirePermission(s.handleSTTProviders, hasModelsPerm))

	// TTS local voice store (Faz 2.6)
	route("/api/tts/voices", s.requirePermission(s.handleTTSVoices, hasModelsPerm))
	route("/api/tts/voices/download", s.requirePermission(s.handleTTSVoiceDownload, hasModelsPerm))
	route("/api/tts/voices/select", s.requirePermission(s.handleTTSVoiceSelect, hasModelsPerm))

	// Live Mode v2 (see PLAN_live_mode_v2.md). A live session hands the
	// spoken request to the agent with all its tools, so it needs the agent
	// permission although opening the socket is a GET.
	route("/api/livemode/active", s.requirePermission(s.handleLiveModeActive, hasModelsPerm))
	route("/api/livemode/engines", s.requirePermission(s.handleLiveModeEngines, hasModelsPerm))
	route("/api/livemode/engines/models", s.handleLiveModeEngineModels)
	route("/api/livemode/session", s.requirePermissionStrict(s.handleLiveModeSession, hasAgentPerm))

	// OpenRouter
	route("/api/openrouter/connect", s.requirePermission(s.handleOpenRouterConnect, hasModelsPerm))
	route("/api/openrouter/models", s.handleOpenRouterModels)
	// Kilo Code AI Gateway (kilo.ai) model browser — no /connect endpoint
	// (Kilo is added/edited through the generic provider config form like
	// OpenCode Zen/Go, not OpenRouter's dedicated validate-and-save flow);
	// /models needs no permission gate for the same reason
	// /api/openrouter/models doesn't — a read-only catalog browse, and
	// Kilo's own endpoint needs no credential at all to answer it.
	route("/api/kilo/models", s.handleKiloModels)
	// OpenCode Zen's own rich (free-aware) model browser — same reasoning
	// as Kilo's above. Deliberately no OpenCode Go equivalent, see
	// handleOpenCodeZenModels' own doc comment for why.
	route("/api/opencode-zen/models", s.handleOpenCodeZenModels)
	route("/api/cline/models", s.handleClineModels)

	// Orchestra mode
	route("/api/orchestra/config", s.adminWrites(s.handleOrchestraConfig))

	// Proactive learning system. What it learned is the owner's day.
	route("/api/proactive/settings", s.adminWrites(s.handleProactiveSettings))
	route("/api/proactive/pending", s.adminOnly(s.handleProactivePending))
	route("/api/proactive/respond", s.adminOnly(s.handleProactiveRespond))
	route("/api/proactive/patterns", s.adminOnly(s.handleProactivePatterns))
	route("/api/proactive/patterns/forget", s.adminOnly(s.handleProactiveForget))
	route("/api/proactive/clear", s.adminOnly(s.handleProactiveClear))

	// Agent mode
	// Agent permission (Faz 5.1.1, yapacam.md), lenient-gated. That includes
	// /api/agent/permission (singular — the answer to a tool call that waits
	// for a yes): it used to be open, so an account that may only chat could
	// say yes to a command another person's agent asked about. An account
	// without the permission never gets such a question of its own, because
	// its turns run without the agent's tools (tools.AgentAllowed).
	route("/api/agent/chat", s.requirePermission(s.handleAgentChat, hasAgentPerm))
	// Empty chat <-> project (agent) chat; same permission as creating an agent chat.
	route("/api/chats/project", s.requirePermission(s.handleChatProject, hasAgentPerm))
	// Project folders (.memo/): status / setup / decline. Setup writes into the
	// user's project folder, so it needs the same permission as agent chats.
	route("/api/projects/status", s.requirePermission(s.handleProjectStatus, hasAgentPerm))
	route("/api/projects/setup", s.requirePermission(s.handleProjectSetup, hasAgentPerm))
	route("/api/projects/decline", s.requirePermission(s.handleProjectDecline, hasAgentPerm))
	route("/api/projects/permissions", s.requirePermission(s.handleProjectPermissions, hasAgentPerm))
	route("/api/projects/permissions/save", s.requirePermission(s.handleProjectPermissionsSave, hasAgentPerm))
	route("/api/projects/permissions/trust", s.requirePermission(s.handleProjectPermissionsTrust, hasAgentPerm))
	route("/api/agent/enabled", s.requirePermission(s.handleAgentEnabled, hasAgentPerm))
	route("/api/agent/on-demand-tools", s.requirePermission(s.handleAgentOnDemandTools, hasAgentPerm))
	route("/api/agent/turn-limit", s.requirePermission(s.handleAgentTurnLimit, hasAgentPerm))
	route("/api/agent/permission", s.requirePermission(s.handleAgentPermission, hasAgentPerm))
	route("/api/agent/permission/seen", s.requirePermission(s.handleAgentPermissionSeen, hasAgentPerm))
	// Strict: its GET names commands and files.
	route("/api/agent/permissions", s.requirePermissionStrict(s.handleAgentPermissions, hasAgentPerm))
	route("/api/agent/auto-permission", s.requirePermission(s.handleAgentAutoPermission, hasAgentPerm))
	// Strict: its GET names a file on this computer.
	route("/api/agent/undo", s.requirePermissionStrict(s.handleAgentUndo, hasAgentPerm))
	// Strict as well: its GET shows the content of files.
	route("/api/agent/changes", s.requirePermissionStrict(s.handleAgentChanges, hasAgentPerm))

	// Normal-chat sub-agents use the same agent permission as their parent.
	route("/api/subagents", s.requirePermission(s.handleChatSubAgents, hasAgentPerm))
	route("/api/subagents/settings", s.requirePermission(s.handleChatSubAgentSettings, hasAgentPerm))
	route("/api/subagents/", s.requirePermission(s.handleChatSubAgentByID, hasAgentPerm))

	// Task lists: Self-Driving runs tools without asking, so starting, changing
	// or steering a list needs the agent permission. Strict (GET too): a list
	// says what the owner has Memo do, a report what came of it.
	route("/api/tasklists", s.requirePermissionStrict(s.handleTaskLists, hasAgentPerm))
	route("/api/tasklists/", s.requirePermissionStrict(s.handleTaskListByID, hasAgentPerm))
	route("/api/taskloop/settings", s.requirePermissionStrict(s.handleTaskLoopSettings, hasAgentPerm))
	route("/api/tasks/running", s.requirePermissionStrict(s.handleTasksRunning, hasAgentPerm))
	route("/api/mascot/activity", s.handleMascotActivity)
	route("/api/tasks/events", s.requirePermissionStrict(s.handleTasksEvents, hasAgentPerm))
	route("/api/tasks/", s.requirePermission(s.handleTaskControlByID, hasAgentPerm))

	// WhatsApp
	// WhatsApp permission (Faz 5.1.1, yapacam.md), lenient-gated — except the
	// owner's conversations themselves: reading those needs it too.
	route("/api/whatsapp/status", s.handleWhatsAppStatus)
	route("/api/whatsapp/start", s.requirePermission(s.handleWhatsAppStart, hasWhatsAppPerm))
	route("/api/whatsapp/stop", s.requirePermission(s.handleWhatsAppStop, hasWhatsAppPerm))
	route("/api/whatsapp/logout", s.requirePermission(s.handleWhatsAppLogout, hasWhatsAppPerm))
	route("/api/whatsapp/send", s.requirePermission(s.handleWhatsAppSend, hasWhatsAppPerm))
	route("/api/whatsapp/search", s.requirePermissionStrict(s.handleWhatsAppSearch, hasWhatsAppPerm))
	route("/api/whatsapp/chats", s.requirePermissionStrict(s.handleWhatsAppChats, hasWhatsAppPerm))
	route("/api/whatsapp/messages", s.requirePermissionStrict(s.handleWhatsAppMessages, hasWhatsAppPerm))
	route("/api/whatsapp/avatar", s.requirePermissionStrict(s.handleWhatsAppAvatar, hasWhatsAppPerm)) // asks WhatsApp in the owner's name
	route("/api/websearch", s.adminWrites(s.handleWebSearchSettings))
	// Automatic image routing + the default image model. Changing it decides
	// which provider a picture request is sent to (and paid by), so it is an
	// admin write; reading it is ambient.
	route("/api/image/config", s.adminWrites(s.handleImageConfig))
	route("/api/browser", s.adminWrites(s.handleBrowserSettings))
	route("/api/browser/install", s.adminOnly(s.handleBrowserInstall))
	route("/api/browser/install/progress", s.handleBrowserInstallProgress)
	// Agent-gated: the interactive browser runs as the server's own OS
	// user on the server's own network, so an account denied agent (tool
	// execution) access must not be able to drive it directly either —
	// that would reach LAN hosts and this backend's own loopback-trusted
	// API (remoteAuthOK) on its behalf. Strict for the status (GET): it names
	// the page the agent has open.
	route("/api/browser/session/navigate", s.requirePermission(s.handleBrowserSessionNavigate, hasAgentPerm))
	route("/api/browser/session/click", s.requirePermission(s.handleBrowserSessionClick, hasAgentPerm))
	route("/api/browser/session/scroll", s.requirePermission(s.handleBrowserSessionScroll, hasAgentPerm))
	route("/api/browser/session/type", s.requirePermission(s.handleBrowserSessionType, hasAgentPerm))
	route("/api/browser/session/close", s.requirePermission(s.handleBrowserSessionClose, hasAgentPerm))
	route("/api/browser/session/status", s.requirePermissionStrict(s.handleBrowserSessionStatus, hasAgentPerm))
	route("/api/whatsapp/stats", s.handleWhatsAppStats)
	route("/api/whatsapp/chat-mode", s.requirePermission(s.handleWhatsAppChatMode, hasWhatsAppPerm))
	route("/api/whatsapp/chat-stream", s.requirePermission(s.handleWhatsAppChatStream, hasWhatsAppPerm))
	route("/api/whatsapp/self-chat-assistant", s.requirePermission(s.handleWhatsAppSelfChatAssistant, hasWhatsAppPerm))

	// Telegram
	// Telegram permission (Faz 5.1.1, yapacam.md), lenient-gated.
	route("/api/telegram/status", s.handleTelegramStatus)
	route("/api/telegram/connect", s.requirePermission(s.handleTelegramConnect, hasTelegramPerm))
	route("/api/telegram/reconnect", s.requirePermission(s.handleTelegramReconnect, hasTelegramPerm))
	route("/api/telegram/stop", s.requirePermission(s.handleTelegramStop, hasTelegramPerm))
	route("/api/telegram/disconnect", s.requirePermission(s.handleTelegramDisconnect, hasTelegramPerm))
	route("/api/telegram/pair", s.requirePermission(s.handleTelegramPair, hasTelegramPerm))
	route("/api/telegram/unlink", s.requirePermission(s.handleTelegramUnlink, hasTelegramPerm))

	// Mail subsystem
	route("/api/twin/events", s.adminOnly(s.handleTwinEvents))
	for _, op := range twinOperations {
		route("/api/twin/"+op, s.adminOnly(s.handleTwin))
	}
	route("/api/mail/accounts", s.adminOnly(s.handleMailAccounts))
	route("/api/mail/autodiscover", s.adminOnly(s.handleMailAutodiscover))
	route("/api/mail/oauth/start", s.adminOnly(s.handleMailOAuthStart))
	route("/api/mail/oauth/status", s.adminOnly(s.handleMailOAuthStatus))
	route("/api/mail/oauth/manual", s.adminOnly(s.handleMailOAuthManual))
	route("/api/mail/accounts/password", s.adminOnly(s.handleMailPasswordConnect))
	route("/api/mail/inbox", s.adminOnly(s.handleMailInbox))
	route("/api/mail/message", s.adminOnly(s.handleMailMessage))
	route("/api/mail/attachment", s.adminOnly(s.handleMailAttachment))
	route("/api/mail/search", s.adminOnly(s.handleMailSearch))
	route("/api/mail/send", s.adminOnly(s.handleMailSend))
	route("/api/mail/draft", s.adminOnly(s.handleMailDraft))
	route("/api/mail/sync", s.adminOnly(s.handleMailSync))
	route("/api/mail/stats", s.handleMailStats)
	route("/api/mail/security/check", s.adminOnly(s.handleMailSecurityCheck))
	route("/api/mail/settings", s.adminWrites(s.handleMailSettings))
	// Whether an AI model may read what others write to the owner (WhatsApp, mail).
	route("/api/message-reading", s.adminOnly(s.handleMessageReading))
	// Stops everything Memo does by itself. Every client shows that it is on.
	route("/api/pause", s.adminWrites(s.handlePause))

	route("/api/export", s.adminOnly(s.handleExport))

	// Skills: installing or removing one changes it for everybody. Which of the
	// installed ones a chat uses (skills/active) is part of chatting.
	route("/api/skills/list", s.handleListSkills)
	route("/api/skills/install", s.adminOnly(s.handleInstallSkill))
	route("/api/skills/remove/{name}", s.adminOnly(s.handleRemoveSkill))
	route("/api/skills/get/{name}", s.handleGetSkill)
	route("/api/skills/active", s.handleSetActiveSkills)
	route("/api/skills/active-list", s.handleGetActiveSkills)
	route("/api/import", s.adminOnly(s.handleImport))
	route("/api/backups", s.adminOnly(s.handleBackups))
	route("/api/backups/restore", s.adminOnly(s.handleBackupRestore))
	route("/api/wipe", s.adminOnly(s.handleWipe))
	route("/api/cli/remove", s.adminOnly(s.handleCLIRemove))
	route("/api/cli/reinstall", s.adminOnly(s.handleCLIReinstall))
	route("/api/uninstall", s.adminOnly(s.handleUninstall))

	// Calendar
	// Calendar permission (Faz 5.1.1, yapacam.md). Strict (GET too): an event,
	// also in a reminder, is the title of a private appointment.
	route("/api/calendar/reminders", s.requirePermissionStrict(s.handleCalendarReminders, hasCalendarPerm))
	route("/api/calendar/reminders/", s.requirePermissionStrict(s.handleCalendarReminders, hasCalendarPerm))
	route("/api/calendar/events", s.requirePermissionStrict(s.handleCalendarEvents, hasCalendarPerm))
	route("/api/calendar/changes", s.requirePermissionStrict(s.handleCalendarChanges, hasCalendarPerm))
	route("/api/calendar/events/", s.requirePermissionStrict(s.handleCalendarEvent, hasCalendarPerm))
	route("/api/calendar/settings", s.requirePermissionStrict(s.handleCalendarSettings, hasCalendarPerm))
	// Strict (GET too): a suggestion names who wrote what in a private message.
	route("/api/calendar/notices", s.requirePermissionStrict(s.handleCalendarNotices, hasCalendarPerm))
	route("/api/calendar/notices/", s.requirePermissionStrict(s.handleCalendarNotices, hasCalendarPerm))
	route("/api/calendar/draft", s.requirePermission(s.handleCalendarDraft, hasCalendarPerm))
	// Strict (GET too): the file is the whole calendar.
	route("/api/calendar/export.ics", s.requirePermissionStrict(s.handleCalendarExport, hasCalendarPerm))
	route("/api/calendar/import", s.requirePermission(s.handleCalendarImport, hasCalendarPerm))

	// Learning settings
	route("/api/learning/settings", s.adminWrites(s.handleLearningSettings))

	// Routines (scheduled automations)
	// Routines permission (Faz 5.1.1, yapacam.md). Strict (GET too): a routine
	// carries its last result, which can be the summary of a private chat.
	route("/api/routines", s.requirePermissionStrict(s.handleRoutines, hasRoutinesPerm))
	route("/api/routines/parse", s.requirePermission(s.handleParseRoutine, hasRoutinesPerm))
	route("/api/routines/channels", s.requirePermissionStrict(s.handleRoutineChannels, hasRoutinesPerm))
	route("/api/routines/notices", s.requirePermissionStrict(s.handleRoutineNotices, hasRoutinesPerm))
	route("/api/routines/", s.requirePermissionStrict(s.handleRoutine, hasRoutinesPerm))
	route("/api/routines/sync-offset", s.requirePermission(s.handleRoutinesSyncOffset, hasRoutinesPerm))

	// Dev gateway (Settings > Developer): local Anthropic/OpenAI-compatible
	// API surface. /v1/messages and /v1/chat/completions (and /v1/models) are
	// NOT under /api/ — they must match Anthropic's and OpenAI's real paths
	// exactly so pointing a client's ANTHROPIC_BASE_URL/OPENAI_BASE_URL at
	// Memo works unmodified.
	route("/api/dev-gateway/config", s.adminWrites(s.handleDevGatewayConfig))
	route("/api/dev-gateway/token/rotate", s.adminOnly(s.handleDevGatewayRotateToken))
	route("/api/dev-gateway/models", s.handleDevGatewayModels)
	route("/api/dev-gateway/logs", s.adminOnly(s.handleDevGatewayLogs))
	route("/api/dev-gateway/claude-code-cli", s.adminWrites(s.handleClaudeCodeCLIConnection))
	// Reading needs the Models permission: it names the accounts signed in to.
	route("/api/subscriptions", s.adminWrites(s.requirePermissionStrict(s.handleSubscriptions, hasModelsPerm)))
	route("/api/webchat", s.adminWrites(s.handleWebChat))
	mux.HandleFunc("/v1/messages", s.handleAnthropicMessages)
	mux.HandleFunc("/v1/chat/completions", s.handleOpenAIChatCompletions)
	mux.HandleFunc("/v1/models", s.handleOpenAIModels)

	// MCP server (docs/plans/PLAN_mcp_server.md): other agents use Memo's
	// tools through /mcp with their own client token. Managing clients
	// hands out credentials, so it is admin-only, like the gateway token.
	mux.HandleFunc("/mcp", s.handleMCP)
	route("/api/mcp/config", s.adminWrites(s.handleMCPConfig))
	route("/api/mcp/clients", s.adminOnly(s.handleMCPClients))
	route("/api/mcp/clients/", s.adminOnly(s.handleMCPClient))
	// Connecting an agent edits its configuration on this computer: admin
	// only, and the handlers refuse a caller from another device.
	route("/api/mcp/agents", s.adminOnly(s.handleMCPAgents))
	route("/api/mcp/agents/", s.adminOnly(s.handleMCPAgent))
	route("/api/mcp/check", s.adminOnly(s.handleMCPCheck))
	// Approving an MCP action (send mail, message) is the user's answer,
	// so only an admin session — the desktop app — may give it.
	route("/api/mcp/approvals", s.adminOnly(s.handleMCPApprovals))
	route("/api/mcp/approvals/", s.adminOnly(s.handleMCPApproval))
	// Memory notes (internal/app/memory_notes.go): the pinned memory as
	// Markdown notes; vault linking touches the user's files, so admin only.
	route("/api/memory/notes", s.adminOnly(s.handleMemoryNotes))
	route("/api/memory/notes/sync", s.adminOnly(s.handleMemoryNotesSync))
	route("/api/memory/notes/vault", s.adminOnly(s.handleMemoryNotesVault))

	// Mood
	route("/api/mood/score", s.handleMoodScore)
	route("/api/mood/settings", s.adminWrites(s.handleMoodSettings))
	route("/api/mood/self-interest", s.adminWrites(s.handleSelfInterestSettings))
	route("/api/mood/system-management", s.adminWrites(s.handleSystemManagementSettings))

	// Hale: the system service and its health reports
	route("/api/os/doctor/event", s.adminOnly(s.handleOSDoctorEvent))
	route("/api/os/status", s.handleOSStatus)

	// Minimal browser client (index.html/app.js/style.css) — a catch-all,
	// lowest-priority route: Go's ServeMux always prefers the more specific
	// "/api/..." registrations above over this "/", so it can never shadow
	// an API endpoint no matter the registration order.
	mux.Handle("/", http.HandlerFunc(s.handleWebUIAssets))

	if s.stopCleaner != nil {
		close(s.stopCleaner)
	}
	s.stopCleaner = make(chan struct{})
	s.patterns = mux.patterns
	handler := s.localKeyMiddleware(limitBodyMiddleware(rateLimitMiddleware(s.stopCleaner, s.corsMiddleware(s.remoteAuthMiddleware(mux))), 50<<20)) // 50 MB body limit
	s.srv = &http.Server{
		Addr:    fmt.Sprintf("%s:%d", addr, port),
		Handler: handler,
	}
	s.srv.ConnContext = withConn
	s.port = port
	s.listenAddr = addr

	ln, err := net.Listen("tcp", s.srv.Addr)
	if err != nil {
		return fmt.Errorf("cannot listen on port %d: %w", port, err)
	}
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.port = tcpAddr.Port
	}

	s.listener = ln
	s.running = true
	var addrLog = addr
	if addr == "0.0.0.0" {
		addrLog = "0.0.0.0 (LAN accessible)"
	}
	// Captured as a local rather than read from s.srv inside the goroutine
	// below: a rapid Stop()+StartHTTPWithAddr() rebind (e.g.
	// ensureTailscaleWebServerBind, SetRemoteAccess) reassigns the field
	// for the new server while this goroutine — spawned by the *previous*
	// call — may still be at these very first lines, unsynchronized reads
	// of the struct field would then race the new call's writes (caught
	// live by go test -race once a test actually exercised back-to-back
	// Stop+Start).
	srv := s.srv
	var localIPs []string
	if addr == "0.0.0.0" {
		localIPs = lanIPs()
		s.devices.mu.Lock()
		s.devices.refuse = false
		s.devices.mu.Unlock()
	}
	go func() {
		defer logx.Recover("webserver.Server/HTTP serve")
		logx.Info("Flutter API server (HTTP) started", "addr", fmt.Sprintf("http://%s:%d", addrLog, port))
		for _, ip := range localIPs {
			logx.Info("LAN address available", "ip", ip, "port", port)
		}
		if err := srv.Serve(deviceListener{ln, &s.devices}); err != nil && err != http.ErrServerClosed {
			logx.Error("Flutter server error", "err", err)
		}
		s.mu.Lock()
		if s.srv == srv { // else a new one took its place and is running
			s.running = false
		}
		s.mu.Unlock()
	}()

	return nil
}

func (s *Server) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.running || s.srv == nil {
		return nil
	}

	logx.Info("Stopping server...")
	srv, ln := s.srv, s.listener
	s.running = false
	if s.stopCleaner != nil {
		close(s.stopCleaner)
		s.stopCleaner = nil
	}
	// Unlock before blocking Shutdown so Serve's exit path can take s.mu.
	s.mu.Unlock()
	// Wait for Shutdown so the port is free before a follow-up
	// StartHTTPWithAddr (e.g. SetRemoteAccess rebind for Swarm LAN). Fire-
	// and-forget Shutdown raced Listen and caused intermittent "address
	// already in use" on create-room.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logx.Printf("server shutdown: %v", err)
	}
	// Shutdown knows the listener only once Serve has it. Stopped right after the
	// start, the port stayed taken and the next start failed: no server at all.
	_ = ln.Close()
	s.mu.Lock()
	return nil
}

func (s *Server) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Server) GetPort() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

func (s *Server) GetAddresses() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listenAddr == "127.0.0.1" {
		return []string{fmt.Sprintf("http://127.0.0.1:%d", s.port)}
	}
	// Asked for anew: Memo may be listening since before the Wi-Fi was there, and
	// a laptop takes it along into other networks.
	var addrs []string
	for _, ip := range lanIPs() {
		addrs = append(addrs, fmt.Sprintf("http://%s:%d", ip, s.port))
	}
	return addrs
}

func (s *Server) GetListenAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listenAddr
}

func (s *Server) SetListenAddr(addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listenAddr = addr
}

// ─── Handlers ───────────────────────────────────────────────────

// handleWebUIAssets serves the embedded web app (webAppFS — the same
// Flutter app as the desktop build, compiled for web, see webapp.go) for
// a bare "/" and every asset path under it, with Cache-Control: no-store
// on every response. Plain http.FileServer sends no caching headers at
// all by default, so a browser that already had this page open (or just
// visited it before) can silently keep serving its own cached copy
// indefinitely, never even asking the server again, long after a
// `memo service update`/binary swap actually shipped new ones. Found
// live, against the previous hand-rolled webui this replaced: a user
// re-ran the install script, CI confirmed the new build was genuinely
// running, and they still saw the old page until a hard refresh — the
// server was serving the new files correctly the whole time, the browser
// just never asked. Flutter's own flutter_service_worker.js does real
// content-hash-based caching for the app's assets, but that mechanism
// itself depends on the browser actually re-fetching index.html/
// flutter_bootstrap.js to learn a new version exists — no-store here
// guarantees that entry point is never the thing silently going stale.
func (s *Server) handleWebUIAssets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/" {
		if _, err := fs.Stat(s.assets, "flutter_bootstrap.js"); err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, webAppMissingPage)
			return
		}
	}
	http.FileServer(http.FS(s.assets)).ServeHTTP(w, r)
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Message string `json:"message"`
		ChatID  string `json:"chat_id"` // optional, see handleSendStream
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		http.Error(w, "message is empty", http.StatusBadRequest) // see handleSendStream
		return
	}
	if !s.memoryCommandAllowed(r, req.Message) {
		http.Error(w, "forbidden: missing permission", http.StatusForbidden)
		return
	}
	var reply string
	if s.fullBridge != nil {
		ctx, private, finish := s.beginChatTurn(r, req.ChatID)
		defer finish()
		if req.ChatID != "" && !private {
			reply = collectChatReply(s.fullBridge.SendMessageStreamTo(ctx, req.ChatID, req.Message))
		} else {
			reply = collectChatReply(s.fullBridge.SendMessageStream(ctx, req.Message))
		}
	} else {
		reply = s.bridge.SendMessage(req.Message)
	}
	writeJSON(w, map[string]string{"reply": reply})
}

// imageDataSender is implemented by bridges that can take a picture from memory
// (App does); a bridge that cannot is given a temp file as before.
type imageDataSender interface {
	SendMessageWithImageData(userMsg, name string, data []byte) string
}

func (s *Server) handleSendFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}

	err := r.ParseMultipartForm(50 << 20) // 50 MB
	if err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	msg := r.FormValue("message")

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	// Read into memory: a picture is handed over from there and never written to
	// the OS temp directory in the clear (see handleSendFileStream).
	content, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil {
		http.Error(w, "copy error", http.StatusInternalServerError)
		return
	}
	if len(content) > maxUploadBytes {
		http.Error(w, "the file is larger than 50 MB", http.StatusRequestEntityTooLarge)
		return
	}
	isImage := detectIsImageBytes(content, header.Filename)

	if sender, ok := s.bridge.(attachmentSender); ok {
		chatID := r.FormValue("chat_id")
		ctx, _, finish := s.beginChatTurn(r, chatID)
		defer finish()
		writeJSON(w, map[string]string{"reply": collectChatReply(sender.SendAttachmentStream(ctx, chatID, msg, header.Filename, content, isImage))})
		return
	}
	if isImage {
		if ds, ok := s.bridge.(imageDataStreamSender); ok {
			ctx, _, finish := s.beginChatTurn(r, "")
			defer finish()
			writeJSON(w, map[string]string{"reply": collectChatReply(ds.SendMessageWithImageDataStream(ctx, msg, header.Filename, content))})
			return
		}
		if ds, ok := s.bridge.(imageDataSender); ok {
			writeJSON(w, map[string]string{"reply": ds.SendMessageWithImageData(msg, header.Filename, content)})
			return
		}
	}

	tmpFile, err := os.CreateTemp("", "memo_web_*_"+filepath.Base(header.Filename))
	if err != nil {
		http.Error(w, "tmp error", http.StatusInternalServerError)
		return
	}
	defer os.Remove(tmpFile.Name())
	_, werr := tmpFile.Write(content)
	cerr := tmpFile.Close() // Close before sending to bridge
	if werr != nil || cerr != nil {
		http.Error(w, "copy error", http.StatusInternalServerError)
		return
	}
	tmpFilePath := tmpFile.Name()

	var reply string
	if s.fullBridge != nil {
		ctx, _, finish := s.beginChatTurn(r, "")
		defer finish()
		if isImage {
			reply = collectChatReply(s.fullBridge.SendMessageWithImageStream(ctx, msg, tmpFilePath))
		} else {
			reply = collectChatReply(s.fullBridge.SendMessageWithFileStream(ctx, msg, tmpFilePath))
		}
	} else if isImage {
		reply = s.bridge.SendMessageWithImage(msg, tmpFilePath)
	} else {
		reply = s.bridge.SendMessageWithFile(msg, tmpFilePath)
	}

	writeJSON(w, map[string]string{"reply": reply})
}

func (s *Server) handleChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.bridge.WebListChats())
}

func (s *Server) handleNewChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// {"reuse_empty": true} (the desktop "+ New Chat" button): an untouched blank
	// chat is reopened instead of adding a second empty entry. Without it every
	// call creates a chat, as before.
	var req struct {
		ReuseEmpty bool `json:"reuse_empty"`
		// Activate=false leaves the chat that is open in the app alone, as for
		// /api/agent/chat: the desktop starts its own chat beside it.
		Activate *bool `json:"activate"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if bg, ok := s.bridge.(interface{ NewChatNoActivate() string }); ok && req.Activate != nil && !*req.Activate {
		writeJSON(w, map[string]string{"id": bg.NewChatNoActivate()})
		return
	}
	if rb, ok := s.bridge.(interface{ NewOrReuseEmptyChat() string }); ok && req.ReuseEmpty {
		writeJSON(w, map[string]string{"id": rb.NewOrReuseEmptyChat()})
		return
	}
	id := s.bridge.NewChat()
	writeJSON(w, map[string]string{"id": id})
}

func (s *Server) handleSwitchChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.bridge.SwitchChat(req.ID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleDeleteChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
		// ForgetMemories also deletes what Memo learned in this chat.
		ForgetMemories bool `json:"forget_memories"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	// First, so that a failure leaves the chat there to try again.
	if req.ForgetMemories && !s.forgetChatMemories(w, r, req.ID) {
		return
	}
	if err := s.bridge.DeleteChat(req.ID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if req.ForgetMemories {
		// Again, for what an answer that was still running has saved meanwhile.
		if _, err := s.fullBridge.ForgetChatMemories(req.ID); err != nil {
			logx.Printf("chat %s: forget what was learned at the end: %v", req.ID, err)
		}
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleRenameChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.bridge.RenameChat(req.ID, req.Title); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleActiveChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]string{"id": s.bridge.GetActiveChatID()})
}

// chatScopedMessages is implemented by *app.App: the message endpoints'
// explicit-chat forms. Asserted rather than added to AppBridge so the many
// test bridges that never touch these routes stay unchanged.
type chatScopedMessages interface {
	GetMessagesForChat(chatID string) ([]sessions.ChatMessage, bool)
	UpdateMessageInChat(chatID string, index int, content string) error
	DeleteMessageInChat(chatID string, index int) error
	AppendMessageInChat(chatID, role, content string) error
}

// handleMessages implements GET /api/messages[?chat_id=…].
//
// With chat_id it returns that chat's messages (404 if the chat is gone).
// It used to ignore chat_id entirely and always answer with the globally
// active chat, so a client could only read a chat by first switching the
// whole backend to it — two separate requests, with nothing stopping
// another client (a second device, a Telegram/WhatsApp reply, a task-list
// worker) from switching in between, and a client asking for a chat that
// another device had just deleted silently got a different chat's
// history. Without chat_id the old active-chat behavior is kept for older
// clients.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if chatID := r.URL.Query().Get("chat_id"); chatID != "" {
		cs, ok := s.bridge.(chatScopedMessages)
		if !ok {
			http.Error(w, "chat_id not supported", http.StatusNotImplemented)
			return
		}
		msgs, exists := cs.GetMessagesForChat(chatID)
		if !exists {
			http.Error(w, "chat not found", http.StatusNotFound)
			return
		}
		if msgs == nil {
			writeJSON(w, []struct{}{})
			return
		}
		writeJSON(w, msgs)
		return
	}
	msgs := s.bridge.WebGetActiveMessages()
	if msgs == nil {
		writeJSON(w, []struct{}{})
		return
	}
	writeJSON(w, msgs)
}

// handleUpdateMessage edits one message by index — in chat_id's chat when
// given (see handleMessages for why), else in the active chat. Editing by
// index in "whatever chat is active right now" meant an edit made on one
// device could land on a different chat another device had just switched
// to.
func (s *Server) handleUpdateMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ChatID  string `json:"chat_id"`
		Index   int    `json:"index"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	var err error
	if req.ChatID != "" {
		cs, ok := s.bridge.(chatScopedMessages)
		if !ok {
			http.Error(w, "chat_id not supported", http.StatusNotImplemented)
			return
		}
		err = cs.UpdateMessageInChat(req.ChatID, req.Index, req.Content)
	} else {
		err = s.bridge.UpdateMessage(req.Index, req.Content)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// handleAppendMessage persists a message into chat_id's history (without one,
// the active session's) with no LLM turn involved — see App.AppendMessage's doc comment. Its one
// caller today is Live Mode's transcript display (POST /api/messages/
// append), added alongside messagesProvider.addMessage() so a live
// conversation's bubbles actually survive a chat switch or app restart,
// not just the current in-memory client state.
func (s *Server) handleAppendMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ChatID  string `json:"chat_id"`
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if req.Role != "user" && req.Role != "assistant" {
		http.Error(w, "role must be \"user\" or \"assistant\"", http.StatusBadRequest)
		return
	}
	var err error
	if req.ChatID != "" {
		cs, ok := s.bridge.(chatScopedMessages)
		if !ok {
			http.Error(w, "chat_id not supported", http.StatusNotImplemented)
			return
		}
		err = cs.AppendMessageInChat(req.ChatID, req.Role, req.Content)
	} else {
		err = s.bridge.AppendMessage(req.Role, req.Content)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleDeleteMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ChatID string `json:"chat_id"`
		Index  int    `json:"index"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	// Same explicit-chat form as handleUpdateMessage, and for the same
	// reason — a delete by index is the one that loses data when it lands
	// on the wrong chat.
	var err error
	if req.ChatID != "" {
		cs, ok := s.bridge.(chatScopedMessages)
		if !ok {
			http.Error(w, "chat_id not supported", http.StatusNotImplemented)
			return
		}
		err = cs.DeleteMessageInChat(req.ChatID, req.Index)
	} else {
		err = s.bridge.DeleteMessage(req.Index)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{
		"connection":   s.bridge.WebCheckConnection(),
		"memory_count": s.bridge.GetMemoryCount(),
		"port":         s.port,
		"listen_addr":  s.listenAddr,
	})
}

func (s *Server) handleIncognito(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.bridge.GetIncognito()})
	case http.MethodPost:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		s.bridge.ToggleIncognito(req.Enabled)
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	audioData, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	text, err := s.bridge.TranscribeAudio(audioData)
	if err != nil {
		logx.Error("Transcribe error", "err", err)
		writeWordedError(w, err)
		return
	}
	writeJSON(w, map[string]string{"text": text})
}

// ─── Helpers ────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		logx.Error("writeJSON error", "err", err)
	}
}

// t picks the user-facing message variant for the active UI language —
// the webserver-side twin of App.t (internal/app/settings.go), with the
// same semantics: exactly "tr" yields Turkish, everything else (unset,
// unknown, or no fullBridge to ask at all) yields English. Handlers use it
// for error strings that the Flutter/mobile clients surface directly, so
// an English-default GUI no longer sees Turkish provider/API errors.
func (s *Server) t(tr, en string) string {
	if s.fullBridge != nil && s.fullBridge.GetUILanguage() == "tr" {
		return tr
	}
	return en
}

// isLoopbackOrigin reports whether origin is exactly http://localhost,
// http://127.0.0.1, or http://[::1] (any port) — parsed and compared by
// exact hostname, never a substring/prefix match. A prefix check
// (the previous implementation: strings.HasPrefix(origin, "http://localhost"))
// is a classic CORS bypass (CWE-346): an attacker who registers
// "localhost.attacker.com" — a perfectly ordinary subdomain of a domain
// they own — sends Origin: http://localhost.attacker.com, which starts
// with "http://localhost" as a raw string despite being a completely
// different, attacker-controlled host. Combined with a credential-less
// endpoint like POST /api/auth/login, that let an external attacker's
// webpage use a LAN-connected victim's browser as a relay to reach and
// read responses from Memo instances the attacker has no direct network
// path to (classic browser-as-LAN-pivot). Parsing the URL and checking
// u.Hostname() exactly closes this: "localhost.attacker.com" parses to
// hostname "localhost.attacker.com", never "localhost".
func isLoopbackOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

// recordingMux remembers what was registered, so that a test can ask everything.
type recordingMux struct {
	*http.ServeMux
	patterns []string
}

func (m *recordingMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.Handle(pattern, http.HandlerFunc(handler))
}

func (m *recordingMux) Handle(pattern string, handler http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, handler)
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		// Allow loopback origins (localhost/127.0.0.1/::1 — the desktop app
		// and a locally-opened web UI) AND origins that exactly match the
		// address this request was addressed to (r.Host). The second rule
		// is what makes the embedded web UI work when the user opens it via
		// its LAN address: the page's own origin is then
		// http://192.168.1.x:8090, and every same-server call from it
		// carries that origin with Host: 192.168.1.x:8090. Reflecting the
		// origin only when it equals the request's own Host is still safe
		// against the CWE-346 browser-as-LAN-pivot attack: a malicious
		// page's Origin is set by the browser to the attacker's own origin,
		// which can never equal the Host of a request aimed at Memo — so
		// arbitrary websites stay blocked, exactly as before.
		//
		// Where Memo has a key (local_key.go), whoever listens at some port of
		// this computer is a stranger, and only Memo's own pages are answered.
		allow := isLoopbackOrigin(origin) && s.localKey == "" || isSameHostOrigin(origin, r.Host)
		if allow {
			if origin == "" {
				origin = "http://localhost"
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Memo-Token")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isSameHostOrigin reports whether origin is exactly the host:port this
// request was addressed to (the Host header) — i.e. a page served by Memo
// itself calling its own address. This is the "the embedded web app talking
// to the backend that served it" case; browsers treat such requests as
// same-origin when the wording matches exactly and need no CORS at all, but
// the same page calling the same backend under a differently-worded alias
// (http://localhost:8090 vs http://192.168.1.106:8090, or a hostname) is
// cross-origin and does need the header. Compared by exact host:port —
// never a prefix/substring match, for the same CWE-346 reason documented on
// isLoopbackOrigin.
func isSameHostOrigin(origin, host string) bool {
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// remoteCredential extracts the caller-presented credential — device token
// or session token alike, both travel the same two headers — from r.
func remoteCredential(r *http.Request) string {
	got := r.Header.Get("X-Memo-Token")
	if got == "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			got = strings.TrimPrefix(auth, "Bearer ")
		}
	}
	return got
}

// isLoopbackListen reports whether a listener on addr can only be reached from
// this computer. Everything else — 0.0.0.0, one network interface's own
// address, an empty address (all interfaces) — is reachable from outside.
func isLoopbackListen(addr string) bool {
	return addr == "localhost" || isLoopbackIP(addr)
}

// remoteAuthOK reports whether a request may proceed given the server's
// current listen address and configured auth mode (Faz 2, yapacam.md).
// Pulled out as a pure function (verifyDevice/validateSession passed in as
// closures rather than a *Server/FullBridge dependency) so the mode-gating
// logic is directly unit-testable without a full FullBridge mock.
//
// A listener on this computer only (local-only mode) passes every request
// regardless of mode — unless something relayed it here: a tunnel or reverse
// proxy also connects from 127.0.0.1, so a forwarded request always goes on to
// the mode check. Turning remote access off once left Memo's own public
// tunnel running, and this shortcut then let the internet in with no
// credential at all. The same goes for a request addressed to a name that is not
// this computer's (see namesThisComputer) and for a program of somebody else who is
// logged in on this computer (see fromAnotherPerson).
//
//   - "none":  always passes — the deliberately insecure opt-in; callers must
//     surface a loud warning elsewhere (see warnAuthDisabled), this function
//     only implements the gate. authModeFor never hands it over for a visitor
//     who came through Memo's own tunnel.
//   - "token": verifyDevice only — a device token from CreateRemoteDevice.
//   - "password": validateSession only — a session token from
//     POST /api/auth/login. A device token, even a genuinely valid one,
//     does NOT satisfy this mode: the whole point of choosing
//     password-only is that pre-shared device tokens aren't the account's
//     credential anymore.
//   - "token_password": either satisfies (OR logic, per yapacam.md).
//   - anything else (shouldn't happen — validate() defaults empty to
//     "token"): fails closed.
func remoteAuthOK(listenAddr, mode string, r *http.Request, verifyDevice, validateSession func(string) bool) bool {
	if isLoopbackListen(listenAddr) && !isForwardedRequest(r) && namesThisComputer(r.Host) && !fromAnotherPerson(r) {
		return true // where Memo has a key, localKeyMiddleware has seen it
	}
	if mode == "none" {
		return true
	}
	// Loopback requests need no credential regardless of mode: traffic
	// from 127.0.0.1/::1 can only come from software on this machine (the
	// installed desktop app talks to 127.0.0.1 exclusively), and the gate
	// exists to keep *remote* callers out — loopback is exactly as trusted
	// as the unauthenticated local-only bind. A LAN-IP client on the same
	// box ("192.168.1.xxx" bounced back locally) still gets gated, since
	// RemoteAddr then carries the interface's non-loopback address.
	//
	// Except: a local reverse proxy or tunnel (cloudflared, ngrok, nginx,
	// ssh -L) forwarding public/LAN traffic to this same loopback address
	// produces a connection that is *also*, genuinely, RemoteAddr==127.0.0.1
	// — indistinguishable from the real desktop client by IP alone. Found
	// live: a Cloudflare Tunnel ingress rule of `service: http://localhost:
	// 8090` (an ordinary, commonly-suggested way to self-host) let anyone
	// on the public internet reach every /api/ route with zero credential,
	// completely bypassing password/token auth. isForwardedRequest's
	// comment explains why checking for proxy-forwarding headers here is
	// safe to use as a "don't trust this" signal.
	if fromThisComputer(r) {
		return true
	}
	cred := remoteCredential(r)
	if cred == "" {
		return false
	}
	switch mode {
	case "token":
		return verifyDevice(cred)
	case "password":
		return validateSession(cred)
	case "token_password":
		return verifyDevice(cred) || validateSession(cred)
	default:
		return false
	}
}

// remoteAuthMiddleware wires remoteAuthOK into the request chain. The listen
// address alone does not decide: a request relayed by a tunnel or proxy is
// checked on a 127.0.0.1 listener too.
func (s *Server) remoteAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.fullBridge == nil {
			next.ServeHTTP(w, r)
			return
		}
		// Before everything that needs no credential: the login, the first
		// setup, the /v1 gateway, and whatever this computer may do.
		if s.fromForeignPage(r) {
			http.Error(w, "forbidden: this request comes from another website (behind your own proxy, let it pass the Host header on)", http.StatusForbidden)
			return
		}
		// Worker join registration: a joining machine has no X-Memo-Token —
		// auth is the room id+secret pair checked inside HostSwarmAddWorker.
		// Both /api/ and /api/v1/ aliases must be skipped (route() registers both).
		if isSwarmWorkerAddPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		// Password login itself can't require a credential — that's the
		// whole point of the endpoint. Rate-limited independently by
		// internal/remoteauth's brute-force limiter inside LoginRemotePassword,
		// not by this check.
		if isRemoteLoginPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		// First-run bootstrap (Faz 5.1, yapacam.md): same reasoning as the
		// login path above — a client checking "is setup needed" or
		// creating the very first account has no credential to present yet.
		if isSetupBootstrapPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		// Minimal web UI's static assets (index.html/app.js/style.css,
		// served off the "/" catch-all) are deliberately unauthenticated
		// even in LAN mode — the page has to load before it can show a
		// token-entry screen at all. No secrets live in these files; every
		// actual data call the page makes still goes through /api/... and
		// stays fully gated below. Every registered route in this server is
		// under /api/ except that one catch-all, so this check is exact,
		// not a heuristic.
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		s.mu.Lock()
		listenAddr := s.listenAddr
		s.mu.Unlock()
		mode := s.authModeFor(r)
		if s.strangerHere(r) || !remoteAuthOK(listenAddr, mode, r, s.fullBridge.VerifyRemoteDeviceToken, s.fullBridge.ValidateRemoteSession) {
			http.Error(w, "unauthorized: missing or invalid credential", http.StatusUnauthorized)
			return
		}
		ctx := tools.WithCommunicationAccess(r.Context(), s.callerIsAdmin(r))
		ctx = tools.WithMemoryAccess(ctx, s.callerHasPermission(r, hasMemoryPerm))
		ctx = tools.WithCalendarAccess(ctx, s.callerHasPermission(r, hasCalendarPerm))
		r = r.WithContext(tools.WithAgentAccess(ctx, s.callerHasPermission(r, hasAgentPerm)))
		next.ServeHTTP(w, r)
	})
}

// limitBodyMiddleware limits request body size to prevent DoS.
// File upload handlers that need larger limits should skip this or set their own.
func limitBodyMiddleware(next http.Handler, maxBytes int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			limit := maxBytes
			if r.URL.Path == "/api/import" && limit < 700<<20 {
				// Encrypted backup JSON base64 expands a restorable 500 MiB archive.
				limit = 700 << 20
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

// rateLimitMiddleware limits requests to 100/second per IP using a simple
// token bucket. Excess requests get 429 Too Many Requests.
// stop is closed when the server stops to terminate the bucket cleaner goroutine.
func rateLimitMiddleware(stop <-chan struct{}, next http.Handler) http.Handler {
	type bucket struct {
		tokens   float64
		lastSeen time.Time
	}
	var (
		mu      sync.Mutex
		buckets = make(map[string]*bucket)
	)
	const (
		rate       = 100.0 // tokens per second
		burst      = 200.0 // max burst
		cleanEvery = 60 * time.Second
	)
	go func() {
		defer logx.Recover("webserver rate limiter cleanup")
		ticker := time.NewTicker(cleanEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				mu.Lock()
				now := time.Now()
				for ip, b := range buckets {
					if now.Sub(b.lastSeen) > 5*time.Minute {
						delete(buckets, ip)
					}
				}
				mu.Unlock()
			}
		}
	}()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// r.RemoteAddr includes the ephemeral source port (e.g.
		// "127.0.0.1:54321"), which is different for every new TCP
		// connection — keying the bucket map on the full RemoteAddr gave
		// every single connection its own fresh bucket, so the 100 req/s
		// limit was trivially bypassed by opening new connections (which
		// e.g. a browser or a simple retry loop does routinely) rather than
		// reusing one. Strip the port so the bucket is actually per-IP.
		ip := r.RemoteAddr
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
			ip = host
		}
		// Do NOT trust X-Forwarded-For without a trusted proxy configuration —
		// on LAN deployments an attacker can rotate spoofed IPs to bypass rate
		// limiting entirely.

		mu.Lock()
		b, ok := buckets[ip]
		if !ok {
			b = &bucket{tokens: burst, lastSeen: time.Now()}
			buckets[ip] = b
		}
		now := time.Now()
		elapsed := now.Sub(b.lastSeen).Seconds()
		b.lastSeen = now
		b.tokens = min(burst, b.tokens+elapsed*rate) - 1
		allowed := b.tokens >= 0
		mu.Unlock()

		if !allowed {
			http.Error(w, "429 Too Many Requests", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// virtualInterfacePrefixes lists interface name prefixes that are very
// unlikely to be the physical LAN link a phone/desktop client would
// actually use to reach this box: Docker/Podman bridges and veth pairs,
// libvirt's virbr0, VPN tun/tap devices, and common container-CNI bridges
// (Flannel, Calico, Kubernetes' own kube-bridge). BUG-ONB1: with no
// filtering at all, a box running Docker showed 3-4 "LAN address
// available" lines (the real 192.168.x.x alongside 172.17-19.x.x Docker
// bridge IPs) with nothing distinguishing which one the user should
// actually type into a browser — an average user could easily try a
// bridge IP first and get a connection failure.
var virtualInterfacePrefixes = []string{
	"docker", "br-", "veth", "virbr", "tun", "tap",
	"podman", "cni", "flannel", "kube-bridge", "cali",
}

func isVirtualNetworkInterface(name string) bool {
	lower := strings.ToLower(name)
	for _, prefix := range virtualInterfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// lanIPs is getLocalIPs, replaceable in tests.
var lanIPs = getLocalIPs

// getLocalIPs enumerates this machine's non-loopback IPv4 addresses,
// excluding virtual/container network interfaces (see
// isVirtualNetworkInterface) so LAN-access display (the desktop Settings
// UI, `memo remote status`, and the self-hosted install scripts) surfaces
// only addresses another device on the same physical network could
// actually reach.
func getLocalIPs() []string {
	var ips []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range ifaces {
		if isVirtualNetworkInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
				ips = append(ips, ipnet.IP.String())
			}
		}
	}
	return ips
}

func collectChatReply(stream <-chan api.StreamChunk) string {
	var reply strings.Builder
	var firstError string
	for chunk := range stream {
		if firstError == "" && chunk.Error != "" {
			firstError = chunk.Error
		}
		if chunk.FinishReason == "" {
			reply.WriteString(chunk.Content)
		}
	}
	if firstError != "" {
		return firstError
	}
	return reply.String()
}
