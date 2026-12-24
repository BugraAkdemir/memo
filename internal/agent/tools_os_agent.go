// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"memo/internal/osbridge"
)

// SystemToolFor runs the system tools for the agent of another maker, in the process
// that the agent started (`memo mcp`). The person sees who asks: the system service
// looks at that process, and the reason begins with the name of the agent.
type SystemToolFor struct {
	client  *osbridge.Client
	reasons osReasons
}

// NewSystemToolFor asks at socketPath ("" = the usual place).
func NewSystemToolFor(socketPath string) *SystemToolFor {
	return &SystemToolFor{client: osbridge.NewClient(socketPath)}
}

var errOwnTerminal = errors.New("nothing was done: run commands with your own terminal, where your user sees and approves them")

// Run carries out one call of the agent called who.
func (s *SystemToolFor) Run(ctx context.Context, who, name string, rawArgs json.RawMessage) (string, error) {
	if !slices.Contains(OSToolNames, name) {
		return "", fmt.Errorf("unknown tool: %s", name)
	}
	args, err := osArgs(rawArgs)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	// In a chat Memo asks before it runs a free command. Nobody would ask here.
	if osDanger(rawArgs) != Safe {
		return "", errOwnTerminal
	}
	reason := strings.TrimSuffix(who+": "+strings.Join(strings.Fields(args["reason"]), " "), ": ")
	delete(args, "reason")
	clean, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	return runOSTool(WithAskedFor(ctx, reason), s.client, &s.reasons, name, clean)
}
