package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func stepsOf(evs ...AgentEvent) []*Step {
	t := &stepTracker{}
	var out []*Step
	for _, ev := range evs {
		out = append(out, t.mark(ev).Step)
	}
	return out
}

const (
	logsArgs  = `{"action":"logs","unit":"NetworkManager.service"}`
	startArgs = `{"action":"start","unit":"cups.service"}`
)

func call(kind AgentEventType, tool, args, result string) AgentEvent {
	return AgentEvent{Type: kind, ToolName: tool, Args: json.RawMessage(args), Result: result}
}

func TestSteps_FindingsComeWithTheNarration(t *testing.T) {
	got := stepsOf(
		AgentEvent{Type: EventNarration, Content: "Önce kayıtlara bakıyorum."},
		call(EventToolExecuting, LoadToolsName, `{"groups":["os"]}`, ""),
		call(EventToolResult, LoadToolsName, `{"groups":["os"]}`, "Loaded os"),
		call(EventToolExecuting, "sys_systemd_manage", logsArgs, ""),
		call(EventToolResult, "sys_systemd_manage", logsArgs, `{"status":"ok","output":"…"}`),
		AgentEvent{Type: EventNarration, Content: "Akşamdan beri **7 kez** kopmuş. Şimdi sinyale bakıyorum."},
		call(EventToolExecuting, "run_command", `{"command":"iw dev"}`, ""),
		AgentEvent{Type: EventToolError, ToolName: "run_command", Error: "timeout"},
		AgentEvent{Type: EventFinalResponse, Content: "Bitti."},
	)
	for _, i := range []int{0, 1, 2, 8} {
		if got[i] != nil {
			t.Errorf("event %d has a step: %+v", i, got[i])
		}
	}
	if got[3] == nil || got[3].State != StepWorking || got[4].State != StepDone || got[4].ID != got[3].ID {
		t.Fatalf("first call: %+v %+v", got[3], got[4])
	}
	if f := got[5]; f == nil || f.ID != got[3].ID || f.State != StepDone || f.Found != "Akşamdan beri 7 kez kopmuş." {
		t.Errorf("finding = %+v", f)
	}
	if got[6].ID == got[3].ID || got[7].ID != got[6].ID || got[7].State != StepFailed {
		t.Errorf("second call: %+v %+v", got[6], got[7])
	}
}

// A request that waits for approval is sent again with the same arguments. For
// the person this is one step, and it keeps waiting while the second call runs.
func TestSteps_ApprovalIsOneStep(t *testing.T) {
	got := stepsOf(
		call(EventToolExecuting, "sys_systemd_manage", startArgs, ""),
		call(EventToolResult, "sys_systemd_manage", startArgs, `{"status":"pending_approval"}`),
		AgentEvent{Type: EventNarration, Content: "Onaylaman için Ctrl+Alt+Shift+Esc'e bas."},
		call(EventToolExecuting, "sys_systemd_manage", `{"unit":"cups.service","action":"start"}`, ""),
		call(EventToolResult, "sys_systemd_manage", startArgs, `{"status":"running"}`),
		call(EventToolExecuting, "sys_systemd_manage", startArgs, ""),
		call(EventToolResult, "sys_systemd_manage", startArgs, `{"status":"ok"}`),
		call(EventToolExecuting, "sys_systemd_manage", startArgs, ""),
		call(EventToolResult, "sys_systemd_manage", startArgs, `{"status":"denied"}`),
	)
	want := []StepState{StepWorking, StepWaiting, "", StepWaiting, StepWorking, StepWorking, StepDone, StepWorking, StepRefused}
	for i, w := range want {
		switch {
		case w == "":
			if got[i] != nil {
				t.Errorf("event %d: a request to approve is not a finding: %+v", i, got[i])
			}
		case got[i] == nil || got[i].State != w:
			t.Errorf("event %d: %+v, want %s", i, got[i], w)
		case i < 7 && got[i].ID != got[0].ID, i >= 7 && got[i].ID == got[0].ID:
			t.Errorf("event %d belongs to the wrong step", i)
		}
	}
}

func TestSteps_AskedInTheChat(t *testing.T) {
	got := stepsOf(
		AgentEvent{Type: EventToolError, ToolName: "write_file", Error: "not loaded"},
		call(EventPermissionRequest, "run_command", `{"command":"ls"}`, ""),
		call(EventToolExecuting, "run_command", `{"command":"ls"}`, ""),
		call(EventToolResult, "run_command", `{"command":"ls"}`, "a b"),
		call(EventPermissionRequest, "run_command", `{"command":"rm x"}`, ""),
		call(EventPermissionDenied, "run_command", `{"command":"rm x"}`, ""),
	)
	if got[0] != nil {
		t.Errorf("a call that never began has a step: %+v", got[0])
	}
	for i, w := range []StepState{StepWaiting, StepWorking, StepDone, StepWaiting, StepRefused} {
		if got[i+1] == nil || got[i+1].State != w {
			t.Errorf("event %d: %+v, want %s", i+1, got[i+1], w)
		}
	}
	if got[1].ID != got[3].ID || got[4].ID == got[1].ID || got[5].ID != got[4].ID {
		t.Error("the events of one call do not share one id")
	}
}

func TestFirstSentence(t *testing.T) {
	for in, want := range map[string]string{
		"NetworkManager.service 2.1 sürümünde. İkinci cümle.": "NetworkManager.service 2.1 sürümünde.",
		"- `cups` kapalı!\nSonra başka satır.":                "cups kapalı!",
		"  Kanal boş, 5. kanal da öyle  ":                     "Kanal boş, 5. kanal da öyle",
		"":                                                    "",
	} {
		if got := firstSentence(in); got != want {
			t.Errorf("firstSentence(%q) = %q, want %q", in, got, want)
		}
	}
	if got := []rune(firstSentence(strings.Repeat("ş", 500))); len(got) != maxFound {
		t.Errorf("a long remark has %d characters", len(got))
	}
}
