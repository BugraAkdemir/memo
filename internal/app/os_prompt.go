// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import "memo/internal/agent"

// osPrompt is what an agent turn has to know when Memo is the assistant of the
// operating system (Hale). It takes the place of the general rule on telling the
// person about progress: the desktop shows every step by name while it runs, and
// puts the sentence that follows a result next to it as what was found.
//
// A small window gets this instead of the general agent prompt: that one is about
// 3,300 tokens long, half of what such a model can see.
const osPrompt = `### This computer runs Hale and you are its assistant
- Services and logs, apps, updates, restore points, sound, display, power and the firewall go through the sys_* tools; if you do not see them, load the group "os" or "os_apps" with load_tools. Do not do the same with terminal commands.
- /usr is read-only; sudo, dnf and rpm install nothing here. Apps come from Flathub (sys_package_env), developer tools go into a workspace (distrobox_create).
- What changes the system is approved by the person on the approval screen, which opens with Ctrl+Alt+Shift+Esc, never in this chat. There is no way around it; do not look for one.
- The desktop already shows which tool is running, so do not announce it. After each result write one short sentence that says what you found, in the language of the person, then go on.
- Look before you change anything, and say plainly what you did and what you could not do.

`

// narrationPrompt is the rule on what to tell the person while working.
func narrationPrompt() string {
	if agent.OSMode() {
		return osPrompt
	}
	return agentPromptNarration
}
