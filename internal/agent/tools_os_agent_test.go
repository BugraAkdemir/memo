// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"memo/internal/osbridge"
)

func TestSystemToolFor_SaysWhoAsks(t *testing.T) {
	_, sysd := osRegistry(t, osbridge.ActionResult{Status: osbridge.StatusOK})
	s := NewSystemToolFor(os.Getenv("KORTEKS_SYSD_SOCKET"))
	out, err := s.Run(context.Background(), "claude-code", "sys_systemd_manage", json.RawMessage(`{"action":"restart","unit":"cups.service","reason":"the printer\n hangs"}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `"status":"ok"`; !json.Valid([]byte(out)) || len(out) < len(want) {
		t.Errorf("answer = %s", out)
	}
	got := sysd.got[0]
	if got["reason"] != "claude-code: the printer hangs" || got["action"] != "restart" {
		t.Errorf("asked = %v", got)
	}
	if args, _ := got["args"].(map[string]any); args["reason"] != nil || args["unit"] != "cups.service" {
		t.Errorf("args = %v", got["args"])
	}
}

func TestSystemToolFor_NoFreeCommandsAndNoOtherTools(t *testing.T) {
	_, sysd := osRegistry(t, osbridge.ActionResult{Status: osbridge.StatusOK})
	s := NewSystemToolFor(os.Getenv("KORTEKS_SYSD_SOCKET"))
	if _, err := s.Run(context.Background(), "codex", "sys_network_security", json.RawMessage(`{"action":"sandbox_run","command":"id"}`)); !errors.Is(err, errOwnTerminal) {
		t.Errorf("a free command: %v", err)
	}
	if _, err := s.Run(context.Background(), "codex", "run_command", json.RawMessage(`{"action":"x"}`)); err == nil {
		t.Error("another tool ran")
	}
	if len(sysd.got) != 0 {
		t.Errorf("the system service was asked: %v", sysd.got)
	}
}
