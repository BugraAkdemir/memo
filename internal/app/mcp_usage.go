// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"encoding/json"
	"os"
	"sync"
	"time"

	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/logx"
)

// mcpUsage remembers when each MCP client last used Memo, so the user can see
// which connections are alive. It has a file of its own: config.yaml should
// not be rewritten because an agent called a tool.
type mcpUsage struct {
	mu    sync.Mutex
	at    map[string]time.Time // by client id; nil until loaded
	saved time.Time
}

// mcpUsageSaveEvery limits the writing; what is lost in a crash is minutes.
const mcpUsageSaveEvery = 5 * time.Minute

func mcpUsagePath() string { return config.DataPath("mcp-usage.json") }

func (u *mcpUsage) loadLocked() {
	if u.at != nil {
		return
	}
	u.at = map[string]time.Time{}
	if data, err := os.ReadFile(mcpUsagePath()); err == nil {
		if err := json.Unmarshal(data, &u.at); err != nil || u.at == nil {
			u.at = map[string]time.Time{}
		}
	}
}

// note records a use of client id at now.
func (u *mcpUsage) note(id string, now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.loadLocked()
	_, known := u.at[id]
	u.at[id] = now.UTC().Truncate(time.Second)
	if known && now.Sub(u.saved) < mcpUsageSaveEvery {
		return
	}
	u.saved = now
	data, err := json.Marshal(u.at)
	if err == nil {
		err = os.MkdirAll(config.DataDir(), 0o755)
	}
	if err == nil {
		err = fileutil.AtomicWrite(mcpUsagePath(), data, 0o600)
	}
	if err != nil {
		logx.Printf("MCP: last use not saved: %v", err)
	}
}

// last is when client id was used last, nil if never.
func (u *mcpUsage) last(id string) *time.Time {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.loadLocked()
	if t, ok := u.at[id]; ok {
		return &t
	}
	return nil
}

func (b mcpBackend) ClientUsed(id string) { b.a.mcpUsed.note(id, time.Now()) }
