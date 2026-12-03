// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupActions holds the tools that act on the user's behalf
// (PLAN_mcp_server.md step 6). Opt-in, and every single call needs the
// user's approval — whatever Memo's own auto/full-auto permission
// settings say, and whatever "always allow" was chosen in a Memo chat.
//
// create_routine and cancel_routine are deliberately not here, although
// the plan listed them: a routine created from a chat runs later as a Memo
// agent turn with its tools auto-approved (CreateRoutineFromChat), so
// letting an outside agent write one would hand it unapproved tool use —
// shell included — at a time of its choosing.
const GroupActions = "actions"

func init() {
	groupTools[GroupActions] = []string{"mail_send", "mail_save_draft", "whatsapp_send", "telegram_send"}
}

func needsApproval(tool string) bool { return slices.Contains(groupTools[GroupActions], tool) }

// approvalTimeout is how long a call waits for the user before it is
// refused.
const approvalTimeout = 2 * time.Minute

// ApprovalBackend asks the user in Memo itself (the desktop app and the
// approvals API), for clients that cannot show an MCP elicitation.
type ApprovalBackend interface {
	RequestApproval(ctx context.Context, c Client, tool string, args json.RawMessage) (bool, error)
}

type approvedKey struct{}

// withApproved marks ctx as carrying the user's approval for this one call.
func withApproved(ctx context.Context) context.Context {
	return context.WithValue(ctx, approvedKey{}, true)
}

// Approved reports whether the user approved the call ctx belongs to. The
// backend refuses any non-read-only tool without it.
func Approved(ctx context.Context) bool {
	v, _ := ctx.Value(approvedKey{}).(bool)
	return v
}

// ApprovalMessage is what the user is shown: who, what, and the exact
// arguments (pretty-printed, capped).
func ApprovalMessage(clientName, tool string, args json.RawMessage) string {
	var pretty bytes.Buffer
	if json.Indent(&pretty, args, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(args)
	}
	body := pretty.String()
	if r := []rune(body); len(r) > 2000 {
		body = string(r[:2000]) + "…"
	}
	return fmt.Sprintf("%q wants Memo to run %s:\n\n%s\n\nApprove only if you asked for this.", clientName, tool, body)
}

var approveSchema = json.RawMessage(`{"type":"object","properties":{"approve":{"type":"boolean","title":"Approve","description":"Run it","default":false}},"required":["approve"]}`)

// approve asks the user. A client that supports elicitation shows the
// question in its own UI — answered by the person, not the model; anything
// else waits for an answer in Memo. Silence is a refusal.
func approve(ctx context.Context, b Backend, c Client, ss *mcp.ServerSession, tool string, args json.RawMessage) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, approvalTimeout)
	defer cancel()
	if ss != nil {
		if ip := ss.InitializeParams(); ip != nil && ip.Capabilities != nil && ip.Capabilities.Elicitation != nil {
			res, err := ss.Elicit(ctx, &mcp.ElicitParams{
				Message:         ApprovalMessage(c.Name, tool, args),
				RequestedSchema: approveSchema,
			})
			if err == nil {
				ok, _ := res.Content["approve"].(bool)
				return res.Action == "accept" && ok, nil
			}
			if ctx.Err() != nil {
				return false, nil
			}
			// The client advertised elicitation but could not show it:
			// fall back to asking in Memo.
		}
	}
	return b.RequestApproval(ctx, c, tool, args)
}
