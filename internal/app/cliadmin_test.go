package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"memo/internal/config"
)

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no CLI wrapper concept on windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	localBin := filepath.Join(home, ".local", "bin")
	memoBin := filepath.Join(home, ".memo", "bin")
	if err := os.MkdirAll(localBin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(memoBin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localBin, "memo"), []byte("wrapper"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memoBin, "memo"), []byte("binary"), 0755); err != nil {
		t.Fatal(err)
	}

	a := &App{}
	if err := a.RemoveCLI(); err != nil {
		t.Fatalf("RemoveCLI() error = %v", err)
	}

	if _, err := os.Stat(filepath.Join(localBin, "memo")); !os.IsNotExist(err) {
		t.Errorf("~/.local/bin/memo should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(memoBin, "memo")); !os.IsNotExist(err) {
		t.Errorf("~/.memo/bin/memo should be removed, stat err = %v", err)
	}
}

func TestRemoveCLI_MissingFilesIsNotError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no CLI wrapper concept on windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	a := &App{}
	if err := a.RemoveCLI(); err != nil {
		t.Fatalf("RemoveCLI() on a clean home should not error, got %v", err)
	}
}

func TestReinstallCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no CLI wrapper concept on windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	a := &App{}
	if err := a.ReinstallCLI(); err != nil {
		t.Fatalf("ReinstallCLI() error = %v", err)
	}

	targetBinary := filepath.Join(home, ".memo", "bin", "memo")
	info, err := os.Stat(targetBinary)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", targetBinary, err)
	}
	if info.Size() == 0 {
		t.Error("copied binary is empty")
	}

	wrapperPath := filepath.Join(home, ".local", "bin", "memo")
	wrapperInfo, err := os.Lstat(wrapperPath)
	if err != nil {
		t.Fatalf("expected wrapper at %s: %v", wrapperPath, err)
	}
	if wrapperInfo.Mode()&os.ModeSymlink != 0 {
		t.Error("wrapper should be a regular file, not a symlink")
	}

	content, err := os.ReadFile(wrapperPath)
	if err != nil {
		t.Fatal(err)
	}
	wantDataDir := filepath.Join(home, ".memo", "data")
	if !strings.Contains(string(content), wantDataDir) {
		t.Errorf("wrapper missing MEMO_DATA_DIR=%s, got:\n%s", wantDataDir, content)
	}
	if !strings.Contains(string(content), targetBinary) {
		t.Errorf("wrapper missing exec target %s, got:\n%s", targetBinary, content)
	}
}

// TestReinstallCLI_ReplacesStaleSymlink reproduces the exact corruption bug:
// a pre-existing plain symlink at ~/.local/bin/memo (from before the wrapper
// approach) must be replaced with an independent regular file, not written
// through into whatever it points at.
func TestReinstallCLI_ReplacesStaleSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no CLI wrapper concept on windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	memoBin := filepath.Join(home, ".memo", "bin")
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(memoBin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(localBin, 0755); err != nil {
		t.Fatal(err)
	}
	oldReal := filepath.Join(memoBin, "memo")
	if err := os.WriteFile(oldReal, []byte("old real binary content"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(oldReal, filepath.Join(localBin, "memo")); err != nil {
		t.Fatal(err)
	}

	a := &App{}
	if err := a.ReinstallCLI(); err != nil {
		t.Fatalf("ReinstallCLI() error = %v", err)
	}

	info, err := os.Lstat(filepath.Join(localBin, "memo"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Error("stale symlink should have been replaced with a regular file")
	}

	realContent, err := os.ReadFile(oldReal)
	if err != nil {
		t.Fatal(err)
	}
	if string(realContent) == "old real binary content" {
		t.Error("real binary at ~/.memo/bin/memo should have been overwritten with the freshly copied binary, not left untouched by a corrupting write-through")
	}
}

func TestPreserveMemoryDir(t *testing.T) {
	dataDir := t.TempDir()
	memoryDir := filepath.Join(dataDir, "memory")
	if err := os.MkdirAll(memoryDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memoryDir, "memory.db"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)

	backupDir, err := preserveMemoryDir(dataDir)
	if err != nil {
		t.Fatalf("preserveMemoryDir() error = %v", err)
	}
	if filepath.Dir(backupDir) != home || !strings.HasPrefix(filepath.Base(backupDir), "memo-memory-backup-") {
		t.Fatalf("backup went to %q, want a dated folder in the home folder", backupDir)
	}

	if _, err := os.Stat(memoryDir); !os.IsNotExist(err) {
		t.Errorf("original memory dir should be gone, stat err = %v", err)
	}
	backupFile := filepath.Join(backupDir, "memory.db")
	if content, err := os.ReadFile(backupFile); err != nil {
		t.Fatalf("expected backup at %s: %v", backupFile, err)
	} else if string(content) != "data" {
		t.Errorf("backup content = %q, want %q", content, "data")
	}
}

func TestPreserveMemoryDir_NoMemoryDirIsNotError(t *testing.T) {
	dataDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)

	if dir, err := preserveMemoryDir(dataDir); err != nil || dir != "" {
		t.Fatalf("preserveMemoryDir() with no memory dir = %q, %v, want nothing", dir, err)
	}
}

func TestPreserveMemoryDir_NeverTouchesAnEarlierBackup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	seen := map[string]bool{}
	for _, body := range []string{"first", "second"} {
		dataDir := t.TempDir()
		writeTestFile(t, filepath.Join(dataDir, "memory", "memory.db"), body)
		dir, err := preserveMemoryDir(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if seen[dir] {
			t.Fatalf("both backups went to %s", dir)
		}
		seen[dir] = true
	}
	if len(seen) != 2 {
		t.Fatalf("backups = %v, want two folders", seen)
	}
	for dir := range seen {
		if _, err := os.Stat(filepath.Join(dir, "memory.db")); err != nil {
			t.Errorf("%s lost its memory: %v", dir, err)
		}
	}
}

func TestCopyDirChecked(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	writeTestFile(t, filepath.Join(src, "memory.db"), "data")
	writeTestFile(t, filepath.Join(src, "notes", "a.md"), "note")
	if err := copyDirChecked(src, dst); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"memory.db": "data", filepath.Join("notes", "a.md"): "note"} {
		if got, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(src, "memory.db")); err != nil {
		t.Errorf("the original must stay until the copy is checked: %v", err)
	}
}

// "Keep memory" is on and the home folder takes no new file: the uninstall has to
// stop before it deletes anything.
func TestUninstallMemo_DeletesNothingWhenTheMemoryCannotBeSaved(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that refuses writes")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	dataDir := filepath.Join(home, ".memo", "data")
	t.Setenv("MEMO_DATA_DIR", dataDir)
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	memoryDB := filepath.Join(dataDir, "memory", "memory.db")
	chat := filepath.Join(dataDir, "sessions", "chat.json")
	writeTestFile(t, memoryDB, "data")
	writeTestFile(t, chat, "{}")

	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o700) })

	a := &App{}
	backup, err := a.UninstallMemo(true)
	var worded *WordedError
	if !errors.As(err, &worded) || worded.ErrorCode() != "uninstall_backup_failed" || backup != "" {
		t.Fatalf("UninstallMemo() = %q, %v, want the sentence about the backup", backup, err)
	}
	for _, f := range []string{memoryDB, chat} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s is gone although the uninstall stopped: %v", f, err)
		}
	}
}

func TestUninstallMemo_KeepsTheMemoryAndSaysWhere(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("removes the ProgramData folders and starts the Setup uninstaller there")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	dataDir := filepath.Join(home, ".memo", "data")
	t.Setenv("MEMO_DATA_DIR", dataDir)
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	writeTestFile(t, filepath.Join(dataDir, "memory", "memory.db"), "data")
	writeTestFile(t, filepath.Join(home, "Applications", "Memo.app", "Contents", "MacOS", "memo-launcher"), "#!/bin/bash")
	otherApp := filepath.Join(home, "Applications", "Memo AI.app", "Contents", "MacOS", "Other")
	writeTestFile(t, otherApp, "not ours")

	a := &App{}
	backup, err := a.UninstallMemo(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "Applications", "Memo.app")); !os.IsNotExist(err) {
		t.Errorf("the starter on a Mac should be gone, stat err = %v", err)
	}
	if _, err := os.Stat(otherApp); err != nil {
		t.Errorf("another program was removed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(backup, "memory.db")); err != nil || string(got) != "data" {
		t.Errorf("backup in %q = %q, %v", backup, got, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".memo")); !os.IsNotExist(err) {
		t.Errorf("~/.memo should be gone, stat err = %v", err)
	}
}
