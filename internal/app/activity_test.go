package app

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"memo/internal/agent"
	"memo/internal/livemode"
	"memo/internal/models"
)

// resetActivity restores the tracker to its zero state and the real
// wireGlobalActivityHook wiring, so each test starts clean regardless of
// what a previous test (or NewApp, called by other packages' tests in the
// same binary) left behind.
func resetActivity(t *testing.T) *App {
	t.Helper()
	globalActivity.mu.Lock()
	globalActivity.turns = 0
	clear(globalActivity.asked)
	globalActivity.setLocked(models.ActivityStatus{State: models.ActivityIdle})
	globalActivity.mu.Unlock()
	lastLiveModeSpeaking.Store(0)
	wireGlobalActivityHook()
	wireLiveModeActivityHook()
	return &App{}
}

func TestGetActivityStatus_DefaultsIdle(t *testing.T) {
	a := resetActivity(t)
	got := a.GetActivityStatus()
	if got.State != models.ActivityIdle {
		t.Errorf("State = %q, want idle", got.State)
	}
}

func TestGlobalActivityHook_WriteToolReportsWriting(t *testing.T) {
	a := resetActivity(t)
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "edit_file"})

	got := a.GetActivityStatus()
	if got.State != models.ActivityWriting {
		t.Errorf("State = %q, want writing", got.State)
	}
	if got.ToolName != "edit_file" {
		t.Errorf("ToolName = %q, want edit_file", got.ToolName)
	}
}

func TestGlobalActivityHook_OtherToolReportsTool(t *testing.T) {
	a := resetActivity(t)
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "run_command"})

	got := a.GetActivityStatus()
	if got.State != models.ActivityTool {
		t.Errorf("State = %q, want tool", got.State)
	}
}

func TestGlobalActivityHook_ResultReportsGenerating(t *testing.T) {
	a := resetActivity(t)
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "run_command"})
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolResult, ToolName: "run_command"})

	got := a.GetActivityStatus()
	if got.State != models.ActivityGenerating {
		t.Errorf("State = %q, want generating", got.State)
	}
}

func TestGlobalActivityHook_ErrorReportsIdle(t *testing.T) {
	a := resetActivity(t)
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "run_command"})
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolError, ToolName: "run_command"})

	got := a.GetActivityStatus()
	if got.State != models.ActivityIdle {
		t.Errorf("State = %q, want idle", got.State)
	}
}

func TestGlobalActivityHook_FinalResponseReportsDone(t *testing.T) {
	a := resetActivity(t)
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventFinalResponse})

	got := a.GetActivityStatus()
	if got.State != models.ActivityDone {
		t.Errorf("State = %q, want done", got.State)
	}
}

func TestLiveModeActivityHook_AudioOutReportsSpeaking(t *testing.T) {
	a := resetActivity(t)
	livemode.GlobalActivityHook()

	got := a.GetActivityStatus()
	if got.State != models.ActivitySpeaking {
		t.Errorf("State = %q, want speaking", got.State)
	}
}

func TestLiveModeActivityHook_ThrottlesWithinTwoSeconds(t *testing.T) {
	a := resetActivity(t)
	livemode.GlobalActivityHook()
	first := a.GetActivityStatus().Since

	livemode.GlobalActivityHook()
	second := a.GetActivityStatus().Since

	if !second.Equal(first) {
		t.Errorf("activity was re-armed within the 2s throttle window: first=%v second=%v", first, second)
	}
}

func TestLiveModeActivityHook_ThrottleIsRaceSafe(t *testing.T) {
	a := resetActivity(t)
	const callers = 32
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			livemode.GlobalActivityHook()
		}()
	}
	wg.Wait()

	got := a.GetActivityStatus()
	if got.State != models.ActivitySpeaking {
		t.Fatalf("State = %q, want speaking", got.State)
	}
}

func TestSetActivity_AutoIdlesAfterTimeout(t *testing.T) {
	a := resetActivity(t)
	original := activityIdleTimeout
	activityIdleTimeout = 20 * time.Millisecond
	defer func() { activityIdleTimeout = original }()

	setActivity(models.ActivityTool, "run_command")
	if got := a.GetActivityStatus().State; got != models.ActivityTool {
		t.Fatalf("State right after setActivity = %q, want tool", got)
	}

	time.Sleep(60 * time.Millisecond)
	if got := a.GetActivityStatus().State; got != models.ActivityIdle {
		t.Errorf("State after idle timeout = %q, want idle", got)
	}
}

func TestSetActivity_DoneAutoIdlesAfterItsOwnShorterTimeout(t *testing.T) {
	a := resetActivity(t)
	original := activityDoneTimeout
	activityDoneTimeout = 20 * time.Millisecond
	defer func() { activityDoneTimeout = original }()

	setActivity(models.ActivityDone, "")
	if got := a.GetActivityStatus().State; got != models.ActivityDone {
		t.Fatalf("State right after setActivity = %q, want done", got)
	}

	time.Sleep(60 * time.Millisecond)
	if got := a.GetActivityStatus().State; got != models.ActivityIdle {
		t.Errorf("State after done timeout = %q, want idle", got)
	}
}

func TestSetActivity_SpeakingAutoIdlesAfterItsOwnTimeout(t *testing.T) {
	a := resetActivity(t)
	original := activitySpeakingTimeout
	activitySpeakingTimeout = 20 * time.Millisecond
	defer func() { activitySpeakingTimeout = original }()

	setActivity(models.ActivitySpeaking, "")
	if got := a.GetActivityStatus().State; got != models.ActivitySpeaking {
		t.Fatalf("State right after setActivity = %q, want speaking", got)
	}

	time.Sleep(60 * time.Millisecond)
	if got := a.GetActivityStatus().State; got != models.ActivityIdle {
		t.Errorf("State after speaking timeout = %q, want idle", got)
	}
}

func TestSetActivity_NewerEventCancelsStaleAutoIdle(t *testing.T) {
	a := resetActivity(t)
	original := activityIdleTimeout
	activityIdleTimeout = 20 * time.Millisecond
	defer func() { activityIdleTimeout = original }()

	setActivity(models.ActivityTool, "run_command")
	time.Sleep(15 * time.Millisecond)
	setActivity(models.ActivityWriting, "edit_file")

	time.Sleep(15 * time.Millisecond)
	if got := a.GetActivityStatus().State; got != models.ActivityWriting {
		t.Errorf("State = %q, want writing (stale timer must not have reset it)", got)
	}
}

// Inside a turn a long silence is a slow model or a slow tool. The state stays
// until the turn says that it is over.
func TestTurn_KeepsTheStateUntilItEnds(t *testing.T) {
	a := resetActivity(t)
	original := activityIdleTimeout
	activityIdleTimeout = 10 * time.Millisecond
	defer func() { activityIdleTimeout = original }()

	end := beginTurn()
	if got := a.GetActivityStatus().State; got != models.ActivityThinking {
		t.Fatalf("at the start: %q, want thinking", got)
	}
	args := json.RawMessage(`{"action":"logs","unit":"NetworkManager.service"}`)
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "sys_systemd_manage", Args: args})
	time.Sleep(40 * time.Millisecond)
	if got := a.GetActivityStatus(); got.State != models.ActivityTool || got.Action != "logs" {
		t.Errorf("a slow tool: %+v, want tool with its action", got)
	}
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventToolError, ToolName: "sys_systemd_manage"})
	if got := a.GetActivityStatus().State; got != models.ActivityGenerating {
		t.Errorf("after a tool error inside a turn: %q, want generating", got)
	}
	end()
	end()
	if got := a.GetActivityStatus().State; got != models.ActivityIdle {
		t.Errorf("after the turn: %q, want idle", got)
	}
}

func TestActivity_WaitingForThePerson(t *testing.T) {
	a := resetActivity(t)
	hook := agent.GlobalActivityHook
	hook(agent.AgentEvent{Type: agent.EventPermissionRequest, ToolName: "run_command"})
	if got := a.GetActivityStatus().State; got != models.ActivityWaiting {
		t.Errorf("asked in the chat: %q, want waiting", got)
	}
	hook(agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "run_command", Step: &agent.Step{State: agent.StepWorking}})
	if got := a.GetActivityStatus().State; got != models.ActivityTool {
		t.Errorf("allowed: %q, want tool", got)
	}
	hook(agent.AgentEvent{Type: agent.EventToolResult, ToolName: "sys_systemd_manage", Step: &agent.Step{State: agent.StepWaiting}})
	if got := a.GetActivityStatus().State; got != models.ActivityWaiting {
		t.Errorf("asked on the approval screen: %q, want waiting", got)
	}
}

// Two chats: one asks, the other comes and goes. The question is still there.
func TestActivity_AQuestionOutlivesAnotherTurn(t *testing.T) {
	a := resetActivity(t)
	original := activityDoneTimeout
	activityDoneTimeout = 10 * time.Millisecond
	defer func() { activityDoneTimeout = original }()
	state := func() models.ActivityState { return a.GetActivityStatus().State }
	ask := func(s agent.StepState) agent.AgentEvent {
		return agent.AgentEvent{Type: agent.EventToolExecuting, ToolName: "run_command", Step: &agent.Step{ID: "q", State: s}}
	}

	endFirst := beginTurn()
	agent.GlobalActivityHook(ask(agent.StepWaiting))
	endSecond := beginTurn()
	if got := state(); got != models.ActivityThinking {
		t.Errorf("the second turn works: %q", got)
	}
	endSecond() // it failed, without a last answer
	if got := a.GetActivityStatus(); got.State != models.ActivityWaiting || got.ToolName != "run_command" {
		t.Errorf("after a failed second turn: %+v, want the question", got)
	}

	endThird := beginTurn()
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventFinalResponse})
	endThird()
	time.Sleep(40 * time.Millisecond)
	if got := state(); got != models.ActivityWaiting {
		t.Errorf("after a finished third turn: %q, want waiting", got)
	}

	agent.GlobalActivityHook(ask(agent.StepWorking))
	agent.GlobalActivityHook(agent.AgentEvent{Type: agent.EventFinalResponse})
	time.Sleep(40 * time.Millisecond)
	if got := state(); got != models.ActivityThinking {
		t.Errorf("answered: %q, want thinking until the turn ends", got)
	}
	endFirst()
	if got := state(); got != models.ActivityIdle {
		t.Errorf("at the end: %q, want idle", got)
	}
}

func TestWatchActivity_WakesOnChange(t *testing.T) {
	a := resetActivity(t)
	_, changed := a.WatchActivity()
	select {
	case <-changed:
		t.Fatal("woken without a change")
	default:
	}
	setActivity(models.ActivityThinking, "")
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("a change went unnoticed")
	}
}
