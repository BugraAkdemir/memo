package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/apierr"
	"memo/internal/config"
)

// newRestoreTestApp is an App with its own data folder, its config file where
// a real install keeps it, and the given system prompt saved.
func newRestoreTestApp(t *testing.T, prompt string) *App {
	t.Helper()
	t.Setenv("MEMO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: cfg}
	setPrompt(t, a, prompt)
	return a
}

func setPrompt(t *testing.T, a *App, prompt string) {
	t.Helper()
	if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.Identity.SystemRole = prompt }); err != nil {
		t.Fatalf("save config: %v", err)
	}
}

func savedConfig(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(config.ConfigFilePath())
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	return string(b)
}

// TestRestore_NothingOldIsWrittenBack: the running app still holds the old
// settings after a restore, and any save (a changed setting, a phone being
// seen) used to put them back before the restart.
func TestRestore_NothingOldIsWrittenBack(t *testing.T) {
	a := newRestoreTestApp(t, "prompt from the backup")
	backup, err := a.ExportData(false)
	if err != nil {
		t.Fatalf("ExportData: %v", err)
	}
	setPrompt(t, a, "prompt of today")

	if err := a.ImportData(backup); err != nil {
		t.Fatalf("ImportData: %v", err)
	}
	setPrompt(t, a, "changed after the restore")
	if got := savedConfig(t); !strings.Contains(got, "prompt from the backup") ||
		strings.Contains(got, "prompt of today") || strings.Contains(got, "changed after the restore") {
		t.Fatalf("config.yaml is not the restored one any more:\n%s", got)
	}

	// The next start reads the restored settings.
	config.ResetForTests()
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil || cfg.Identity.SystemRole != "prompt from the backup" {
		t.Fatalf("after the restart: prompt %q, err %v", cfg.Identity.SystemRole, err)
	}
}

// TestRestore_DoesNotOpenTheNetwork: settings of another computer, or of a time
// when remote access was on, must not make this one reachable at the next start.
func TestRestore_DoesNotOpenTheNetwork(t *testing.T) {
	everything := config.RemoteAccessConfig{Enabled: true, KeepOpen: true, NgrokMode: true, TunnelMode: "tailscale", AuthMode: "none"}
	set := func(t *testing.T, a *App, want config.RemoteAccessConfig) {
		t.Helper()
		if err := a.updateConfig(func(cfg *config.AppConfig) {
			ra := &cfg.RemoteAccess
			ra.Enabled, ra.KeepOpen, ra.NgrokMode, ra.TunnelMode, ra.AuthMode = want.Enabled, want.KeepOpen, want.NgrokMode, want.TunnelMode, want.AuthMode
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		here config.RemoteAccessConfig // before the restore, and wanted after it
	}{
		{"nothing is open here", config.RemoteAccessConfig{TunnelMode: "lan", AuthMode: "none"}},
		// The backup would also switch the sign-in off for everybody in it.
		{"only the network is open here", config.RemoteAccessConfig{Enabled: true, KeepOpen: true, TunnelMode: "lan", AuthMode: "token"}},
		{"everything is open here too", everything},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newRestoreTestApp(t, "prompt from the backup")
			set(t, a, everything)
			backup, err := a.ExportData(false)
			if err != nil {
				t.Fatalf("ExportData: %v", err)
			}
			setPrompt(t, a, "prompt of today")
			set(t, a, c.here)
			if err := a.ImportData(backup); err != nil {
				t.Fatalf("ImportData: %v", err)
			}

			config.ResetForTests()
			cfg, err := config.Load(config.ConfigFilePath())
			if err != nil || cfg.Identity.SystemRole != "prompt from the backup" {
				t.Fatalf("after the restart: prompt %q, err %v", cfg.Identity.SystemRole, err)
			}
			ra := cfg.RemoteAccess
			if ra.Enabled != c.here.Enabled || ra.KeepOpen != c.here.KeepOpen || ra.NgrokMode != c.here.NgrokMode || ra.TunnelMode != c.here.TunnelMode || ra.AuthMode != c.here.AuthMode {
				t.Errorf("after the restart: enabled %v, keep open %v, ngrok %v, tunnel %q, sign-in %q; want %+v", ra.Enabled, ra.KeepOpen, ra.NgrokMode, ra.TunnelMode, ra.AuthMode, c.here)
			}
		})
	}
}

func TestRestore_CanBeUndone(t *testing.T) {
	a := newRestoreTestApp(t, "prompt from the backup")
	backup, err := a.ExportData(false)
	if err != nil {
		t.Fatalf("ExportData: %v", err)
	}
	setPrompt(t, a, "prompt of today")
	if len(a.ListBackupCopies()) != 0 {
		t.Fatal("a copy exists before the first restore")
	}
	if err := a.ImportData(backup); err != nil {
		t.Fatalf("ImportData: %v", err)
	}

	copies := a.ListBackupCopies()
	if len(copies) != 1 || copies[0].Kind != "before_restore" || copies[0].Size == 0 {
		t.Fatalf("copies after a restore: %+v", copies)
	}
	if err := a.RestoreBackupCopy(copies[0].Name, false); err != nil {
		t.Fatalf("RestoreBackupCopy: %v", err)
	}
	if got := savedConfig(t); !strings.Contains(got, "prompt of today") {
		t.Fatalf("undo did not bring the settings back:\n%s", got)
	}
	if got := len(a.ListBackupCopies()); got != 2 {
		t.Errorf("%d copies after the undo, want 2 (the undo can be undone too)", got)
	}

	for _, name := range []string{"nope.zip", "../config/config.yaml", ""} {
		if err := a.RestoreBackupCopy(name, false); apierr.Code(err) != apierr.BackupNotFound {
			t.Errorf("RestoreBackupCopy(%q) = %v, want %s", name, err, apierr.BackupNotFound)
		}
	}
}

// TestRestore_NeedsASafetyCopy: no copy, no restore, unless the person says so.
func TestRestore_NeedsASafetyCopy(t *testing.T) {
	a := newRestoreTestApp(t, "prompt from the backup")
	backup, err := a.ExportData(false)
	if err != nil {
		t.Fatalf("ExportData: %v", err)
	}
	setPrompt(t, a, "prompt of today")
	// A file where the folder should be: the copy cannot be written.
	if err := os.MkdirAll(config.DataDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.DataPath("backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(backup, "", false); apierr.Code(err) != apierr.SafetyCopyFailed {
		t.Fatalf("restore without a safety copy: %v", err)
	}
	if got := savedConfig(t); !strings.Contains(got, "prompt of today") {
		t.Fatalf("a refused restore changed config.yaml:\n%s", got)
	}
	if err := a.RestoreBackup(backup, "", true); err != nil {
		t.Fatalf("restore after the person agreed: %v", err)
	}
	if got := savedConfig(t); !strings.Contains(got, "prompt from the backup") {
		t.Fatalf("nothing was restored:\n%s", got)
	}
}

func TestRestore_SaysWhatIsWrongWithTheFile(t *testing.T) {
	a := newRestoreTestApp(t, "prompt of today")
	locked, err := a.ExportEncryptedData(false, "right-password")
	if err != nil {
		t.Fatalf("ExportEncryptedData: %v", err)
	}
	for _, c := range []struct {
		name, password, want string
		data                 []byte
	}{
		{"not a backup", "", apierr.BackupInvalid, []byte("holiday photo")},
		{"password for a file without one", "some-password", apierr.BackupInvalid, []byte("holiday photo")},
		{"wrong password", "wrong-password", apierr.BackupPasswordWrong, locked},
		{"password forgotten", "", apierr.BackupPasswordWrong, locked},
	} {
		if err := a.RestoreBackup(c.data, c.password, false); apierr.Code(err) != c.want {
			t.Errorf("%s: %v (code %q), want %q", c.name, err, apierr.Code(err), c.want)
		}
	}
	if len(a.ListBackupCopies()) != 0 {
		t.Error("a file that cannot be restored still produced a safety copy")
	}
}

// TestWipe_LeavesNoSecretBehind: the wipe said "configuration is deleted" and
// left config.yaml with every name, prompt, password hash and token in it.
func TestWipe_LeavesNoSecretBehind(t *testing.T) {
	a := newRestoreTestApp(t, "SECRET-prompt")
	outside := filepath.Join(t.TempDir(), "SECRET-token.json")
	if err := os.WriteFile(outside, []byte("google"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.Identity.UserName = "SECRET-name"
		cfg.Identity.LearnedStyleNotes = "SECRET-notes"
		cfg.Identity.UILanguage = "tr"
		cfg.Sync.ClientSecret = "SECRET-client"
		cfg.Sync.Passphrase = "SECRET-passphrase"
		cfg.Sync.TokenPath = outside
		cfg.RemoteAccess.Enabled = true
		cfg.RemoteAccess.Port = 8123
		cfg.RemoteAccess.NgrokToken = "SECRET-ngrok"
		cfg.RemoteAccess.TailscaleKey = "SECRET-tailscale"
		cfg.RemoteAccess.Username = "SECRET-user"
		cfg.RemoteAccess.Accounts = []config.Account{{ID: "1", Username: "SECRET-account", PasswordHash: "SECRET-hash", Role: "admin"}}
		cfg.RemoteAccess.Devices = []config.RemoteDevice{{ID: "1", Name: "SECRET-phone", TokenHash: "SECRET-device"}}
		cfg.Llama.EngineMode = "cpu"
		cfg.ActiveProvider = "SECRET-provider"
	}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"sessions/one.json", "tailscale/state", "backups/pre_import_20261201_101010.zip", "models/chat.gguf"} {
		full := config.DataPath(filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := a.WipeAllData(); err != nil {
		t.Fatalf("WipeAllData: %v", err)
	}
	saved := savedConfig(t)
	if strings.Contains(saved, "SECRET") {
		t.Errorf("config.yaml still knows the person:\n%s", saved)
	}
	if a.GetUILanguage() != "tr" || a.cfg.RemoteAccess.Port != 8123 || a.cfg.Llama.EngineMode != "cpu" {
		t.Errorf("settings of the installation were lost: language %q, port %d, engine %q",
			a.GetUILanguage(), a.cfg.RemoteAccess.Port, a.cfg.Llama.EngineMode)
	}
	if a.cfg.RemoteAccess.Enabled || !a.NeedsSetup() {
		t.Error("remote access is still set up")
	}
	for f, want := range map[string]bool{
		config.DataPath("sessions", "one.json"): false,
		config.DataPath("tailscale"):            false,
		config.DataPath("backups"):              false,
		outside:                                 false,
		config.DataPath("models", "chat.gguf"):  true,
	} {
		if _, err := os.Stat(f); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", f, err == nil, want)
		}
	}

	// What the running app still remembers does not come back.
	setPrompt(t, a, "SECRET-prompt")
	if strings.Contains(savedConfig(t), "SECRET") {
		t.Error("a later save wrote the old settings back")
	}
}

// TestWipe_AfterARestore: the restore protects config.yaml until the restart;
// a wipe before that restart must still empty it.
func TestWipe_AfterARestore(t *testing.T) {
	a := newRestoreTestApp(t, "SECRET-prompt")
	backup, err := a.ExportData(false)
	if err != nil {
		t.Fatalf("ExportData: %v", err)
	}
	if err := a.ImportData(backup); err != nil {
		t.Fatalf("ImportData: %v", err)
	}
	if err := a.WipeAllData(); err != nil {
		t.Fatalf("WipeAllData: %v", err)
	}
	if strings.Contains(savedConfig(t), "SECRET") {
		t.Error("the restored settings survived the wipe")
	}
}
