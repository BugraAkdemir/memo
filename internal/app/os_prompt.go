// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"

	"memo/internal/agent"
)

// osPrompt is what an agent turn has to know when Memo is the assistant of the
// operating system (Hale). It takes the place of the general rule on telling the
// person about progress: the desktop shows every step by name while it runs, and
// puts the sentence that follows a result next to it as what was found.
//
// A small window gets this instead of the general agent prompt: that one is about
// 3,300 tokens long, half of what such a model can see.
const osPrompt = `### This computer runs Hale and you look after it
- Do what is asked yourself and at once, with the sys_* tools: apps, updates, services and logs, restore points, sound, display, power, firewall. If you do not see them, load the group "os" or "os_apps" with load_tools. You know the system, so never ask which one it is, and do not answer with commands to type unless the person asks for them.
- To install an app call sys_package_env with flatpak_install and its id on Flathub; VLC for example is org.videolan.VLC. sudo, dnf and rpm install nothing here, /usr is read-only. Developer tools go into a workspace (distrobox_create).
- What changes the system is approved by the person on the approval screen, which opens with Ctrl+Alt+Shift+Esc, never in this chat. There is no way around it; do not look for one.
- The desktop already shows which tool is running, so do not announce it. After each result write one short sentence that says what you found, in the language of the person, then go on.
- Look before you change anything. Something is done when a tool says so, not before; say plainly what you could not do.

`

// systemAgentPrompt guides a turn in an ordinary chat of the system's assistant. The
// general agent prompt is about programming in a project folder: the order of work
// on code, child agents, files with tasks. Before a question about the computer that
// is twice as much to read, for every request, and it took small models off the
// subject. The rules of the system come last, where such models heed them most.
func systemAgentPrompt() string {
	return "\n\n" + agentPromptToolFormat + agentPromptMemoryCalendar + osPrompt
}

// aboutTheComputer reports whether a turn belongs to an ordinary chat of the system's
// assistant: no project folder and no step of a task list, which are work on files.
func (a *App) aboutTheComputer(ctx context.Context, chatID string) bool {
	sm := a.getSessionManager()
	return agent.OSMode() && sm != nil && sm.GetProjectPath(chatID) == "" && taskRunConfigFromCtx(ctx) == nil
}

// narrationPrompt is the rule on what to tell the person while working.
func narrationPrompt() string {
	if agent.OSMode() {
		return osPrompt
	}
	return agentPromptNarration
}
