package app

import (
	"context"
	"errors"
	"sync"
	"time"
)

// errTurnBudget is the cancellation cause of a turn that used up its time.
var errTurnBudget = errors.New("the turn used up its time")

// turnBudget limits how long an agent turn may work. The time it waits for the
// person to answer a permission question does not count.
type turnBudget struct {
	mu      sync.Mutex
	timer   *time.Timer
	left    time.Duration
	since   time.Time // when the clock last started; meaningless while paused
	waiting int
}

// withTurnBudget returns a context that is cancelled after limit of working time.
// pause goes to agent.WithPermissionPause.
func withTurnBudget(ctx context.Context, limit time.Duration) (turnCtx context.Context, pause func(waiting bool), cancel func()) {
	turnCtx, cancelCause := context.WithCancelCause(ctx)
	b := &turnBudget{left: limit, since: time.Now()}
	b.timer = time.AfterFunc(limit, func() { cancelCause(errTurnBudget) })
	return turnCtx, b.pause, func() {
		b.timer.Stop()
		cancelCause(nil)
	}
}

func (b *turnBudget) pause(waiting bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if waiting {
		b.waiting++
		if b.waiting == 1 && b.timer.Stop() {
			b.left -= time.Since(b.since)
		}
		return
	}
	if b.waiting == 0 {
		return
	}
	b.waiting--
	if b.waiting == 0 {
		b.since = time.Now()
		b.timer.Reset(max(b.left, time.Millisecond))
	}
}
