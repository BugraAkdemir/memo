// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memo/internal/localonly"
)

// MemoryState says what Memo's memory can do at this moment.
type MemoryState struct {
	On    bool `json:"on"`
	Ready bool `json:"ready"` // the store is open
	// ByMeaning: the embedding model answers. Without it a search finds only
	// memories that contain a word of the question.
	ByMeaning bool `json:"by_meaning"`
}

// Describe is the state in a sentence, with what to do about it.
func (m MemoryState) Describe() string {
	switch {
	case !m.On:
		return "turned off. The user can turn it on in Memo's settings"
	case !m.Ready:
		return "on, but still starting; try again in a few seconds"
	case !m.ByMeaning:
		return "on, searched by words only, because the embedding model is not running. The user can start it in Memo's settings"
	}
	return "on, searched by meaning and by words"
}

// StatusBackend is what memo_status needs from Memo.
type StatusBackend interface {
	MemoryState(ctx context.Context) MemoryState
	// GroupProblem says in one sentence what keeps a group's tools from
	// working right now, "" when nothing is known.
	GroupProblem(ctx context.Context, group string) string
}

// alwaysTools need no group: they tell a client only about itself.
var alwaysTools = []string{"memo_status"}

func init() {
	no := false
	nativeTools["memo_status"] = nativeTool{
		tool: mcp.Tool{
			Name: "memo_status",
			Description: "Show Memo's version, what you may use, which memory applies to this workspace, and why something does not work right now with how to fix it. " +
				"Call it when a Memo tool is missing, fails or returns nothing.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no, OpenWorldHint: &no},
		},
		handler: func(b Backend, c Client) mcp.ToolHandler {
			return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return textResult(false, "%s", statusText(ctx, b, c, resolveMemoryAccess(ctx, b, c, req.Session))), nil
			}
		},
	}
}

func statusText(ctx context.Context, b Backend, c Client, a MemoryAccess) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Memo %s, connected as %q.\n", b.Version(), c.Name)
	if hasGroup(c, GroupMemory) || hasGroup(c, GroupMemoryWrite) {
		state := b.MemoryState(ctx)
		fmt.Fprintf(&sb, "Memory: %s.\n", state.Describe())
		fmt.Fprintf(&sb, "This workspace uses: %s.", a.describe())
		if a.ProjectID == "" && a.Folder != "" {
			fmt.Fprintf(&sb, " %s is not a Memo project; `memo project init` there gives it a memory of its own.", a.Folder)
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("Memory: not allowed for you.\n")
	}

	sb.WriteString("You may use:\n")
	var missing []string
	for _, g := range KnownGroups() {
		if g == GroupMemoryWrite {
			continue // an old name, part of memory
		}
		if !hasGroup(c, g) {
			missing = append(missing, g)
			continue
		}
		state := "ok"
		if localonly.On() && slices.Contains(personalGroups, g) {
			state = "refused while " + onlyHereOn
		} else if problem := b.GroupProblem(ctx, g); problem != "" {
			state = problem
		}
		what := strings.Join(availableTools(b, g), ", ")
		if g == GroupSkills {
			what = "the user's Memo skills, as prompts"
		}
		fmt.Fprintf(&sb, "- %s (%s): %s\n", g, what, state)
	}
	if len(missing) > 0 {
		fmt.Fprintf(&sb, "Not allowed: %s. Only the user can change that, in Memo (Developer > Connect your agents) or with `memo mcp client update %s --add-groups <name>`; new tools appear when you connect again.\n", strings.Join(missing, ", "), c.ID)
	}
	return sb.String()
}

// availableTools are the group's tools this Memo really has now.
func availableTools(b Backend, group string) []string {
	return slices.DeleteFunc(slices.Clone(groupTools[group]), func(name string) bool {
		if _, native := nativeTools[name]; native {
			return false
		}
		_, ok := b.ToolSpec(name)
		return !ok
	})
}
