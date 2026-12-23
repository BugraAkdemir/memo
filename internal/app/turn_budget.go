package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"memo/internal/agent"
	"memo/internal/config"
)

// The time limit of one agent turn (agent_mode.turn_budget_secs, 0 = none).
//
// The agent loop is bounded by its number of steps, but a wedged step could
// still keep a turn alive for an hour. When the time is up the pipeline sees a
// cancelled context, exactly like after a press on stop — so the reason travels
// with the context: a turn that ran out of time says that, and how to go on,
// instead of "Response stopped", which nobody did.

var errTurnBudget = errors.New("turn time limit reached")

// codeModeBudgetFactor: coding tasks are long, so Code Mode gets a longer turn,
// the way it gets more steps.
const codeModeBudgetFactor = 3

type turnBudgetKey struct{}

type turnBudget struct {
	parent context.Context
	limit  time.Duration
}

// withTurnBudget starts the clock of one agent turn. The time the turn waits for
// the person to answer a permission question does not count. The returned func
// must be called.
func (a *App) withTurnBudget(ctx context.Context) (context.Context, context.CancelFunc) {
	secs := 0
	a.cfgMu.RLock()
	if a.cfg != nil {
		secs = a.cfg.AgentMode.TurnBudgetSecs
	}
	a.cfgMu.RUnlock()
	if codeModeActive(ctx) {
		secs *= codeModeBudgetFactor
	}
	if secs <= 0 {
		return ctx, func() {}
	}
	limit := time.Duration(secs) * time.Second
	limited, pause, cancel := withTurnClock(ctx, limit)
	limited = agent.WithPermissionPause(limited, pause)
	return context.WithValue(limited, turnBudgetKey{}, turnBudget{parent: ctx, limit: limit}), cancel
}

// turnClock ends a turn after its working time.
type turnClock struct {
	mu      sync.Mutex
	timer   *time.Timer
	left    time.Duration
	since   time.Time // when the clock last started; meaningless while paused
	waiting int
}

// withTurnClock returns a context that is cancelled after limit of working time.
// pause goes to agent.WithPermissionPause.
func withTurnClock(ctx context.Context, limit time.Duration) (turnCtx context.Context, pause func(waiting bool), cancel context.CancelFunc) {
	turnCtx, cancelCause := context.WithCancelCause(ctx)
	c := &turnClock{left: limit, since: time.Now()}
	c.timer = time.AfterFunc(limit, func() { cancelCause(errTurnBudget) })
	return turnCtx, c.pause, func() {
		c.timer.Stop()
		cancelCause(nil)
	}
}

func (c *turnClock) pause(waiting bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if waiting {
		c.waiting++
		if c.waiting == 1 && c.timer.Stop() {
			c.left -= time.Since(c.since)
		}
		return
	}
	if c.waiting == 0 {
		return
	}
	c.waiting--
	if c.waiting == 0 {
		c.since = time.Now()
		c.timer.Reset(max(c.left, time.Millisecond))
	}
}

// turnBudgetNotice is what a turn that ran out of time ends with, or "" when ctx
// is not over or ended for another reason.
func (a *App) turnBudgetNotice(ctx context.Context) string {
	b, ok := ctx.Value(turnBudgetKey{}).(turnBudget)
	if !ok || !errors.Is(context.Cause(ctx), errTurnBudget) {
		return ""
	}
	mins := max(int(b.limit/time.Minute), 1)
	return fmt.Sprintf(a.t(
		"⏱️ Bu cevap %d dakikalık süre sınırına ulaştı. Kaldığı yerden sürdürmek için \"devam et\" yaz. Sınırı Ayarlar > Genel bölümünden değiştirebilirsin.",
		"⏱️ This answer reached its %d-minute time limit. Write \"continue\" to go on from here. You can change the limit in Settings > General."), mins)
}

// turnBudgetParent is ctx without its time limit: what the last chunks of a turn
// that ran out of time are sent on.
func turnBudgetParent(ctx context.Context) context.Context {
	if b, ok := ctx.Value(turnBudgetKey{}).(turnBudget); ok {
		return b.parent
	}
	return ctx
}

// maxTurnLimitMinutes is the longest limit a person can choose (a day); 0 turns
// the limit off.
const maxTurnLimitMinutes = 24 * 60

// GetAgentTurnLimit returns the time limit of one agent turn in minutes, 0 for
// none.
func (a *App) GetAgentTurnLimit() int {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	if a.cfg == nil || a.cfg.AgentMode.TurnBudgetSecs <= 0 {
		return 0
	}
	return max(a.cfg.AgentMode.TurnBudgetSecs/60, 1)
}

// SetAgentTurnLimit saves the limit. It applies from the next turn on.
func (a *App) SetAgentTurnLimit(minutes int) error {
	if minutes < 0 || minutes > maxTurnLimitMinutes {
		return fmt.Errorf("the limit must be between 0 and %d minutes", maxTurnLimitMinutes)
	}
	return a.updateConfig(func(cfg *config.AppConfig) {
		cfg.AgentMode.TurnBudgetSecs = minutes * 60
	})
}
