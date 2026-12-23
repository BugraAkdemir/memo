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
