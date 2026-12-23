package app

import (
	"context"
	"errors"

	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/twin"
	"memo/internal/webserver"
)

// One switch stops everything Memo does without being asked: suggestions,
// routines, briefings, automatic replies and messages to Telegram or WhatsApp.
// Answering the person, reminders they set themselves and tasks they started go
// on.

var _ webserver.PauseBridge = (*App)(nil)

var errEverythingPaused = errors.New("paused by the owner")

// EverythingPaused reports whether that switch is on.
func (a *App) EverythingPaused() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg != nil && a.cfg.PauseEverything
}

// SetEverythingPaused turns the switch. Replies that were about to go out by
// themselves wait for the person from now on, also after resuming: they may be
// hours old by then.
func (a *App) SetEverythingPaused(paused bool) error {
	if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.PauseEverything = paused }); err != nil {
		return err
	}
	logx.Printf("pause everything: %v", paused)
	if paused {
		a.holdAutomaticReplies(a.lifecycle())
	}
	return nil
}

func (a *App) holdAutomaticReplies(ctx context.Context) {
	a.twinMu.RLock()
	defer a.twinMu.RUnlock()
	if a.twinStore == nil {
		return
	}
	actions, err := a.twinStore.ApprovalActions(ctx)
	if err != nil {
		logx.Printf("pause: could not list the prepared replies: %v", err)
		return
	}
	for _, v := range actions {
		if v.Mode != "grace_period_auto" {
			continue
		}
		if err := a.twinStore.HoldAutomatic(ctx, v.ID); err != nil && !errors.Is(err, twin.ErrDeliveryConflict) {
			logx.Printf("pause: could not hold a prepared reply: %v", err)
		}
	}
}

// selfChatPauseCommand answers /pause and /resume in the chats with Memo.
func (a *App) selfChatPauseCommand(lang string, paused bool) string {
	if err := a.SetEverythingPaused(paused); err != nil {
		logx.Printf("pause: %v", err)
		return scT(lang, "sc_pause_err")
	}
	if paused {
		return scT(lang, "sc_paused")
	}
	return scT(lang, "sc_resumed")
}

// selfChatPausedLine is added to /status while the switch is on.
func (a *App) selfChatPausedLine(lang string) string {
	if !a.EverythingPaused() {
		return ""
	}
	return "\n" + scT(lang, "sc_status_paused")
}
