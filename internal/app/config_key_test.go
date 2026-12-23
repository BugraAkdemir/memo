package app

import (
	"errors"
	"testing"

	"memo/internal/config"
)

func newConfigKeyTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	return &App{cfg: cfg}
}

func configOnDisk(t *testing.T) *config.AppConfig {
	t.Helper()
	config.ResetForTests()
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// "memo config set" said it had saved, and the next save of the running
// backend put the old value back.
func TestSetConfigKey_SurvivesTheNextSave(t *testing.T) {
	a := newConfigKeyTestApp(t)
	got, err := a.SetConfigKey("llama.ctx_size", "8192")
	if err != nil || got != "8192" {
		t.Fatalf("SetConfigKey = %q, %v", got, err)
	}
	if err := a.SetUILanguage("en"); err != nil { // any other setting being saved
		t.Fatal(err)
	}
	if cfg := configOnDisk(t); cfg.Llama.CtxSize != 8192 || cfg.Identity.UILanguage != "en" {
		t.Errorf("on disk: ctx_size %d, language %q", cfg.Llama.CtxSize, cfg.Identity.UILanguage)
	}
}

func TestSetConfigKey_ReportsTheValueThatWasKept(t *testing.T) {
	a := newConfigKeyTestApp(t)
	want := config.Default().Memory.TopK
	got, err := a.SetConfigKey("memory.top_k", "-3")
	if err != nil {
		t.Fatal(err)
	}
	if a.cfg.Memory.TopK != want || got == "-3" {
		t.Errorf("an impossible value: stored %d, reported %q", a.cfg.Memory.TopK, got)
	}
}

func TestSetConfigKey_RefusesTheAccessSection(t *testing.T) {
	a := newConfigKeyTestApp(t)
	before := a.cfg.RemoteAccess.AuthMode
	_, err := a.SetConfigKey("remote_access.auth_mode", "none")
	var keyErr *config.KeyError
	if !errors.As(err, &keyErr) || a.cfg.RemoteAccess.AuthMode != before {
		t.Errorf("err = %v, auth mode %q", err, a.cfg.RemoteAccess.AuthMode)
	}
}

// Every request to the developer gateway asks for its token. Reading it used
// to write the whole settings file each time.
func TestGetDevGatewayToken_WritesOnlyWhenItMakesOne(t *testing.T) {
	a := newConfigKeyTestApp(t)
	token := a.GetDevGatewayToken()
	if token == "" || configOnDisk(t).DevGateway.Token != token {
		t.Fatal("a new token has to be saved")
	}

	edited := config.Default()
	edited.DevGateway.Token = token
	edited.Llama.CtxSize = 16384
	if err := config.Save(edited); err != nil {
		t.Fatal(err)
	}
	if got := a.GetDevGatewayToken(); got != token {
		t.Errorf("token changed from %q to %q", token, got)
	}
	if got := configOnDisk(t).Llama.CtxSize; got != 16384 {
		t.Errorf("reading the token rewrote the settings file (ctx_size %d)", got)
	}
}
