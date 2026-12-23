package app

import (
	"path/filepath"
	"testing"

	"memo/internal/agent"
	"memo/internal/config"
)

func TestGetSetAgentEnabled(t *testing.T) {
	a := &App{}

	if a.GetAgentEnabled() {
		t.Fatal("expected agent mode to default to false")
	}

	if err := a.SetAgentEnabled(true); err != nil {
		t.Fatalf("SetAgentEnabled(true): %v", err)
	}
	if !a.GetAgentEnabled() {
		t.Fatal("expected agent mode to be true after SetAgentEnabled(true)")
	}

	if err := a.SetAgentEnabled(false); err != nil {
		t.Fatalf("SetAgentEnabled(false): %v", err)
	}
	if a.GetAgentEnabled() {
		t.Fatal("expected agent mode to be false after SetAgentEnabled(false)")
	}
}

// TestSetAgentEnabled_PersistsAcrossReload is the regression test for
// "agent mode looks on in the UI but the backend acts as if it's off":
// SetAgentEnabled was an in-memory-only flag reset to false on every App
// init, so a backend restart (desktop app relaunch, --kill) silently
// dropped it while clients kept showing it on. It now writes through to
// config.yaml, and App init restores a.agentEnabled from there.
func TestSetAgentEnabled_PersistsAcrossReload(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	cfgFile := filepath.Join(t.TempDir(), "config.yaml")

	cfg, err := config.Load(cfgFile)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !cfg.AgentMode.Enabled {
		t.Fatal("precondition: agent mode should default to on")
	}

	a := &App{cfg: cfg}
	if err := a.SetAgentEnabled(false); err != nil {
		t.Fatalf("SetAgentEnabled(false): %v", err)
	}

	reloadedOff, err := config.Load(cfgFile)
	if err != nil {
		t.Fatalf("config.Load (reload off): %v", err)
	}
	if reloadedOff.AgentMode.Enabled {
		t.Fatal("agent mode off state did not persist to config.yaml")
	}

	if err := a.SetAgentEnabled(true); err != nil {
		t.Fatalf("SetAgentEnabled(true): %v", err)
	}

	reloadedOn, err := config.Load(cfgFile)
	if err != nil {
		t.Fatalf("config.Load (reload on): %v", err)
	}
	if !reloadedOn.AgentMode.Enabled {
		t.Fatal("agent mode did not persist to config.yaml — a backend restart would silently lose it")
	}
}

// Every agent.* wrapper method must fail gracefully (no panic, a clear error)
// when the agent executor hasn't been initialized yet — e.g. the app started
// without an active provider, or agent mode was never turned on.
func TestAgentWrappers_NilExecutor(t *testing.T) {
	a := &App{}

	if err := a.HandleAgentPermission("req-1", "allow"); err == nil {
		t.Error("HandleAgentPermission: expected error with nil agentExecutor")
	}

	if perms := a.GetAgentPermissions(); perms == nil || len(perms) != 0 {
		t.Errorf("GetAgentPermissions: expected empty non-nil slice, got %#v", perms)
	}

	if err := a.RevokeAgentPermission("perm-1"); err == nil {
		t.Error("RevokeAgentPermission: expected error with nil agentExecutor")
	}

	// Must not panic even though there's nothing to clear.
	a.ClearAgentPermissions()

	if _, err := a.UndoAgentEdit("", "", false); err == nil {
		t.Error("UndoAgentEdit: expected error with nil agentExecutor")
	}

	if err := a.SetAgentAutoPermission(true); err == nil {
		t.Error("SetAgentAutoPermission: expected error with nil agentExecutor")
	}

	if a.GetAgentAutoPermission() {
		t.Error("GetAgentAutoPermission: expected false with nil agentExecutor")
	}
}

// With a real (but provider-less) executor wired in, the wrappers should
// delegate to it instead of short-circuiting.
func TestAgentWrappers_WithExecutor(t *testing.T) {
	// NewExecutor keeps its undo history under config.DataDir(), which is
	// cached per process: without the reset, this test inherited whichever
	// data dir an earlier test in the package resolved first — including its
	// agent-backups/history.json — and "nothing was ever edited" failed
	// whenever an earlier test (or an earlier -count iteration) had edited.
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	exec := agent.NewExecutor(t.TempDir(), nil, nil, nil)
	a := &App{agentExecutor: exec}

	if err := a.SetAgentAutoPermission(true); err != nil {
		t.Fatalf("SetAgentAutoPermission: %v", err)
	}
	if !a.GetAgentAutoPermission() {
		t.Error("expected auto-permission to be true after enabling it")
	}
	if err := a.SetAgentAutoPermission(false); err != nil {
		t.Fatalf("SetAgentAutoPermission: %v", err)
	}
	if a.GetAgentAutoPermission() {
		t.Error("expected auto-permission to be false after disabling it")
	}

	if perms := a.GetAgentPermissions(); len(perms) != 0 {
		t.Errorf("expected no recorded permissions yet, got %#v", perms)
	}

	// No pending request with this ID — a real executor with nothing pending
	// should report that clearly rather than silently succeeding.
	if err := a.HandleAgentPermission("does-not-exist", "allow"); err == nil {
		t.Error("expected error for an unknown/expired permission request ID")
	}

	if err := a.RevokeAgentPermission("does-not-exist"); err == nil {
		t.Error("expected error revoking a permission that was never granted")
	}

	// Must not panic on an executor with no recorded permissions.
	a.ClearAgentPermissions()

	if _, err := a.UndoAgentEdit("", "", false); err == nil {
		t.Error("expected error undoing an edit when nothing was ever edited")
	}
}
