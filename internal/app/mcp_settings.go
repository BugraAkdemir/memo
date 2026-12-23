// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"memo/internal/mcpserver"
)

// mcpFeature is one Memo feature an MCP client with the settings group may
// switch. Each goes through the same App setter the desktop settings use,
// so side effects (starting/stopping the embedding or Whisper server…) are
// identical.
type mcpFeature struct {
	name, description string
	get               func(a *App) bool
	set               func(a *App, on bool) error
}

// mcpFeatures is the whole list, on purpose short. Left out, because each
// weakens a safeguard or acts outside this machine: agent mode and its
// auto/bypass permissions, Telegram/WhatsApp auto-approval, the self-interest
// protocol (it can lift permission prompts via system management), remote
// access/ngrok/Tailscale, the WhatsApp self-chat assistant, Google Drive
// sync, telemetry, Beta, the Dev Gateway and the MCP server itself.
var mcpFeatures = []mcpFeature{
	{"memory", "Memo's long-term memory (remembering conversations, facts and preferences; runs a local embedding model)",
		(*App).GetMemoryEnabled, (*App).SetMemoryEnabled},
	{"memory_dreams", "periodic background tidy-up of the memory (merges duplicates, drops stale entries)",
		func(a *App) bool { on, _, _ := a.GetMemoryDreamSettings(); return on },
		func(a *App, on bool) error {
			_, delay, interval := a.GetMemoryDreamSettings()
			return a.SetMemoryDreamSettings(on, delay, interval)
		}},
	{"web_search", "web search and page reading for Memo's own chats",
		(*App).GetWebSearchEnabled, (*App).UpdateWebSearchConfig},
	{"speech_to_text", "local speech-to-text (Whisper server)",
		(*App).GetWhisperEnabled,
		func(a *App, on bool) error {
			err := a.SetWhisperEnabled(on)
			if err == nil && on && !a.GetWhisperEnabled() {
				return errors.New("not yet: its speech model (488 MB) is being downloaded now, and it switches itself on when that is done")
			}
			return err
		}},
	{"mood", "Memo's mood engine, which colours its tone",
		(*App).GetMoodEnabled, (*App).UpdateMoodConfig},
	{"proactive", "proactive suggestions from Memo to the user (keeps the configured level)",
		func(a *App) bool { return a.GetProactiveSettings().Enabled },
		func(a *App, on bool) error { return a.SetProactiveSettings(on, a.GetProactiveSettings().Level) }},
	{"minimal_mode", "minimal mode: a plain assistant without persona and extras",
		(*App).GetMinimalMode, (*App).SetMinimalMode},
	{"on_demand_tools", "load agent tools on demand instead of sending all of them every turn",
		(*App).GetOnDemandTools, (*App).SetOnDemandTools},
	{"browser_keep_alive", "keep the browser engine running between uses instead of closing it each time",
		(*App).GetBrowserKeepAlive, (*App).SetBrowserKeepAlive},
}

func (b mcpBackend) Features() []mcpserver.Feature {
	out := make([]mcpserver.Feature, len(mcpFeatures))
	for i, f := range mcpFeatures {
		out[i] = mcpserver.Feature{Name: f.name, Description: f.description, Enabled: f.get(b.a)}
	}
	return out
}

func (b mcpBackend) SetFeature(_ context.Context, name string, on bool) (mcpserver.Feature, error) {
	for _, f := range mcpFeatures {
		if f.name != name {
			continue
		}
		if err := f.set(b.a, on); err != nil {
			return mcpserver.Feature{}, err
		}
		// The desktop app caches these toggles; tell it one changed
		// underneath it.
		if ev, err := json.Marshal(map[string]any{"feature": f.name, "enabled": on, "source": "mcp"}); err == nil {
			b.a.emitEvent("settings:changed", string(ev))
		}
		return mcpserver.Feature{Name: f.name, Description: f.description, Enabled: f.get(b.a)}, nil
	}
	return mcpserver.Feature{}, fmt.Errorf("unknown feature %q", name)
}
