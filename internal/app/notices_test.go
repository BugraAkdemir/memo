package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"memo/internal/config"
	"memo/internal/localonly"
	"memo/internal/sessions"
)

func TestNotices_ReportADamagedSettingsFileUntilItIsDismissed(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	path := config.ConfigFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{invalid: "), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: cfg, sessions: sm}

	got := a.Notices()
	if len(got) != 1 || got[0].Kind != "config_reset" || !filepath.IsAbs(got[0].Path) {
		t.Fatalf("Notices() = %+v, want one config_reset with the kept file", got)
	}
	if err := a.DismissNotice(got[0].ID); err != nil {
		t.Fatal(err)
	}

	// Also after a restart.
	cfg, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if left := (&App{cfg: cfg, sessions: sm}).Notices(); len(left) != 0 {
		t.Errorf("a dismissed notice came back: %+v", left)
	}
}

// Up to 5.2 an agent got the memory scope "none" unless something else was chosen,
// and that kept it out of the general memory. It no longer does: the person has to
// hear that once, with the names.
func TestNotices_NameTheAgentsThatNowReachTheGeneralMemory(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	cfg.MCP = config.MCPConfig{Enabled: true, Clients: []config.MCPClient{
		{ID: "1", Name: "Claude Code", Groups: []string{"calendar", "memory", "web"}, MemoryScope: "none"},
		{ID: "2", Name: "Codex", Groups: []string{"memory"}},
		{ID: "3", Name: "Cursor", Groups: []string{"memory"}, MemoryScope: "general"},
		{ID: "4", Name: "Zed", Groups: []string{"memory"}, MemoryScope: "all"},
		{ID: "5", Name: "Gemini CLI", Groups: []string{"web"}, MemoryScope: "none"},
	}}
	a := &App{cfg: cfg, sessions: sm}

	got := a.Notices()
	if len(got) != 1 || got[0].Kind != "mcp_general_memory" || !got[0].AdminOnly ||
		!slices.Equal(got[0].Names, []string{"Claude Code", "Codex"}) {
		t.Fatalf("Notices() = %+v, want one mcp_general_memory with Claude Code and Codex", got)
	}
	id := got[0].ID

	// Switched off, the agents reach nothing.
	cfg.MCP.Enabled = false
	if got := a.Notices(); len(got) != 0 {
		t.Errorf("with the MCP server off: %+v", got)
	}
	cfg.MCP.Enabled = true

	// Nor while everything stays on this computer; the notice comes when that ends.
	localonly.Set(true)
	t.Cleanup(func() { localonly.Set(false) })
	if got := a.Notices(); len(got) != 0 {
		t.Errorf("while only this computer is used: %+v", got)
	}
	localonly.Set(false)
	if got := a.Notices(); len(got) != 1 {
		t.Errorf("after the switch is off again: %+v", got)
	}

	if err := a.DismissNotice(id); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.MCP.Clients) != 5 {
		t.Fatalf("the agents were not saved: %+v", cfg.MCP)
	}
	if left := (&App{cfg: cfg, sessions: sm}).Notices(); len(left) != 0 {
		t.Errorf("a dismissed notice came back: %+v", left)
	}
}

func TestNotices_ReportChatsThatAreNotSaved(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old.json"), []byte("{\"id\": \"ol"), 0o600); err != nil {
		t.Fatal(err)
	}
	sm, err := sessions.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: &config.AppConfig{}, sessions: sm}
	if got := a.Notices(); len(got) != 1 || got[0].Kind != "chats_damaged" || got[0].Count != 1 {
		t.Fatalf("Notices() = %+v, want the damaged chat", got)
	}

	id := sm.NewChat()
	if err := os.MkdirAll(filepath.Join(dir, id+".json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	sm.AddMessageToSession(id, "user", "hello", "", "")
	got := a.Notices()
	if len(got) != 2 || got[1].Kind != "chats_not_saved" || got[1].Detail == "" {
		t.Fatalf("Notices() = %+v, want chats_not_saved as well", got)
	}

	if got := (&App{cfg: &config.AppConfig{}}).Notices(); len(got) != 1 || got[0].Kind != "chats_not_saved" {
		t.Errorf("without a chat folder: %+v", got)
	}
}
