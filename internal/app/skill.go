package app

import (
	"context"
	"fmt"
	"strings"

	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/skill"
	"memo/internal/truncate"
)

// ListSkills returns all installed skill definitions.
func (a *App) ListSkills() []skill.SkillDefinition {
	if a.skillManager == nil {
		return nil
	}
	defs := a.skillManager.List()
	result := make([]skill.SkillDefinition, len(defs))
	for i, d := range defs {
		result[i] = *d
	}
	return result
}

// InstallSkill installs a skill from the given path.
func (a *App) InstallSkill(path string) (*skill.SkillDefinition, error) {
	if a.skillManager == nil {
		return nil, fmt.Errorf("skill manager not initialized")
	}
	return a.skillManager.Install(path)
}

// RemoveSkill uninstalls a skill by name.
func (a *App) RemoveSkill(name string) error {
	if a.skillManager == nil {
		return fmt.Errorf("skill manager not initialized")
	}
	return a.skillManager.Remove(name)
}

// GetSkill retrieves a skill definition by name.
func (a *App) GetSkill(name string) (*skill.SkillDefinition, error) {
	if a.skillManager == nil {
		return nil, fmt.Errorf("skill manager not initialized")
	}
	def, ok := a.skillManager.Get(name)
	if !ok {
		return nil, fmt.Errorf("skill %q not found", name)
	}
	return def, nil
}

// SetChatActiveSkills sets chatID's active skill list, validating every
// name against the installed skills first (same UX as the old global
// SetActive: an unknown name errors rather than being silently dropped).
func (a *App) SetChatActiveSkills(chatID string, names []string) error {
	if a.skillManager == nil {
		return fmt.Errorf("skill manager not initialized")
	}
	for _, name := range names {
		// The chat's own project skills count too (see project_skills.go).
		if _, ok := a.lookupSkill(chatID, name); !ok {
			return fmt.Errorf("skill %q not found", name)
		}
	}
	sm := a.getSessionManager()
	if sm == nil {
		return fmt.Errorf("session manager not initialized")
	}
	return sm.SetActiveSkills(chatID, names)
}

// GetChatActiveSkills returns chatID's active skill names.
func (a *App) GetChatActiveSkills(chatID string) []string {
	sm := a.getSessionManager()
	if sm == nil {
		return nil
	}
	return sm.GetActiveSkills(chatID)
}

// activeSkillSet is GetChatActiveSkills as a lookup set, for callers that
// need membership tests (ToOpenAITools' allowlist) rather than the plain
// name list buildActiveSkillPrompt below iterates.
func (a *App) activeSkillSet(chatID string) map[string]bool {
	names := a.GetChatActiveSkills(chatID)
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// handleSkillCommand intercepts /skill prefixed messages and handles them as commands.
func (a *App) handleSkillCommand(ctx context.Context, chatID, userMsg string) <-chan api.StreamChunk {
	if a.skillManager == nil {
		return nil
	}
	if !strings.HasPrefix(userMsg, "/skill") {
		return nil
	}
	// "/skill", "/skill:on x", "/skill add y" are commands; "/skill-builder" is a
	// call to a skill that happens to start with the same letters.
	if rest := userMsg[len("/skill"):]; rest != "" && rest[0] != ' ' && rest[0] != ':' && rest[0] != '\t' && rest[0] != '\n' {
		return nil
	}

	ch := make(chan api.StreamChunk, 10)
	msg := strings.TrimSpace(strings.TrimPrefix(userMsg, "/skill"))

	if msg == "" {
		var b strings.Builder
		skills := a.skillManager.List()
		if len(skills) == 0 {
			b.WriteString("**📦 Installed Skills:**\n\nNo skills installed. Use `/skill install <path>` to add one.")
		} else {
			activeHere := a.activeSkillSet(chatID)
			b.WriteString("**📦 Installed Skills:**\n\n")
			for _, s := range skills {
				active := ""
				if activeHere[s.Manifest.Name] {
					active = " ✅ **active in this chat**"
				}
				b.WriteString(fmt.Sprintf("- **%s**%s — %s\n", s.Manifest.Name, active, s.Manifest.Description))
			}
			b.WriteString("\nUse `/skill:on <name>` to activate, `/skill:off <name>` to deactivate.")
		}
		if proj := a.projectSkillList(chatID); len(proj) > 0 {
			activeHere := a.activeSkillSet(chatID)
			b.WriteString("\n\n**📁 Project skills (this project only):**\n\n")
			for _, s := range proj {
				active := ""
				if activeHere[s.Dir] {
					active = " ✅ **active in this chat**"
				}
				b.WriteString(fmt.Sprintf("- **%s**%s — %s\n", s.Dir, active, s.Description))
			}
			b.WriteString("\nProject skills are instructions only; they are used only while switched on.")
		}
		ch <- api.StreamChunk{Content: b.String()}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch
	}

	parts := strings.Fields(msg)
	cmd := parts[0]

	switch {
	case (cmd == "install" || cmd == "add" || cmd == "remove") && !tools.CommunicationAllowed(ctx):
		// Same rule as /api/skills/install: false only for a signed-in account
		// that is not an admin.
		ch <- api.StreamChunk{Content: a.t(
			"❌ Yetenekleri yalnızca bir yönetici ekleyip kaldırabilir.",
			"❌ Only an admin can add or remove skills.",
		)}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch

	case cmd == "install" && len(parts) >= 2:
		path := parts[1]
		def, err := a.skillManager.Install(path)
		if err != nil {
			ch <- api.StreamChunk{Content: fmt.Sprintf("❌ Install failed: %s", err.Error())}
		} else {
			ch <- api.StreamChunk{Content: fmt.Sprintf("✅ Skill **%s** installed successfully!", def.Manifest.Name)}
		}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch

	case cmd == "add" && len(parts) >= 2:
		source := strings.TrimSpace(strings.TrimPrefix(msg, "add"))
		res, err := a.InstallProjectSkill(ctx, chatID, source)
		if err != nil {
			ch <- api.StreamChunk{Content: fmt.Sprintf("❌ Could not add the skill: %s", err.Error())}
		} else {
			ch <- api.StreamChunk{Content: "✅ " + describeInstalledSkill(res)}
		}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch

	case cmd == "remove" && len(parts) >= 2:
		name := parts[1]
		var err error
		if _, isProject := a.projectSkillDef(chatID, name); isProject {
			err = a.RemoveProjectSkill(chatID, name)
		} else {
			err = a.skillManager.Remove(name)
			if err == nil {
				a.deactivateChatSkill(chatID, name)
			}
		}
		if err != nil {
			ch <- api.StreamChunk{Content: fmt.Sprintf("❌ Remove failed: %s", err.Error())}
		} else {
			ch <- api.StreamChunk{Content: fmt.Sprintf("✅ Skill **%s** removed.", name)}
		}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch

	case strings.HasPrefix(cmd, ":on"):
		name := strings.TrimPrefix(cmd, ":on")
		if name == "" && len(parts) >= 2 {
			name = parts[1]
		}
		if name == "" {
			ch <- api.StreamChunk{Content: "❌ Usage: `/skill:on <skill-name>`"}
			ch <- api.StreamChunk{Done: true}
			close(ch)
			return ch
		}
		active := a.GetChatActiveSkills(chatID)
		alreadyActive := false
		for _, n := range active {
			if n == name {
				alreadyActive = true
				break
			}
		}
		if alreadyActive {
			ch <- api.StreamChunk{Content: fmt.Sprintf("ℹ️ Skill **%s** is already active in this chat.", name)}
		} else {
			if err := a.SetChatActiveSkills(chatID, append(active, name)); err != nil {
				ch <- api.StreamChunk{Content: fmt.Sprintf("❌ Activation failed: %s", err.Error())}
			} else {
				ch <- api.StreamChunk{Content: fmt.Sprintf("✅ Skill **%s** activated in this chat.", name)}
			}
		}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch

	case strings.HasPrefix(cmd, ":off"):
		name := strings.TrimPrefix(cmd, ":off")
		if name == "" && len(parts) >= 2 {
			name = parts[1]
		}
		if name == "" {
			a.SetChatActiveSkills(chatID, nil)
			ch <- api.StreamChunk{Content: "✅ All skills deactivated in this chat."}
		} else {
			active := a.GetChatActiveSkills(chatID)
			var remaining []string
			for _, n := range active {
				if n != name {
					remaining = append(remaining, n)
				}
			}
			if err := a.SetChatActiveSkills(chatID, remaining); err != nil {
				ch <- api.StreamChunk{Content: fmt.Sprintf("❌ Deactivation failed: %s", err.Error())}
			} else {
				ch <- api.StreamChunk{Content: fmt.Sprintf("✅ Skill **%s** deactivated in this chat.", name)}
			}
		}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch

	default:
		ch <- api.StreamChunk{Content: fmt.Sprintf("❌ Unknown skill command: `%s`\n\nUsage:\n- `/skill` — list skills\n- `/skill install <path>` — install from path\n- `/skill add <github source>` — add a skill from GitHub (to this project if in one, otherwise globally; owner/repo, a github.com URL, or a pasted `npx skills add …` line; nothing is run)\n- `/skill remove <name>` — remove skill\n- `/skill:on <name>` — activate skill\n- `/skill:off <name>` — deactivate skill\n- `/skill:off` — deactivate all", cmd)}
		ch <- api.StreamChunk{Done: true}
		close(ch)
		return ch
	}
}

// buildActiveSkillPrompt returns a formatted skill-instructions block for
// every skill active in chatID. skillTokenBudget, if given and positive,
// caps the TOTAL size of that block — a whole skill is either included in
// full or left out entirely (never truncated mid-instructions, which would
// hand the model a broken, half-explained procedure that's arguably worse
// than not mentioning it at all). Omitted with no cap (the pre-existing,
// unbounded behavior) for every non-local API/orchestra turn, which already
// has a huge context window.
//
// Found live: a single chat with 5 active Claude-Code-imported skills
// (codebase-memory, frontend-design, testsprite-onboard, testsprite-verify,
// ui-ux-pro-max — testsprite-verify's SKILL.md alone is ~25KB) blew a
// 4096-ctx local model's ENTIRE budget by itself on a bare "selam" with
// nothing else in the request (~20K estimated system-prompt tokens against
// a ~3840 budget) — this function injected every active skill's full,
// unbounded Instructions with no size check at all, regardless of how many
// were active or how large. Confirmed via the CONTEXT log line the user
// captured live (system=20101, budget=3840) — the persona/origin/style/
// capabilities/passive blocks together account for only a few hundred
// tokens of that, and it wasn't the memory block either (already
// budget-capped by the fix in helpers.go). Root cause of *why* 5 skills
// were simultaneously active in the first place: activation used to be one
// global, persisted list, so a skill turned on anywhere stayed on in every
// chat forever — now it's per-chat (Session.ActiveSkills), which is what
// chatID selects here.
func (a *App) buildActiveSkillPrompt(chatID string, skillTokenBudget ...int) string {
	if a.skillManager == nil {
		return ""
	}
	sm := a.getSessionManager()
	if sm == nil {
		return ""
	}
	names := sm.GetActiveSkills(chatID)
	if len(names) == 0 {
		return ""
	}

	maxTok := 0
	if len(skillTokenBudget) > 0 && skillTokenBudget[0] > 0 {
		maxTok = skillTokenBudget[0]
	}

	var body strings.Builder
	used := 0
	omitted := 0
	for _, name := range names {
		def, ok := a.lookupSkill(chatID, name)
		if !ok {
			// A skill this chat had active was since removed — nothing
			// meaningful to inject, and not an error worth surfacing here.
			continue
		}
		a.noteFeature("skills")
		var block strings.Builder
		block.WriteString(fmt.Sprintf("### Skill: %s\n", name))
		if def.Manifest.Description != "" {
			block.WriteString(fmt.Sprintf("_%s_\n\n", def.Manifest.Description))
		}
		block.WriteString(def.Instructions)
		block.WriteString("\n\n---\n\n")
		text := block.String()

		if maxTok > 0 {
			blockTokens := truncate.EstimateTokens(text)
			if used+blockTokens > maxTok {
				omitted++
				continue
			}
			used += blockTokens
		}
		body.WriteString(text)
	}
	if omitted > 0 {
		fmt.Fprintf(&body, "(%d more active skill(s) not shown here — not enough context budget on this model)\n\n", omitted)
	}
	if body.Len() == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n\n## Active Skills\n\n")
	b.WriteString("The following skills are active. Follow their instructions carefully:\n\n")
	b.WriteString(body.String())
	return b.String()
}
