package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"memo/internal/config"
)

// withFreeDisk makes the disk look as empty or as full as the test needs.
func withFreeDisk(t *testing.T, free uint64) {
	t.Helper()
	old := freeDiskBytes
	freeDiskBytes = func(string) (uint64, error) { return free, nil }
	t.Cleanup(func() { freeDiskBytes = old })
}

func automaticCopies(a *App) []string {
	var names []string
	for _, c := range a.ListBackupCopies() {
		if c.Kind == "automatic" {
			names = append(names, c.Name)
		}
	}
	return names
}

func TestAutoBackup_OncePerDayAndOnlyWhenSomethingChanged(t *testing.T) {
	withFreeDisk(t, 100<<30)
	a := newRestoreTestApp(t, "first")
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)

	a.autoBackup(day)
	if got := automaticCopies(a); len(got) != 1 {
		t.Fatalf("copies after the first day: %v", got)
	}
	setPrompt(t, a, "second")
	a.autoBackup(day.Add(3 * time.Hour))
	if got := automaticCopies(a); len(got) != 1 {
		t.Errorf("a second copy on the same day: %v", got)
	}
	a.autoBackup(day.AddDate(0, 0, 1))
	if got := automaticCopies(a); len(got) != 2 {
		t.Errorf("no copy of the changed data on the next day: %v", got)
	}
	a.autoBackup(day.AddDate(0, 0, 2))
	if got := automaticCopies(a); len(got) != 2 {
		t.Errorf("nothing changed, but there is another copy: %v", got)
	}
	if st := a.GetAutoBackup(); !st.Enabled || st.Problem != "" || st.CheckedAt == nil {
		t.Errorf("status: %+v", st)
	}
}

func TestAutoBackup_KeepsSevenAndLeavesTheOthers(t *testing.T) {
	withFreeDisk(t, 100<<30)
	a := newRestoreTestApp(t, "x")
	if err := os.MkdirAll(backupsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(backupsDir(), "pre_import_20260101_101010.zip")
	leftover := filepath.Join(backupsDir(), "auto-123.tmp")
	for _, f := range []string{other, leftover} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	for i := 0; i < 9; i++ {
		setPrompt(t, a, "day "+string(rune('a'+i)))
		a.autoBackup(day.AddDate(0, 0, i))
	}
	got := automaticCopies(a)
	if len(got) != 7 || got[0] != "auto_20261209_090000.zip" || got[6] != "auto_20261203_090000.zip" {
		t.Errorf("copies after nine days: %v", got)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a copy from before a restore was deleted: %v", err)
	}
	if _, err := os.Stat(leftover); err == nil {
		t.Error("the rest of an interrupted copy is still there")
	}
}

func TestAutoBackup_CanBeRestored(t *testing.T) {
	withFreeDisk(t, 100<<30)
	a := newRestoreTestApp(t, "prompt of yesterday")
	a.autoBackup(time.Now())
	names := automaticCopies(a)
	if len(names) != 1 {
		t.Fatalf("copies: %v", names)
	}
	setPrompt(t, a, "prompt of today")
	if err := a.RestoreBackupCopy(names[0], false); err != nil {
		t.Fatalf("RestoreBackupCopy: %v", err)
	}

	// Until the restart no copy mixes the restored files with the old state.
	a.autoBackup(time.Now().AddDate(0, 0, 1))
	if got := automaticCopies(a); len(got) != 1 {
		t.Errorf("a copy was made between the restore and the restart: %v", got)
	}

	config.ResetForTests() // the restart
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Identity.SystemRole != "prompt of yesterday" {
		t.Errorf("after the restart: prompt %q", cfg.Identity.SystemRole)
	}
}

func TestAutoBackup_FullDiskAndSwitchedOff(t *testing.T) {
	withFreeDisk(t, 500<<20)
	a := newRestoreTestApp(t, "x")
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	a.autoBackup(day)
	if got := automaticCopies(a); len(got) != 0 {
		t.Errorf("a copy on a nearly full disk: %v", got)
	}
	if st := a.GetAutoBackup(); st.Problem != autoBackupDiskFull {
		t.Errorf("the person is not told why: %+v", st)
	}

	freeDiskBytes = func(string) (uint64, error) { return 100 << 30, nil }
	if err := a.SetAutoBackup(false); err != nil {
		t.Fatal(err)
	}
	a.autoBackup(day.AddDate(0, 0, 1))
	if got := automaticCopies(a); len(got) != 0 || a.GetAutoBackup().Enabled {
		t.Errorf("switched off, but still copying: %v", got)
	}
	if err := a.SetAutoBackup(true); err != nil {
		t.Fatal(err)
	}
	a.autoBackup(day.AddDate(0, 0, 1))
	if got := automaticCopies(a); len(got) != 1 || a.GetAutoBackup().Problem != "" {
		t.Errorf("switched on again: %v, %+v", got, a.GetAutoBackup())
	}
}
