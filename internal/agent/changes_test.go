package agent

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// turnEdit is agentEdit for a certain turn of chat "a" in a project.
func turnEdit(t *testing.T, bm *BackupManager, turn, project, name, text string) *BackupScope {
	t.Helper()
	path := filepath.Join(project, name)
	scope := bm.Begin("a", turn, "write_file", project)
	if err := scope.Create(path); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if text == "" {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	} else {
		writeFile(t, path, text)
	}
	scope.Finish()
	return scope
}

func TestTurnDiffsAndUndo(t *testing.T) {
	dir := t.TempDir()
	bm := NewBackupManager(t.TempDir())
	writeFile(t, filepath.Join(dir, "a.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(dir, "gone.txt"), "x\ny\n")
	writeFile(t, filepath.Join(dir, "later.txt"), "old\n")

	turnEdit(t, bm, "t1", dir, "a.txt", "one\n2\n")
	turnEdit(t, bm, "t1", dir, "a.txt", "one\n2\nthree\n") // the same file again
	turnEdit(t, bm, "t1", dir, "new.txt", "hello\n")
	turnEdit(t, bm, "t1", dir, "gone.txt", "")
	turnEdit(t, bm, "t1", dir, "later.txt", "mine\n")
	turnEdit(t, bm, "t2", dir, "later.txt", "next turn\n")

	diffs, err := bm.TurnDiffs("a", "t1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]FileDiff{}
	for _, d := range diffs {
		got[d.Name] = d
	}
	if len(got) != 4 {
		t.Fatalf("files = %+v, want 4", diffs)
	}
	if d := got["a.txt"]; d.Action != ActionModify || d.Added != 2 || d.Removed != 1 || !strings.Contains(d.Diff, "-two") || !strings.Contains(d.Diff, "+three") {
		t.Errorf("a.txt = %+v, want both edits as one change", d)
	}
	if d := got["new.txt"]; d.Action != ActionCreate || d.Added != 1 || d.Removed != 0 {
		t.Errorf("new.txt = %+v", d)
	}
	if d := got["gone.txt"]; d.Action != ActionDelete || d.Removed != 2 {
		t.Errorf("gone.txt = %+v", d)
	}
	// The next turn changed it; what this turn left is in that turn's backup.
	if d := got["later.txt"]; !d.ChangedSince || !strings.Contains(d.Diff, "+mine") || strings.Contains(d.Diff, "next turn") {
		t.Errorf("later.txt = %+v, want this turn's change only", d)
	}

	if _, err := bm.TurnDiffs("b", "t1"); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("another chat sees the turn: %v", err)
	}

	done, err := bm.UndoTurn("a", "t1", "new.txt")
	if err != nil || !slices.Equal(done.Restored, []string{"new.txt"}) {
		t.Fatalf("undo of one file = %+v, %v", done, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("new.txt is still there: %v", err)
	}

	done, err = bm.UndoTurn("a", "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(done.Restored)
	if !slices.Equal(done.Restored, []string{"a.txt", "gone.txt"}) || !slices.Equal(done.Kept, []string{"later.txt"}) {
		t.Errorf("undo = %+v", done)
	}
	wantFile(t, filepath.Join(dir, "a.txt"), "one\ntwo\n")
	wantFile(t, filepath.Join(dir, "gone.txt"), "x\ny\n")
	wantFile(t, filepath.Join(dir, "later.txt"), "next turn\n")

	// The later turn is untouched and can still be taken back.
	if done, err := bm.UndoTurn("a", "t2", ""); err != nil || len(done.Restored) != 1 {
		t.Fatalf("undo of the later turn = %+v, %v", done, err)
	}
	wantFile(t, filepath.Join(dir, "later.txt"), "mine\n")
}

func TestUndoTurn_FolderWithAnEditedFile(t *testing.T) {
	dir := t.TempDir()
	bm := NewBackupManager(t.TempDir())
	if err := os.Mkdir(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join("pkg", "a.txt")
	writeFile(t, filepath.Join(dir, file), "first")
	turnEdit(t, bm, "t1", dir, file, "second")
	turnEdit(t, bm, "t1", dir, "pkg", "")

	if done, err := bm.UndoTurn("a", "t1", ""); err != nil || len(done.Kept) != 0 {
		t.Fatalf("undo = %+v, %v", done, err)
	}
	wantFile(t, filepath.Join(dir, file), "first")
}

func TestReportChanges(t *testing.T) {
	dir := t.TempDir()
	bm := NewBackupManager(t.TempDir())
	writeFile(t, filepath.Join(dir, "a.txt"), "one\n")
	p := &Pipeline{backup: bm, sessionID: "a", turnID: "t1"}
	var sent []AgentEvent
	report := func(name, text string) {
		p.reportChanges(turnEdit(t, bm, "t1", dir, name, text), func(ev AgentEvent) { sent = append(sent, ev) })
	}

	report("a.txt", "one\n") // nothing changed: nothing to say
	if len(sent) != 0 {
		t.Fatalf("events = %+v, want none", sent)
	}
	report("a.txt", "one\ntwo\n")
	report("b.txt", "x\n")
	last := sent[len(sent)-1]
	if last.Type != EventFileChanges || last.TurnID != "t1" || len(last.Files) != 2 || last.Files[0].Name != "a.txt" || last.Files[0].Added != 1 {
		t.Fatalf("last event = %+v", last)
	}
	if len(sent[0].Files) != 1 {
		t.Errorf("an earlier event changed afterwards: %+v", sent[0])
	}
	report("a.txt", "one\n") // back to how it was
	if last := sent[len(sent)-1]; len(last.Files) != 1 || last.Files[0].Name != "b.txt" {
		t.Errorf("after going back: %+v", last.Files)
	}

	// A run without a chat has nobody to show the list to.
	n := len(sent)
	p = &Pipeline{backup: bm, turnID: "t1"}
	report("a.txt", "three\n")
	if len(sent) != n {
		t.Error("a run without a chat reported changes")
	}
}
