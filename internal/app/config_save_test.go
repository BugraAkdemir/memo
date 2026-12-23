package app

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"memo/internal/config"
	"memo/internal/identity"
)

// TestSettingsSavesDoNotRace runs many setters at the same time. Each one
// changes the shared config and then writes ALL of it to disk, so the save of
// one setter reads the fields the others are changing. Run with -race this
// fails for almost any pair below if a setter goes back to saving after
// releasing cfgMu, or to changing the config without a lock.
func TestSettingsSavesDoNotRace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	t.Cleanup(config.ResetForTests)
	a := &App{
		cfg:      cfg,
		events:   &eventRing{},
		identity: identity.New("Test", "Memo", "casual", "", false),
	}
	onDisk := func() config.AppConfig {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read saved config: %v", err)
		}
		var saved config.AppConfig
		if err := yaml.Unmarshal(data, &saved); err != nil {
			t.Fatalf("saved config is not valid YAML: %v", err)
		}
		return saved
	}
	token, err := a.CreateRemoteDevice("first device")
	if err != nil {
		t.Fatalf("CreateRemoteDevice: %v", err)
	}
	// The first use of a token saves its "last seen" time in the background.
	// Wait for that save, so nothing writes to the temp dir after the test.
	a.VerifyRemoteDeviceToken(token)
	for deadline := time.Now().Add(10 * time.Second); onDisk().RemoteAccess.Devices[0].LastSeenAt.IsZero(); {
		if time.Now().After(deadline) {
			t.Fatal("last-seen time was never saved")
		}
		time.Sleep(5 * time.Millisecond)
	}

	setters := []func(i int) error{
		func(i int) error { return a.UpdateIdentity("user "+strconv.Itoa(i), "Memo", "casual") },
		func(i int) error { return a.SetSystemPrompt("prompt " + strconv.Itoa(i)) },
		func(i int) error { return a.SetIncognitoPrompt("private " + strconv.Itoa(i)) },
		func(i int) error { return a.SetCodeSubModePrompt("plan", "plan "+strconv.Itoa(i)) },
		func(i int) error { return a.SetAgentEnabled(i%2 == 0) },
		func(i int) error { return a.UpdateWebSearchConfig(i%2 == 0) },
		func(i int) error { return a.UpdateSelfInterestConfig(i%2 == 0) },
		func(i int) error { return a.UpdateMemorySettings(5+i%10, 0.4) },
		func(i int) error { return a.UpdateCalendarSettings(10+i, i%2 == 0) },
		func(i int) error { return a.SetLlamaBinaryPath("/opt/llama-" + strconv.Itoa(i)) },
		func(i int) error { return a.SetOnboardingComplete(i%2 == 0) },
		func(i int) error { return a.SetWhatsAppAutoApprovePermissions(i%2 == 0) },
		func(i int) error { a.SetNgrokAutoStart(i%2 == 0); return nil },
		func(i int) error { _, err := a.CreateRemoteDevice("device " + strconv.Itoa(i)); return err },
		func(i int) error { a.VerifyRemoteDeviceToken(token); return nil },
	}

	const rounds = 8
	var wg sync.WaitGroup
	for _, set := range setters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range rounds {
				if err := set(i); err != nil {
					t.Errorf("setter: %v", err)
				}
				_ = a.GetSystemPrompt()
				_ = a.GetIncognitoPrompt()
			}
		}()
	}
	wg.Wait()

	// Every change is saved in the same step, so whichever save ran last
	// wrote all of them.
	saved := onDisk()
	last := strconv.Itoa(rounds - 1)
	for _, c := range []struct{ field, got, want string }{
		{"identity.user_name", saved.Identity.UserName, "user " + last},
		{"identity.system_role", saved.Identity.SystemRole, "prompt " + last},
		{"identity.incognito_prompt", saved.Identity.IncognitoPrompt, "private " + last},
		{"agent_mode.code_plan_prompt", saved.AgentMode.CodePlanPrompt, "plan " + last},
		{"llama.binary_path", saved.Llama.BinaryPath, "/opt/llama-" + last},
	} {
		if c.got != c.want {
			t.Errorf("%s on disk = %q, want %q", c.field, c.got, c.want)
		}
	}
	if got, want := len(saved.RemoteAccess.Devices), rounds+1; got != want {
		t.Errorf("devices on disk = %d, want %d", got, want)
	}
}

// A bare App without a config (several tests and early start-up paths) must
// not crash when something tries to save.
func TestUpdateConfig_NoConfigIsANoop(t *testing.T) {
	called := false
	if err := (&App{}).updateConfig(func(*config.AppConfig) { called = true }); err != nil {
		t.Fatalf("updateConfig: %v", err)
	}
	if called {
		t.Error("change ran without a config")
	}
}
