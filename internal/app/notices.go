package app

import (
	"fmt"
	"path/filepath"
	"slices"

	"memo/internal/config"
	"memo/internal/webserver"
)

var _ webserver.NoticeBridge = (*App)(nil)

// noticeNotSaved is the id of the notice that chats are not being saved. It goes
// away by itself with the next good save and is never stored as dismissed.
const noticeNotSaved = "chats_not_saved"

// Notices reports what went wrong with the person's own data and would otherwise
// only be in the log: a settings file that could not be read, chat files that
// could not be read, chats that are not being saved.
func (a *App) Notices() []webserver.Notice {
	out := []webserver.Notice{}
	add := func(n webserver.Notice, dismissed []string) {
		if !slices.Contains(dismissed, n.ID) {
			out = append(out, n)
		}
	}

	a.cfgMu.RLock()
	started := a.cfg != nil
	var recovery *config.ConfigRecovery
	var dismissed []string
	if started {
		dismissed = append(dismissed, a.cfg.DismissedNotices...)
		if a.cfg.Recovery != nil {
			r := *a.cfg.Recovery
			recovery = &r
		}
	}
	a.cfgMu.RUnlock()

	if recovery != nil {
		kind := "config_reset"
		if recovery.Partial {
			kind = "config_partial"
		}
		path := recovery.File
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		add(webserver.Notice{ID: "config:" + filepath.Base(recovery.File), Kind: kind, Path: path}, dismissed)
	}

	sm := a.getSessionManager()
	if sm == nil {
		if started {
			add(webserver.Notice{ID: noticeNotSaved, Kind: "chats_not_saved"}, nil)
		}
		return out
	}
	if damaged := sm.DamagedChats(); len(damaged) > 0 {
		path := sm.Dir()
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		add(webserver.Notice{
			ID:    fmt.Sprintf("chats:%d:%s", len(damaged), damaged[len(damaged)-1]),
			Kind:  "chats_damaged",
			Path:  path,
			Count: len(damaged),
		}, dismissed)
	}
	if err := sm.SaveError(); err != nil {
		add(webserver.Notice{ID: noticeNotSaved, Kind: "chats_not_saved", Detail: err.Error()}, nil)
	}
	return out
}

// DismissNotice remembers that the person has seen a notice.
func (a *App) DismissNotice(id string) error {
	if id == noticeNotSaved {
		return nil
	}
	return a.updateConfig(func(cfg *config.AppConfig) {
		if !slices.Contains(cfg.DismissedNotices, id) {
			cfg.DismissedNotices = append(cfg.DismissedNotices, id)
		}
	})
}
