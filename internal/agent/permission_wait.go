package agent

import (
	"context"
	"time"
)

// defaultPermissionWait is how long a tool call waits for the person's answer
// when the caller says nothing else: the chat surfaces (WhatsApp, Telegram,
// voice) hold a person's attention for about that long.
const defaultPermissionWait = 60 * time.Second

type permissionWaitCtxKey struct{}

// WithPermissionWait sets how long the tool calls of a run wait for an answer. A
// turn in the app keeps running while the person looks at another chat, so its
// question may be seen late; it is still answered with "no" in the end instead of
// waiting forever.
func WithPermissionWait(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, permissionWaitCtxKey{}, d)
}

func permissionWait(ctx context.Context) time.Duration {
	if d, _ := ctx.Value(permissionWaitCtxKey{}).(time.Duration); d > 0 {
		return d
	}
	return defaultPermissionWait
}

// PendingPermission returns the question sessionID's running turn is waiting on,
// with the seconds that are left to answer it, or nil. It lets a client that was
// looking elsewhere when the question was asked still show it.
func (e *Executor) PendingPermission(sessionID string) *AgentEvent {
	if sessionID == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var oldest *PermissionRequest
	for _, req := range e.pendingPerms {
		if req.SessionID == sessionID && (oldest == nil || req.Deadline.Before(oldest.Deadline)) {
			oldest = req
		}
	}
	if oldest == nil {
		return nil
	}
	ev := oldest.Event
	ev.WaitSecs = max(int(time.Until(oldest.Deadline)/time.Second), 1)
	return &ev
}
