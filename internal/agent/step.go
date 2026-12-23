// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"memo/internal/osbridge"
)

// Step is one piece of work for somebody who follows a turn from outside the
// chat window (the desktop of Hale). Every event about a tool call carries it:
// the id stays the same from the first event to the last, also when a request
// that had to be approved is sent again. An event without a step is nothing a
// person needs to see (loading tools, a call that was refused before it began).
type Step struct {
	ID    string    `json:"id"`
	State StepState `json:"state"`
	// Found is one sentence on what came out, in the model's own words. It comes
	// with the narration that follows the result; the last step of a turn has
	// none, the answer says it.
	Found string `json:"found,omitempty"`
}

// StepState is how far a step is.
type StepState string

const (
	StepWorking StepState = "working"
	StepWaiting StepState = "waiting" // for the person: in the chat or on the approval screen
	StepDone    StepState = "done"
	StepFailed  StepState = "failed"
	StepRefused StepState = "refused" // by the person or by the rules of the computer
)

// maxFound bounds Step.Found to what fits next to a step.
const maxFound = 160

// stepTracker follows the calls of one run. A run executes one call at a time.
type stepTracker struct {
	mu   sync.Mutex
	cur  *Step            // the call that is under way
	last *Step            // the call that ended, until the model has said something about it
	open map[string]*Step // waiting for approval or still running at the system service
}

// mark returns ev with its step filled in.
func (t *stepTracker) mark(ev AgentEvent) AgentEvent {
	if ev.ToolName == LoadToolsName {
		return ev
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var s *Step
	switch ev.Type {
	case EventPermissionRequest:
		s = t.begin(ev)
		s.State = StepWaiting
	case EventToolExecuting:
		if t.cur != nil {
			t.cur.State = StepWorking // allowed in the chat
		}
		s = t.begin(ev)
	case EventToolResult, EventToolError, EventPermissionDenied:
		if t.cur == nil {
			return ev
		}
		s, t.cur = t.cur, nil
		s.State = outcome(ev)
		if s.State == StepWaiting || s.State == StepWorking {
			if t.open == nil {
				t.open = map[string]*Step{}
			}
			t.open[ev.ToolName+hashArgs(ev.Args)] = s
		} else {
			t.last = s
		}
	case EventNarration:
		if t.last == nil {
			return ev
		}
		s, t.last = t.last, nil
		s.Found = firstSentence(ev.Content)
	default:
		return ev
	}
	step := *s
	ev.Step = &step
	return ev
}

// begin returns the step of the call that ev starts.
func (t *stepTracker) begin(ev AgentEvent) *Step {
	if t.cur != nil {
		return t.cur
	}
	t.last = nil
	key := ev.ToolName + hashArgs(ev.Args)
	if s, ok := t.open[key]; ok {
		delete(t.open, key)
		t.cur = s
		return s
	}
	t.cur = &Step{ID: generateID(), State: StepWorking}
	return t.cur
}

// outcome is the state a call ended in. The system tools answer with a status of
// their own.
func outcome(ev AgentEvent) StepState {
	switch {
	case ev.Type == EventPermissionDenied:
		return StepRefused
	case ev.Type == EventToolError:
		return StepFailed
	case !slices.Contains(OSToolNames, ev.ToolName):
		return StepDone
	}
	var res osbridge.ActionResult
	if json.Unmarshal([]byte(ev.Result), &res) != nil {
		return StepFailed
	}
	switch res.Status {
	case osbridge.StatusOK:
		return StepDone
	case osbridge.StatusDenied:
		return StepRefused
	case osbridge.StatusPendingApproval:
		return StepWaiting
	case osbridge.StatusRunning:
		return StepWorking
	}
	return StepFailed
}

// SystemAction is the action a system tool was called for, "" for every other tool.
func SystemAction(tool string, args json.RawMessage) string {
	if !slices.Contains(OSToolNames, tool) {
		return ""
	}
	var a struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(args, &a)
	return a.Action
}

var plainText = strings.NewReplacer("**", "", "__", "", "`", "", "### ", "", "## ", "", "# ", "")

// firstSentence is the first sentence of a remark, without its markup.
func firstSentence(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(plainText.Replace(text)), "\n")
	line = strings.TrimSpace(strings.TrimLeft(line, "-*• "))
	for i, r := range line {
		if !strings.ContainsRune(".!?…", r) {
			continue
		}
		end := i + utf8.RuneLen(r)
		// "NetworkManager.service", "2.1" and "5. madde" go on after the dot.
		next, _ := utf8.DecodeRuneInString(strings.TrimLeft(line[end:], " "))
		if strings.HasPrefix(line[end:], " ") && unicode.IsUpper(next) {
			line = line[:end]
			break
		}
	}
	if r := []rune(line); len(r) > maxFound {
		return strings.TrimSpace(string(r[:maxFound-1])) + "…"
	}
	return line
}
