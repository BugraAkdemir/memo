package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/logx"
)

// resolveSelfChatPermission answers a single permission_request event —
// see drainSelfChatTurn's doc comment for the full picture.
func (a *App) resolveSelfChatPermission(
	ev agent.AgentEvent,
	autoApprove bool,
	buildQuestion func(ev agent.AgentEvent) string,
	sendQuestion func(text string) error,
	awaitAnswer func(ctx context.Context) (string, bool),
) {
	if autoApprove {
		if ev.Risk == tools.RiskOutside {
			_ = a.AnswerAgentPermission(ev.RequestID, string(agent.DenyOnce), autoApproveStaysInside)
			return
		}
		_ = a.HandleAgentPermission(ev.RequestID, string(agent.AllowOnce))
		return
	}

	if err := sendQuestion(buildQuestion(ev)); err != nil {
		logx.Printf("self-chat permission: send question error: %v", err)
		_ = a.HandleAgentPermission(ev.RequestID, string(agent.DenyOnce))
		return
	}

	// 45s, not the full 60s the question itself waits: sendQuestion's
	// round-trip already eats into those, so waiting the full 60 here would
	// race that timer instead of safely beating it to a real answer.
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	answer, ok := awaitAnswer(ctx)
	if !ok {
		// No reply in time: the question runs out on its own and the agent goes
		// on without the step; nothing further to do here.
		return
	}

	policy := agent.DenyOnce
	if isAffirmativeAnswer(answer) {
		policy = agent.AllowOnce
	}
	_ = a.HandleAgentPermission(ev.RequestID, string(policy))
}

// autoApproveStaysInside is the reason the model reads when a channel approves by
// itself and the command would leave the project folder.
const autoApproveStaysInside = "Automatic approval does not cover commands that leave the project folder. Stay inside it, or offer to switch the working directory with change_directory."

// permissionPreviewMax bounds what a phone question shows of a change: enough to
// decide, short enough to read in one message.
const permissionPreviewMax = 1200

// permissionPreview is what a chat channel shows about a tool call before the
// person answers: the preview the app shows, or the raw arguments when the tool
// has none. A cut is always said.
func (a *App) permissionPreview(ev agent.AgentEvent) string {
	return permissionPreviewText(a.GetUILanguage(), ev)
}

func permissionPreviewText(lang string, ev agent.AgentEvent) string {
	text := strings.TrimSpace(ev.Preview)
	if text == "" && len(ev.Args) > 2 && ev.ToolName != "configure_provider" { // its arguments hold a key
		text = string(ev.Args)
	}
	if text == "" {
		return ev.ToolName
	}
	if r := []rune(text); len(r) > permissionPreviewMax {
		more := "[%d more characters; open Memo to see all of it]"
		if lang == "tr" {
			more = "[%d karakter daha var; tamamı için Memo'yu aç]"
		}
		text = string(r[:permissionPreviewMax]) + "\n" + fmt.Sprintf(more, len(r)-permissionPreviewMax)
	}
	return text
}

// isAffirmativeAnswer recognizes a y/n reply bilingually — a self-chat
// user types in whatever language they're already speaking, independent of
// the app's own UILanguage setting (which only decides which language *we*
// ask the question in, not what a reply is allowed to look like).
func isAffirmativeAnswer(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "y", "yes", "evet", "e", "onay", "onayla", "onaylıyorum", "tamam":
		return true
	default:
		return false
	}
}
