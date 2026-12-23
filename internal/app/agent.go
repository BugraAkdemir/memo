package app

import (
	"fmt"
	"time"

	"memo/internal/agent"
	"memo/internal/config"
)

// GetAgentEnabled reports whether agent mode is active.
func (a *App) GetAgentEnabled() bool {
	a.agentMu.RLock()
	defer a.agentMu.RUnlock()
	return a.agentEnabled
}

// SetAgentEnabled enables or disables agent mode and persists the choice to
// config.yaml so it survives a backend restart — mirrors
// UpdateWebSearchConfig. Without persistence, a restart silently reverted
// agent mode to off while every client still showed it on, and messages
// routed as plain toolless replies ("agent mode is off, turn it on...").
func (a *App) SetAgentEnabled(enabled bool) error {
	a.agentMu.Lock()
	a.agentEnabled = enabled
	a.agentMu.Unlock()

	return a.updateConfig(func(cfg *config.AppConfig) {
		cfg.AgentMode.Enabled = enabled
	})
}

// GetOnDemandTools reports whether normal/large-window chats start with
// load_tools only and load additional tool groups on demand.
func (a *App) GetOnDemandTools() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg != nil && a.cfg.AgentMode.OnDemandTools
}

// SetOnDemandTools toggles on-demand tool loading and persists it to config.yaml.
func (a *App) SetOnDemandTools(enabled bool) error {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.cfg == nil {
		return nil
	}
	a.cfg.AgentMode.OnDemandTools = enabled
	return config.Save(a.cfg)
}

// HandleAgentPermission records the user's policy decision for a pending permission request.
func (a *App) HandleAgentPermission(requestID string, policy string) error {
	if a.agentExecutor == nil {
		return fmt.Errorf("agent executor not initialized")
	}
	return a.agentExecutor.HandlePermissionResponse(requestID, agent.PermissionPolicy(policy))
}

// AnswerAgentPermission is HandleAgentPermission with what the person wrote next
// to a refusal; the agent reads it.
func (a *App) AnswerAgentPermission(requestID, policy, reason string) error {
	if a.agentExecutor == nil {
		return fmt.Errorf("agent executor not initialized")
	}
	return a.agentExecutor.HandlePermissionAnswer(requestID, agent.PermissionPolicy(policy), reason)
}

// AgentPermissionSeen says that a question is on a person's screen (visible) or
// behind a hidden window, and returns how many seconds it now waits.
func (a *App) AgentPermissionSeen(requestID string, visible bool) (int, error) {
	if a.agentExecutor == nil {
		return 0, fmt.Errorf("agent executor not initialized")
	}
	left, err := a.agentExecutor.MarkPermissionSeen(requestID, visible)
	return int(left / time.Second), err
}

// GetAgentPermissions returns the list of recorded agent permission decisions.
func (a *App) GetAgentPermissions() []agent.PermissionRecord {
	if a.agentExecutor == nil {
		return []agent.PermissionRecord{}
	}
	return a.agentExecutor.GetAgentPermissions()
}

// RevokeAgentPermission revokes a previously granted permission.
func (a *App) RevokeAgentPermission(id string) error {
	if a.agentExecutor == nil {
		return fmt.Errorf("agent executor not initialized")
	}
	return a.agentExecutor.RevokeAgentPermission(id)
}

// ClearAgentPermissions removes all agent permission records.
func (a *App) ClearAgentPermissions() {
	if a.agentExecutor != nil {
		a.agentExecutor.ClearAgentPermissions()
	}
}

// PeekAgentUndo describes the last file change the agent made in a chat ("" = in
// any chat): what an undo would take back.
func (a *App) PeekAgentUndo(chatID string) (agent.UndoInfo, error) {
	if a.agentExecutor == nil {
		return agent.UndoInfo{}, agent.ErrNothingToUndo
	}
	return a.agentExecutor.PeekUndo(chatID)
}

// UndoAgentEdit takes that change back. id is the change the person confirmed
// ("" = whatever is last). A file that was changed since is not overwritten:
// with keepBoth the earlier version is written next to it, otherwise the call
// fails with agent.ErrUndoChanged.
func (a *App) UndoAgentEdit(chatID, id string, keepBoth bool) (agent.UndoInfo, error) {
	if a.agentExecutor == nil {
		return agent.UndoInfo{}, fmt.Errorf("agent not enabled or initialized")
	}
	return a.agentExecutor.Undo(chatID, id, keepBoth)
}

// AgentTurnChanges lists the files one agent turn of a chat changed, with the
// changed lines.
func (a *App) AgentTurnChanges(chatID, turnID string) ([]agent.FileDiff, error) {
	if a.agentExecutor == nil {
		return nil, agent.ErrNothingToUndo
	}
	return a.agentExecutor.TurnDiffs(chatID, turnID)
}

// UndoAgentTurn puts them back to how they were before the turn (name limits it
// to one file). Files changed after the turn are left alone.
func (a *App) UndoAgentTurn(chatID, turnID, name string) (agent.TurnUndo, error) {
	if a.agentExecutor == nil {
		return agent.TurnUndo{}, agent.ErrNothingToUndo
	}
	return a.agentExecutor.UndoTurn(chatID, turnID, name)
}

// SetAgentAutoPermission toggles the Shift+Tab auto-permission mode.
func (a *App) SetAgentAutoPermission(enabled bool) error {
	if a.agentExecutor == nil {
		return fmt.Errorf("agent executor not initialized")
	}
	a.agentExecutor.SetAutoPermission(enabled)
	return nil
}

// GetAgentAutoPermission returns the current auto-permission mode state.
func (a *App) GetAgentAutoPermission() bool {
	if a.agentExecutor == nil {
		return false
	}
	return a.agentExecutor.GetAutoPermission()
}
