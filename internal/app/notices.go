package app

import (
	"fmt"
	"path/filepath"
	"slices"

	"memo/internal/config"
	"memo/internal/localonly"
	"memo/internal/mcpserver"
	"memo/internal/webserver"
)

var _ webserver.NoticeBridge = (*App)(nil)

// noticeNotSaved is the id of the notice that chats are not being saved. It goes
// away by itself with the next good save and is never stored as dismissed.
const noticeNotSaved = "chats_not_saved"

// noticeAgentsMemory is the id of the notice that agents connected with an older
// Memo now reach the general memory. Always the same id: closed once, it is over.
const noticeAgentsMemory = "mcp_general_memory"

// Notices reports what went wrong with the person's own data and would otherwise
// only be in the log: a settings file that could not be read, chat files that
// could not be read, chats that are not being saved. Also which agents reach more
// of it since an update than the person had allowed.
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
	var dismissed, agents []string
	if started {
		dismissed = append(dismissed, a.cfg.DismissedNotices...)
		agents = agentsNewToGeneralMemory(a.cfg.MCP)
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
	// While "Only on this computer" is on they reach nothing personal, so the notice
	// waits until it is switched off.
	if len(agents) > 0 && !localonly.On() {
		add(webserver.Notice{ID: noticeAgentsMemory, Kind: "mcp_general_memory", Names: agents, AdminOnly: true}, dismissed)
	}
	return out
}

// agentsNewToGeneralMemory names the connected agents stored with the memory scope
// "none", or without one. Up to 5.2 that was the default and kept them out of the
// general memory; now it does not, and no client is stored with it any more.
func agentsNewToGeneralMemory(m config.MCPConfig) []string {
	if !m.Enabled {
		return nil
	}
	var names []string
	for _, c := range m.Clients {
		if (c.MemoryScope == "" || c.MemoryScope == mcpserver.MemoryScopeNone) && slices.Contains(c.Groups, mcpserver.GroupMemory) {
			names = append(names, c.Name)
		}
	}
	return names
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
