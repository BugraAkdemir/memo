package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func deleteArgs(path string) json.RawMessage {
	b, _ := json.Marshal(DeleteFileArgs{Path: path})
	return b
}

func projectDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDeleteFile_FolderButNeverTheProject(t *testing.T) {
	base := projectDir(t)
	if err := os.MkdirAll(filepath.Join(base, "old", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "old", "sub", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{".", "./", "old/..", base} {
		if _, err := DeleteFile(context.Background(), deleteArgs(path), base, nil); err == nil {
			t.Fatalf("delete_file %q deleted the project folder", path)
		}
		if _, err := DeleteFilePreview(deleteArgs(path), base); err == nil {
			t.Errorf("%q is asked about although it cannot work", path)
		}
	}

	var saved string
	if _, err := DeleteFile(context.Background(), deleteArgs("old"), base, func(p string) error { saved = p; return nil }); err != nil {
		t.Fatalf("delete a folder: %v", err)
	}
	if saved != filepath.Join(base, "old") {
		t.Errorf("backup asked for %q", saved)
	}
	if _, err := os.Stat(filepath.Join(base, "old")); !os.IsNotExist(err) {
		t.Errorf("the folder is still there: %v", err)
	}
}

// A folder that undo could not bring back is refused after the yes, so the
// question must not be asked.
func TestDeleteFilePreview_RefusesWhatCannotBeKept(t *testing.T) {
	base := projectDir(t)
	big := filepath.Join(base, "big")
	if err := os.Mkdir(big, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= FolderBackupMaxFiles; i++ {
		if err := os.WriteFile(filepath.Join(big, fmt.Sprint(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := DeleteFilePreview(deleteArgs("big"), base); err == nil || !strings.Contains(err.Error(), "run_command") {
		t.Errorf("err = %v, want the reason and another way", err)
	}
}
