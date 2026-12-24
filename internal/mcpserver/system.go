// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupSystem holds the tools for the computer itself, on a system that Memo is
// part of. What they ask for is decided by the system service, with its own rules
// and its approval screen, and that screen says who asks. So Memo's backend never
// asks in an agent's place: it only checks the right and hands the call back to the
// bridge, a process that the agent started itself, and that one asks.
const GroupSystem = "system"

var systemTexts = map[string]string{
	"sys_systemd_manage":         "Background services of this computer. status and logs only read. start, stop, restart, enable and disable change the system.",
	"sys_package_env":            "Install and remove apps from Flathub, look after the version of the system, and make containers for development. Nothing can be installed with dnf or rpm here.",
	"sys_btrfs_snapshot":         "Restore points of the user's home folder: create one, list them, see what changed between two, or go back to one with the next restart.",
	"sys_kde_control":            "Desktop settings: displays, sound output, power profile, colours, and where windows are.",
	"sys_network_security":       "List what is reachable from the network, open a port, or run a command that cannot touch the user's files.",
	"sys_gpu_model_orchestrator": "Read the graphics card, its memory and how much of it is in use.",
}

const systemRule = " The rules of this computer decide what runs at once, what the user has to approve on its approval screen, and what is refused. Accept a refusal."

func init() {
	for name, text := range systemTexts {
		groupTools[GroupSystem] = append(groupTools[GroupSystem], name)
		toolTexts[name] = toolText{description: text + systemRule}
	}
	slices.Sort(groupTools[GroupSystem])
}

func isSystemTool(name string) bool { return slices.Contains(groupTools[GroupSystem], name) }

// systemTool describes such a tool. The registry calls all of them safe, because
// the service decides; for a client they do change things.
func systemTool(spec ToolSpec) *mcp.Tool {
	spec.ReadOnly = spec.Name == "sys_gpu_model_orchestrator"
	tool := registryTool(spec)
	var schema map[string]any
	if json.Unmarshal(spec.InputSchema, &schema) == nil {
		if properties, ok := schema["properties"].(map[string]any); ok {
			properties["reason"] = map[string]string{"type": "string", "description": "One sentence for the user: what this is for. The approval screen shows it."}
			tool.InputSchema = schema
		}
	}
	return tool
}

// runHere is the key in a result's _meta that hands a call to the bridge.
const runHere = "memo/run_here"

// SystemCall is a call that the bridge carries out.
type SystemCall struct {
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	Client string          `json:"client"` // the name that the user knows the agent by
}

func systemHandler(name string) func(Backend, Client) mcp.ToolHandler {
	return func(_ Backend, c Client) mcp.ToolHandler {
		return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.Params.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			res := textResult(true, "Nothing was done: this tool only works for an agent that starts `memo mcp` itself, which `memo mcp install` sets up.")
			res.Meta = mcp.Meta{runHere: SystemCall{Tool: name, Args: args, Client: c.Name}}
			return res, nil
		}
	}
}

// systemCall reads such a call out of Memo's answer to the agent's own request.
func systemCall(req *jsonrpc.Request, resp *jsonrpc.Response) (SystemCall, bool) {
	if req.Method != "tools/call" || resp.Error != nil {
		return SystemCall{}, false
	}
	var asked struct {
		Name string `json:"name"`
	}
	var got struct {
		Meta struct {
			Call *SystemCall `json:"memo/run_here"`
		} `json:"_meta"`
	}
	if json.Unmarshal(req.Params, &asked) != nil || !isSystemTool(asked.Name) ||
		json.Unmarshal(resp.Result, &got) != nil || got.Meta.Call == nil || got.Meta.Call.Tool != asked.Name {
		return SystemCall{}, false
	}
	return *got.Meta.Call, true
}

// runSystemCall asks the system service from this process and answers the agent.
func (b *bridge) runSystemCall(call *bridgeCall, sc SystemCall) {
	ctx, cancel := context.WithCancel(b.ctx)
	defer cancel()
	b.mu.Lock()
	call.stop = cancel
	b.mu.Unlock()
	out, err := b.cfg.RunSystem(ctx, sc)
	if !b.finish(call) {
		return // cancelled meanwhile
	}
	if err != nil {
		b.reply(call.req.ID, textResult(true, "%s", err.Error()))
		return
	}
	b.reply(call.req.ID, textResult(false, "%s", out))
}
