package backupdata

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The undo copies of a few large folders must not cost the person the backup of
// everything else.
func TestArchive_LeavesOutAnUndoHistoryThatIsTooLarge(t *testing.T) {
	old := maxUndoBytes
	maxUndoBytes = 10
	t.Cleanup(func() { maxUndoBytes = old })

	for undo, want := range map[string]int{"small": 2, "larger than ten bytes": 1} {
		dir := t.TempDir()
		for name, text := range map[string]string{"agent-backups/a.bak": undo, "calendar/events.json": "[]"} {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		data, count, err := Archive(Sources(dir, filepath.Join(dir, "memory"), filepath.Join(dir, "none.yaml"), false, false))
		if err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if count != want || len(zr.File) != want {
			t.Errorf("undo history %q: %d files (%d reported), want %d", undo, len(zr.File), count, want)
		}
	}
}
