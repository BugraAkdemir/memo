package backupdata

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveRejectsFileTooLargeToRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	_, _, err := Archive([]Source{{Entry: "data/models/model.gguf", Path: path}})
	if err == nil || !strings.Contains(err.Error(), "restore size limit") {
		t.Fatalf("expected restore size limit, got %v", err)
	}
}

func TestSessionPicturePathsRemapWindowsAndUnix(t *testing.T) {
	for _, path := range []string{`C:\\Users\\test\\Memo\\data\\images\\one.png`, `/old/data/images/one.png`} {
		blob := []byte(`{"messages":[{"image_path":"` + path + `"}]}`)
		got, err := RestoreContent("sessions/one.json", blob, "/new/data", "/new/data/sessions/one.json")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(got, []byte(filepath.ToSlash(filepath.Join("/new/data", "images", "one.png")))) {
			t.Fatalf("unmapped: %s", got)
		}
	}
}

// The undo copy of a deleted folder may hold links. One of them used to stop
// every export, the daily copy and the copy before a restore.
func TestArchive_LinksInUndoCopiesDoNotStopTheBackup(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "project_1.bak")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "main.go"), []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("main.go", filepath.Join(folder, "link.go")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, count, err := Archive([]Source{{Entry: agentBackupsEntry, Path: dir}}); err != nil || count != 1 {
		t.Errorf("undo copies: %d files, %v; want the one real file", count, err)
	}
	// Anywhere else a link still means that the archive would not be complete.
	if _, _, err := Archive([]Source{{Entry: "sessions/", Path: dir}}); err == nil {
		t.Error("a link among the chats was left out without a word")
	}
}
