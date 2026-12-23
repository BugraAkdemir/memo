package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// agentEdit does what a file tool does: back up, write, finish. Empty text
// deletes the path.
func agentEdit(t *testing.T, bm *BackupManager, chat, path, text string) {
	t.Helper()
	scope := bm.Begin(chat, "turn", "write_file", filepath.Dir(path))
	if err := scope.Create(path); err != nil {
		t.Fatalf("backup: %v", err)
	}
	var err error
	if text == "" {
		err = os.RemoveAll(path)
	} else {
		err = os.WriteFile(path, []byte(text), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	scope.Finish()
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

func TestUndo_RestoresAndNamesTheFile(t *testing.T) {
	dir := t.TempDir()
	bm := NewBackupManager(t.TempDir())
	path := filepath.Join(dir, "run.sh")
	writeFile(t, path, "original")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	agentEdit(t, bm, "a", path, "modified")

	info, err := bm.PeekUndo("a")
	if err != nil || info.Name != "run.sh" || info.Action != ActionModify || info.ChangedSince {
		t.Fatalf("PeekUndo = %+v, %v", info, err)
	}
	if _, err := bm.Undo("a", info.ID, false); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	wantFile(t, path, "original")
	if _, err := bm.Undo("a", "", false); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("second undo = %v, want ErrNothingToUndo", err)
	}

	// A deleted file comes back with its permission bits.
	agentEdit(t, bm, "a", path, "")
	info, err = bm.Undo("a", "", false)
	if err != nil || info.Action != ActionDelete {
		t.Fatalf("undo of a delete = %+v, %v", info, err)
	}
	wantFile(t, path, "original")
	if st, err := os.Stat(path); err != nil || st.Mode().Perm()&0o100 == 0 && os.PathSeparator == '/' {
		t.Errorf("mode after undo: %v, %v", st, err)
	}

	// A created file goes away again.
	created := filepath.Join(dir, "new.txt")
	agentEdit(t, bm, "a", created, "hello")
	if _, err := bm.Undo("a", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Errorf("the created file is still there: %v", err)
	}
}

func TestUndo_IsPerChat(t *testing.T) {
	dir := t.TempDir()
	bm := NewBackupManager(t.TempDir())
	first, second := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	writeFile(t, first, "a0")
	writeFile(t, second, "b0")
	agentEdit(t, bm, "chat-a", first, "a1")
	agentEdit(t, bm, "chat-b", second, "b1")
	agentEdit(t, bm, "", second, "b2") // a sub-agent

	info, err := bm.Undo("chat-a", "", false)
	if err != nil || info.Name != "a.txt" {
		t.Fatalf("undo in chat-a = %+v, %v", info, err)
	}
	wantFile(t, first, "a0")
	wantFile(t, second, "b2")
	if _, err := bm.PeekUndo("chat-c"); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("a chat that changed nothing offers an undo: %v", err)
	}
	// Somebody else changed chat-b's file after it.
	if _, err := bm.Undo("chat-b", "", false); !errors.Is(err, ErrUndoChanged) {
		t.Errorf("undo in chat-b = %v, want ErrUndoChanged", err)
	}
	wantFile(t, second, "b2")
}

func TestUndo_NeverOverwritesLaterWork(t *testing.T) {
	dir := t.TempDir()
	bm := NewBackupManager(t.TempDir())
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, "original")
	agentEdit(t, bm, "a", path, "agent")
	writeFile(t, path, "agent and an hour of my own work")

	info, err := bm.Undo("a", "", false)
	if !errors.Is(err, ErrUndoChanged) || !info.ChangedSince || info.Name != "a.txt" {
		t.Fatalf("undo over a changed file = %+v, %v", info, err)
	}
	wantFile(t, path, "agent and an hour of my own work")

	info, err = bm.Undo("a", info.ID, true)
	if err != nil {
		t.Fatalf("keep both: %v", err)
	}
	wantFile(t, path, "agent and an hour of my own work")
	wantFile(t, info.KeptAs, "original")
	if filepath.Dir(info.KeptAs) != dir {
		t.Errorf("kept as %s, want it next to the file", info.KeptAs)
	}

	// A created file the person filled in stays.
	created := filepath.Join(dir, "new.txt")
	agentEdit(t, bm, "a", created, "template")
	writeFile(t, created, "filled in")
	if _, err := bm.Undo("a", "", false); !errors.Is(err, ErrUndoChanged) {
		t.Fatalf("err = %v, want ErrUndoChanged", err)
	}
	if _, err := bm.Undo("a", "", true); err != nil {
		t.Fatal(err)
	}
	wantFile(t, created, "filled in")
}

func TestUndo_StepsBackThroughOneFile(t *testing.T) {
	bm := NewBackupManager(t.TempDir())
	path := filepath.Join(t.TempDir(), "a.txt")
	writeFile(t, path, "0")
	agentEdit(t, bm, "a", path, "1")
	agentEdit(t, bm, "a", path, "2")
	for _, want := range []string{"1", "0"} {
		if _, err := bm.Undo("a", "", false); err != nil {
			t.Fatal(err)
		}
		wantFile(t, path, want)
	}
}

func TestUndo_ConfirmedChangeMustStillBeTheLatest(t *testing.T) {
	bm := NewBackupManager(t.TempDir())
	path := filepath.Join(t.TempDir(), "a.txt")
	writeFile(t, path, "0")
	agentEdit(t, bm, "a", path, "1")
	seen, _ := bm.PeekUndo("a")
	agentEdit(t, bm, "a", path, "2")
	if _, err := bm.Undo("a", seen.ID, false); !errors.Is(err, ErrUndoStale) {
		t.Errorf("err = %v, want ErrUndoStale", err)
	}
	wantFile(t, path, "2")
}

func TestBackup_FailedToolLeavesNothingToUndo(t *testing.T) {
	bm := NewBackupManager(t.TempDir())
	path := filepath.Join(t.TempDir(), "a.txt")
	writeFile(t, path, "0")
	scope := bm.Begin("a", "", "edit_file", filepath.Dir(path))
	if err := scope.Create(path); err != nil {
		t.Fatal(err)
	}
	scope.Finish() // the tool changed nothing
	if _, err := bm.PeekUndo("a"); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("err = %v, want ErrNothingToUndo", err)
	}
}

func TestUndo_DeletedFolderComesBack(t *testing.T) {
	bm := NewBackupManager(t.TempDir())
	folder := filepath.Join(t.TempDir(), "pkg")
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(folder, "sub", "a.txt"), "inside")
	agentEdit(t, bm, "a", folder, "")
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Fatal("the folder was not deleted")
	}
	if _, err := bm.Undo("a", "", false); err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(folder, "sub", "a.txt"), "inside")
}

// History written before 5.3 knows neither the chat nor the state it left.
func TestUndo_OldHistoryAsksFirst(t *testing.T) {
	data, dir := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, "now")
	backups := filepath.Join(data, "agent-backups")
	if err := os.MkdirAll(backups, 0o755); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(backups, "a.bak")
	writeFile(t, saved, "then")
	raw, _ := json.Marshal([]map[string]string{{"id": "1", "action": "modify", "file_path": path, "backup_path": saved, "timestamp": "2026-10-01T10:00:00Z"}})
	writeFile(t, filepath.Join(backups, "history.json"), string(raw))

	bm := NewBackupManager(data)
	if _, err := bm.Undo("any-chat", "", false); !errors.Is(err, ErrUndoChanged) {
		t.Fatalf("err = %v, want ErrUndoChanged", err)
	}
	info, err := bm.Undo("any-chat", "", true)
	if err != nil {
		t.Fatal(err)
	}
	wantFile(t, path, "now")
	wantFile(t, info.KeptAs, "then")
}

func TestBackupManager_MaxBackups(t *testing.T) {
	bm := NewBackupManager(t.TempDir())
	bm.maxEntries = 2
	path := filepath.Join(t.TempDir(), "test.txt")
	writeFile(t, path, "0")
	for _, text := range []string{"1", "2", "3", "4"} {
		agentEdit(t, bm, "a", path, text)
	}
	bm.mu.Lock()
	n := len(bm.history)
	bm.mu.Unlock()
	if n != 2 {
		t.Errorf("expected history length to be 2, got %d", n)
	}
}
