package app

import (
	"context"
	"errors"
	"fmt"
	"memo/internal/api"
	"memo/internal/logx"
	"memo/internal/provider"
	"memo/internal/taskloop"
	"path/filepath"
	"strings"
	"time"
)

// taskloopUnavailable: the task system did not start (its folder could not be
// opened); the log has the reason.
func (a *App) taskloopUnavailable() error {
	return errors.New(a.t("Görev sistemi başlatılamadı.", "The task system did not start."))
}

func (a *App) CreateTaskList(chatID, title string, items []string) (*taskloop.TaskList, error) {
	if a.taskloopStore == nil {
		return nil, a.taskloopUnavailable()
	}
	sm := a.getSessionManager()
	if sm == nil || !sm.IsAgentChat(chatID) {
		return nil, errors.New(a.t(
			"Görev listesi yalnızca bir proje klasörüne bağlı sohbette çalışır; önce bir proje sohbeti aç.",
			"A task list only works in a chat that has a project folder; open a project chat first."))
	}
	return a.taskloopStore.Create(chatID, title, items)
}

// CreateTaskListFromTaskMd parses a Task.md file, seeds a task list from its
// checkbox items, and records the notification level (from the "# bildirim:"
// header) plus the file path so item completion can mirror "[ ]" -> "[x]" back
// into it. Already-checked items are stored as done. A file with no checkboxes
// is an error.
func (a *App) CreateTaskListFromTaskMd(chatID, title, taskMdPath string) (*taskloop.TaskList, error) {
	if a.taskloopStore == nil {
		return nil, a.taskloopUnavailable()
	}
	sm := a.getSessionManager()
	if sm == nil || !sm.IsAgentChat(chatID) {
		return nil, errors.New(a.t(
			"Görev listesi yalnızca bir proje klasörüne bağlı sohbette çalışır; önce bir proje sohbeti aç.",
			"A task list only works in a chat that has a project folder; open a project chat first."))
	}
	parsed, err := taskloop.ParseTaskMd(taskMdPath)
	if err != nil {
		return nil, err
	}
	if len(parsed.Items) == 0 {
		return nil, fmt.Errorf(a.t("Bu dosyada \"- [ ]\" ile başlayan bir madde yok: %s", "This file has no item that starts with \"- [ ]\": %s"), taskMdPath)
	}
	texts := make([]string, len(parsed.Items))
	for i, it := range parsed.Items {
		texts[i] = it.Text
	}
	if strings.TrimSpace(title) == "" {
		title = filepath.Base(taskMdPath)
	}
	tl, err := a.taskloopStore.CreateWithMeta(chatID, title, texts, parsed.NotifyLevel, taskMdPath)
	if err != nil {
		return nil, err
	}
	// Mode: "# mod: worker" for the legacy one-turn-per-item loop, anything
	// else (including no header) → planner/executor. Planexec keeps its coder
	// turns in isolated sub-agent runs; worker mode streams every round into
	// this chat's history and floods it, so it's now strictly opt-in.
	switch strings.ToLower(strings.TrimSpace(parsed.Headers["mod"])) {
	case "worker", "işçi", "isci":
		// leave Mode "" (worker)
	default:
		if err := a.taskloopStore.SetMode(tl.ID, taskloop.ModePlanner); err != nil {
			logx.Printf("taskloop: set mode planlayıcı %s: %v", tl.ID, err)
		}
	}
	// "# onay: otomatik" skips the plan approval gate for this list.
	switch strings.ToLower(strings.TrimSpace(parsed.Headers["onay"])) {
	case "otomatik", "auto", "automatic":
		if err := a.taskloopStore.SetAutoApprovePlan(tl.ID, true); err != nil {
			logx.Printf("taskloop: set auto-approve %s: %v", tl.ID, err)
		}
	}
	for i, it := range parsed.Items {
		if i >= len(tl.Items) {
			break
		}
		// Record the source line so completion can flip the checkbox in place.
		if err := a.taskloopStore.SetItemLine(tl.ID, tl.Items[i].ID, it.Line); err != nil {
			logx.Printf("taskloop: seed item line %s: %v", tl.Items[i].ID, err)
		}
		// Carry over pre-checked items so a partially-done Task.md resumes
		// rather than redoing completed work.
		if it.Status == "done" {
			if err := a.taskloopStore.SetItemDone(tl.ID, tl.Items[i].ID); err != nil {
				logx.Printf("taskloop: seed done item %s: %v", tl.Items[i].ID, err)
			}
		}
	}
	a.noteNamedProviders(tl) // the file may be gone before the first start
	return a.taskloopStore.Get(tl.ID)
}

// memoSystemGuidance returns the instructions of the built-in memo-system
// skill for the task loop's planning/self-heal prompts. It is read directly
// rather than activated, so it never appears in the user's normal skill list.
func (a *App) memoSystemGuidance() string {
	if a.skillManager == nil {
		return ""
	}
	if def, ok := a.skillManager.Get("memo-system"); ok {
		return def.Instructions
	}
	return ""
}

func (a *App) GetTaskList(id string) (*taskloop.TaskList, error) {
	if a.taskloopStore == nil {
		return nil, a.taskloopUnavailable()
	}
	return a.taskloopStore.Get(id)
}

func (a *App) ListTaskLists() []taskloop.TaskListInfo {
	if a.taskloopStore == nil {
		return nil
	}
	return a.taskloopStore.List()
}

func (a *App) DeleteTaskList(id string) error {
	if a.taskloopStore == nil {
		return a.taskloopUnavailable()
	}
	if a.taskloopEngine != nil && a.taskloopEngine.IsRunning(id) {
		a.taskloopEngine.Stop(id)
	}
	return a.taskloopStore.Delete(id)
}

func (a *App) StartTaskList(ctx context.Context, listID string) error {
	if err := a.prepareTaskListStart(listID); err != nil {
		return err
	}
	return a.taskloopEngine.Start(ctx, listID)
}

// RetryTaskList runs the items of a list that failed again and leaves the
// finished ones alone.
func (a *App) RetryTaskList(ctx context.Context, listID string) error {
	if err := a.prepareTaskListStart(listID); err != nil {
		return err
	}
	return a.taskloopEngine.RetryFailed(ctx, listID)
}

// prepareTaskListStart checks that a list may run now, whatever starts it.
func (a *App) prepareTaskListStart(listID string) error {
	if a.taskloopEngine == nil || a.taskloopStore == nil {
		return a.taskloopUnavailable()
	}
	tl, err := a.taskloopStore.Get(listID)
	if err != nil {
		return err
	}
	sm := a.getSessionManager()
	if sm == nil || !sm.IsAgentChat(tl.ChatID) {
		return errors.New(a.t(
			"Bu listenin proje sohbeti artık yok; listeyi yeniden oluştur.",
			"The project chat of this list no longer exists; create the list again."))
	}
	// Every consumer downstream of "which task is this chat's" assumes at
	// most one: chatBoundTaskID (taskstatus_tool.go, backs get_task_status/
	// pause_task/resume_task) picks the first RunningTasks() match for a
	// chatID with no tie-break at all, and the in-chat TaskActivityBlock
	// (frontend) keys its live state by chatId alone, not (chatId, listId)
	// — a second list bound to the same chat would blend both lists'
	// progress into one card and could point Pause/Resume at the wrong
	// list (found in a 2026-09-23 reliability audit). Refuse it here, the
	// one choke point every start path (Tasks tab REST, the
	// start_self_driving_task chat tool) already goes through, rather than
	// trying to correctly support two concurrent bindings across every
	// consumer that currently assumes a single one.
	for _, r := range a.taskloopEngine.RunningTasks() {
		if r.ChatID == tl.ChatID && r.ID != listID {
			return fmt.Errorf(a.t(
				"bu sohbete zaten çalışan bir otonom görev bağlı: %q — önce onu durdurun ya da bitmesini bekleyin",
				"this chat already has a Self-Driving task running: %q — stop it or wait for it to finish first"), r.Title)
		}
	}
	if !a.taskloopEngine.IsRunning(listID) {
		a.noteNamedProviders(tl)
		if err := a.checkNamedProviders(listID, tl.Mode); err != nil {
			a.postTaskNotStarted(tl, err)
			return err
		}
	}
	if a.taskNotifyBus != nil {
		a.taskNotifyBus.SetLevel(listID, tl.NotifyLevel)
	}
	return nil
}

func (a *App) StopTaskList(listID string) {
	if a.taskloopEngine != nil {
		a.taskloopEngine.Stop(listID)
	}
}

// CancelTaskList stops a list and marks it cancelled (terminal — unlike pause,
// it won't resume). The engine writes the terminal status itself, in the right
// order relative to the run goroutine's own ctx-cancel cleanup — doing it here
// after Stop() used to race that cleanup and land back on "paused".
func (a *App) CancelTaskList(listID string) error {
	if a.taskloopEngine == nil || a.taskloopStore == nil {
		return a.taskloopUnavailable()
	}
	tl, err := a.taskloopStore.Get(listID)
	if err != nil {
		return err
	}
	if taskloop.Finished(tl.Status) {
		return errors.New(a.t("Bu liste zaten bitti.", "This list has already ended."))
	}
	a.taskloopEngine.Cancel(listID)
	return nil
}

// SkipCurrentItem abandons whatever item a list is on and moves to the next.
func (a *App) SkipCurrentItem(listID string) error {
	if a.taskloopEngine == nil {
		return a.taskloopUnavailable()
	}
	return a.taskloopEngine.SkipCurrent(listID)
}

// InjectTaskMessage sends a free-text instruction into a task list's own
// agent chat and returns the assistant's reply.
func (a *App) InjectTaskMessage(ctx context.Context, listID, text string) (string, error) {
	if a.taskloopStore == nil {
		return "", a.taskloopUnavailable()
	}
	tl, err := a.taskloopStore.Get(listID)
	if err != nil {
		return "", err
	}
	turnCtx, err := a.withListProvider(context.Background(), tl)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for chunk := range a.SendMessageStreamTo(turnCtx, tl.ChatID, text) {
		if chunk.Error != "" {
			return sb.String(), fmt.Errorf("%s", chunk.Error)
		}
		if chunk.FinishReason == "" { // the others are signs for a screen, see drainToReply
			sb.WriteString(chunk.Content)
		}
		if chunk.Done {
			break
		}
	}
	return strings.TrimSpace(sb.String()), nil
}

// withListProvider makes a message to a list answer from the provider the list
// names for its work, like the items do. ctx comes back as it is when it names none.
func (a *App) withListProvider(ctx context.Context, tl *taskloop.TaskList) (context.Context, error) {
	if a.taskloopEngine == nil || !a.taskloopEngine.IsRunning(tl.ID) {
		a.noteNamedProviders(tl) // the file may say something else since the last run
	}
	c := a.roleChoiceFor(tl.ID, "coder")
	if c.Name == "" {
		return ctx, nil
	}
	if isLocalChoice(c.Name) && a.localEngineAnswers() {
		return context.WithValue(ctx, staysHereCtxKey{}, true), nil
	}
	rp := a.resolveOneRoleProvider(c)
	if rp.err != nil {
		return ctx, rp.err
	}
	route := &subscriptionTextRoute{router: rp.router, provider: rp.name, model: rp.model, effort: rp.effort, only: true}
	if cfg, ok := rp.router.SelectedConfig(); ok {
		route.window = cfg.ContextTokens
	}
	return context.WithValue(ctx, subscriptionTextRouteKey{}, route), nil
}

// ListRunningTasks returns a live view of every executing task list.
func (a *App) ListRunningTasks() []taskloop.RunningTaskInfo {
	if a.taskloopEngine == nil {
		return nil
	}
	return a.taskloopEngine.RunningTasks()
}

func (a *App) runningTaskList() []taskloop.RunningTaskInfo { return a.ListRunningTasks() }

// errIdleWorkerTurn is what a worker turn returns when its stream went quiet
// past workerIdleTimeout.
//
// Deliberately worded without "timed out": classifyProviderErr would read that
// as a transient provider fault and park the whole list on a 5-then-10-minute
// retry timer. A wedged turn should cost its own item and let the list move on
// to the next one.
func (a *App) errIdleWorkerTurn(idle time.Duration) error {
	return errors.New(a.silenceText(idle))
}

func (a *App) silenceText(idle time.Duration) string {
	return fmt.Sprintf(a.t(
		"%d dakika boyunca hiç yanıt gelmedi, takıldı sayıldı. Yeniden dene ya da başka bir model seç.",
		"nothing came back for %d min, so this was considered stuck. Try again or choose another model."), max(int(idle.Minutes()), 1))
}

// taskFailure is a failed call in the work of a list. The engine sorts it by its raw
// text; the person reads the sentence, which is about the provider that was asked
// (from) and not about the one the chats use.
func (a *App) taskFailure(from string, err error) *taskloop.ExplainedError {
	var silent *silentStreamError
	if errors.As(err, &silent) {
		return &taskloop.ExplainedError{Err: err, Text: a.silenceText(silent.idle)}
	}
	text := a.friendlyErrorOf(from, err.Error())
	return &taskloop.ExplainedError{Err: err, Text: strings.TrimSpace(strings.TrimPrefix(text, "⚠️"))}
}

// taskTurnFailure is taskFailure for a turn that does the work of a list. The provider
// it names can go away in the middle of an answer: the model on this computer was
// stopped, the provider switched off. Waiting does not bring it back, so the list ends
// at once, as it does when that happens between two items.
func (a *App) taskTurnFailure(ctx context.Context, from, raw string) error {
	if trc := taskRunConfigFromCtx(ctx); trc != nil && trc.named {
		if gone := a.resolveOneRoleProvider(a.roleChoiceFor(trc.listID, "coder")).err; gone != nil {
			logx.Printf("TASKLOOP: a turn of list %s failed, and its provider cannot be used any more: %s", trc.listID, raw)
			return gone
		}
	}
	return a.taskFailure(from, errors.New(raw))
}

// emptyAnswerText is the reason when a model wrote nothing at all.
func (a *App) emptyAnswerText() string {
	return a.t("Model boş yanıt verdi. Yeniden dene ya da başka bir model seç.",
		"The model gave an empty answer. Try again or choose another model.")
}

// emitChatBusyProbe drops a "waiting" activity line when a worker turn is
// about to queue behind another turn in the same chat, before it actually
// does — the queueing itself happens silently inside SendMessageStreamTo
// (lockChatStreamWait polls chat_locks.go's per-chat mutex with no callback
// out). Found while reviewing this code, not from a live report: the queue
// can legitimately run for minutes (chatLockWaitMax is 5), and until this,
// nothing told the card that's what was happening — SilentSec just climbed
// with no tool line and no "model generating" text either (that label is
// keyed off silence *while running*, not off queueing), reading as a stall.
//
// The probe itself can't be wrong in the way that matters: if the lock is
// free, it acquires and immediately releases it, so the real call right
// after this just re-acquires a free lock — a harmless no-op. If it's held,
// the chat was genuinely busy at this instant, which is exactly when the
// "waiting" line is true. A race either way (freed a moment later, or taken
// by someone else a moment later) only ever costs one redundant or missed
// activity line, never correctness.
func (a *App) emitChatBusyProbe(listID, chatID string) {
	if listID == "" || a.taskloopEngine == nil {
		return
	}
	if release, ok := a.lockChatStream(chatID); ok {
		release()
		return
	}
	a.taskloopEngine.EmitActivity(listID, "waiting",
		a.t("Sohbet meşgul, sırada bekleniyor…", "Chat is busy, waiting in line…"))
}

func (a *App) buildTaskLoopRunWorker() taskloop.RunWorker {
	return func(ctx context.Context, chatID, prompt string) (string, error) {
		// SendMessageStreamTo (docs/plans/PLAN_chatid_refactor.md Faz 3)
		// targets chatID directly and activates tool execution because the
		// chat itself is an agent chat — no SwitchChat, no global agent-mode
		// flag to flip and race back. There is no longer a global
		// taskloopRunMu: each list's turns land in that list's own agent
		// chat, so the per-chat stream lock (chat_locks.go) already keeps a
		// list's turns from overlapping, and two different lists run in
		// parallel instead of queueing (v4.6.0 Faz C).
		a.cfgMu.RLock()
		taskMem := a.cfg.TaskLoop.TaskMemory
		a.cfgMu.RUnlock()
		if !taskMem {
			ctx = withTaskMemoryDisabled(ctx)
		}

		// Feed this list's live token estimate (worker mode has no per-step
		// hook like planexec does) so the in-chat block shows a number that
		// keeps climbing while the turn streams — a "not frozen" signal.
		tokListID, from := "", ""
		if trc := taskRunConfigFromCtx(ctx); trc != nil {
			if trc.err != nil {
				return "", trc.err
			}
			tokListID, from = trc.listID, trc.providerName
		}
		if tokListID != "" {
			a.taskloopEngine.AddTokens(tokListID, taskloop.EstTokens(prompt))
		}

		// Queue behind whatever is already streaming in this chat instead of
		// bouncing off the per-chat lock: the agent turn that called
		// start_self_driving_task is still streaming in exactly this chat when
		// the loop reaches its first item, so fail-fast made every item die
		// instantly with "işçi hatası: ⏳ Lütfen önceki cevap..." and the
		// whole list fail in under two seconds (chat_locks.go).
		//
		a.emitChatBusyProbe(tokListID, chatID)

		// Hard ceiling on silence. A worker turn is a whole agent run — model
		// call, tool, model call — and any one of those can wedge: a
		// run_command whose backgrounded child held the output pipes open
		// froze item 1 of a list indefinitely, with the card stuck on
		// "No response" and items 2..N never starting. The tool bug itself is
		// fixed (internal/agent/tools.PrepareCommand), but the loop must not
		// depend on every tool being well-behaved, so an idle stream now ends
		// the turn instead of hanging the list forever. The timer resets on
		// every chunk, so a turn that keeps producing runs as long as it likes.
		turnCtx, turnCancel := context.WithCancel(withChatLockWait(ctx))
		defer turnCancel()
		idle := a.workerIdleTimeout()

		ch := a.SendMessageStreamTo(turnCtx, chatID, prompt)
		var sb strings.Builder
		timer := time.NewTimer(idle)
		defer timer.Stop()
	drain:
		for {
			var chunk api.StreamChunk
			var open bool
			select {
			case chunk, open = <-ch:
				if !open {
					break drain
				}
			case <-timer.C:
				turnCancel()
				// Drain in the background so the producer goroutine isn't leaked.
				go func() {
					for range ch { //nolint:revive // discard
					}
				}()
				return sb.String(), a.errIdleWorkerTurn(idle)
			}

			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(idle)

			if chunk.Error != "" {
				// A busy chat is not a provider fault — tag it so the engine
				// waits and retries the same item instead of marking it stuck.
				if chunk.Error == a.busyNotice() {
					return sb.String(), fmt.Errorf("%w: %s", taskloop.ErrChatBusy, chunk.Error)
				}
				return sb.String(), a.taskTurnFailure(ctx, from, chunk.Error)
			}
			if tokListID != "" && chunk.Content != "" {
				a.taskloopEngine.AddTokens(tokListID, taskloop.EstTokens(chunk.Content))
			}
			// Only real assistant prose — skip the status chunks the stream
			// interleaves (agent_event tool JSON, the memory_used count),
			// otherwise the chief reviews polluted input.
			if chunk.Content != "" && (chunk.FinishReason == "" || chunk.FinishReason == "stop") {
				sb.WriteString(chunk.Content)
			}
			if chunk.Done {
				break drain
			}
		}
		result := sb.String()
		if result == "" {
			return "", errors.New(a.emptyAnswerText())
		}
		return result, nil
	}
}

func (a *App) buildTaskLoopReviewChief() taskloop.ReviewChief {
	return func(ctx context.Context, itemText, workerOutput string) (bool, string, error) {
		if trc := taskRunConfigFromCtx(ctx); trc != nil {
			verifier, err := a.planexecRoleRouter(trc.listID, "verifier")
			if err != nil {
				return false, "", err
			}
			if verifier != nil {
				return a.reviewChiefViaLocal(ctx, itemText, workerOutput, verifier)
			}
			ctx = withTaskRunConfig(ctx, nil) // nobody is named for the review: the model of the chat, not of the work
		}

		a.providerMu.RLock()
		orch := a.orchestraConductor
		orchEnabled := orch != nil && orch.Config().Enabled
		a.providerMu.RUnlock()

		if orchEnabled {
			return a.reviewChiefViaOrchestra(ctx, itemText, workerOutput)
		}
		return a.reviewChiefViaLocal(ctx, itemText, workerOutput, nil)
	}
}

func (a *App) reviewChiefViaOrchestra(ctx context.Context, itemText, workerOutput string) (bool, string, error) {
	a.providerMu.RLock()
	cfg := a.orchestraConductor.Config()
	a.providerMu.RUnlock()

	prov, used, err := a.orchestraConductor.CreateProviderForType(cfg.ChiefType, cfg.ChiefModel)
	if err != nil {
		return false, "", errors.New(a.orchestraErrText(err))
	}

	req := provider.ChatRequest{
		Model: used.Model,
		Messages: []provider.Message{
			provider.TextMessage("system", taskloop.ChiefReviewSystemPrompt()+a.feedbackLanguage()),
			provider.TextMessage("user", taskloop.ChiefReviewPrompt(itemText, workerOutput)),
		},
		Temperature: 0.2,
		MaxTokens:   1024,
		EffortLevel: used.EffortLevel,
	}

	reviewCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	resp, err := prov.ChatCompletion(reviewCtx, req)
	if err != nil {
		return false, "", a.taskFailure(used.Name, err)
	}

	return a.reviewVerdict(resp.Content)
}

func (a *App) reviewChiefViaLocal(ctx context.Context, itemText, workerOutput string, verifier *provider.Router) (bool, string, error) {
	msgs := []api.Message{
		api.NewTextMessage("system", taskloop.ChiefReviewSystemPrompt()+a.feedbackLanguage()),
		api.NewTextMessage("user", taskloop.ChiefReviewPrompt(itemText, workerOutput)),
	}

	raw := a.callLLMForReviewWith(ctx, msgs, categoryTaskReview, verifier)
	if strings.HasPrefix(raw, "\u26a0") {
		return false, "", a.taskFailure(askedProvider(verifier), errors.New(raw))
	}

	return a.reviewVerdict(raw)
}

// feedbackLanguage asks whoever checks the work to say in the person's language what
// is missing: when no further try helps, that is the reason they read.
func (a *App) feedbackLanguage() string {
	return a.t("\nfeedback'i Türkçe yaz.", "\nfeedback'i İngilizce yaz.")
}

// reviewVerdict reads the answer of whoever checked the work.
func (a *App) reviewVerdict(raw string) (bool, string, error) {
	approved, feedback, err := taskloop.ExtractAndParseReview(raw)
	if err != nil {
		return false, "", &taskloop.ExplainedError{Err: err, Text: a.t(
			"Denetleyen model anlaşılır bir karar vermedi. Yeniden dene ya da başka bir model seç.",
			"The model that checks the work gave no clear verdict. Try again or choose another model.")}
	}
	return approved, feedback, nil
}

// callLLMForReview is the taskloop's single-completion helper (worker-mode CEO
// review, planner/executor-mode fuzzy acceptance checks, state-doc compaction,
// finish reports). The budget is generous — a reasoning model or a queued
// endpoint can legitimately take a few minutes to answer a review of a large
// output — but still bounded so a dead endpoint fails.
func (a *App) callLLMForReview(ctx context.Context, messages []api.Message, category string) string {
	return a.callLLMForReviewWith(ctx, messages, category, nil)
}

// callLLMForReviewWith is callLLMForReview with an optional caller-supplied
// router (a planexec verifier role's private single-provider router, model
// already baked in). A nil router keeps the original global-provider
// behaviour, except inside a turn of a list whose provider is named (the summary
// of a long chat): that one answers. category tags the persisted usage event (see
// the categoryTask* constants) so a long autonomous run's review/compaction/
// plan-config token spend shows up in /api/stats/usage instead of vanishing.
func (a *App) callLLMForReviewWith(ctx context.Context, messages []api.Message, category string, roleRouter *provider.Router) string {
	start := time.Now()
	if roleRouter == nil && staysWithItsProvider(ctx) {
		if trc := taskRunConfigFromCtx(ctx); trc != nil {
			roleRouter = trc.exec.ActiveRouter()
		} else {
			r, _, _, err := a.resolveAgentProviderForContext(ctx)
			if err != nil {
				return "⚠️ " + err.Error()
			}
			roleRouter = r
		}
	}

	if roleRouter != nil {
		pctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()
		pMsgs := make([]provider.Message, len(messages))
		for i, m := range messages {
			pMsgs[i] = provider.Message{Role: m.Role, Content: m.Content}
		}
		resp, err := roleRouter.ChatCompletion(pctx, provider.ChatRequest{
			Messages:    pMsgs,
			Temperature: 0.2,
			MaxTokens:   1024,
		})
		if err != nil {
			return "⚠️ " + err.Error()
		}
		a.recordReviewUsage(start, routerProviderName(roleRouter), resp.Model, category, messages, resp.Usage, resp.Content)
		return resp.Content
	}

	a.providerMu.RLock()
	activeName := a.activeProviderName
	providerRouter := a.providerRouter
	a.providerMu.RUnlock()

	if activeName != "" && providerRouter != nil {
		pctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()

		pMsgs := make([]provider.Message, len(messages))
		for i, m := range messages {
			pMsgs[i] = provider.Message{Role: m.Role, Content: m.Content}
		}

		req := provider.ChatRequest{
			Messages:    pMsgs,
			Temperature: 0.2,
			MaxTokens:   1024,
		}

		resp, err := providerRouter.ChatCompletion(pctx, req)
		if err != nil {
			return "⚠️ " + err.Error()
		}
		model := resp.Model
		if model == "" {
			model = a.activeProviderModel(activeName)
		}
		a.recordReviewUsage(start, activeName, model, category, messages, resp.Usage, resp.Content)
		return resp.Content
	}

	lctx, cancel := context.WithTimeout(ctx, 240*time.Second)
	defer cancel()

	a.clientMu.RLock()
	llmClient := a.client
	a.clientMu.RUnlock()

	if llmClient == nil {
		return a.t("⚠️ Yerel model yüklenmemiş. Lütfen bir model başlatın veya API sağlayıcı seçin.", "⚠️ Local model not loaded. Start a model or select an API provider.")
	}

	resp, err := llmClient.ChatCompletion(lctx, messages, 0.2, 1.0, 1024)
	if err != nil {
		return "⚠️ " + err.Error()
	}
	if len(resp.Choices) == 0 {
		return "⚠️ " + a.emptyAnswerText()
	}
	reply := resp.Choices[0].Message.GetTextContent()
	var usage *provider.Usage
	if resp.Usage.PromptTokens > 0 || resp.Usage.CompletionTokens > 0 {
		// No cache fields: this is the local llama-server branch, whose
		// OpenAI-shaped usage carries no prompt-cache accounting at all.
		usage = &provider.Usage{PromptTokens: resp.Usage.PromptTokens, CompletionTokens: resp.Usage.CompletionTokens}
	}
	a.recordReviewUsage(start, "local", a.localModelName(), category, messages, usage, reply)
	return reply
}

// recordReviewUsage persists one taskloop single-completion call to the
// usage-stats store, preferring the provider's real token counts and falling
// back to the len/3-consistent word estimate when it reported none.
func (a *App) recordReviewUsage(start time.Time, providerName, model, category string, messages []api.Message, usage *provider.Usage, reply string) {
	prompt, completion := estimateMessagesTokens(messages), estimateContentTokens(reply)
	if usage != nil && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
		prompt, completion = usage.PromptTokens, usage.CompletionTokens
	}
	a.recordCallLLMUsage(context.Background(), start, providerName, model, category, prompt, completion, usageCacheTokens(usage))
}

// recordTaskStreamUsage is recordReviewUsage for the streaming sub-agent
// paths (planner, coder step, escalation, worker sub-agents): those drain a
// provider stream rather than a single ChatCompletion, so the real usage
// arrives on the terminal chunk (see internal/agent/pipeline.go) via
// drainStreamIdleUsage, and promptEst is the caller's own EstTokens sum.
func (a *App) recordTaskStreamUsage(start time.Time, providerName, model, category string, usage *provider.Usage, promptEst int, reply string) {
	prompt, completion := promptEst, estimateContentTokens(reply)
	if usage != nil && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
		prompt, completion = usage.PromptTokens, usage.CompletionTokens
	}
	a.recordCallLLMUsage(context.Background(), start, providerName, model, category, prompt, completion, usageCacheTokens(usage))
}

// askedProvider names the provider r asks, "" without a router of its own.
func askedProvider(r *provider.Router) string {
	if r != nil {
		if cfg, ok := r.SelectedConfig(); ok {
			return cfg.Name
		}
	}
	return ""
}

// routerProviderName is a best-effort label for a role router whose active
// provider isn't otherwise in scope at the call site.
func routerProviderName(r *provider.Router) string {
	if r != nil {
		if ps := r.ActiveProviders(); len(ps) > 0 && ps[0].Name != "" {
			return ps[0].Name
		}
	}
	return "taskloop"
}
