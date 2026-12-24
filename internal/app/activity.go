package app

import (
	"sync"
	"sync/atomic"
	"time"

	"memo/internal/agent"
	"memo/internal/livemode"
	"memo/internal/models"
)

// codeModeWriteTools mirrors the file-editing tool set Code Mode's "auto"
// sub-mode auto-approves (see agent.Pipeline's codeSubMode /
// codeModeToolAutoApproveSet) — the same intuition applies here: these read
// as "writing" to a human watching, everything else as a more generic
// "tool".
var codeModeWriteTools = map[string]bool{
	"write_file":   true,
	"edit_file":    true,
	"insert_line":  true,
	"delete_lines": true,
}

// activityIdleTimeout: no new agent event within this window and the
// tracker reports idle again on its own — a crashed/abandoned turn
// (context cancelled, process killed mid-tool) would otherwise leave the
// tracker stuck reporting stale activity forever, since nothing else ever
// tells it the turn ended.
var activityIdleTimeout = 12 * time.Second // var, not const: shortened in tests

// activityDoneTimeout: how long models.ActivityDone's "completed" pulse
// stays up before falling back to idle on its own — short, since it's a
// one-off beat meant to be noticed and then get out of the way, not a
// lingering status the way "generating"/"tool" are.
var activityDoneTimeout = 2500 * time.Millisecond // var, not const: shortened in tests

// activitySpeakingTimeout: how long models.ActivitySpeaking stays up after
// the last audio_out chunk before falling back to idle — audio_out fires
// repeatedly throughout playback (re-arming this on every chunk, see
// wireLiveModeActivityHook), so in practice this only matters for the tail
// end once speech actually stops. Shorter than activityIdleTimeout since a
// gap this size in a real-time audio stream reliably means playback ended,
// not just a slow chunk.
var activitySpeakingTimeout = 4 * time.Second // var, not const: shortened in tests

type activityTracker struct {
	mu     sync.Mutex
	status models.ActivityStatus
	turns  int // chat turns under way
	// asked holds the steps that wait for the person, by their id: a chat that
	// works on in the meantime must not make the question disappear.
	asked   map[string]models.ActivityStatus
	gen     uint64        // invalidates a stale auto-idle timer race
	changed chan struct{} // closed and replaced when status changes
}

// globalActivity is intentionally package-level, not a field on *App: the
// only thing that writes to it is agent.GlobalActivityHook (set once in
// NewApp, below), which every RunStream caller across the whole app goes
// through regardless of which chat, task list, or channel (WhatsApp/
// Telegram) it belongs to — see agent/executor.go's wrappedOnEvent. A
// per-App field would need the hook closure to capture *App, which is
// fine too, but this keeps the tracker's own concurrency story (a single
// mutex, no relation to App's own locks) fully self-contained.
var globalActivity = &activityTracker{
	status:  models.ActivityStatus{State: models.ActivityIdle, Since: time.Now()},
	changed: make(chan struct{}),
}

// setLocked changes the status and wakes those who watch it. The caller holds mu.
func (t *activityTracker) setLocked(st models.ActivityStatus) {
	st.Since = time.Now()
	t.status = st
	t.gen++
	close(t.changed)
	t.changed = make(chan struct{})
}

// noteQuestion remembers a step that waits for the person, and forgets it with
// the next thing that step says.
func (t *activityTracker) noteQuestion(step *agent.Step, st models.ActivityStatus) {
	if step == nil || step.ID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.asked, step.ID)
	if step.State == agent.StepWaiting {
		if t.asked == nil {
			t.asked = map[string]models.ActivityStatus{}
		}
		st.State = models.ActivityWaiting
		t.asked[step.ID] = st
	}
}

// restLocked is what there is to show inside a turn when nothing else goes on.
// The caller holds mu.
func (t *activityTracker) restLocked() models.ActivityStatus {
	for _, st := range t.asked {
		return st
	}
	return models.ActivityStatus{State: models.ActivityThinking}
}

func setActivity(state models.ActivityState, toolName string) {
	setActivityStatus(models.ActivityStatus{State: state, ToolName: toolName})
}

func setActivityStatus(st models.ActivityStatus) {
	t := globalActivity
	t.mu.Lock()
	t.setLocked(st)
	gen := t.gen
	t.mu.Unlock()

	var timeout time.Duration
	switch st.State {
	case models.ActivityIdle:
		return
	case models.ActivityDone:
		timeout = activityDoneTimeout
	case models.ActivitySpeaking:
		timeout = activitySpeakingTimeout
	default:
		timeout = activityIdleTimeout
	}
	time.AfterFunc(timeout, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.gen != gen {
			return
		}
		next := models.ActivityStatus{State: models.ActivityIdle}
		if t.turns > 0 {
			// Silence inside a turn is a slow model or a slow tool, not the end:
			// the turn says itself when it is over (beginTurn).
			if st.State != models.ActivityDone && st.State != models.ActivitySpeaking {
				return
			}
			next = t.restLocked()
		}
		t.setLocked(next)
	})
}

// beginTurn notes that a chat turn has started, from any surface. The function it
// returns ends it: with the last one, whatever is still shown as work is over.
func beginTurn() (end func()) {
	t := globalActivity
	t.mu.Lock()
	t.turns++
	t.mu.Unlock()
	setActivity(models.ActivityThinking, "")
	return sync.OnceFunc(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.turns--
		if t.turns == 0 {
			clear(t.asked)
		}
		switch t.status.State {
		case models.ActivityIdle, models.ActivityDone, models.ActivitySpeaking:
		default:
			if t.turns == 0 {
				t.setLocked(models.ActivityStatus{State: models.ActivityIdle})
			} else if len(t.asked) > 0 {
				t.setLocked(t.restLocked())
			}
		}
	})
}

// wireGlobalActivityHook sets agent.GlobalActivityHook once at App
// construction. Deliberately coarse and best-effort (see
// models.ActivityStatus's doc comment): two concurrent agent turns (the task
// loop now allows this) just overwrite each other's state — good enough for a
// decorative desktop companion, not a queue or per-session record. Live Mode's
// activity signal is wired separately, see wireLiveModeActivityHook.
func wireGlobalActivityHook() {
	agent.GlobalActivityHook = func(ev agent.AgentEvent) {
		st := models.ActivityStatus{ToolName: ev.ToolName, Action: agent.SystemAction(ev.ToolName, ev.Args)}
		waiting := ev.Step != nil && ev.Step.State == agent.StepWaiting
		globalActivity.noteQuestion(ev.Step, st)
		switch ev.Type {
		case agent.EventToolExecuting, agent.EventPermissionRequest:
			switch {
			case waiting || ev.Type == agent.EventPermissionRequest:
				st.State = models.ActivityWaiting
			case codeModeWriteTools[ev.ToolName]:
				st.State = models.ActivityWriting
			default:
				st.State = models.ActivityTool
			}
			setActivityStatus(st)
		case agent.EventToolResult:
			st.State = models.ActivityGenerating
			if waiting {
				st.State = models.ActivityWaiting
			}
			setActivityStatus(st)
		case agent.EventToolError, agent.EventPermissionDenied:
			// The model reads the refusal and goes on; outside a turn it is over.
			globalActivity.mu.Lock()
			inTurn := globalActivity.turns > 0
			globalActivity.mu.Unlock()
			if inTurn {
				setActivity(models.ActivityGenerating, "")
			} else {
				setActivity(models.ActivityIdle, "")
			}
		case agent.EventFinalResponse:
			setActivity(models.ActivityDone, "")
		}
	}
}

// lastLiveModeSpeaking throttles wireLiveModeActivityHook's setActivity
// calls to at most once per 2s. A compare-and-swap is required here because
// livemode.GlobalActivityHook can be invoked concurrently from more than
// one pumpLiveModeSessionEvents goroutine if more than one Live Mode
// session is open at once. A Load followed by Store would let two
// concurrent callers both pass the window and defeat the throttle.
var lastLiveModeSpeaking atomic.Int64

func shouldReportLiveModeSpeaking(now time.Time) bool {
	stamp := now.UnixNano()
	for {
		last := lastLiveModeSpeaking.Load()
		if last != 0 && now.Sub(time.Unix(0, last)) < 2*time.Second {
			return false
		}
		if lastLiveModeSpeaking.CompareAndSwap(last, stamp) {
			return true
		}
	}
}

// wireLiveModeActivityHook sets livemode.GlobalActivityHook once at App
// construction, the Live Mode half of wireGlobalActivityHook. See
// models.ActivitySpeaking's doc comment for what this does and doesn't
// cover.
func wireLiveModeActivityHook() {
	livemode.GlobalActivityHook = func() {
		if !shouldReportLiveModeSpeaking(time.Now()) {
			return
		}
		setActivity(models.ActivitySpeaking, "")
	}
}

// GetActivityStatus reports Memo's current app-wide activity. Read by the
// desktop mascot's own polling loop (a separate window/process with no chat
// context) via GET /api/mascot/activity.
func (a *App) GetActivityStatus() models.ActivityStatus {
	st, _ := a.WatchActivity()
	return st
}

// WatchActivity is GetActivityStatus plus a channel that is closed when the
// status it returned has changed.
func (a *App) WatchActivity() (models.ActivityStatus, <-chan struct{}) {
	globalActivity.mu.Lock()
	defer globalActivity.mu.Unlock()
	return globalActivity.status, globalActivity.changed
}
