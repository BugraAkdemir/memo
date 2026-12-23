package taskloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"memo/internal/logx"
	"memo/internal/truncate"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// plannerMaxAttempts is how many times runPlanExec retries the planner call
// (stream stall / 429 / network / bad JSON) before failing the list.
const plannerMaxAttempts = 3

// chatBusyWait / maxChatBusyWaits bound processItem's wait when the list's own
// chat is occupied by another turn (ErrChatBusy). The host already queues for
// minutes before reporting busy, so these only cover the case where it gave up.
var (
	chatBusyWait     = 30 * time.Second
	maxChatBusyWaits = 3
)

type RunWorker func(ctx context.Context, chatID, prompt string) (string, error)
type ReviewChief func(ctx context.Context, itemText, workerOutput string) (approved bool, feedback string, err error)
type BypassSetter func(bool)

// Planner turns a task list's items into a reviewed Plan for "planlayıcı"
// mode. projectRoot / preamble carry the repo rules already assembled by
// buildPlanningPreamble; granularity is "intent" | "literal" | "hybrid".
type Planner func(ctx context.Context, listID, chatID, projectRoot, preamble string, items []string, granularity string) (*Plan, error)

// StepRunner executes one plan step (a fresh ephemeral coder turn). stateDoc
// is the running project-state handoff (empty until Phase B wires it).
type StepRunner func(ctx context.Context, listID string, step PlanStep, stateDoc string) (output string, err error)

// AcceptanceChecker verifies a step's acceptance checks after the coder ran.
type AcceptanceChecker func(ctx context.Context, listID string, step PlanStep) (pass bool, detail string, err error)

// Escalator re-plans one failed step (a targeted cloud call). It returns the
// replacement steps, or an error. A network error signals "offline" — the
// engine then parks the list in waiting-escalation and retries on resume.
type Escalator func(ctx context.Context, listID string, step PlanStep, failure EscalationInput) ([]PlanStep, error)

type Engine struct {
	store        *Store
	runWorker    RunWorker
	reviewChief  ReviewChief
	setBypass    BypassSetter
	onEvent      func(name, data string)
	mu           sync.Mutex
	activeCount  int
	active       map[string]context.CancelFunc
	runWG        sync.WaitGroup // tracks every live run() goroutine — see Shutdown
	shuttingDown bool           // set once by Shutdown; Start refuses afterwards

	// Optional hooks wired via EngineOption. All nil-safe.
	ruleReader       func(projectRoot string) (string, error)
	systemGuidance   func() string
	projectPathFn    func(chatID string) string
	workerConfigHook func(ctx context.Context, listID string) context.Context
	selfHeal         func(ctx context.Context, listID string, workerErr error) bool
	modelLabelFn     func(listID string) string // "provider/model" for the activity log; nil-safe
	text             func(tr, en string) string // picks the interface language; see txt
	planConfig       func(ctx context.Context, listID, chatID string, items []string) error
	retry            *RetryScheduler
	subOrch          *SubAgentOrchestrator
	subSpecs         func(ctx context.Context, itemText, feedback string) []SubAgentSpec

	// v4.5.0 planner/executor mode (all nil/zero-safe; only used when a list's
	// Mode == ModePlanner and a Planner is configured).
	planner        Planner
	stepRunner     StepRunner
	acceptChecker  AcceptanceChecker
	stateCompactor func(ctx context.Context, listID, current string) (string, error)
	escalator      Escalator

	// planexec tunables — mutable at runtime via ApplyConfig, so read them
	// through the guarded accessors below, never the fields directly.
	cfgMu          sync.RWMutex
	granularity    string
	autoApprove    bool
	maxPar         int
	maxAttempts    int
	stateMaxTokens int
	maxConcurrent  int // task lists allowed to run at once; 0 = unlimited

	rtMu     sync.RWMutex
	runtimes map[string]*listRuntime

	skipReq map[string]bool // list IDs whose current item the user asked to skip

	// transientAttempts counts escalating wait-and-retry rounds already spent on
	// the current stuck episode, keyed by listID+"\x00"+itemID. Guarded by rtMu.
	transientAttempts map[string]int
	// transientRetryDelays is the escalating backoff for a transient provider
	// fault when the provider lock is on: wait delays[0], retry the same
	// provider; wait delays[1], retry once more; then leave the item stuck.
	transientRetryDelays []time.Duration
}

// EngineOption configures optional Engine behaviour without breaking the
// positional constructor.
type EngineOption func(*Engine)

// WithRuleReader supplies the function the planning phase uses to read a
// project's own rule files (AGENTS.md / CLAUDE.md / …). Without it the loop
// simply skips repo-rule injection.
func WithRuleReader(fn func(projectRoot string) (string, error)) EngineOption {
	return func(e *Engine) { e.ruleReader = fn }
}

// WithSystemGuidance supplies the built-in memo-system skill text prepended to
// every worker item during planning.
func WithSystemGuidance(fn func() string) EngineOption {
	return func(e *Engine) { e.systemGuidance = fn }
}

// WithProjectPathFn resolves a task list's agent chat ID to the on-disk
// project root, so the planning phase knows where to look for rule files.
func WithProjectPathFn(fn func(chatID string) string) EngineOption {
	return func(e *Engine) { e.projectPathFn = fn }
}

// WithWorkerConfigHook lets the host wrap the context handed to each worker
// turn — used to attach a task-local provider/model snapshot so the loop runs
// against a fixed provider independent of the user's global setting. Nil-safe;
// without it the worker turn uses whatever the host's default path resolves.
func WithWorkerConfigHook(fn func(ctx context.Context, listID string) context.Context) EngineOption {
	return func(e *Engine) { e.workerConfigHook = fn }
}

// WithSelfHeal supplies a callback invoked when a worker turn errors. If it
// returns true it has repaired the task's config (e.g. switched to another
// provider) and the item is retried; false means the error stands and the
// item is marked stuck. Nil-safe.
func WithSelfHeal(fn func(ctx context.Context, listID string, workerErr error) bool) EngineOption {
	return func(e *Engine) { e.selfHeal = fn }
}

// WithModelLabel supplies a "which provider/model is this list running on"
// lookup, surfaced as a "model" activity-log line when execution begins and
// whenever the provider changes. Nil-safe.
func WithModelLabel(fn func(listID string) string) EngineOption {
	return func(e *Engine) { e.modelLabelFn = fn }
}

// WithText supplies the choice between a Turkish and an English sentence for
// everything a person reads: errors, the reason an item stopped, activity lines.
func WithText(fn func(tr, en string) string) EngineOption {
	return func(e *Engine) { e.text = fn }
}

func (e *Engine) txt(tr, en string) string {
	if e.text == nil {
		return tr
	}
	return e.text(tr, en)
}

// emitModelLine writes the current provider/model into the activity log, if a
// label lookup is wired and returns something.
func (e *Engine) emitModelLine(listID string) {
	if e.modelLabelFn == nil {
		return
	}
	if label := strings.TrimSpace(e.modelLabelFn(listID)); label != "" {
		e.emitActivity(listID, "model", "Model: "+label)
	}
}

// WithPlanConfig supplies a callback run once during the planning phase,
// before any item executes, letting the host choose this task's provider /
// model / Orchestra setup autonomously. Its error is logged and ignored — a
// planning-config failure must never block the task. Nil-safe.
func WithPlanConfig(fn func(ctx context.Context, listID, chatID string, items []string) error) EngineOption {
	return func(e *Engine) { e.planConfig = fn }
}

// WithRetryScheduler enables rate-limit handling: on a 429/quota worker error
// the list is parked in "waiting-limit" and a one-shot timer (interval, or
// DefaultRetryInterval when <= 0) later re-enters the loop from the same item.
func WithRetryScheduler(interval time.Duration) EngineOption {
	return func(e *Engine) {
		e.retry = NewRetryScheduler(interval, func(listID string) {
			if err := e.Start(context.Background(), listID); err != nil {
				logx.Printf("TASKLOOP: retry resume %s: %v", listID, err)
			}
		})
	}
}

// WithSubAgents enables fan-out: for an item shouldSpawn() considers large,
// the loop resolves specs using the list context and complete worker prompt
// (project rules, item, prior output and feedback), then runs them through orch
// instead of a single worker turn. Both must be non-nil to take effect.
func WithSubAgents(orch *SubAgentOrchestrator, specFn func(ctx context.Context, itemText, feedback string) []SubAgentSpec) EngineOption {
	return func(e *Engine) {
		e.subOrch = orch
		e.subSpecs = specFn
	}
}

// ArmRetry parks listID's wait timer without a preceding worker error — used
// on startup to re-arm lists found persisted in "waiting-limit". No-op if no
// retry scheduler is configured.
func (e *Engine) ArmRetry(listID string) {
	e.retry.Arm(listID)
}

// WithPlanner enables "planlayıcı" mode: for a list whose Mode == ModePlanner
// the loop asks fn for a Plan, writes Plan.md, waits for approval (unless
// WithAutoApprovePlan), then runs the plan's steps via the StepRunner.
func WithPlanner(fn Planner) EngineOption { return func(e *Engine) { e.planner = fn } }

// WithStepRunner supplies the per-step coder turn for planner mode.
func WithStepRunner(fn StepRunner) EngineOption { return func(e *Engine) { e.stepRunner = fn } }

// WithAcceptanceChecker supplies the post-step verification for planner mode.
func WithAcceptanceChecker(fn AcceptanceChecker) EngineOption {
	return func(e *Engine) { e.acceptChecker = fn }
}

// WithGranularity sets the planner's step granularity ("intent"|"literal"|"hybrid").
func WithGranularity(g string) EngineOption { return func(e *Engine) { e.granularity = g } }

// WithAutoApprovePlan skips the plan approval gate.
func WithAutoApprovePlan(v bool) EngineOption { return func(e *Engine) { e.autoApprove = v } }

// WithMaxParallelSteps caps how many ready steps run at once (default 1).
func WithMaxParallelSteps(n int) EngineOption {
	return func(e *Engine) {
		if n > 0 {
			e.maxPar = n
		}
	}
}

// WithStateCompactor supplies a summariser for the running state doc, called
// when it grows past WithStateMaxTokens. Without it an oversized state doc is
// just truncated.
func WithStateCompactor(fn func(ctx context.Context, listID, current string) (string, error)) EngineOption {
	return func(e *Engine) { e.stateCompactor = fn }
}

// WithStateMaxTokens sets the state-doc size (approx tokens) that triggers
// compaction. 0 disables it.
func WithStateMaxTokens(n int) EngineOption { return func(e *Engine) { e.stateMaxTokens = n } }

// WithEscalator enables the escalation valve: after a step has failed
// WithMaxExecutorAttempts times it is re-planned by fn instead of just going
// stuck. Requires a RetryScheduler for the offline-park path.
func WithEscalator(fn Escalator) EngineOption { return func(e *Engine) { e.escalator = fn } }

// WithMaxExecutorAttempts sets how many times a step's coder turn may fail
// before it escalates (default 3).
func WithMaxExecutorAttempts(n int) EngineOption {
	return func(e *Engine) {
		if n > 0 {
			e.maxAttempts = n
		}
	}
}

// WithMaxConcurrentLists caps how many task lists Start will allow to run at
// once. 0 (the default) is unlimited.
func WithMaxConcurrentLists(n int) EngineOption {
	return func(e *Engine) {
		if n > 0 {
			e.maxConcurrent = n
		}
	}
}

func NewEngine(store *Store, runWorker RunWorker, reviewChief ReviewChief, setBypass BypassSetter, onEvent func(name, data string), opts ...EngineOption) *Engine {
	e := &Engine{
		store:                store,
		runWorker:            runWorker,
		reviewChief:          reviewChief,
		setBypass:            setBypass,
		onEvent:              onEvent,
		active:               make(map[string]context.CancelFunc),
		skipReq:              make(map[string]bool),
		transientAttempts:    make(map[string]int),
		transientRetryDelays: []time.Duration{5 * time.Minute, 10 * time.Minute},
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// WithTransientRetryDelays overrides the escalating backoff used when a
// provider-locked task hits a transient fault (default 5m, then 10m). Tests
// shrink these; an empty slice disables wait-and-retry (straight to stuck).
func WithTransientRetryDelays(d ...time.Duration) EngineOption {
	return func(e *Engine) { e.transientRetryDelays = append([]time.Duration(nil), d...) }
}

func (e *Engine) Start(ctx context.Context, listID string) error {
	e.cfgMu.RLock()
	limit := e.maxConcurrent
	e.cfgMu.RUnlock()

	// A cancelled list is terminal — it must not be resumable (that is the
	// whole difference between Cancel() and Stop()).
	if tl, err := e.store.Get(listID); err == nil && tl.Status == taskListCancelled {
		return e.cancelledError()
	}

	e.mu.Lock()
	if e.shuttingDown {
		e.mu.Unlock()
		return errors.New(e.txt("Memo kapanıyor, liste başlatılmadı.", "Memo is shutting down; the list was not started."))
	}
	if _, running := e.active[listID]; running {
		e.mu.Unlock()
		return e.runningError()
	}
	if limit > 0 && len(e.active) >= limit {
		e.mu.Unlock()
		return fmt.Errorf(e.txt("Aynı anda en fazla %d görev listesi çalışabilir.", "At most %d task lists can run at the same time."), limit)
	}
	listCtx, cancel := context.WithCancel(ctx)
	e.active[listID] = cancel
	e.activeCount++
	shouldBypass := e.activeCount == 1
	// Add() under e.mu, before the goroutine is launched: Shutdown does its
	// cancel sweep while holding e.mu, so once it releases the lock and calls
	// runWG.Wait() this counter is already >= 1 for every list it swept. A
	// bare Add() after the unlock could race Wait() down to zero and let a
	// run() start after Shutdown returned (BUG-SCAN6).
	e.runWG.Add(1)
	e.mu.Unlock()
	e.retry.Cancel(listID) // started by hand while a wait timer was still armed

	if shouldBypass {
		e.setBypass(true)
		if e.onEvent != nil {
			e.onEvent("taskloop:bypass_enabled", e.txt("araç izinleri otomatik onaylanıyor", "tool permissions are approved automatically"))
		}
	}

	go func() {
		defer e.runWG.Done()
		e.run(listCtx, listID)
	}()
	return nil
}

// Shutdown cancels every running list and blocks until their run()
// goroutines have fully returned, or ctx expires. Unlike Stop() — which
// returns the moment the cancel signal is sent — this guarantees no
// goroutine is still writing to the store or the filesystem once it
// returns. Both the app shutdown path and tests depend on that ordering: a
// run() still mirroring Task.md into a directory the caller is about to
// delete is a "directory not empty" failure.
func (e *Engine) Shutdown(ctx context.Context) {
	if e == nil {
		return
	}
	e.retry.CancelAll() // stop the scheduler for good so a fired backoff can't resume() mid-teardown

	e.mu.Lock()
	e.shuttingDown = true // Start() refuses from here on — closes the skip-restart / ApprovePlan / resume re-entry paths
	for _, cancel := range e.active {
		cancel() // run()'s own defer removes it from e.active + fixes activeCount
	}
	e.mu.Unlock()

	// Bound the drain independently of the caller's ctx (shutdownSync passes
	// one with no deadline): a worker turn wedged in something that ignores
	// its listCtx must not hold up llama/whisper teardown until the 15s hard
	// os.Exit — 5s is plenty for a well-behaved run() to observe the cancel.
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	done := make(chan struct{})
	go func() {
		e.runWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-waitCtx.Done():
		logx.Printf("TASKLOOP: shutdown timed out before every run() goroutine exited")
	}
}

func (e *Engine) Stop(listID string) {
	// Cancel a pending rate-limit retry even if the list isn't actively
	// running (a suspended list is not in e.active).
	e.retry.Cancel(listID)
	e.clearTransientFor(listID)

	e.mu.Lock()
	cancel, ok := e.active[listID]
	if !ok {
		e.mu.Unlock()
		// Not running, but it may be parked in waiting-limit/waiting-user —
		// still move it to paused so the UI shows a stopped list.
		if tl, err := e.store.Get(listID); err == nil {
			switch tl.Status {
			case taskListWaitingLimit, taskListWaitingUser, taskListWaitingEscalation:
				e.parkPaused(listID)
			}
		}
		return
	}
	cancel()
	delete(e.active, listID)
	e.mu.Unlock()

	e.parkPaused(listID)
}

// parkPaused moves a list to "paused" as part of a Stop()/ctx-cancel shutdown,
// but refuses to overwrite a status that is already terminal. Without this
// guard a Cancel() — which sets "cancelled" and only then cancels the context —
// has its terminal status clobbered straight back to "paused" by the run()
// goroutine's own ctx.Done cleanup landing a moment later (observed live: the
// list stayed resumable and the card kept showing "Resume" after a cancel).
func (e *Engine) parkPaused(listID string) {
	if tl, err := e.store.Get(listID); err == nil {
		switch tl.Status {
		case taskListCancelled, taskListDone, taskListFailed:
			return
		}
	}
	if err := e.store.SetStatus(listID, taskListPaused); err != nil {
		logx.Printf("TASKLOOP: set list paused %s: %v", listID, err)
	}
	if e.onEvent != nil {
		e.onEvent("taskloop:paused", listID)
	}
}

// Cancel terminates a list for good. Unlike Stop() (pause — the list stays
// resumable), Cancel moves it to "cancelled" and it stays there. The terminal
// status is written BEFORE the context is cancelled so the run() goroutine's
// own ctx.Done cleanup (parkPaused) sees it and leaves it alone. A list that is
// already finished keeps its result.
func (e *Engine) Cancel(listID string) {
	if tl, err := e.store.Get(listID); err == nil && Finished(tl.Status) {
		return
	}
	e.retry.Cancel(listID)
	e.clearTransientFor(listID)

	e.mu.Lock()
	cancel, ok := e.active[listID]
	e.mu.Unlock()

	if err := e.store.SetStatus(listID, taskListCancelled); err != nil {
		logx.Printf("TASKLOOP: set list cancelled %s: %v", listID, err)
	}
	if e.onEvent != nil {
		e.onEvent("taskloop:cancelled", listID)
	}
	if ok {
		cancel()
	}
}

func (e *Engine) IsRunning(listID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.active[listID]
	return ok
}

// SkipCurrent abandons the item a running list is on and continues with the
// rest. If the list isn't running, the first pending item is marked stuck.
func (e *Engine) SkipCurrent(listID string) error {
	tl, err := e.store.Get(listID)
	if err != nil {
		return err
	}

	// O4: a planner/executor list (see run()'s identical Mode/e.planner
	// check) runs steps in dependency-ordered, possibly-parallel waves
	// (executePlan), not one item at a time — there is no single
	// well-defined "current item" the way worker mode has. Before this
	// check, calling Skip here silently degraded to the same thing as
	// Pause: it cancelled the run's ctx, and executePlan's ctx.Done()
	// branch treats every cancellation identically (park paused, step
	// left untouched to be retried unchanged on resume) — same "Atla"
	// button, same label, a completely different and undocumented result
	// depending on the list's mode. Fail loudly instead of no-op-ing so
	// the caller can tell the user Skip isn't supported here yet.
	if tl.Mode == ModePlanner && e.planner != nil {
		return errors.New(e.txt(
			"Planlı bir listede tek bir adım atlanamaz; listeyi duraklatabilir ya da iptal edebilirsin.",
			"A single step of a planned list cannot be skipped; you can pause or cancel the list."))
	}

	e.mu.Lock()
	cancel, running := e.active[listID]
	if running {
		e.skipReq[listID] = true
		cancel()
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	for _, it := range tl.Items {
		if it.Status == "pending" || it.Status == "running" {
			return e.store.SetItemStuck(listID, it.ID, e.skippedNote())
		}
	}
	return nil
}

func (e *Engine) run(ctx context.Context, listID string) {
	defer func() {
		e.mu.Lock()
		delete(e.active, listID)
		e.activeCount--
		shouldRestore := e.activeCount == 0
		e.mu.Unlock()

		if shouldRestore {
			e.setBypass(false)
			if e.onEvent != nil {
				e.onEvent("taskloop:bypass_disabled", e.txt("araç izinleri normale döndü", "tool permissions are back to normal"))
			}
		}
	}()

	// A panic anywhere in the injected runWorker/reviewChief callbacks (or in
	// store/logic code below) must not take down the whole app — just this
	// one list.
	defer func() {
		if r := recover(); r != nil {
			logx.Printf("TASKLOOP: panic in list %s: %v", listID, r)
			e.setNote(listID, e.txt("Beklenmeyen bir hata oldu; ayrıntısı günlükte.", "Something unexpected went wrong; the log has the details."))
			if err := e.store.SetStatus(listID, "paused"); err != nil {
				logx.Printf("TASKLOOP: set list paused after panic %s: %v", listID, err)
			}
		}
	}()

	tl, err := e.store.Get(listID)
	if err != nil {
		logx.Printf("TASKLOOP: list %s not found: %v", listID, err)
		return
	}

	e.rtStart(listID)
	defer e.rtEnd(listID)
	e.setNote(listID, "") // why it stopped last time no longer applies

	// v4.5.0: a planner/executor list takes a completely separate path. The
	// worker-mode body below is byte-for-byte unchanged.
	if tl.Mode == ModePlanner && e.planner != nil {
		e.runPlanExec(ctx, listID, tl)
		return
	}

	// Planning phase: gather the repo's own rules and the memo-system
	// guidance into a preamble prepended to every worker item.
	if err := e.store.SetStatus(listID, taskListPlanning); err != nil {
		logx.Printf("TASKLOOP: set list planning %s: %v", listID, err)
	}
	if e.onEvent != nil {
		e.onEvent("taskloop:planning", listID)
	}
	preamble := e.buildPlanningPreamble(tl)

	if e.planConfig != nil {
		itemTexts := make([]string, len(tl.Items))
		for i, it := range tl.Items {
			itemTexts[i] = it.Text
		}
		if err := e.planConfig(ctx, listID, tl.ChatID, itemTexts); err != nil {
			logx.Printf("TASKLOOP: plan-config for %s: %v (continuing)", listID, err)
		}
	}

	select {
	case <-ctx.Done():
		e.parkPaused(listID)
		return
	default:
	}

	if err := e.store.SetStatus(listID, taskListExecuting); err != nil {
		logx.Printf("TASKLOOP: set list executing %s: %v", listID, err)
	}
	e.emitModelLine(listID)

	for i := range tl.Items {
		select {
		case <-ctx.Done():
			e.parkPaused(listID)
			return
		default:
		}

		item := &tl.Items[i]
		if item.Status == "done" || item.Status == "stuck" {
			continue
		}

		e.rtSetItem(listID, item.Text)
		if e.onEvent != nil {
			e.onEvent("tasklist:item_started", fmt.Sprintf("%s:%s", listID, item.ID))
		}

		if err := e.store.SetItemRunning(listID, item.ID); err != nil {
			logx.Printf("TASKLOOP: set item running %s/%s: %v", listID, item.ID, err)
		}

		itemCtx := ctx
		if e.workerConfigHook != nil {
			itemCtx = e.workerConfigHook(ctx, listID)
		}
		ok, cancelled, suspended := e.processItem(itemCtx, listID, item, tl.ChatID, preamble)

		if suspended {
			// Rate-limited: processItem parked the list in waiting-limit,
			// reset the item to pending, and armed the retry timer. Unwind
			// this run; the timer will re-enter from the same item.
			return
		}

		if cancelled {
			e.mu.Lock()
			skip := e.skipReq[listID]
			delete(e.skipReq, listID)
			e.mu.Unlock()
			if skip {
				// User asked to skip this item: mark it stuck and re-enter to
				// continue with the rest (a fresh Start, since our ctx is now
				// cancelled).
				item.Note = e.skippedNote()
				if err := e.store.SetItemStuck(listID, item.ID, item.Note); err != nil {
					logx.Printf("TASKLOOP: skip mark stuck %s/%s: %v", listID, item.ID, err)
				}
				if e.onEvent != nil {
					e.onEvent("tasklist:item_stuck", fmt.Sprintf("%s:%s", listID, item.ID))
				}
				e.emitActivity(listID, "item_stuck", e.stuckActivityLine(item))
				go func() {
					time.Sleep(150 * time.Millisecond) // let this run's deferred cleanup finish
					if err := e.Start(context.Background(), listID); err != nil {
						logx.Printf("TASKLOOP: restart after skip %s: %v", listID, err)
					}
				}()
				return
			}
			// Interrupted (Stop() or shutdown), not actually failed — put the
			// item back so a resumed run retries it instead of skipping it
			// forever.
			if err := e.store.ResetItemPending(listID, item.ID); err != nil {
				logx.Printf("TASKLOOP: reset item pending %s/%s: %v", listID, item.ID, err)
			}
			e.parkPaused(listID)
			return
		}

		if ok {
			e.rtMu.Lock()
			delete(e.transientAttempts, transientKey(listID, item.ID))
			e.rtMu.Unlock()
			if err := e.store.SetItemResult(listID, item.ID, item.Result); err != nil {
				logx.Printf("TASKLOOP: set item result %s/%s: %v", listID, item.ID, err)
			}
			if err := e.store.SetItemDone(listID, item.ID); err != nil {
				logx.Printf("TASKLOOP: set item done %s/%s: %v", listID, item.ID, err)
			}
			// Mirror the completion back into the source Task.md ("[ ]" -> "[x]").
			// Best-effort: a file that moved or is read-only must not fail the task.
			if tl.TaskMdPath != "" && item.Line > 0 {
				if err := MarkItemDone(tl.TaskMdPath, item.Line); err != nil {
					logx.Printf("TASKLOOP: mirror %s line %d: %v", tl.TaskMdPath, item.Line, err)
				}
			}
			if e.onEvent != nil {
				e.onEvent("tasklist:item_done", fmt.Sprintf("%s:%s", listID, item.ID))
			}
		} else {
			if err := e.store.SetItemStuck(listID, item.ID, item.Note); err != nil {
				logx.Printf("TASKLOOP: set item stuck %s/%s: %v", listID, item.ID, err)
			}
			if e.onEvent != nil {
				e.onEvent("tasklist:item_stuck", fmt.Sprintf("%s:%s", listID, item.ID))
			}
			e.emitActivity(listID, "item_stuck", e.stuckActivityLine(item))
		}
	}

	e.clearTransientFor(listID)

	// Terminal state: "done" if at least one item completed, "failed" if every
	// attempted item is stuck. An empty list is trivially "done".
	final := taskListDone
	if fresh, err := e.store.Get(listID); err == nil {
		anyDone, anyStuck := false, false
		for _, it := range fresh.Items {
			switch it.Status {
			case "done":
				anyDone = true
			case "stuck":
				anyStuck = true
			}
		}
		if !anyDone && anyStuck {
			final = taskListFailed
		}
	}
	if err := e.store.SetStatus(listID, final); err != nil {
		logx.Printf("TASKLOOP: set list %s %s: %v", final, listID, err)
	}
	if e.onEvent != nil {
		e.onEvent("tasklist:finished", fmt.Sprintf("%s:%s", listID, final))
	}
}

// ---- v4.5.0 planner/executor mode -------------------------------------------

// runPlanExec drives a Mode==ModePlanner list: plan (once) -> approval gate ->
// execute the plan's steps. Re-entrant: on a resume after approval a plan
// already exists, so it skips straight to execution.
func (e *Engine) runPlanExec(ctx context.Context, listID string, tl *TaskList) {
	granularity, autoApprove := e.planCfg()
	if tl.AutoApprovePlan {
		autoApprove = true // per-list "# onay: otomatik" wins
	}
	if !e.store.HasPlan(listID) {
		if err := e.store.SetStatus(listID, taskListPlanning); err != nil {
			logx.Printf("TASKLOOP: set planning %s: %v", listID, err)
		}
		e.emitEvent("taskloop:planning", listID)
		e.emitActivity(listID, "plan_start", e.txt("Plan hazırlanıyor — repo inceleniyor", "Preparing the plan — looking at the repository"))

		preamble := e.buildPlanningPreamble(tl)
		root := ""
		if e.projectPathFn != nil {
			root = e.projectPathFn(tl.ChatID)
		}

		// Planning is one big LLM call — a stream stall, a 429, a network
		// blip, or a flaky model emitting bad JSON should not kill the whole
		// list on the first try. Retry a few times with a short backoff before
		// giving up.
		var plan *Plan
		var perr error
		for attempt := 1; attempt <= plannerMaxAttempts; attempt++ {
			plan, perr = e.planner(ctx, listID, tl.ChatID, root, preamble, itemTexts(tl), granularity)
			if perr == nil {
				if nerr := plan.Normalize(); nerr != nil {
					perr = fmt.Errorf(e.txt("geçersiz plan: %w", "invalid plan: %w"), nerr)
				}
			}
			if perr == nil {
				break
			}
			if why, ok := providerUnusable(perr); ok {
				e.failPlan(listID, why)
				return
			}
			logx.Printf("TASKLOOP: planner attempt %d/%d for %s failed: %v", attempt, plannerMaxAttempts, listID, perr)
			if attempt == plannerMaxAttempts {
				break
			}
			select {
			case <-ctx.Done():
				e.parkPaused(listID)
				return
			case <-time.After(time.Duration(attempt) * 3 * time.Second):
			}
		}
		if perr != nil {
			e.failPlan(listID, fmt.Sprintf(e.txt("Plan %d denemede hazırlanamadı: %s", "The plan could not be made in %d attempts: %s"), plannerMaxAttempts, explained(perr)))
			return
		}
		plan.ListID = listID
		if err := e.store.SavePlan(listID, *plan); err != nil {
			e.failPlan(listID, err.Error())
			return
		}
		e.emitActivity(listID, "plan_done", fmt.Sprintf(e.txt("Plan hazır — %d adım", "Plan ready — %d steps"), len(plan.Steps)))
		if tl.TaskMdPath != "" {
			if err := WritePlanMd(PlanMdPath(tl.TaskMdPath), *plan, itemTextMap(tl)); err != nil {
				logx.Printf("TASKLOOP: write Plan.md %s: %v", listID, err)
			}
		}
		if !autoApprove {
			if err := e.store.SetStatus(listID, taskListAwaitingPlan); err != nil {
				logx.Printf("TASKLOOP: set awaiting-plan %s: %v", listID, err)
			}
			e.emitEvent("taskloop:awaiting_plan", listID)
			return
		}
	}

	select {
	case <-ctx.Done():
		e.parkPaused(listID)
		return
	default:
	}
	e.executePlan(ctx, listID, tl)
}

// ApprovePlan moves an awaiting-plan-approval list into execution. It re-reads
// Plan.md first (the user may have edited it) and starts the loop.
func (e *Engine) ApprovePlan(ctx context.Context, listID string) error {
	tl, err := e.store.Get(listID)
	if err != nil {
		return err
	}
	if tl.Status != taskListAwaitingPlan {
		return errors.New(e.txt("Bu listenin onay bekleyen bir planı yok.", "This list has no plan waiting for approval."))
	}
	if tl.TaskMdPath != "" {
		if p, perr := ParsePlanMd(PlanMdPath(tl.TaskMdPath)); perr == nil {
			p.ListID = listID
			if serr := e.store.SavePlan(listID, *p); serr != nil {
				return serr
			}
		} else {
			logx.Printf("TASKLOOP: ApprovePlan re-read Plan.md %s: %v (keeping stored plan)", listID, perr)
		}
	}
	if err := e.store.SetStatus(listID, taskListExecuting); err != nil {
		return err
	}
	return e.Start(ctx, listID)
}

// executePlan runs the plan's steps in dependency order: each wave takes the
// ready set (pending steps whose deps are done) and runs it, up to maxPar at
// once. A running state doc is threaded to every coder turn and compacted when
// it grows too large.
func (e *Engine) executePlan(ctx context.Context, listID string, tl *TaskList) {
	if err := e.store.SetStatus(listID, taskListExecuting); err != nil {
		logx.Printf("TASKLOOP: set executing %s: %v", listID, err)
	}
	e.emitEvent("taskloop:executing", listID)
	e.emitModelLine(listID)

	if e.stepRunner == nil {
		e.failPlan(listID, e.txt("Adımları yürütecek ajan hazır değil.", "The agent that carries out the steps is not available."))
		return
	}
	// Steps that a pause or a restart cut off are still marked running; nothing
	// is working on them now, and only pending steps are picked up below.
	if err := e.store.RequeueInterruptedSteps(listID); err != nil {
		logx.Printf("TASKLOOP: requeue steps %s: %v", listID, err)
	}
	plan, err := e.store.GetPlan(listID)
	if err != nil {
		e.failPlan(listID, err.Error())
		return
	}

	par, maxAttempts, stateMaxTokens := e.execCfg()
	state := e.store.GetState(listID)

	// Resume path: a step failed offline last time and the list was parked.
	if plan.PendingEscalation != nil {
		if !e.resumePendingEscalation(ctx, listID, tl, plan) {
			return // still offline — re-armed and parked
		}
		reloaded, gerr := e.store.GetPlan(listID)
		if gerr != nil {
			e.failPlan(listID, gerr.Error())
			return
		}
		plan = reloaded
	}

	for {
		select {
		case <-ctx.Done():
			e.parkPaused(listID)
			return
		default:
		}
		ready := plan.ReadySteps()
		if len(ready) == 0 {
			// Nothing runnable. Before giving up, try the escalation valve on
			// any stuck step that has exhausted its coder attempts.
			if e.escalator != nil {
				esc, parked := e.escalateStuckSteps(ctx, listID, tl, plan, maxAttempts)
				if parked {
					return // offline (waiting-escalation, retry armed), or ended because of its provider
				}
				if esc {
					if r2, gerr := e.store.GetPlan(listID); gerr == nil {
						plan = r2
						continue
					}
				}
			}
			break
		}

		if stateMaxTokens > 0 && approxTokens(state) > stateMaxTokens && e.stateCompactor != nil {
			if c, cerr := e.stateCompactor(ctx, listID, state); cerr == nil && strings.TrimSpace(c) != "" {
				state = strings.TrimSpace(c)
				_ = e.store.SaveState(listID, state)
			}
		}

		type stepRes struct {
			id      string
			err     error
			summary string
			out     string
		}
		results := make(chan stepRes, len(ready))
		sem := make(chan struct{}, par)
		var wg sync.WaitGroup
		for _, step := range ready {
			wg.Add(1)
			go func(step PlanStep) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if ctx.Err() != nil {
					results <- stepRes{step.ID, ctx.Err(), "", ""}
					return
				}
				e.rtSetItem(listID, step.Text)
				e.emitActivity(listID, "step_start", step.ID+" · "+truncateLine(step.Text, 140))
				out, rerr := e.runOneStep(ctx, listID, step, state)
				results <- stepRes{step.ID, rerr, summariseStep(step, out, rerr), out}
			}(step)
		}
		wg.Wait()
		close(results)

		if ctx.Err() != nil {
			e.parkPaused(listID)
			return
		}

		// Reload once to read the fresh per-step Attempts (runOneStep bumped
		// them) before deciding retry vs. stuck.
		fresh, _ := e.store.GetPlan(listID)
		attemptsOf := func(id string) int {
			if fresh == nil {
				return 0
			}
			for _, s := range fresh.Steps {
				if s.ID == id {
					return s.Attempts
				}
			}
			return 0
		}

		progressed := false
		completed, retried := 0, 0
		unusable := ""
		for r := range results {
			if why, ok := providerUnusable(r.err); ok {
				unusable = why // no fault of the step: it goes back in line below
				continue
			}
			if r.err == nil {
				_ = e.store.SetStepDone(listID, r.id, truncateLine(r.out, 240))
				e.emitEvent("taskloop:step_done", fmt.Sprintf("%s:%s", listID, r.id))
				doneLine := r.id + e.txt(" bitti", " done")
				if o := truncateLine(r.out, 180); o != "" {
					doneLine += " — " + o
				}
				e.emitActivity(listID, "step_done", doneLine)
				progressed = true
				completed++
			} else if attemptsOf(r.id) < maxAttempts {
				// Not out of tries yet — back to pending so the next wave
				// re-runs it (coder gets another shot, then escalation).
				logx.Printf("TASKLOOP: step %s/%s failed (attempt %d/%d), retrying: %v",
					listID, r.id, attemptsOf(r.id), maxAttempts, stepErrorReason(r.err))
				_ = e.store.SetStepStatus(listID, r.id, "pending", r.err.Error())
				e.emitActivity(listID, "step_retry", fmt.Sprintf(e.txt("%s tekrar deneniyor (%d/%d)", "%s is tried again (%d/%d)"), r.id, attemptsOf(r.id), maxAttempts))
				progressed = true // a wave with a retry queued is still forward motion
				retried++
			} else {
				logx.Printf("TASKLOOP: step %s/%s stuck after %d attempts: %v", listID, r.id, maxAttempts, stepErrorReason(r.err))
				_ = e.store.SetStepStatus(listID, r.id, "stuck", r.err.Error())
				e.emitActivity(listID, "step_stuck", fmt.Sprintf(e.txt("%s takıldı — %s", "%s is stuck — %s"), r.id, truncateLine(r.err.Error(), 160)))
			}
			if r.summary != "" {
				state = appendState(state, r.summary)
			}
		}
		_ = e.store.SaveState(listID, state)

		// A wave that only re-queued retries and completed nothing: brief
		// backoff so a fast-failing coder doesn't spin.
		if retried > 0 && completed == 0 {
			select {
			case <-ctx.Done():
				e.parkPaused(listID)
				return
			case <-time.After(3 * time.Second):
			}
		}

		reloaded, gerr := e.store.GetPlan(listID)
		if gerr != nil {
			e.failPlan(listID, gerr.Error())
			return
		}
		plan = reloaded
		if completed > 0 {
			// Mirror any item whose last step just went green — incrementally,
			// not only in finishPlanItems at the very end, so the item
			// counters and Task.md checkboxes track a long run and a run that
			// never finishes still shows the progress it made (BUG-PLAN11).
			e.syncItemProgress(listID, plan)
		}
		if unusable != "" {
			if err := e.store.RequeueInterruptedSteps(listID); err != nil {
				logx.Printf("TASKLOOP: requeue steps %s: %v", listID, err)
			}
			e.failPlan(listID, unusable)
			return
		}
		if !progressed {
			// No step advanced this wave; the top-of-loop empty-ready branch
			// (with its escalation attempt) decides whether to stop.
			continue
		}
	}

	e.finishPlanItems(listID, tl, plan)
}

// escalateStuckSteps re-plans the first stuck step that has run out of coder
// attempts. Returns (escalated, parked); a parked list is not touched any more.
func (e *Engine) escalateStuckSteps(ctx context.Context, listID string, tl *TaskList, plan *Plan, maxAttempts int) (bool, bool) {
	for _, s := range plan.Steps {
		if s.Status != "stuck" || s.Attempts < maxAttempts {
			continue
		}
		// Depth guard: a step already re-planned twice is not escalated a
		// third time — it just stays stuck. Tracked via PlanStep.EscalationDepth
		// (set by ReplaceStep), not inferred from the step ID's dot-count —
		// see EscalationDepth's doc comment for why counting dots let an
		// escalator that names its own replacement steps bypass this guard
		// entirely.
		if s.EscalationDepth >= 2 {
			continue
		}
		input := EscalationInput{StepID: s.ID, Error: s.Note}
		e.emitEvent("taskloop:escalating", fmt.Sprintf("%s:%s", listID, s.ID))
		e.emitActivity(listID, "escalate", s.ID+e.txt(" takıldı → yeniden planlanıyor", " is stuck → planning it again"))
		repl, err := e.escalator(ctx, listID, s, input)
		if err != nil {
			if why, ok := providerUnusable(err); ok {
				e.failPlan(listID, why)
				return false, true
			}
			if isOfflineErr(err) {
				plan.PendingEscalation = &input
				_ = e.store.SavePlan(listID, *plan)
				e.setNote(listID, truncateLine(input.Error, 300))
				_ = e.store.SetStatus(listID, taskListWaitingEscalation)
				e.emitEvent("taskloop:waiting_escalation", listID)
				if e.retry != nil {
					e.retry.Arm(listID)
				}
				return false, true
			}
			logx.Printf("TASKLOOP: escalator failed %s/%s: %v (leaving stuck)", listID, s.ID, err)
			continue
		}
		if len(repl) == 0 {
			continue
		}
		plan.ReplaceStep(s.ID, repl)
		if err := plan.Normalize(); err != nil {
			logx.Printf("TASKLOOP: escalated plan invalid %s: %v", listID, err)
			continue
		}
		_ = e.store.SavePlan(listID, *plan)
		if tl.TaskMdPath != "" {
			if werr := WritePlanMd(PlanMdPath(tl.TaskMdPath), *plan, itemTextMap(tl)); werr != nil {
				logx.Printf("TASKLOOP: rewrite Plan.md %s: %v", listID, werr)
			}
		}
		// BUG-PLAN11 (part c): the step denominator can jump (6 -> 8 -> 13)
		// whenever a stuck step is escalated into several sub-steps, with no
		// UI explanation for where the extra steps came from. Announce the
		// resolution — not just the "escalating" start line above — with the
		// actual sub-step count, so the chat activity log and Tasks detail
		// screen both carry an explicit "+N adım" line.
		e.emitActivity(listID, "escalate", e.escalationResolvedText(s.ID, len(repl)))
		e.emitEvent("taskloop:escalated", fmt.Sprintf("%s:%s", listID, s.ID))
		return true, false
	}
	return false, false
}

// escalationResolvedText describes what an escalation actually produced: a
// genuine split into replCount sub-steps grows the plan's step denominator
// by replCount-1, which is what confused users in BUG-PLAN11 ("7/13" with no
// explanation of the 13); a same-count replacement is just a reworded retry,
// not a split, so it gets a plainer message instead of a misleading "+0".
func (e *Engine) escalationResolvedText(stepID string, replCount int) string {
	delta := replCount - 1
	if delta > 0 {
		return fmt.Sprintf(e.txt("%s %d alt-adıma bölündü (+%d adım)", "%s was split into %d smaller steps (+%d steps)"), stepID, replCount, delta)
	}
	return fmt.Sprintf(e.txt("%s yeniden planlandı", "%s was planned again"), stepID)
}

// resumePendingEscalation retries a parked offline escalation. Returns true if
// it resolved (plan updated / given up cleanly), false if still offline (the
// list is re-armed and left parked) or if the list ended because of its provider.
func (e *Engine) resumePendingEscalation(ctx context.Context, listID string, tl *TaskList, plan *Plan) bool {
	pe := *plan.PendingEscalation
	var step PlanStep
	for _, s := range plan.Steps {
		if s.ID == pe.StepID {
			step = s
			break
		}
	}
	repl, err := e.escalator(ctx, listID, step, pe)
	if err != nil {
		if why, ok := providerUnusable(err); ok {
			e.failPlan(listID, why)
			return false
		}
		if isOfflineErr(err) {
			if e.retry != nil {
				e.retry.Arm(listID)
			}
			_ = e.store.SetStatus(listID, taskListWaitingEscalation)
			return false
		}
		logx.Printf("TASKLOOP: resume escalation %s/%s gave up: %v", listID, pe.StepID, err)
		plan.PendingEscalation = nil
		_ = e.store.SavePlan(listID, *plan)
		return true
	}
	plan.ReplaceStep(pe.StepID, repl)
	plan.PendingEscalation = nil
	if nerr := plan.Normalize(); nerr != nil {
		logx.Printf("TASKLOOP: resumed escalation plan invalid %s: %v", listID, nerr)
	}
	_ = e.store.SavePlan(listID, *plan)
	if tl.TaskMdPath != "" {
		_ = WritePlanMd(PlanMdPath(tl.TaskMdPath), *plan, itemTextMap(tl))
	}
	e.emitActivity(listID, "escalate", e.escalationResolvedText(pe.StepID, len(repl)))
	e.emitEvent("taskloop:escalated", fmt.Sprintf("%s:%s", listID, pe.StepID))
	return true
}

// ApplyConfig updates the planexec tunables at runtime (from Settings). Values
// <= 0 (or "" for granularity) leave that field unchanged.
func (e *Engine) ApplyConfig(granularity string, autoApprove bool, maxPar, maxAttempts, stateMaxTokens, maxConcurrent int) {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	if granularity != "" {
		e.granularity = granularity
	}
	e.autoApprove = autoApprove
	if maxPar > 0 {
		e.maxPar = maxPar
	}
	if maxAttempts > 0 {
		e.maxAttempts = maxAttempts
	}
	if stateMaxTokens >= 0 {
		e.stateMaxTokens = stateMaxTokens
	}
	if maxConcurrent >= 0 {
		e.maxConcurrent = maxConcurrent
	}
}

func (e *Engine) planCfg() (granularity string, autoApprove bool) {
	e.cfgMu.RLock()
	defer e.cfgMu.RUnlock()
	return e.granularity, e.autoApprove
}

func (e *Engine) execCfg() (maxPar, maxAttempts, stateMaxTokens int) {
	e.cfgMu.RLock()
	defer e.cfgMu.RUnlock()
	p := e.maxPar
	if p < 1 {
		p = 1
	}
	a := e.maxAttempts
	if a < 1 {
		a = 3
	}
	return p, a, e.stateMaxTokens
}

// isOfflineErr reports whether err looks like a lost network connection (vs. a
// real API/logic failure).
func isOfflineErr(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := providerUnusable(err); ok {
		return false // names a provider, and a name can hold any of the words below
	}
	s := strings.ToLower(err.Error())
	for _, m := range []string{
		"no such host", "dial tcp", "connection refused", "network is unreachable",
		"no route to host", "i/o timeout", "tls handshake timeout", "temporary failure in name resolution",
		"connection reset by peer", "eof",
	} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// runOneStep runs the coder turn for one step and applies its acceptance
// checks. Returns nil only when the step both ran and passed.
func (e *Engine) runOneStep(ctx context.Context, listID string, step PlanStep, stateDoc string) (string, error) {
	_ = e.store.SetStepStatus(listID, step.ID, "running", "")
	if _, err := e.store.IncrementStepAttempts(listID, step.ID); err != nil {
		logx.Printf("TASKLOOP: bump attempts %s/%s: %v", listID, step.ID, err)
	}
	out, err := e.stepRunner(ctx, listID, step, stateDoc)
	if err != nil {
		return "", err
	}
	if e.acceptChecker != nil {
		pass, detail, cerr := e.acceptChecker(ctx, listID, step)
		if cerr != nil {
			return "", fmt.Errorf(e.txt("kabul kontrolü hatası: %w", "the check of the result failed to run: %w"), cerr)
		}
		if !pass {
			return "", checkError{fmt.Sprintf(e.txt("kabul kontrolü geçmedi: %s", "the result did not pass its check: %s"), detail)}
		}
	}
	return out, nil
}

// checkError is a step whose result did not pass its check. The text also says
// what was missing, in the words of the checking model or the output of a
// command: the person reads it in the list, and it does not belong into the log.
type checkError struct{ text string }

func (e checkError) Error() string { return e.text }

// stepErrorReason is what the log gets of a failed step.
func stepErrorReason(err error) error {
	if errors.As(err, new(checkError)) {
		return errors.New("the result did not pass its check")
	}
	return err
}

func approxTokens(s string) int { return len(s) / 4 }

func summariseStep(step PlanStep, out string, err error) string {
	if err != nil {
		return fmt.Sprintf("- %s (%s): TAKILDI — %s", step.ID, step.Text, truncate.Text(err.Error(), 200))
	}
	line := fmt.Sprintf("- %s (%s): tamam", step.ID, step.Text)
	if o := strings.TrimSpace(out); o != "" {
		line += " — " + truncate.Text(o, 300)
	}
	return line
}

func appendState(state, line string) string {
	if strings.TrimSpace(state) == "" {
		return "## İlerleme\n" + line
	}
	return state + "\n" + line
}

// syncItemProgress mirrors step completion up to the Task.md items *while the
// plan is still executing*: the moment every step serving an item is done, the
// item is marked done, its Task.md checkbox is ticked and a tasklist:item_done
// event fires. Before this the item statuses (and the checkboxes, and every
// item counter derived from them) only moved in finishPlanItems at the very
// end, so a run that stalled on one step sat at "0/N items" forever even with
// most steps green (BUG-PLAN11). It re-reads the list so it sees live item
// statuses and is idempotent — an item already done is skipped — so calling it
// every wave is cheap.
func (e *Engine) syncItemProgress(listID string, plan *Plan) {
	tl, err := e.store.Get(listID)
	if err != nil {
		return
	}
	for idx := range tl.Items {
		it := &tl.Items[idx]
		if it.Status == "done" {
			continue
		}
		steps := plan.StepsForItem(strconv.Itoa(idx + 1))
		if len(steps) == 0 {
			continue
		}
		allDone := true
		for _, s := range steps {
			if s.Status != "done" {
				allDone = false
				break
			}
		}
		if !allDone {
			continue
		}
		if err := e.store.SetItemResult(listID, it.ID, stepsResult(steps)); err != nil {
			logx.Printf("TASKLOOP: plan item result %s/%s: %v", listID, it.ID, err)
		}
		if err := e.store.SetItemDone(listID, it.ID); err != nil {
			logx.Printf("TASKLOOP: plan item done %s/%s: %v", listID, it.ID, err)
		}
		if tl.TaskMdPath != "" && it.Line > 0 {
			if err := MarkItemDone(tl.TaskMdPath, it.Line); err != nil {
				logx.Printf("TASKLOOP: mirror %s line %d: %v", tl.TaskMdPath, it.Line, err)
			}
		}
		e.emitEvent("tasklist:item_done", fmt.Sprintf("%s:%s", listID, it.ID))
	}
}

// finishPlanItems settles the Task.md items once execution has stopped: it
// first flushes any item completed by the final wave (syncItemProgress), then
// marks every still-unfinished item stuck. The list ends "done" if any item
// completed, else "failed".
func (e *Engine) finishPlanItems(listID string, tl *TaskList, plan *Plan) {
	e.clearTransientFor(listID)
	e.syncItemProgress(listID, plan)

	fresh, err := e.store.Get(listID)
	if err != nil {
		fresh = tl
	}
	anyDone, anyStuck := false, false
	for idx := range fresh.Items {
		it := &fresh.Items[idx]
		if len(plan.StepsForItem(strconv.Itoa(idx+1))) == 0 {
			continue
		}
		if it.Status == "done" {
			anyDone = true
			continue
		}
		it.Note = e.unfinishedReason(plan, strconv.Itoa(idx+1))
		if err := e.store.SetItemStuck(listID, it.ID, it.Note); err != nil {
			logx.Printf("TASKLOOP: plan item stuck %s/%s: %v", listID, it.ID, err)
		}
		e.emitEvent("tasklist:item_stuck", fmt.Sprintf("%s:%s", listID, it.ID))
		e.emitActivity(listID, "item_stuck", e.stuckActivityLine(it))
		anyStuck = true
	}
	final := taskListDone
	if !anyDone && anyStuck {
		final = taskListFailed
	}
	if err := e.store.SetStatus(listID, final); err != nil {
		logx.Printf("TASKLOOP: set list %s %s: %v", final, listID, err)
	}
	e.emitEvent("tasklist:finished", fmt.Sprintf("%s:%s", listID, final))
}

func (e *Engine) failPlan(listID, note string) {
	e.clearTransientFor(listID)
	logx.Printf("TASKLOOP: list %s failed: %s", listID, note)
	e.setNote(listID, note)
	if err := e.store.SetStatus(listID, taskListFailed); err != nil {
		logx.Printf("TASKLOOP: set failed %s: %v", listID, err)
	}
	e.emitEvent("tasklist:finished", listID+":"+taskListFailed)
}

func (e *Engine) emitEvent(name, data string) {
	if e.onEvent != nil {
		e.onEvent(name, data)
	}
}

const activitySep = "\x1f" // unit separator: listID<US>kind<US>text

// emitActivity emits one human-readable "here is what I'm doing right now" line
// for the live chat activity block (v4.6.0). kind is one of plan_start,
// plan_done, step_start, step_done, step_retry, step_stuck, escalate, tool,
// paused, resumed. It also refreshes the list's last-activity timestamp so a
// client can tell "working" from "hung".
func (e *Engine) emitActivity(listID, kind, text string) {
	e.rtTouch(listID)
	e.emitEvent("taskloop:activity", listID+activitySep+kind+activitySep+text)
}

// EmitActivity is the exported hook the host (internal/app) uses to forward
// per-tool step activity from the coder turn's AgentEvent callback.
func (e *Engine) EmitActivity(listID, kind, text string) { e.emitActivity(listID, kind, text) }

// AddTokens is the exported hook the host uses to feed a list's running token
// estimate (approx, len/4) as planner/coder turns process context and emit
// output. Surfaced on RunningTaskInfo.Tokens and the chat event stream.
func (e *Engine) AddTokens(listID string, n int) { e.rtAddTokens(listID, n) }

// EstTokens is the shared "how many tokens is this string, roughly" estimate
// (len/4) so the host feeds AddTokens the same unit the engine uses elsewhere.
func EstTokens(s string) int { return approxTokens(s) }

// stuckActivityLine turns a stuck item into a one-line "why" for the chat
// activity log, so a red row says what actually failed (worker error, empty
// output, CEO never approved, …) instead of a bare "item stuck".
func (e *Engine) stuckActivityLine(item *TaskItem) string {
	note := strings.TrimSpace(item.Note)
	if note == "" {
		note = e.txt("sebep belirtilmedi", "no reason was given")
	}
	if head := truncateLine(item.Text, 50); head != "" {
		return head + " — " + truncateLine(note, 180)
	}
	return truncateLine(note, 200)
}

func truncateLine(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func itemTexts(tl *TaskList) []string {
	out := make([]string, len(tl.Items))
	for i, it := range tl.Items {
		out[i] = it.Text
	}
	return out
}

func itemTextMap(tl *TaskList) map[string]string {
	m := make(map[string]string, len(tl.Items))
	for i, it := range tl.Items {
		m[strconv.Itoa(i+1)] = it.Text
	}
	return m
}

// buildPlanningPreamble assembles the standing instructions prepended to the
// first worker turn of every item: the repo's own rules, then the built-in
// memo-system guidance, then a one-line orientation.
func (e *Engine) buildPlanningPreamble(tl *TaskList) string {
	var b strings.Builder
	if e.projectPathFn != nil && e.ruleReader != nil {
		if root := e.projectPathFn(tl.ChatID); root != "" {
			if rules, err := e.ruleReader(root); err != nil {
				logx.Printf("TASKLOOP: read rules for %s: %v", tl.ID, err)
			} else if rules != "" {
				b.WriteString("# Repo kuralları (bu görevde bunlara uy)\n\n")
				b.WriteString(rules)
				b.WriteString("\n\n")
			}
		}
	}
	if e.systemGuidance != nil {
		if g := strings.TrimSpace(e.systemGuidance()); g != "" {
			b.WriteString("# Memo öz-yönetim rehberi\n\n")
			b.WriteString(g)
			b.WriteString("\n\n")
		}
	}
	if b.Len() > 0 {
		fmt.Fprintf(&b, "# Görev\n\nBu bir Self-Driving görev listesi (%d madde). Aşağıdaki maddeyi eksiksiz tamamla; commit davranışı için repo kurallarına uy.\n\n",
			len(tl.Items))
	}
	return b.String()
}

// processItem drives one task item through worker/CEO rounds.
//   - ok:        the item was approved
//   - cancelled: ctx was cancelled mid-item (Stop()/shutdown) — an
//     interruption, not a failure; the caller leaves the item resumable
//   - suspended: a rate-limit error parked the list in waiting-limit and armed
//     the retry timer; the caller must unwind the run without a terminal state.
//     Also when the list was ended here already (endedForProvider)
func (e *Engine) processItem(ctx context.Context, listID string, item *TaskItem, chatID, preamble string) (ok, cancelled, suspended bool) {
	withPreamble := func(s string) string {
		if preamble == "" {
			return s
		}
		return preamble + s
	}
	workerPrompt := withPreamble(item.Text)
	useSubAgents := e.subOrch != nil && e.subSpecs != nil && shouldSpawn(item.Text)
	lastFeedback := ""
	busyWaits := 0

	for round := 1; round <= maxRoundsPerItem; round++ {
		select {
		case <-ctx.Done():
			return false, true, false
		default:
		}

		logx.Printf("TASKLOOP: item %s round %d/%d (subagents=%v)", item.ID, round, maxRoundsPerItem, useSubAgents)

		var workerOutput string
		var err error
		if useSubAgents {
			specs := e.subSpecs(ctx, workerPrompt, lastFeedback)
			roles := make([]string, len(specs))
			for i, s := range specs {
				roles[i] = string(s.Role)
			}
			e.rtAddSubAgents(listID, roles...)
			if e.onEvent != nil {
				e.onEvent("tasklist:subagent_spawned", fmt.Sprintf("%s:%s:%d", listID, item.ID, len(specs)))
			}
			results, serr := e.subOrch.Spawn(ctx, item.Text, specs)
			if serr != nil {
				err = serr
			} else {
				workerOutput = AggregateResults(results)
				allFailed := len(results) > 0
				var causes []error
				for _, r := range results {
					if r.Err != nil {
						causes = append(causes, r.Err)
					}
					if r.Err == nil {
						allFailed = false
						break
					}
				}
				if allFailed {
					err = fmt.Errorf(e.txt("tüm alt-agent'lar başarısız oldu: %w", "every sub-agent failed: %w"), errors.Join(causes...))
				}
			}
		} else {
			workerOutput, err = e.runWorker(ctx, chatID, workerPrompt)
		}
		if err != nil {
			if ctx.Err() != nil {
				return false, true, false
			}
			logx.Printf("TASKLOOP: worker error on item %s round %d: %v", item.ID, round, err)
			if e.endedForProvider(listID, item, err) {
				return false, false, true
			}
			// The list's chat was busy — the turn never reached a model, so
			// this round doesn't count. Wait for the other turn (usually the
			// agent turn that launched the list) to finish and re-run the
			// same item.
			if IsChatBusyErr(err) {
				if busyWaits >= maxChatBusyWaits {
					item.Note = fmt.Sprintf(e.txt(
						"görev sohbeti %d denemede de meşguldü. Oradaki cevap bitince yeniden dene.",
						"the chat of this task was still busy after %d waits. Try again when the answer there is finished."), maxChatBusyWaits)
					return false, false, false
				}
				busyWaits++
				logx.Printf("TASKLOOP: chat busy for item %s, waiting %s (%d/%d)", item.ID, chatBusyWait, busyWaits, maxChatBusyWaits)
				select {
				case <-ctx.Done():
					return false, true, false
				case <-time.After(chatBusyWait):
				}
				round--
				continue
			}
			if e.retry != nil && IsRateLimitErr(err) {
				if suspErr := e.suspendForRateLimit(listID, item, err); suspErr != nil {
					logx.Printf("TASKLOOP: suspend %s: %v", listID, suspErr)
				}
				return false, false, true
			}
			if e.selfHeal != nil && e.selfHeal(ctx, listID, err) {
				logx.Printf("TASKLOOP: self-heal recovered list %s, retrying item %s", listID, item.ID)
				if err := e.store.IncrementRounds(listID, item.ID); err != nil {
					logx.Printf("TASKLOOP: increment rounds %s/%s: %v", listID, item.ID, err)
				}
				continue
			}
			// Provider lock (self-heal declined the switch): a transient fault
			// (5xx / timeout / connection refused) gets an escalating
			// wait-and-retry on the SAME provider (5 min, then 10 min). Only
			// once that budget is spent does the item go stuck.
			if IsTransientErr(err) {
				if e.suspendForTransient(listID, item, err) {
					return false, false, true
				}
				item.Note = fmt.Sprintf(e.txt("geçici sağlayıcı hatası, %d beklemeli denemeden sonra bırakıldı: %s", "the provider kept failing, given up after %d retries: %s"),
					len(e.transientRetryDelays), explained(err))
				e.clearTransientFor(listID)
				return false, false, false
			}
			// An auth / config fault (bad key, unsupported model): retrying on a
			// timer won't fix it. Park the list in waiting-user (item back to
			// pending, no terminal state) so a task_resume retries it once the
			// user has fixed the provider.
			if IsAuthErr(err) {
				logx.Printf("TASKLOOP: provider unusable for %s, parking in waiting-user", listID)
				e.parkWaitingUser(listID, item, err)
				return false, false, true
			}
			item.Note = fmt.Sprintf(e.txt("İşçi hatası (tur %d): %s", "The agent failed (round %d): %s"), round, explained(err))
			return false, false, false
		}

		if workerOutput == "" {
			item.Note = fmt.Sprintf(e.txt("İşçi boş çıktı döndü (tur %d)", "The agent answered nothing (round %d)"), round)
			return false, false, false
		}

		approved, feedback, err := e.reviewChief(ctx, item.Text, workerOutput)
		if err != nil {
			if ctx.Err() != nil {
				return false, true, false
			}
			logx.Printf("TASKLOOP: CEO review error on item %s round %d: %v", item.ID, round, ReviewErrorReason(err))
			if e.endedForProvider(listID, item, err) {
				return false, false, true
			}
			if round < maxRoundsPerItem {
				lastFeedback = "CEO yanıtı anlaşılamadı: " + err.Error()
				workerPrompt = withPreamble(item.Text + "\n\nÖnceki çıktı:\n" + truncate.Text(workerOutput, 2000) + "\n\nEksik/yanlış: " + lastFeedback + ". Lütfen görevi eksiksiz tamamlayıp tekrar dene.")
				if err := e.store.IncrementRounds(listID, item.ID); err != nil {
					logx.Printf("TASKLOOP: increment rounds %s/%s: %v", listID, item.ID, err)
				}
				continue
			}
			item.Note = fmt.Sprintf(e.txt("Sonuç denetlenemedi (tur %d): %s", "The result could not be reviewed (round %d): %s"), round, explained(err))
			return false, false, false
		}

		if approved {
			item.Result = truncate.Text(strings.TrimSpace(workerOutput), itemResultMax)
			return true, false, false
		}

		if err := e.store.IncrementRounds(listID, item.ID); err != nil {
			logx.Printf("TASKLOOP: increment rounds %s/%s: %v", listID, item.ID, err)
		}

		if round >= maxRoundsPerItem {
			item.Note = fmt.Sprintf(e.txt("%d tur sonunda onaylanmadı: %s", "Not accepted after %d rounds: %s"), maxRoundsPerItem, feedback)
			return false, false, false
		}

		lastFeedback = feedback
		workerPrompt = withPreamble(fmt.Sprintf(
			"Madde: %s\n\nÖnceki çıktı:\n%s\n\nCEO'nun eksik/yanlış buldukları:\n%s\n\nBu eksikleri gider, hataları düzelt ve görevi eksiksiz tamamla.",
			item.Text,
			truncate.Text(workerOutput, 2000),
			feedback,
		))
	}

	item.Note = e.txt("maksimum tur sayısına ulaşıldı", "the highest number of rounds was reached")
	return false, false, false
}

// endedForProvider ends the list when err says that the provider it names cannot
// be used: every other item would only hear the same. The item goes back in line,
// so that starting the list again goes on with it.
func (e *Engine) endedForProvider(listID string, item *TaskItem, err error) bool {
	why, ok := providerUnusable(err)
	if !ok {
		return false
	}
	if err := e.store.ResetItemPending(listID, item.ID); err != nil {
		logx.Printf("TASKLOOP: reset item %s/%s: %v", listID, item.ID, err)
	}
	e.failPlan(listID, why)
	return true
}

// parkWaitingUser puts a list into waiting-user when self-heal has exhausted
// every provider: the current item goes back to pending and a waiting_user
// event fires. The user resumes it (task_resume) after fixing a key.
func (e *Engine) parkWaitingUser(listID string, item *TaskItem, cause error) {
	if err := e.store.ResetItemPending(listID, item.ID); err != nil {
		logx.Printf("TASKLOOP: park reset item %s/%s: %v", listID, item.ID, err)
	}
	why := explained(cause)
	e.setNote(listID, truncateLine(why, 300))
	if err := e.store.SetStatus(listID, taskListWaitingUser); err != nil {
		logx.Printf("TASKLOOP: park set status %s: %v", listID, err)
	}
	if e.onEvent != nil {
		e.onEvent("taskloop:waiting_user", listID+":"+why)
	}
}

// transientKey identifies one stuck episode (a listID + item pair) for the
// escalating-retry counter.
func transientKey(listID, itemID string) string { return listID + "\x00" + itemID }

// suspendForTransient parks a provider-locked list after a transient fault and
// arms an escalating retry (delays[0], then delays[1], …). It returns true when
// it parked, or false when the retry budget for this item is spent — the caller
// then leaves the item stuck. err is the worker error, kept for the notification.
func (e *Engine) suspendForTransient(listID string, item *TaskItem, workerErr error) bool {
	if e.retry == nil || len(e.transientRetryDelays) == 0 {
		return false
	}
	key := transientKey(listID, item.ID)
	e.rtMu.Lock()
	n := e.transientAttempts[key]
	if n >= len(e.transientRetryDelays) {
		delete(e.transientAttempts, key)
		e.rtMu.Unlock()
		return false
	}
	delay := e.transientRetryDelays[n]
	e.transientAttempts[key] = n + 1
	e.rtMu.Unlock()

	if err := e.store.ResetItemPending(listID, item.ID); err != nil {
		logx.Printf("TASKLOOP: transient park reset item %s/%s: %v", listID, item.ID, err)
	}
	e.setNote(listID, truncateLine(explained(workerErr), 300))
	if err := e.store.SetStatus(listID, taskListWaitingLimit); err != nil {
		logx.Printf("TASKLOOP: transient park set status %s: %v", listID, err)
	}
	if e.onEvent != nil {
		// data: "listID:attempt/total:delay:errSummary"
		e.onEvent("taskloop:waiting_retry", fmt.Sprintf("%s:%d/%d:%s:%s",
			listID, n+1, len(e.transientRetryDelays), delay.String(),
			truncateLine(explained(workerErr), 160)))
	}
	e.retry.ArmWithDelay(listID, delay)
	return true
}

// clearTransientFor drops any escalating-retry counters for a whole list —
// called when the list stops or finishes.
func (e *Engine) clearTransientFor(listID string) {
	e.rtMu.Lock()
	for k := range e.transientAttempts {
		if strings.HasPrefix(k, listID+"\x00") {
			delete(e.transientAttempts, k)
		}
	}
	e.rtMu.Unlock()
}

// suspendForRateLimit parks a rate-limited list: item back to pending, list
// status waiting-limit, a waiting_limit event carrying any "try again in Ns"
// hint, and the retry timer armed to re-enter the loop later.
func (e *Engine) suspendForRateLimit(listID string, item *TaskItem, workerErr error) error {
	if err := e.store.ResetItemPending(listID, item.ID); err != nil {
		return err
	}
	e.setNote(listID, truncateLine(explained(workerErr), 300))
	if err := e.store.SetStatus(listID, taskListWaitingLimit); err != nil {
		return err
	}
	if e.onEvent != nil {
		detail := ""
		if s := RetryAfterSeconds(workerErr); s > 0 {
			detail = fmt.Sprintf("~%ds", s)
		}
		e.onEvent("taskloop:waiting_limit", fmt.Sprintf("%s:%s", listID, detail))
	}
	e.retry.Arm(listID)
	return nil
}

func ChiefReviewSystemPrompt() string {
	return `Sen bağımsız bir görev denetleyicisisin. Sana bir işçi ajanın yaptığı işin sonucu gösterilecek.
Görevin: İşçinin çıktısını ORİJİNAL görev maddesine göre incele, eksiksiz ve doğru olup olmadığına karar ver.

Kararını şu JSON formatında ver (sadece JSON, başka bir şey yazma):
{"approved": true, "feedback": ""}

Eğer onaylıyorsan feedback boş olabilir. Eğer onaylamıyorsan feedback'te EKSİK ve YANLIŞ olanları somut olarak belirt (işçiye geri bildirilecek, düzeltebilmesi için net ol). Kısa ve öz ol.`
}

func ChiefReviewPrompt(itemText, workerOutput string) string {
	return fmt.Sprintf(
		"Orijinal görev maddesi:\n%s\n\nİşçinin ürettiği çıktı:\n%s\n\nİncele ve JSON olarak kararını ver.",
		itemText,
		truncate.Text(workerOutput, 8000),
	)
}

func ExtractAndParseReview(raw string) (approved bool, feedback string, err error) {
	cleaned := extractJSON(raw)

	var result struct {
		Approved bool   `json:"approved"`
		Feedback string `json:"feedback"`
	}
	if err := json.Unmarshal([]byte(cleaned), &result); err != nil {
		return false, "", fmt.Errorf("JSON ayrıştırılamadı: %w (ham: %s)", err, truncate.Text(cleaned, 200))
	}
	return result.Approved, result.Feedback, nil
}

// ReviewErrorReason is what the log gets of a failed review: an answer that was
// no JSON is quoted in the error, for the worker who tries again, and what a model
// wrote does not belong into the log.
func ReviewErrorReason(err error) error {
	var e *ExplainedError
	if errors.As(err, &e) {
		err = e.Err
	}
	if reason := errors.Unwrap(err); reason != nil {
		return reason
	}
	return err
}

func extractJSON(text string) string {
	if idx := strings.Index(text, "```json"); idx >= 0 {
		start := idx + 7
		if end := strings.Index(text[start:], "```"); end >= 0 {
			return strings.TrimSpace(text[start : start+end])
		}
	}
	if idx := strings.Index(text, "```"); idx >= 0 {
		start := idx + 3
		if nl := strings.Index(text[start:], "\n"); nl >= 0 {
			start += nl + 1
		}
		if end := strings.Index(text[start:], "```"); end >= 0 {
			extracted := strings.TrimSpace(text[start : start+end])
			if strings.HasPrefix(extracted, "{") || strings.HasPrefix(extracted, "[") {
				return extracted
			}
		}
	}
	braceIdx := strings.Index(text, "{")
	bracketIdx := strings.Index(text, "[")
	if braceIdx >= 0 && (bracketIdx < 0 || braceIdx < bracketIdx) {
		if extracted, ok := scanBalanced(text, braceIdx, '{', '}'); ok {
			return extracted
		}
	}
	if bracketIdx >= 0 && (braceIdx < 0 || bracketIdx < braceIdx) {
		if extracted, ok := scanBalanced(text, bracketIdx, '[', ']'); ok {
			return extracted
		}
	}
	return text
}

// scanBalanced returns the substring of text starting at start (the opening
// byte) through its matching closing byte, treating JSON string literals as
// opaque. A naive depth counter miscounts when a quoted string value (e.g. CEO
// feedback like `"Kapanış } eksik"`) contains a literal brace/bracket.
func scanBalanced(text string, start int, open, close byte) (string, bool) {
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(text); i++ {
		c := text[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return text[start : i+1], true
			}
		}
	}
	return "", false
}
