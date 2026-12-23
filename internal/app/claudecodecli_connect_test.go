package app

import (
	"os"
	"path/filepath"
	"testing"

	"memo/internal/provider"
)

const (
	testGatewayURL  = "http://127.0.0.1:8090"
	testClaudeModel = "openai/gpt-4o"
)

// newClaudeCodeTestApp is an app with one usable model and a home folder whose
// Claude Code settings hold the person's own model and a hook.
func newClaudeCodeTestApp(t *testing.T) (*App, string) {
	t.Helper()
	a := newConfigKeyTestApp(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfgMgr := provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), make([]byte, 32))
	cfgMgr.Set(provider.ProviderConfig{Type: provider.ProviderOpenAI, Name: "p", Model: "gpt-4o", Enabled: true})
	a.providerCfgMgr = cfgMgr

	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeClaudeSettings(t, path, `{"model":"opus","env":{"FOO":"1"}}`)
	return a, path
}

func writeClaudeSettings(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// claudeSettings returns the model and the address in the file.
func claudeSettings(t *testing.T, path string) (model, url any) {
	t.Helper()
	doc, err := readJSONObject(path)
	if err != nil {
		t.Fatal(err)
	}
	env, _ := doc["env"].(map[string]any)
	if env["FOO"] != "1" {
		t.Errorf("the person's own env value is gone: %+v", doc)
	}
	return doc["model"], env["ANTHROPIC_BASE_URL"]
}

// blockClaudeSettings makes writing the settings file fail, also for root, and
// returns the function that ends it.
func blockClaudeSettings(t *testing.T, path string) func() {
	t.Helper()
	obstacle := path + ".memo-tmp"
	if err := os.Mkdir(obstacle, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() { _ = os.Remove(obstacle) }
}

// Connecting without a model rewrote the settings at once and left every
// claude command failing until one was picked.
func TestConnectClaudeCodeCLI_NeedsAModelThatExists(t *testing.T) {
	a, path := newClaudeCodeTestApp(t)
	for _, model := range []string{"", "openai/none", "local/not-running"} {
		if err := a.ConnectClaudeCodeCLI(testGatewayURL, model); err == nil {
			t.Errorf("connected with model %q", model)
		}
	}
	if model, url := claudeSettings(t, path); model != "opus" || url != nil || a.GetClaudeCodeCLIConnected() {
		t.Errorf("model %v, url %v, connected %v: nothing may have changed", model, url, a.GetClaudeCodeCLIConnected())
	}
}

func TestClaudeCodeCLI_AFailedWriteLosesNothing(t *testing.T) {
	a, path := newClaudeCodeTestApp(t)
	unblock := blockClaudeSettings(t, path)
	if err := a.ConnectClaudeCodeCLI(testGatewayURL, testClaudeModel); err == nil {
		t.Fatal("the write was supposed to fail")
	}
	if a.GetClaudeCodeCLIConnected() {
		t.Error("shown as connected although nothing was written")
	}
	unblock()

	if err := a.ConnectClaudeCodeCLI(testGatewayURL, testClaudeModel); err != nil {
		t.Fatal(err)
	}
	unblock = blockClaudeSettings(t, path)
	if err := a.DisconnectClaudeCodeCLI(); err == nil {
		t.Fatal("the write was supposed to fail")
	}
	if !a.GetClaudeCodeCLIConnected() {
		t.Error("shown as off while claude still points at Memo")
	}
	unblock()
	if err := a.DisconnectClaudeCodeCLI(); err != nil {
		t.Fatal(err)
	}
	if model, url := claudeSettings(t, path); model != "opus" || url != nil {
		t.Errorf("model %v, url %v: the person's own values did not come back", model, url)
	}
}

// With Memo closed, claude pointed at a port nobody answered on.
func TestClaudeCodeCLI_OwnSettingsWhileMemoIsClosed(t *testing.T) {
	a, path := newClaudeCodeTestApp(t)
	if err := a.ConnectClaudeCodeCLI(testGatewayURL, testClaudeModel); err != nil {
		t.Fatal(err)
	}
	if model, url := claudeSettings(t, path); model != testClaudeModel || url != testGatewayURL {
		t.Fatalf("connected: model %v, url %v", model, url)
	}

	a.suspendClaudeCodeCLI()
	if model, url := claudeSettings(t, path); model != "opus" || url != nil {
		t.Errorf("closed: model %v, url %v, want the person's own", model, url)
	}
	if !a.GetClaudeCodeCLIConnected() {
		t.Error("closing Memo must not switch the connection off for good")
	}

	writeClaudeSettings(t, path, `{"model":"sonnet","env":{"FOO":"1"}}`) // changed meanwhile
	a.resumeClaudeCodeCLI()
	if model, url := claudeSettings(t, path); model != testClaudeModel || url != testGatewayURL {
		t.Errorf("opened again: model %v, url %v", model, url)
	}
	if err := a.DisconnectClaudeCodeCLI(); err != nil {
		t.Fatal(err)
	}
	if model, url := claudeSettings(t, path); model != "sonnet" || url != nil {
		t.Errorf("off: model %v, url %v, want the newer own values", model, url)
	}
}

func TestClaudeCodeCLI_LeavesSettingsThatNoLongerPointAtMemo(t *testing.T) {
	a, path := newClaudeCodeTestApp(t)
	if err := a.ConnectClaudeCodeCLI(testGatewayURL, testClaudeModel); err != nil {
		t.Fatal(err)
	}
	writeClaudeSettings(t, path, `{"model":"haiku","env":{"FOO":"1","ANTHROPIC_BASE_URL":"https://proxy.example"}}`)
	if err := a.DisconnectClaudeCodeCLI(); err != nil {
		t.Fatal(err)
	}
	if model, url := claudeSettings(t, path); model != "haiku" || url != "https://proxy.example" {
		t.Errorf("model %v, url %v: the person's own change was overwritten", model, url)
	}
	if a.GetClaudeCodeCLIConnected() {
		t.Error("still shown as connected")
	}
}

// A connection made before the address was written down is recognized by its key.
func TestClaudeCodeCLI_SuspendsAConnectionOfAnOlderVersion(t *testing.T) {
	a, path := newClaudeCodeTestApp(t)
	if err := a.ConnectClaudeCodeCLI(testGatewayURL, testClaudeModel); err != nil {
		t.Fatal(err)
	}
	a.cfg.DevGateway.ClaudeCodeCLI.BaseURL = ""
	a.suspendClaudeCodeCLI()
	if model, url := claudeSettings(t, path); model != "opus" || url != nil {
		t.Errorf("model %v, url %v, want the person's own", model, url)
	}
	a.resumeClaudeCodeCLI()
	if _, url := claudeSettings(t, path); url != testGatewayURL {
		t.Errorf("url %v after the restart", url)
	}
}
