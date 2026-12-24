// Package app implements the Memo application core logic.
package app

import (
	"context"
	"embed"
	"fmt"
	"memo/internal/logx"
	"memo/internal/project"
	"memo/internal/webchat"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/autonomy"
	"memo/internal/beta"
	"memo/internal/browserengine"
	"memo/internal/calendar"
	"memo/internal/cliproxy"
	"memo/internal/cloudsync"
	"memo/internal/config"
	"memo/internal/database"
	"memo/internal/identity"
	"memo/internal/intent"
	"memo/internal/livemode"
	"memo/internal/llama"
	"memo/internal/localonly"
	"memo/internal/mail"
	"memo/internal/memory"
	"memo/internal/memory/mdmirror"
	"memo/internal/modelstore"
	moodpkg "memo/internal/mood"
	"memo/internal/ngrok"
	"memo/internal/observer"
	"memo/internal/orchestra"
	"memo/internal/proactive"
	"memo/internal/provider"
	"memo/internal/remoteauth"
	"memo/internal/routecatalog"
	"memo/internal/routine"
	"memo/internal/sessions"
	"memo/internal/skill"
	"memo/internal/skills"
	"memo/internal/stats"
	"memo/internal/stt"
	"memo/internal/subagents"
	"memo/internal/swarm"
	"memo/internal/taskloop"
	"memo/internal/telegram"
	"memo/internal/telemetry"
	"memo/internal/tts"
	"memo/internal/twin"
	"memo/internal/websearch"
	"memo/internal/webserver"
	"memo/internal/whatsapp"
	"memo/internal/whisper"
)

// ConnectionStatus holds the connection state and available model list.
type ConnectionStatus struct {
	Connected bool     `json:"connected"`
	Models    []string `json:"models"`
	Error     string   `json:"error,omitempty"`
}

// SyncAccount holds Google Drive account information for the cloud sync UI.
type SyncAccount struct {
	Authenticated bool   `json:"authenticated"`
	Name          string `json:"name,omitempty"`
	Email         string `json:"email,omitempty"`
}

type saveTask struct {
	scope   memory.Scope
	userMsg string
	reply   string
}

// AppEvent represents a background notification for the UI.
type AppEvent struct {
	Name string `json:"name"`
	Data string `json:"data,omitempty"`
	// Seq is a monotonically increasing, per-process counter assigned at
	// push time — never reused, unlike Name+Data which is frequently
	// identical across events (every memory:saved carries the same empty
	// Data). Callers that need "did X happen after this point in time"
	// must key off Seq, not struct equality: two events with equal
	// Name+Data are NOT necessarily the same occurrence, and treating them
	// as interchangeable silently collapses distinct events (see
	// replcli.memorySavedSince's history for the bug this caused).
	Seq uint64 `json:"seq"`
}

// eventRing is a fixed-size ring buffer of recent events.
type eventRing struct {
	mu      sync.Mutex
	buf     [64]AppEvent
	pos     int // next write position
	full    bool
	nextSeq uint64
}

func (r *eventRing) push(e AppEvent) {
	r.mu.Lock()
	r.nextSeq++
	e.Seq = r.nextSeq
	r.buf[r.pos] = e
	r.pos = (r.pos + 1) % len(r.buf)
	if r.pos == 0 {
		r.full = true
	}
	r.mu.Unlock()
}

func (r *eventRing) snapshot() []AppEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(r.buf)
	if !r.full {
		n = r.pos
	}
	out := make([]AppEvent, n)
	if r.full {
		copy(out, r.buf[r.pos:])
		copy(out[len(r.buf)-r.pos:], r.buf[:r.pos])
	} else {
		copy(out, r.buf[:r.pos])
	}
	return out
}

// App is the central application object.
type App struct {
	// quotaSource replaces the sidecar's quota snapshot; tests only (see quotasignal.go).
	quotaSource func() cliproxy.QuotaSet

	shutdownOnce         sync.Once          // guards Shutdown() against double-call
	bg                   bgGroup            // post-turn follow-up work (chat titles); see background.go
	lifecycleCtx         context.Context    // goroutine lifecycle only — NOT for request-scoped operations
	lifecycleCancel      context.CancelFunc // cancels lifecycleCtx on shutdown
	client               *api.Client
	clientMu             sync.RWMutex // protects client and embeddingClient reassignment
	store                *memory.Store
	storeMu              sync.RWMutex
	identity             *identity.Identity
	mood                 *moodpkg.Engine
	cfg                  *config.AppConfig
	cfgMu                sync.RWMutex // protects a.cfg.Llama field reassignment (UpdateLlamaConfig writes vs concurrent reads)
	sessions             *sessions.Manager
	incognitoMu          sync.RWMutex
	isIncognito          bool
	incognitoMessages    []api.Message
	incognitoPictures    map[string][]byte // drawn in this Incognito session, by name; never a file
	incognitoSession     uint64            // counts Incognito sessions; see incognito_turn.go
	chatTurns            chatTurns
	whisperServer        *whisper.Server
	whisperMu            sync.RWMutex
	voiceInput           voiceInputState // speech model download and engine start (voice_input.go)
	ttsSynthesizer       *tts.Synthesizer
	ttsFillerCache       *tts.FillerCache
	ttsMu                sync.RWMutex
	ttsProviderCfgMgr    *tts.ConfigManager
	ttsRouter            *tts.Router
	ttsRouterMu          sync.RWMutex
	ttsVoiceStore        *tts.VoiceStore
	sttProviderCfgMgr    *stt.ConfigManager
	sttRouter            *stt.Router
	sttRouterMu          sync.RWMutex
	liveModeEngineCfgMgr *livemode.ConfigManager
	liveModeMu           sync.RWMutex
	// Live Mode delegation (Phase 9, PLAN_live_mode_v2.md §4) — deliberately
	// separate locks from liveModeMu (config) and a.streamMu (interactive
	// chat streaming): see livemode_delegate.go's doc comments.
	liveModeChatID string
	liveModeChatMu sync.Mutex
	liveJobsMu     sync.Mutex
	liveJobs       map[string]context.CancelFunc

	// projectMgr resolves project folders to stable project ids (see
	// projectManager); built lazily.
	projectMgr   *project.Manager
	projectMgrMu sync.Mutex
	// projectSkillBaseURL points project-skill downloads at another archive host;
	// only tests set it. Empty means GitHub.
	projectSkillBaseURL string
	// livePermMu/livePendingPermAnswerCh: while non-nil, the next transcript
	// routed via routeLiveTranscriptToPermissionAnswer is treated as the
	// spoken answer to an outstanding voice_prompt permission question
	// rather than ordinary conversation — mirrors waPendingPermAnswerCh/
	// waPendingPermChatJID, minus the chatJID match since Live Mode only
	// ever has one active session at a time. See livemode_session_wrapper.go.
	livePermMu              sync.Mutex
	livePendingPermAnswerCh chan string
	webServer               *webserver.Server
	webMu                   sync.RWMutex
	modelStore              *modelstore.Store

	waClient         *whatsapp.Client
	waMsgStore       *whatsapp.Store
	tgClient         *telegram.Client
	tgStore          *telegram.Store
	twinMu           sync.RWMutex
	twinStore        *twin.Store
	approvalCancel   context.CancelFunc
	approvalDone     chan struct{}
	approvalAsked    approvalQuestions
	radarCancel      context.CancelFunc
	radarDone        chan struct{}
	mailMu           sync.RWMutex
	mailManager      *mail.Manager
	mailGatekeeper   *mail.Gatekeeper
	mailWatcher      *mail.Watcher
	mailShield       *autonomy.Shield
	llamaServer      *llama.Server
	llamaEmbedServer *llama.Server      // dedicated embedding model server
	memoryStoreReady <-chan struct{}    // initial placeholder store has finished
	storeSwapping    atomic.Bool        // reinitMemoryStore is replacing the store
	embeddingMu      sync.Mutex         // serializes embedding start/stop/store rewiring
	embeddingCancel  context.CancelFunc // cfgMu; cancels download/readiness on intentional stop
	embeddingPaused  bool               // cfgMu; engine update temporarily owns the embedding process
	embeddingPath    string             // embeddingMu; last successfully started model, for crash recovery
	embeddingLayers  int                // embeddingMu
	localModel       localModelState    // what the chat engine runs or loads (local_model.go)
	// The download of the memory model (memory_model.go).
	memoryModelFailures int       // embeddingMu; failed downloads in a row
	memoryModelNext     time.Time // embeddingMu; not before this
	setupSeen           atomic.Bool
	startedAt           time.Time
	engineInstall       engineInstallState // installation of the engine (engine_install.go)
	// swarmServer is a separate llama-server used only as the Memo Swarm
	// coordinator. Kept independent of llamaServer so starting/stopping a
	// swarm never tears down the user's normal chat model (and vice versa).
	swarmServer     *llama.Server
	llamaInstaller  *llama.Installer
	originalBaseURL string      // stores the original API base URL before llama override
	embeddingClient *api.Client // separate client for embedding server
	syncManager     *cloudsync.Manager
	syncMu          sync.RWMutex
	memorySaveCh    chan saveTask
	memorySaveWg    sync.WaitGroup
	events          *eventRing

	// embeddingModelFile is the file name of the model behind embeddingClient
	// (clientMu).
	embeddingModelFile string

	// factExtractBuf batches user messages for auto fact-extraction so the
	// narrow extraction LLM call fires once per Memory.FactExtractionEveryNTurns
	// turns instead of after every single saved turn. See queueFactExtraction.
	factExtractMu  sync.Mutex
	factExtractBuf []learnItem
	// Texts that wait until a small local model is idle (learnWhenQuiet).
	learnWaiting []learnItem // factExtractMu
	learnTimer   *time.Timer // factExtractMu
	learnRunMu   sync.Mutex  // held by the one run at a time
	lastChatTurn atomic.Int64

	// The list of facts a chat was asked about before forgetting
	// (memory_plain.go), by chat id.
	pendingForgetMu sync.Mutex
	pendingForgets  map[string]pendingForget

	// workingSets is a per-chat digest of files/commands an agent turn has
	// already touched this session, injected into later turns so the model
	// doesn't re-read what it read two turns ago. In-memory, session-scoped.
	workingSetMu sync.Mutex
	workingSets  map[string]*workingSet

	// convSummaries caches the last "earlier conversation" summary computed
	// for each chat by maybeCompactHistory, so the summarization LLM call
	// only re-runs when the summarized region actually changes.
	convSummaryMu sync.Mutex
	convSummaries map[string]*convSummary

	// ctxState backs the context gauge (context_report.go): per chat, how the
	// last prompt was made up and what the provider reported for the last turn.
	ctxState contextState

	// compactGroups remembers, per chat, which tool groups a small-window
	// model loaded with load_tools (compact_mode.go); in memory only.
	compactGroups compactGroupStore

	providerCfgMgr     *provider.ConfigManager
	providerRouter     *provider.Router
	activeProviderName string // which provider is currently active (by Name)
	healthCheckCancel  context.CancelFunc

	orchestraConductor *orchestra.Conductor

	// Learning system (see docs/learning-system).
	observerStore    *observer.Store
	observerRecorder *observer.Recorder
	observerPatterns *observer.PatternStore
	observerAnalyzer *observer.Analyzer

	// Proactive engine — gated by cfg.Proactive (default off).
	proactivePending *proactive.PendingStore
	proactiveEngine  *proactive.Engine

	// Ambient nudges — see proactive_ambient.go. lastNudgedPattern is set by
	// buildProactiveNudgeBlock (called synchronously while assembling a
	// turn's system prompt) and taken (read + cleared) synchronously by
	// finishStream via takeNudgedPattern, on the same call path as that
	// turn's reply — never read from inside the backgrounded
	// checkAmbientNudgeSurfaced goroutine itself, which would race against a
	// fast-enough next turn's buildProactiveNudgeBlock. resolvingSuggestionID
	// guards checkAmbientNudgeOutcome against double-processing the same
	// pending suggestion from two rapid, overlapping user messages.
	proactiveNudgeMu      sync.Mutex
	lastNudgedPattern     *observer.TimePattern
	resolvingSuggestionID string

	// Intent extraction and calendar system.
	intentExtractor *intent.Extractor
	learningMu      sync.RWMutex // protects intentExtractor reassignment
	calendarStore   *calendar.Store
	calendarRemind  *calendar.ReminderLoop

	routineStore *routine.Store
	routineLoop  *routine.RoutineLoop

	statsStore *stats.Store
	telemetry  *telemetry.Manager // optional anonymous daily summary; nil until initTelemetry (see telemetry.go)

	devGatewayLog gatewayLog

	agentExecutor *agent.Executor
	agentEnabled  bool
	agentMu       sync.RWMutex

	// mcpHandler serves /mcp (mcp.go), built once on first use.
	mcpOnce    sync.Once
	mcpHandler http.Handler
	// mcpApprovals are MCP calls waiting for the user's answer in Memo.
	mcpApprovalsMu sync.Mutex
	mcpApprovals   map[string]*MCPApproval
	// mcpApprovalsEnded are the last ones that no longer wait, and why.
	mcpApprovalsEnded []mcpEndedApproval
	mcpInstallMu      sync.Mutex // one agent is connected or disconnected at a time
	mcpUsed           mcpUsage

	// Markdown notes of the pinned memory (memory_notes.go).
	memNotesMu     sync.Mutex
	memNotes       *mdmirror.Mirror
	memNotesCancel context.CancelFunc

	// webSearchExecutor is a single-tool (web_search only) agent executor
	// used by routeStream's non-agent "web search mode" — see
	// agent.NewWebSearchExecutor's doc comment.
	webSearchExecutor *agent.Executor

	// browserMgr manages the optional headless-browser fallback fetch_page
	// uses for JavaScript-rendered pages, and the interactive session the
	// browser_navigate/browser_screenshot/browser_close agent tools drive
	// (see internal/browserengine's doc comment). Wired into
	// internal/websearch.Browser and tools.InteractiveBrowser in Startup().
	browserMgr *browserengine.Manager

	chatSubAgents      *subagents.Manager
	subAgentTurns      chatTurnQueue
	subAgentWrites     projectMutationQueue
	subAgentDeliveryMu sync.Mutex
	subAgentDelivering map[uint64]bool
	subAgentDispatchWG sync.WaitGroup

	taskloopStore  *taskloop.Store
	taskloopEngine *taskloop.Engine

	// taskRunCfgs holds each running task list's private provider/model
	// snapshot + executor (see tasklist_run.go). Keyed by list ID; populated
	// lazily by the engine's WorkerConfigHook, cleared when a list finishes
	// or pauses so a resume re-snapshots.
	taskRunMu   sync.RWMutex
	taskRunCfgs map[string]*taskRunConfig

	taskNotifyBus *taskloop.NotifyBus
	// taskNotifyQ decouples the engine goroutine from Telegram/WhatsApp
	// delivery — the pump (task_notify.go) drains it in order, one bounded
	// send at a time. Without it a stalled push froze the whole task loop.
	taskNotifyQ chan taskloop.Notification
	taskFocus   taskFocusState

	// task-loop event fan-out to chat SSE clients (GET /api/tasks/events).
	taskEventMu   sync.RWMutex
	taskEventSubs []chan string

	skillManager *skill.Manager

	providerMu sync.RWMutex // protects providerRouter, providerCfgMgr, activeProviderName
	sessionsMu sync.RWMutex // protects sessions

	// backupMu keeps the daily copy, a restore and a wipe apart: all three
	// work on the same files.
	backupMu sync.Mutex
	// restoreWithoutCopy lets the next cloud restore go on without a copy of
	// the current data (PullSync).
	restoreWithoutCopy atomic.Bool

	localKey            string // see RequireLocalKey
	remoteAccessEnabled bool
	ngrokServer         *ngrok.Manager
	tailscaleTunnel     remoteTunnel
	// tunnelMu guards the two pointers above and tunnelOpenedLAN: every
	// request that came through a proxy asks TunnelUp.
	tunnelMu sync.Mutex
	// tunnelOpenedLAN is true while the web server listens on the network only
	// because a tunnel was switched on, so stopping that tunnel closes it again.
	tunnelOpenedLAN bool

	// claudeCode is Claude Code itself, for a Claude subscription (subs_claude.go).
	claudeCode claudeCodeAccount
	// subs is the CLIProxyAPI sidecar manager (see subs.go), created lazily.
	subs                *cliproxy.Manager
	subsMu              sync.Mutex
	subscriptionModelMu sync.Mutex

	// provModels briefly caches each provider's live model list for the model
	// selectors (see ListProviderModels).
	provModelsMu sync.Mutex
	provModels   map[string]providerModelsEntry

	whatsappChatMode    atomic.Bool
	whatsAppSessionID   string     // dedicated session for WhatsApp chat context
	waSelfChatSessionID string     // dedicated session for the WhatsApp self-chat assistant (see runWhatsAppIntentLoop)
	waMu                sync.Mutex // protects waClient, waMsgStore initialization
	// waPendingPermAnswerCh/waPendingPermChatJID: while non-nil, the next
	// incoming message on that exact chat JID is a y/n answer to an
	// outstanding agent permission question (see selfchat_permission.go),
	// not a new chat turn — set by awaitWhatsAppPermissionAnswer, read by
	// routeWhatsAppPermissionAnswer in runWhatsAppIntentLoop. Both guarded
	// by waMu, same as the rest of this block.
	waPendingPermAnswerCh chan string
	waPendingPermChatJID  string
	tgSelfChatSessionID   string     // dedicated session for the Telegram bot assistant (see runTelegramIntentLoop)
	tgMu                  sync.Mutex // protects tgClient, tgStore initialization
	// tgPairing is the code that links the bot's owner, guarded by tgMu.
	tgPairing telegramPairing
	// tgPendingPermAnswerCh/tgPendingPermChatID: Telegram's counterpart to
	// waPendingPermAnswerCh/waPendingPermChatJID above, guarded by tgMu.
	tgPendingPermAnswerCh chan string
	tgPendingPermChatID   int64
	// streamMu is now only a gate, not the stream lock (v4.6.0 Faz A, see
	// chat_locks.go): interactive and task streams take it RLock so many
	// chats stream at once; the routine and incognito paths take it Lock
	// (exclusive) because they flip a global flag. Per-chat serialisation
	// lives in chatStreamLocks.
	streamMu        sync.RWMutex
	chatStreamMu    sync.Mutex
	chatStreamLocks map[string]*sync.Mutex
	// chatStreamActive counts held per-chat stream locks, maintained by
	// lockChatStream/its release under chatStreamMu, so GetStreamingChatIDs
	// can answer without ever touching the locks themselves.
	chatStreamActive map[string]int

	// cliJobs tracks in-flight CLI-backed background streams (see
	// cli_stream.go), keyed by chat id. Deliberately separate from streamMu
	// above: a CLI task can run far longer than a normal reply (yapacam.md
	// §7, no fixed timeout) and must not hold the single global stream slot
	// for that whole time — every other chat in the app would be blocked
	// from sending anything until it finished. Per-chat exclusivity only
	// (two messages can't race into the same chat), never global.
	cliJobsMu sync.Mutex
	cliJobs   map[string]context.CancelFunc

	// bgLLMCancel cancels whatever background (non-chat) local-model call is
	// currently in flight — auto fact extraction today. See preemptBackgroundLLM
	// (llm.go): a real chat message about to hit the local model (which runs
	// with a single inference slot) preempts this first, instead of queueing
	// behind it (BUG_REPORT TD-2). bgLLMCtx is kept alongside so a call's own
	// cleanup can tell whether it's still the one registered (by pointer
	// identity) before clearing/cancelling — otherwise an older call's
	// deferred cleanup could clobber a newer, still-running one's cancel func.
	bgLLMMu     sync.Mutex
	bgLLMCtx    context.Context
	bgLLMCancel context.CancelFunc

	clients clientRegistry // see clients.go — tracks attached CLI/GUI clients for auto-shutdown

	// Memo Swarm (Beta) — host room + worker rpc-server. See PLAN_memo_swarm.md
	// and internal/app/swarm.go. Zero-init only at Startup; heavy pieces
	// (rpc-server, coordinator llama-server) are lazy.
	swarmMu            sync.Mutex
	swarmCoordinator   *swarm.Coordinator
	swarmWorker        *swarm.RPCWorker
	swarmJoinCode      string // room code this machine joined with (worker side)
	swarmJoinHost      string // decoded host address from that code
	swarmJoinConnected bool   // true after a successful register POST

	// Version string passed in from main.
	version string
	// update is the in-app updater's state (update.go); its zero value is ready.
	update updateRuntime

	// Remote-access auth (Faz 2, yapacam.md) — see remote_auth.go.
	// remoteAuthLimiter guards password-login brute-forcing; sessionKey
	// signs/validates the short-lived JWTs a successful password login
	// issues. Both are process-lifetime singletons, lazily initialized on
	// first use rather than in NewApp/Startup, since most installs never
	// touch password auth at all (default AuthMode is "token").
	remoteAuthMu      sync.Mutex
	remoteAuthLimiter *remoteauth.Limiter
	sessionKey        []byte
	setupCode         string // see SetupCode; same mutex, never written to disk
	// remoteDevicesMu protects a.cfg.RemoteAccess.Devices specifically: it's
	// mutated on every authenticated remote request (VerifyRemoteDeviceToken
	// touches LastSeenAt), unlike the rest of a.cfg's RemoteAccess fields,
	// which only change on rare, user-initiated admin actions.
	remoteDevicesMu sync.Mutex
	// pendingDeviceToken holds a just-minted device token's plaintext for
	// exactly one GetRemoteAccessStatus call (see SetRemoteAccess's
	// auto-provision-on-first-enable) — read-and-cleared, never persisted.
	pendingDeviceToken string
	// remoteAccountsMu protects a.cfg.RemoteAccess.Accounts (Faz 5.1,
	// yapacam.md multi-user/role model) — separate from remoteDevicesMu
	// since accounts and devices are independent lists mutated by
	// independent request paths.
	remoteAccountsMu sync.Mutex

	// Caches this install's identity (see install_id.go) so the
	// unauthenticated /api/setup/status poll doesn't hit the disk on
	// every client tick.
	installIDMu  sync.Mutex
	installIDVal string

	// In-memory, process-lifetime registry of files staged for the
	// share_file agent tool's frontend/normal-chat delivery path (a
	// download link) — see sendfile.go. Deliberately not persisted: a
	// backend restart simply invalidates any outstanding links, which is
	// an acceptable cost for what's meant to be a short-lived handoff, not
	// a durable file store.
	outboxMu sync.Mutex
	outbox   map[string]outboxEntry
}

// NewApp creates a new App instance.
func NewApp(_ embed.FS, version string) *App {
	wireGlobalActivityHook()
	wireLiveModeActivityHook()
	return &App{
		events:  &eventRing{},
		version: version,
	}
}

// loadDotEnv reads a .env file and sets any unset environment variables from it.
func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		if key != "" && os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}

func (a *App) emitEvent(name string, data ...interface{}) {
	var dataStr string
	if len(data) > 0 {
		dataStr = fmt.Sprint(data...)
	}
	if a.events != nil {
		a.events.push(AppEvent{Name: name, Data: dataStr})
	}
	// What an event carries is mostly something people wrote or were sent: a mail,
	// a reminder, a task. Only errors and sign-ins go into the log in full.
	if strings.HasSuffix(name, "error") || strings.HasPrefix(name, "remote_auth:") {
		logx.Printf("event: %s — %s", name, dataStr)
	} else {
		logx.Printf("event: %s (%d bytes)", name, len(dataStr))
	}
}

// recoverPanic logs and swallows a panic in a background goroutine. An
// unrecovered panic in ANY goroutine — not just main's — crashes the entire
// process (unlike a per-request net/http handler, Go gives no free recover
// for goroutines spawned with a bare `go`), so every long-running or
// fire-and-forget goroutine this package starts needs one of these (or
// recoverStreamPanic, llm.go's streaming-aware counterpart that also signals
// the error to a listening client) as one of its deferred calls. label
// identifies which goroutine panicked in the log.
func recoverPanic(label string) {
	if r := recover(); r != nil {
		stack := debug.Stack()
		logx.Printf("PANIC in %s: %v\n%s", label, r, string(stack))
		logx.NotifyPanic(r, stack)
	}
}

// goRecover starts fn in a new goroutine with recoverPanic deferred around
// it, so a panic anywhere in fn's call chain — including one that reaches
// into another package this one calls into (proactive.Engine.Start,
// routine.RoutineLoop.Start, llama.Server's monitor loop, etc.) — is logged
// and swallowed instead of crashing the whole process. Use this instead of a
// bare `go` for any call that isn't already a `go func() { defer
// recoverPanic(...); ... }()` closure with its own recover.
func goRecover(label string, fn func()) {
	go func() {
		defer recoverPanic(label)
		fn()
	}()
}

// Startup initializes all application subsystems. It must be called once before
// any other method.
func (a *App) Startup(ctx context.Context) {
	a.lifecycleCtx, a.lifecycleCancel = context.WithCancel(ctx)
	a.startedAt = time.Now()

	// Logged here (rather than from the database package's init()) so a
	// caller that redirects log output before calling Startup — like the
	// terminal REPL keeping backend logs out of the interactive session —
	// still catches it; init() always runs before that redirect is possible.
	database.LogStatus()

	loadDotEnv(".env")

	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		logx.Printf("WARN: config: %v", err)
		a.emitEvent("config_load_error", err.Error())
		if cfg == nil {
			cfg = config.Default()
		}
	}
	a.cfg = cfg
	localonly.Set(cfg.OnlyThisComputer)
	a.originalBaseURL = cfg.API.BaseURL
	a.clientMu.Lock()
	a.client = api.NewClient(cfg.API.BaseURL, cfg.API.TimeoutSeconds)
	a.clientMu.Unlock()

	a.clientMu.RLock()
	initClient := a.client
	a.clientMu.RUnlock()
	embeddingFunc := memory.NewEmbeddingFunc(initClient, cfg.API.EmbeddingModel)

	// Closed once the placeholder store below has landed (success or
	// failure) — reconnectEmbeddingIfAlreadyRunning (started further down,
	// once a.llamaEmbedServer exists) waits on this so it always runs
	// *after*, never racing to overwrite a.store first only to have this
	// goroutine clobber it back to the placeholder afterward.
	memStoreReady := make(chan struct{})
	a.memoryStoreReady = memStoreReady

	go func() {
		defer close(memStoreReady)
		defer recoverPanic("Startup/memory.NewStore")
		store, err := memory.NewStore(memory.StoreConfig{
			Dir:                 cfg.Memory.PersistDir,
			Dimension:           cfg.Memory.EmbeddingDimension,
			EmbeddingFunc:       embeddingFunc,
			DreamSettings:       a.dreamSettings,
			RecencyHalfLifeDays: cfg.Memory.RecencyHalfLifeDays,
			SnapshotDir:         config.DataPath("backups"),
		})
		if err != nil {
			logx.Printf("WARN: memory: %v", err)
			a.emitEvent("memory_store_error", err.Error())
			return
		}
		store.SetConsolidationFunc(a.mergeMemoriesLLM)
		store.SetDreamFunc(a.dreamPinnedFactsLLM)
		a.storeMu.Lock()
		a.store = store
		a.storeMu.Unlock()
		logx.Info("Memory store ready")
		a.startMemoryNotes()
	}()

	a.identity = identity.New(cfg.Identity.UserName, cfg.Identity.AssistantName, cfg.Identity.Style, cfg.Identity.SystemRole, cfg.Identity.MinimalMode)
	a.identity.SetLearnedStyleNotes(cfg.Identity.LearnedStyleNotes)
	a.identity.SetMinimalModeOverrides(
		cfg.Identity.MinimalModeKeepPersona,
		cfg.Identity.MinimalModeKeepCapabilities,
		cfg.Identity.MinimalModeKeepPassive,
		cfg.Identity.MinimalModeKeepProactive,
	)

	moodCfg := moodpkg.Config{
		Enabled:          a.cfg.Mood.Enabled,
		Alpha:            a.cfg.Mood.Alpha,
		Beta:             a.cfg.Mood.Beta,
		SigmaMin:         a.cfg.Mood.SigmaMin,
		SigmaMax:         a.cfg.Mood.SigmaMax,
		DBPath:           config.DataPath("mood", "mood.db"),
		SelfInterest:     a.cfg.Mood.SelfInterest,
		SystemManagement: a.cfg.Mood.SystemManagement,
	}
	if moodEngine, err := moodpkg.New(moodCfg); err != nil {
		logx.Printf("mood engine başlatılamadı (devre dışı): %v", err)
	} else {
		a.mood = moodEngine
	}

	sm, err := sessions.NewManager(config.DataPath("sessions"))
	if err != nil {
		logx.Printf("WARN: sessions: %v", err)
		a.emitEvent("sessions_manager_error", err.Error())
	}
	a.sessionsMu.Lock()
	a.sessions = sm
	a.sessionsMu.Unlock()

	if obsStore, oerr := observer.NewStore(observer.StoreConfig{Dir: config.DataPath("profile")}); oerr != nil {
		logx.Printf("WARN: observer: %v", oerr)
		a.emitEvent("observer_store_error", oerr.Error())
	} else {
		a.observerStore = obsStore
	}
	a.observerRecorder = observer.NewRecorder(a.observerStore)
	a.observerPatterns = observer.NewPatternStore(config.DataPath("profile", "patterns.json"))
	a.observerAnalyzer = observer.NewAnalyzer(a.observerStore, a.observerPatterns)
	if a.observerStore != nil {
		goRecover("runObserverAnalysis", func() { a.runObserverAnalysis(a.lifecycleCtx) })
	}

	goRecover("startClientSweep", func() { a.startClientSweep(a.lifecycleCtx) })

	a.proactivePending = proactive.NewPendingStore(config.DataPath("profile", "pending.json"))
	a.proactiveEngine = proactive.NewEngine(
		proactive.Config{},
		a.observerPatterns,
		a.proactivePending,
		a.proactiveDecide,
		a.proactiveEmit,
		a.proactiveLevel,
	)
	goRecover("proactiveEngine.Start", func() { a.proactiveEngine.Start(a.lifecycleCtx) })

	a.initLearning(ctx)
	a.initTwin()
	a.initMail(a.lifecycleCtx)
	a.initRoutines(ctx)
	a.initStats()
	a.initTelemetry() // after initStats: it reads the usage store; sends nothing until the person agrees
	a.initSwarm()

	// An app update may have bundled engines newer than the ones downloaded
	// earlier; those must not keep shadowing them. Quick, and before any engine starts.
	a.pruneDownloadedEngines()
	a.dropFallbackEngine()

	a.modelStore = modelstore.New(cfg.Llama.ModelsDir)
	a.llamaServer = llama.NewServer(cfg.Llama.Port, cfg.Llama.CtxSize)
	a.llamaEmbedServer = llama.NewServer(cfg.Llama.EmbeddingPort, 512)
	a.llamaServer.SetExitHook(func(err error) { telemetry.NoteExit("llama", llama.ClassifyExit(err)) })
	a.llamaEmbedServer.SetExitHook(func(err error) { telemetry.NoteExit("embedding", llama.ClassifyExit(err)) })
	a.llamaInstaller = llama.NewInstaller(config.DataDir())

	// Buffered generously: a single worker drains this and each save can block up
	// to 10s on a slow embedding endpoint, so a burst of replies must not overflow
	// and silently drop interactions from long-term memory.
	a.memorySaveCh = make(chan saveTask, 1024)
	a.memorySaveWg.Add(1)
	go func() {
		defer a.memorySaveWg.Done()
		defer recoverPanic("memorySaveWorker")
		a.memorySaveWorker()
	}()

	a.resumeRemoteAccess()

	goRecover("startSTTServer", a.startSTTServer)
	goRecover("sealStoredImages", a.sealStoredImages)
	a.initTTS()
	a.initTTSProviders()
	a.initSTTProviders()
	a.initLiveModeEngines()
	a.ttsVoiceStore = tts.NewVoiceStore(config.DataPath("tts_voices"))

	// Wait for the placeholder store before wiring the real embedding client.
	// One owner handles boot and crash recovery; manual starts/stops share its lock.
	goRecover("superviseEmbedding", func() {
		select {
		case <-a.lifecycleCtx.Done():
			return
		case <-memStoreReady:
		}
		a.superviseEmbedding(a.lifecycleCtx, 30*time.Second)
	})
	goRecover("runAutoBackups", func() { a.runAutoBackups(a.lifecycleCtx) })

	a.skipMessageReadingNotice()

	a.startWhatsAppAtLaunch()

	// Auto-reconnect Telegram only when the user had it explicitly enabled
	// (unlike WhatsApp, a saved-but-paused bot token must NOT silently
	// resume polling on every restart — see StopTelegram's doc comment).
	a.tgMu.Lock()
	a.tgStore = telegram.NewStore(config.DataPath("telegram.json"), nil)
	if a.telegramHasStoredToken() {
		a.initTelegram()
	}
	a.tgMu.Unlock()
	a.startApprovalBridge()
	a.startFollowUpRadar()

	// Shared with reinitProviderAndOrchestra (providers.go), which ImportData
	// and cloud restore call after replacing providers.json/orchestra.json on
	// disk — keeping this as one code path means the two can't drift apart.
	purgeLegacySubscriptionData()
	a.reinitProviderAndOrchestra()
	// The models.dev catalogue is the last source of a model's context window
	// (provider.CachedContextWindow reads it without downloading); load it off
	// the startup path. Ensure keeps the last good disk snapshot offline.
	if n := a.cfg.Llama.MaxContextTokens; n > 0 {
		logx.Printf("config: llama.max_context_tokens=%d overrides the context window of EVERY model (cloud ones too); set it to 0 for the models' real windows", n)
	}
	// MEMO_CATALOG_PRELOAD=off skips it (the e2e harness: its tests write their
	// own catalogue snapshot and must stay offline); =needed reads it only for a
	// model whose vendor does not say how large its window is, and lets go of it
	// again: a service that waits all day should not hold 19 MB for that.
	switch os.Getenv("MEMO_CATALOG_PRELOAD") {
	case "off":
	case "needed":
		routecatalog.WhenNeeded.Store(true)
	default:
		goRecover("loadModelCatalog", func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			routecatalog.Shared().Ensure(ctx)
		})
	}
	// The local chat model of the last session, once it is known who answers.
	goRecover("autoStartLocalModel", a.autoStartLocalModel)
	goRecover("bringChosenModel", a.bringChosenModel)
	goRecover("followDeskNotes", func() { a.followDeskNotes(a.lifecycle()) })
	// Subscriptions: if a vendor account is already signed in, bring the
	// bundled CLIProxyAPI sidecar up in the background and (re)register its
	// provider with the sidecar's current port/key. Never blocks startup.
	goRecover("startSubscriptions", a.startSubscriptions)
	goRecover("leadToSignIn", a.leadToSignIn)
	tools.Configurator = a
	tools.Routines = routineToolAdapter{a}
	tools.FileSender = fileToolAdapter{a}
	tools.SelfDrivingTasks = selfDrivingTaskToolAdapter{a}
	tools.TaskMdEditor = taskMdEditorAdapter{a}
	tools.TaskStatus = taskStatusToolAdapter{a}
	tools.PlanSaver = planSaverAdapter{a}
	tools.ProjectSkills = projectSkillToolAdapter{a}
	tools.Skills = skillToolAdapter{a}
	tools.Memories = memoryToolAdapter{a}

	basePath := a.defaultWorkspaceDir()
	a.providerMu.RLock()
	providerRouter, providerCfgMgr := a.providerRouter, a.providerCfgMgr
	a.providerMu.RUnlock()
	// Beta-only agent tools (open_app, browser_*) and the prompt text that
	// mentions them ask this on every call, so the Settings switch takes effect
	// on the next turn.
	beta.SetGate(a.GetBeta)
	a.agentExecutor = agent.NewExecutor(basePath, providerRouter, providerCfgMgr, a.getSessionManager())
	a.agentExecutor.SetProjectChecker(a.projectManager())
	a.agentExecutor.SetBypassPermissions(a.cfg.Mood.SystemManagement)
	a.agentExecutor.SetMaxIterations(a.cfg.AgentMode.MaxIterations)
	a.agentExecutor.SetContextBudget(a.cfg.AgentMode.ContextBudgetTokens)
	a.agentExecutor.SetMaxContinuations(a.cfg.AgentMode.MaxContinuations)
	// Restored from config rather than hardcoded off: the toggle is
	// persisted by SetAgentEnabled now (see config.AgentModeConfig), so a
	// backend restart no longer silently drops agent mode while every
	// client still shows it on.
	a.agentEnabled = a.cfg.AgentMode.Enabled
	logx.Printf("Agent mode initialized (enabled=%v)", a.agentEnabled)
	a.webSearchExecutor = agent.NewWebSearchExecutor(a.agentExecutor)

	a.browserMgr = browserengine.New(a.cfg.Browser.KeepAlive)
	websearch.Browser = a.browserMgr
	tools.InteractiveBrowser = browserToolAdapter{a.browserMgr}

	tlStore, err := taskloop.NewStore(config.DataPath("tasklists"))
	if err != nil {
		logx.Printf("WARN: taskloop store: %v", err)
	} else {
		a.taskloopStore = tlStore
		a.taskRunCfgs = make(map[string]*taskRunConfig)
		a.initTaskNotifyBus()
		a.taskloopEngine = taskloop.NewEngine(
			tlStore,
			a.buildTaskLoopRunWorker(),
			a.buildTaskLoopReviewChief(),
			// Deliberately a no-op: this used to call
			// a.agentExecutor.SetBypassPermissions(v) directly, but
			// a.agentExecutor is the SAME executor every interactive chat /
			// WhatsApp / Telegram agent-mode call runs through
			// (callAgentStream's default exec, see llm.go). That meant any
			// unrelated agent-mode message sent while ANY task list was
			// running had its tool-permission prompt silently skipped for
			// the whole list's run — a real permission bypass reachable by
			// just starting a Self-Driving task. Every task-owned executor
			// already sets its own SetBypassPermissions(true) individually
			// (buildTaskRunConfig, tasklist_escalate.go, tasklist_stepexec.go,
			// tasklist_planner.go, subagent_runner.go) — the shared
			// interactive executor must never be touched by this ref-counted
			// toggle. The "fallback-to-global path" this once covered
			// (buildTaskRunConfig failing to resolve a provider) can't reach
			// a tool call anyway: callAgentStream's non-task branch calls the
			// same resolveAgentProvider() and fails identically before exec
			// is ever used.
			func(v bool) {},
			func(name, data string) {
				a.emitEvent(name, data)
				a.dispatchTaskEvent(name, data)
				a.publishTaskEvent(name, data)
				// Drop a list's provider snapshot once it stops making
				// progress, so a resume re-snapshots from the current global
				// provider. data is "listID" or "listID:extra".
				switch name {
				case "tasklist:finished", "taskloop:cancelled", "taskloop:paused", "taskloop:waiting_user":
					id := data
					if i := strings.IndexByte(id, ':'); i >= 0 {
						id = id[:i]
					}
					a.clearTaskRunConfig(id)
				}
				if name == "tasklist:finished" {
					a.postTaskFinishMessage(data)
				}
			},
			taskloop.WithRuleReader(taskloop.ReadRules),
			taskloop.WithSystemGuidance(a.memoSystemGuidance),
			taskloop.WithProjectPathFn(func(chatID string) string {
				if sm := a.getSessionManager(); sm != nil {
					return sm.GetProjectPath(chatID)
				}
				return ""
			}),
			taskloop.WithWorkerConfigHook(a.taskRunConfigFor),
			taskloop.WithSelfHeal(a.healTaskProvider),
			taskloop.WithModelLabel(a.taskModelLabel),
			taskloop.WithText(a.t),
			taskloop.WithPlanConfig(a.planTaskConfig),
			taskloop.WithRetryScheduler(taskloop.DefaultRetryInterval),
			// v4.5.0 planner/executor mode — only engaged for a list whose
			// Mode == ModePlanner; worker-mode lists never touch this path.
			taskloop.WithPlanner(a.planTask),
			taskloop.WithStepRunner(a.runPlanStep),
			taskloop.WithAcceptanceChecker(a.acceptancecheck),
			taskloop.WithStateCompactor(a.compactPlanState),
			taskloop.WithEscalator(a.escalateStep),
			taskloop.WithGranularity(a.cfg.TaskLoop.StepGranularity),
			taskloop.WithAutoApprovePlan(a.cfg.TaskLoop.AutoApprovePlan),
			taskloop.WithMaxParallelSteps(a.cfg.TaskLoop.MaxParallelSteps),
			taskloop.WithMaxExecutorAttempts(a.cfg.TaskLoop.MaxExecutorAttempts),
			taskloop.WithStateMaxTokens(a.cfg.TaskLoop.HandoffStateMaxTokens),
			taskloop.WithMaxConcurrentLists(a.cfg.TaskLoop.MaxConcurrentLists),
		)
		if a.cfg != nil && a.cfg.TaskLoop.SubAgents {
			// Applied after construction (rather than inline above) only so the
			// whole block stays behind the config gate.
			orch := taskloop.NewSubAgentOrchestrator(&appSubAgentRunner{a: a}, 3)
			taskloop.WithSubAgents(orch, a.resolveSubAgentSpecs)(a.taskloopEngine)
		}
		// Re-arm any list left parked in a retry-driven wait by a previous run
		// (rate limit, or an offline escalation queued for a cloud re-plan).
		for _, info := range tlStore.List() {
			if info.Status == "waiting-limit" || info.Status == "waiting-escalation" {
				a.taskloopEngine.ArmRetry(info.ID)
				logx.Printf("taskloop: re-armed retry for %s (%s)", info.ID, info.Status)
			}
		}
		logx.Info("Task loop engine initialized")
	}

	a.skillManager = skill.NewManager(config.DataDir())
	// Ship the built-in memo-system skill: write it to disk if absent so it is
	// discovered like any other skill. Deleting it is allowed — it comes back
	// on the next start.
	if created, err := skill.MaterializeEmbedded(a.skillManager, "memo-system", skills.MemoSystemFS); err != nil {
		logx.Printf("skill: materialize memo-system: %v", err)
	} else if created {
		logx.Info("skill: materialized built-in memo-system skill")
	}
	if err := a.skillManager.Discover(); err != nil {
		logx.Printf("skill: discover error: %v", err)
	}
	a.skillManager.SetToolRegistrar(newSkillToolRegistrar(a.agentExecutor.Registry(), a.skillManager))
	// Tool result strings (internal/agent/tools) read the UI language from
	// their own process-wide setting — seed it from config at startup;
	// SetUILanguage keeps it in sync on later changes.
	tools.SetUILanguage(a.cfg.Identity.UILanguage)
	// Same seeding for the llama.cpp installer's progress/error strings.
	llama.SetUILanguage(a.cfg.Identity.UILanguage)
	// Register every discovered skill's tools unconditionally — which chat
	// can actually see/use one is a per-chat decision (Session.ActiveSkills)
	// made at dispatch time, not at registration time. See
	// skill.Manager.RegisterAllTools's doc comment.
	a.skillManager.RegisterAllTools()
	if result, err := skill.SyncExternalSkills(a.skillManager, skill.KnownExternalSources()); err != nil {
		logx.Printf("skill: external sync error: %v", err)
	} else if len(result.Imported) > 0 || len(result.Updated) > 0 {
		logx.Printf("skill: imported from external tools — new: %v, updated: %v", result.Imported, result.Updated)
	}
	logx.Info("Skill manager initialized")

	a.initChatSubAgents()
	logx.Info("Memo ready")
}

// RequireLocalKey makes the web server ask the programs on this computer for key
// (package localkey). Call it before StartWebServerHTTP.
func (a *App) RequireLocalKey(key string) { a.localKey = key }

// StartWebServerHTTP starts a plain HTTP API server for the Flutter desktop frontend.
// Returns an error if the port is already in use (e.g. another Memo instance is running).
func (a *App) StartWebServerHTTP(port int) error {
	addr := "127.0.0.1"
	if a.remoteAccessEnabled {
		addr = "0.0.0.0"
	}
	ws := webserver.New(a)
	ws.RequireLocalKey(a.localKey)
	if err := ws.StartHTTPWithAddr(port, addr); err != nil {
		return fmt.Errorf("cannot start server on %s:%d: %w", addr, port, err)
	}
	a.webMu.Lock()
	a.webServer = ws
	a.webMu.Unlock()

	// Tailscale tunnel auto-start (embedded, stable URL). Must run after
	// a.webServer is set: startupTailscale checks getWebServer().IsRunning()
	// to proxy to the actual bound port, and previously ran from Startup()
	// — which always completes and returns *before* this method is even
	// called (see main.go) — so getWebServer() was always nil and the
	// auto-start silently never did anything.
	goRecover("startupTailscale", a.startupTailscale)

	// Only now: Claude Code may use this backend once it answers.
	a.resumeClaudeCodeCLI()

	return nil
}

// shutdownTimeout bounds Shutdown()'s total worst case. If graceful cleanup
// (a wedged subprocess, a stuck network call in a queued memory save, etc.)
// doesn't finish in time, the process force-exits anyway — closing the app
// must always actually close it, not hang around indefinitely.
//
// Both vars (not consts) so a test can shrink the timeout and swap in a
// non-terminating hook to exercise the "timeout wins the race" branch
// without actually killing the test binary.
var (
	shutdownPreEngineTimeout = 5 * time.Second
	shutdownTimeout          = 15 * time.Second
	shutdownForceExit        = os.Exit
	// shutdownCleanup is the cleanup step itself, indirected so a test can
	// substitute one that genuinely never finishes. The watchdog branch used
	// to be exercised by shrinking shutdownTimeout to 1ns instead, which is a
	// scheduler race rather than a guarantee: when both select cases are
	// ready Go picks uniformly at random, and under -race on a loaded CI
	// runner the runtime can deliver the already-expired timer later than the
	// cleanup goroutine finishes. That flaked in CI — the test logged "Memo
	// shutdown completed" (only reachable from the <-done branch) and then
	// failed waiting for a force-exit that had already lost the race.
	shutdownCleanup = (*App).shutdownSync
)

// Shutdown cleans up all running background processes and servers.
func (a *App) Shutdown(ctx context.Context) {
	a.shutdownOnce.Do(func() {
		// Read on the caller's goroutine, not inside the one below, so a
		// test restoring the var afterwards is properly ordered against it
		// instead of racing a background read.
		cleanup := shutdownCleanup
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer recoverPanic("Shutdown/shutdownSync")
			cleanup(a, ctx)
		}()

		select {
		case <-done:
			logx.Info("Memo shutdown completed")
		case <-time.After(shutdownTimeout):
			logx.Printf("WARN: shutdown exceeded %v, forcing exit", shutdownTimeout)
			shutdownForceExit(1)
		}
	})
}

func waitBounded(ctx context.Context, fn func(), label string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer recoverPanic("shutdownSync/" + label)
		fn()
	}()
	select {
	case <-done:
	case <-ctx.Done():
		logx.Printf("WARN: shutdown: %s exceeded pre-engine budget (%v)", label, ctx.Err())
	}
}

// shutdownSync performs the actual cleanup. Split out from Shutdown so the
// watchdog above can bound it without recursing into shutdownOnce.
func (a *App) shutdownSync(ctx context.Context) {
	logx.Info("Memo shutting down, cleaning up background processes...")

	preBudget := shutdownPreEngineTimeout
	if preBudget <= 0 {
		preBudget = 5 * time.Second
	}
	preCtx, preCancel := context.WithTimeout(ctx, preBudget)
	defer preCancel()

	// Stop all running task lists and chat subagents bounded by preBudget so
	// hung pre-engine work cannot starve SQLite store.Close() or engine stops.
	if a.taskloopEngine != nil {
		waitBounded(preCtx, func() { a.taskloopEngine.Shutdown(preCtx) }, "taskloop shutdown")
	}

	if a.chatSubAgents != nil {
		waitBounded(preCtx, func() {
			if err := a.chatSubAgents.Shutdown(preCtx); err != nil {
				logx.Printf("subagent shutdown: %v", err)
			}
		}, "subagent shutdown")
	}

	// Cancel lifecycle context to stop all goroutines (proactive engine, calendar
	// reminders, WhatsApp intent loop, observer analysis, etc.)
	if a.lifecycleCancel != nil {
		a.lifecycleCancel()
	}
	waitBounded(preCtx, a.subAgentDispatchWG.Wait, "subagent dispatch wait")
	// A chat-title generation may still be mid-flight (an LLM call, then a
	// write to the session store). Wait at most the remaining pre-engine budget
	// (capped at 2s) so it cannot starve store.Close() or engine stops.
	bgWait := 2 * time.Second
	if preBudget < bgWait {
		bgWait = preBudget
	}
	if !a.waitBackground(bgWait) {
		logx.Printf("WARN: shutdown: follow-up work (chat title) still running after %v", bgWait)
	}

	a.webMu.RLock()
	webSrv := a.webServer
	a.webMu.RUnlock()
	if webSrv != nil {
		// Not without a server of our own: a second Memo that lost the race for
		// the port also shuts down, while the first one goes on serving.
		a.suspendClaudeCodeCLI()
		if err := webSrv.Stop(); err != nil {
			logx.Printf("webserver shutdown: %v", err)
		}
	}

	// Now that all HTTP handlers (including streaming goroutines) have
	// finished, it is safe to close memorySaveCh — no more sends will occur.
	close(a.memorySaveCh)
	a.memorySaveWg.Wait()

	a.embeddingMu.Lock()
	if a.llamaEmbedServer != nil && a.llamaEmbedServer.IsRunning() {
		_ = a.llamaEmbedServer.Stop()
	}
	a.embeddingMu.Unlock()

	a.stopMemoryNotes()
	a.storeMu.Lock()
	if a.store != nil {
		if err := a.store.Close(); err != nil {
			logx.Printf("memory store shutdown: %v", err)
		}
		a.store = nil
	}
	a.storeMu.Unlock()

	// These subsystems are independent of each other, so stop them
	// concurrently instead of one after another. Each already has its own
	// bounded graceful-then-force-kill window (e.g. llama.Server.Stop()'s
	// 5s) — running them in parallel rather than sequentially is what keeps
	// a normal shutdown fast even with several active at once.
	var wg sync.WaitGroup
	stop := func(name string, fn func() error) {
		if fn == nil {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverPanic("shutdownSync/" + name)
			if err := fn(); err != nil {
				logx.Printf("%s shutdown: %v", name, err)
			}
		}()
	}

	a.whisperMu.RLock()
	ws := a.whisperServer
	a.whisperMu.RUnlock()
	if ws != nil {
		stop("whisper", ws.Stop)
	}
	if a.llamaServer != nil && a.llamaServer.IsRunning() {
		stop("llama chat", a.llamaServer.Stop)
	}
	if a.browserMgr != nil {
		stop("browser engine", a.browserMgr.Stop)
		stop("browser session", a.browserMgr.StopSession)
	}
	// The web-chat browsers (Beta) are separate Chromium processes with their
	// own profiles; they must not outlive Memo.
	stop("web chat browsers", func() error { webchat.CloseAll(); return nil })
	if a.swarmServer != nil {
		stop("swarm coordinator", a.swarmServer.Stop)
	}
	if a.swarmWorker != nil {
		stop("swarm worker", a.swarmWorker.Stop)
	}
	stop("ngrok", func() error { a.stopNgrok(); return nil })
	stop("subscriptions sidecar", func() error { a.stopSubscriptions(); return nil })
	stop("tailscale", func() error { a.stopTailscale(); return nil })
	if a.observerStore != nil {
		stop("observer", a.observerStore.Close)
	}
	stop("twin", a.closeTwin)
	if a.calendarStore != nil {
		stop("calendar", a.calendarStore.Close)
	}
	if a.statsStore != nil {
		stop("stats", a.statsStore.Close)
	}
	if a.mood != nil {
		stop("mood", a.mood.Close)
	}
	wg.Wait()

	stopRecordingProcess()
}

// WebServerPort returns the active web server port, or 0 if not running.
func (a *App) WebServerPort() int {
	a.webMu.RLock()
	defer a.webMu.RUnlock()
	if a.webServer != nil {
		return a.webServer.GetPort()
	}
	return 0
}

// getWebServer returns the current web server under read lock.
func (a *App) getWebServer() *webserver.Server {
	a.webMu.RLock()
	defer a.webMu.RUnlock()
	return a.webServer
}

// setWebServer atomically sets the web server under write lock.
func (a *App) setWebServer(s *webserver.Server) {
	a.webMu.Lock()
	a.webServer = s
	a.webMu.Unlock()
}

// runObserverAnalysis runs the learning system's analysis loop.
func (a *App) runObserverAnalysis(ctx context.Context) {
	// Wait 30s before the first analysis pass, but react to shutdown
	// immediately rather than sitting on the timer — a plain time.After
	// case in the select below would technically still respond right away
	// (select doesn't block behind the "slower" case), but it also leaks
	// the timer for up to 30s after we've already returned. Use an explicit
	// timer we can stop so ctx.Done() gets a prompt, leak-free response.
	startupTimer := time.NewTimer(30 * time.Second)
	defer startupTimer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-startupTimer.C:
	}

	analyze := func() {
		if err := a.observerAnalyzer.Run(ctx); err != nil {
			logx.Printf("OBSERVER: analysis: %v", err)
		}
		if a.observerStore != nil {
			if _, err := a.observerStore.Prune(time.Now().Add(-observer.AnalysisWindow)); err != nil {
				logx.Printf("OBSERVER: prune: %v", err)
			}
		}
	}

	analyze()

	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			analyze()
		}
	}
}

// GetEvents returns recent background events for the frontend to display.
func (a *App) GetEvents() []map[string]string {
	evs := a.events.snapshot()
	out := make([]map[string]string, len(evs))
	for i, e := range evs {
		out[i] = map[string]string{"name": e.Name, "data": e.Data, "seq": strconv.FormatUint(e.Seq, 10)}
	}
	return out
}

// Interface assertion: App must implement FullBridge.
var _ webserver.FullBridge = (*App)(nil)
