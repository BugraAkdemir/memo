// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memo/internal/localonly"
)

// More groups (PLAN_mcp_server.md step 4). Calendar and dev expose read-only
// registry tools; skills has no tools at all — it turns the user's Memo
// skills into MCP prompts, which clients show as slash commands.
const (
	GroupCalendar = "calendar"
	GroupDev      = "dev"
	GroupSkills   = "skills"
)

func init() {
	groupTools[GroupCalendar] = []string{"get_calendar_events", "check_availability", "list_routines"}
	// The coding agent has git itself; this is the cross-project summary
	// Memo keeps for the projects registered in the digital twin.
	groupTools[GroupDev] = []string{"dev_status", "git_project_status"}
	groupTools[GroupSkills] = []string{}
}

// SkillPrompt is one Memo skill offered as an MCP prompt.
type SkillPrompt struct {
	Name         string
	Description  string
	Instructions string
}

// CatalogBackend is the prompts/resources half of Backend.
type CatalogBackend interface {
	// SkillPrompts lists the user's installed Memo skills.
	SkillPrompts() []SkillPrompt
}

func hasGroup(c Client, g string) bool { return slices.Contains(c.Groups, g) }

var promptNameRe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// promptName makes a skill name safe as an MCP prompt name (clients build
// slash commands from it).
func promptName(s string) string {
	return strings.Trim(promptNameRe.ReplaceAllString(strings.TrimSpace(s), "-"), "-")
}

func textResource(uri, text string) *mcp.ReadResourceResult {
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "text/plain", Text: text}}}
}

// addCatalog registers the prompts and resources the client's groups grant.
func addCatalog(srv *mcp.Server, b Backend, c Client) {
	seen := map[string]bool{}
	if hasGroup(c, GroupMemory) {
		addMemoryPrompts(srv, b, c)
		seen[promptStart], seen[promptWrapUp] = true, true
	}
	if hasGroup(c, GroupSkills) {
		for _, sp := range b.SkillPrompts() {
			name := promptName(sp.Name)
			if name == promptStart || name == promptWrapUp {
				name = "skill-" + name // Memo's own prompts have these names
			}
			if name == "" || seen[name] || strings.TrimSpace(sp.Instructions) == "" {
				continue
			}
			seen[name] = true
			srv.AddPrompt(&mcp.Prompt{
				Name:        name,
				Title:       sp.Name,
				Description: sp.Description,
				Arguments:   []*mcp.PromptArgument{{Name: "request", Description: "What to apply the skill to (optional)"}},
			}, skillPromptHandler(b, c, sp))
		}
	}
	if hasGroup(c, GroupMemory) {
		srv.AddResource(&mcp.Resource{
			URI:         "memo://memory/known-facts",
			Name:        "known-facts",
			Title:       "What Memo knows about the user",
			Description: "Facts the user explicitly asked Memo to remember (scoped like memory_known_facts).",
			MIMEType:    "text/plain",
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			cur, ok := currentClient(b, c)
			if !ok || !hasGroup(cur, GroupMemory) {
				return nil, errors.New(noLongerAllowed)
			}
			if localonly.On() {
				return nil, errors.New(keptHere)
			}
			a := resolveMemoryAccess(ctx, b, cur, req.Session)
			if r := memoryPrecheck(b, a); r != nil {
				return textResource(req.Params.URI, r.Content[0].(*mcp.TextContent).Text), nil
			}
			items, err := b.KnownFacts(ctx, a, 100)
			if err != nil {
				return nil, err
			}
			return textResource(req.Params.URI, formatItems(a, items, "No saved facts yet.")), nil
		})
	}
	if hasGroup(c, GroupCalendar) {
		srv.AddResource(&mcp.Resource{
			URI:         "memo://calendar/today",
			Name:        "calendar-today",
			Title:       "Today in Memo's calendar",
			Description: "The user's calendar events for today.",
			MIMEType:    "text/plain",
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			if cur, ok := currentClient(b, c); !ok || !hasGroup(cur, GroupCalendar) {
				return nil, errors.New(noLongerAllowed)
			}
			if localonly.On() {
				return nil, errors.New(keptHere)
			}
			today := time.Now().Format("2006-01-02")
			args, _ := json.Marshal(map[string]string{"from": today, "to": today})
			text, err := b.CallTool(ctx, SessionID(c), "get_calendar_events", args)
			if err != nil {
				return nil, err
			}
			return textResource(req.Params.URI, fenceUntrusted(untrustedSource("get_calendar_events"), text)), nil
		})
	}
}

func skillPromptHandler(b Backend, c Client, sp SkillPrompt) mcp.PromptHandler {
	return func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		if cur, ok := currentClient(b, c); !ok || !hasGroup(cur, GroupSkills) {
			return nil, errors.New(noLongerAllowed)
		}
		text := fmt.Sprintf("Follow the user's Memo skill %q.\n\n%s", sp.Name, strings.TrimSpace(sp.Instructions))
		if r := strings.TrimSpace(req.Params.Arguments["request"]); r != "" {
			text += "\n\nApply it to: " + r
		}
		return &mcp.GetPromptResult{
			Description: sp.Description,
			Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
		}, nil
	}
}
