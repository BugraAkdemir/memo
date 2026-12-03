// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupSettings lets an agent read and switch Memo's features on and off
// ("turn memory on", "is web search on?"). Opt-in.
//
// Only the features the backend lists are switchable, and the backend
// lists none that weakens a safeguard or reaches outside the machine:
// permission modes and auto-approval, remote access, sync, telemetry, the
// MCP server itself and anything that answers other people stay in Memo's
// own settings. Granting the group is the user's consent to these
// switches, so a change needs no per-call approval — every one is
// reversible with the same tool.
const GroupSettings = "settings"

// Feature is one switchable Memo feature.
type Feature struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// SettingsBackend is the settings half of Backend.
type SettingsBackend interface {
	// Features lists the switchable features with their current state.
	Features() []Feature
	// SetFeature switches one feature listed by Features and returns its
	// new state. An unknown name is an error.
	SetFeature(ctx context.Context, name string, enabled bool) (Feature, error)
}

func init() {
	groupTools[GroupSettings] = []string{"memo_settings", "memo_set_feature"}
	notDestructive := false
	nativeTools["memo_settings"] = nativeTool{
		tool: mcp.Tool{
			Name:        "memo_settings",
			Description: "List Memo's features you can switch on or off with memo_set_feature (memory, web search, speech-to-text…) and whether each is on now.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &notDestructive},
		},
		handler: func(b Backend, _ Client) mcp.ToolHandler {
			return func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return textResult(false, "%s", formatFeatures(b.Features())), nil
			}
		},
	}
	nativeTools["memo_set_feature"] = nativeTool{
		tool: mcp.Tool{
			Name: "memo_set_feature",
			Description: "Switch one Memo feature on or off, by its name from memo_settings. Only do this when the user asks for it. " +
				"Security settings (permissions, remote access, sync…) are not switchable here; send the user to Memo's settings for those.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"feature":{"type":"string","description":"Feature name from memo_settings"},"enabled":{"type":"boolean","description":"true = on, false = off"}},"required":["feature","enabled"]}`),
			Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: &notDestructive},
		},
		handler: func(b Backend, _ Client) mcp.ToolHandler {
			return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				var args struct {
					Feature string `json:"feature"`
					Enabled *bool  `json:"enabled"`
				}
				if json.Unmarshal(orEmpty(req.Params.Arguments), &args) != nil || strings.TrimSpace(args.Feature) == "" || args.Enabled == nil {
					return textResult(true, "feature and enabled are required"), nil
				}
				name := strings.ToLower(strings.TrimSpace(args.Feature))
				if !hasFeature(b.Features(), name) {
					return textResult(true, "%q is not a feature that can be switched from here. Switchable: %s", name, featureNames(b.Features())), nil
				}
				f, err := b.SetFeature(ctx, name, *args.Enabled)
				if err != nil {
					return textResult(true, "could not switch %s: %v", name, err), nil
				}
				return textResult(false, "%s is now %s.", f.Name, onOff(f.Enabled)), nil
			}
		},
	}
}

func formatFeatures(fs []Feature) string {
	if len(fs) == 0 {
		return "No switchable features."
	}
	var b strings.Builder
	for _, f := range fs {
		fmt.Fprintf(&b, "- %s: %s — %s\n", f.Name, onOff(f.Enabled), f.Description)
	}
	return strings.TrimRight(b.String(), "\n")
}

func hasFeature(fs []Feature, name string) bool {
	for _, f := range fs {
		if f.Name == name {
			return true
		}
	}
	return false
}

func featureNames(fs []Feature) string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.Name
	}
	return strings.Join(names, ", ")
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
