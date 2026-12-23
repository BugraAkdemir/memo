package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"memo/internal/agent/tools"
)

var (
	// ErrPermissionTimeout: the question was not answered in time.
	ErrPermissionTimeout = errors.New("permission timed out")
	// ErrPermissionClosed: the answer came too late; the question ran out or was
	// answered somewhere else.
	ErrPermissionClosed = errors.New("not found or already answered")
)

const (
	// permissionWait is how long a question waits when no client has shown it to
	// a person: a phone channel, Live Mode, a client that went away.
	permissionWait = 60 * time.Second
	// permissionWaitHidden applies once a client shows the question but its
	// window is hidden, permissionWaitSeen while the window is on screen.
	permissionWaitHidden = 5 * time.Minute
	permissionWaitSeen   = 15 * time.Minute
)

// unansweredToolText is what the model reads when nobody answered.
const unansweredToolText = "The tool did NOT run: the user did not answer the permission question (they may be away). Treat this as \"not now\". Do not ask for the same thing again in this turn. Continue with what you can do without it; if nothing is left, end your turn and say in one sentence what is waiting for their permission."

// deniedToolText is what the model reads after a refusal. reason is what the
// person wrote, unattended a run in which nobody can be asked.
func deniedToolText(risk tools.CommandRisk, reason string, unattended bool) string {
	if unattended && risk.Kind == tools.RiskOutside {
		return fmt.Sprintf("Error: the command leaves the project folder (%s) and nobody can be asked in this run. Stay inside the project folder.", risk.Detail)
	}
	text := "Error: User denied permission to execute this tool."
	if reason = strings.TrimSpace(reason); reason != "" {
		text += " They wrote: " + reason
	}
	return text
}

// commandRisk assesses run_command calls; other tools have no such risk.
func commandRisk(toolName string, args json.RawMessage, basePath string) tools.CommandRisk {
	if toolName != "run_command" {
		return tools.CommandRisk{}
	}
	return tools.AssessCommand(args, basePath)
}

// permissionEvent builds the question a person sees.
func permissionEvent(reqID string, def ToolDef, args json.RawMessage, basePath, preview string, risk tools.CommandRisk) AgentEvent {
	return AgentEvent{
		Type:        EventPermissionRequest,
		RequestID:   reqID,
		ToolName:    def.Name,
		Args:        args,
		DangerLevel: def.DangerLevel,
		Preview:     preview,
		Cwd:         basePath,
		Risk:        risk.Kind,
		RiskDetail:  risk.Detail,
		Remember:    RememberScope(def.Name, risk),
		WaitSecs:    int(permissionWait / time.Second),
	}
}

// grantedPolicy keeps an answer within what the question offered: "always" where
// it is not offered counts once.
func grantedPolicy(policy PermissionPolicy, ev AgentEvent) PermissionPolicy {
	if policy == AllowForever && ev.Remember == "" {
		return AllowOnce
	}
	return policy
}

type permissionPauseKey struct{}

// WithPermissionPause has pause(true) called when a run starts waiting for a
// person and pause(false) when it goes on, so that the time somebody needs to
// answer does not eat the run's own time limit.
func WithPermissionPause(ctx context.Context, pause func(waiting bool)) context.Context {
	return context.WithValue(ctx, permissionPauseKey{}, pause)
}

func pauseForPermission(ctx context.Context) (resume func()) {
	pause, _ := ctx.Value(permissionPauseKey{}).(func(bool))
	if pause == nil {
		return func() {}
	}
	pause(true)
	return func() { pause(false) }
}

// awaitPermission blocks until the request is answered or its time is up. A
// client that shows the question to a person prolongs it (MarkPermissionSeen).
func (e *Executor) awaitPermission(ctx context.Context, req *PermissionRequest) (PermissionPolicy, error) {
	defer pauseForPermission(ctx)()
	timer := time.NewTimer(e.permissionTimeLeft(req))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return DenyOnce, ctx.Err()
		case policy := <-req.ResCh:
			return policy, nil
		case <-timer.C:
			left := e.permissionTimeLeft(req)
			if left <= 0 {
				return DenyOnce, ErrPermissionTimeout
			}
			timer.Reset(left)
		}
	}
}

func (e *Executor) permissionTimeLeft(req *PermissionRequest) time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return time.Until(req.deadline)
}

// MarkPermissionSeen prolongs a question that is in front of a person and
// returns how long it now waits. visible is false while the window is hidden.
func (e *Executor) MarkPermissionSeen(requestID string, visible bool) (time.Duration, error) {
	wait := permissionWaitHidden
	if visible {
		wait = permissionWaitSeen
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	req, ok := e.pendingPerms[requestID]
	if !ok {
		return 0, fmt.Errorf("permission request %s: %w", requestID, ErrPermissionClosed)
	}
	// Only ever later: hiding the window must not cut the time short.
	if until := time.Now().Add(wait); until.After(req.deadline) {
		req.deadline = until
	}
	return time.Until(req.deadline), nil
}

// HandlePermissionAnswer is HandlePermissionResponse with what the person wrote
// next to a refusal; the model reads it.
func (e *Executor) HandlePermissionAnswer(requestID string, policy PermissionPolicy, reason string) error {
	reason = strings.TrimSpace(reason)
	if r := []rune(reason); len(r) > 2000 {
		reason = string(r[:2000])
	}
	e.mu.Lock()
	if _, ok := e.pendingPerms[requestID]; ok && reason != "" {
		if e.denyReasons == nil {
			e.denyReasons = make(map[string]string)
		}
		e.denyReasons[requestID] = reason
	}
	e.mu.Unlock()
	return e.HandlePermissionResponse(requestID, policy)
}

// takeDenyReason returns and forgets what was written for requestID.
func (e *Executor) takeDenyReason(requestID string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	reason := e.denyReasons[requestID]
	delete(e.denyReasons, requestID)
	return reason
}
