package cloudsync

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"

	"memo/internal/apierr"
	"memo/internal/backupdata"
)

// TestStatus_RemembersAFailedBackup: a failed backup was only ever written to
// the log, so people believed in backups that did not exist.
func TestStatus_RemembersAFailedBackup(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	configFile := filepath.Join(root, "config", "config.yaml")
	writeBackupFixture(t, filepath.Join(dataDir, "sessions", "one.json"), []byte("{}"))
	m := &Manager{ctx: context.Background(), persistDir: filepath.Join(dataDir, "memory"), passphrase: "secret", drive: &driveClient{}}
	m.SetBackupPaths(dataDir, configFile)

	if m.runPipeline() { // nobody is signed in to Drive
		t.Fatal("a backup without a Google login reported success")
	}
	s := m.Status()
	if s.Op != "" || s.LastErrorOp != "backup" || s.LastErrorCode != apierr.SyncLoginExpired || s.LastErrorAt == nil {
		t.Fatalf("status after the failure: %+v", s)
	}

	// Still known after a restart, and gone after the next success.
	next := &Manager{}
	next.SetBackupPaths(dataDir, configFile)
	if got := next.Status(); got.LastErrorCode != apierr.SyncLoginExpired {
		t.Fatalf("status after a restart: %+v", got)
	}
	next.begin(opBackup)
	next.succeed(opBackup, 1234)
	if got := next.Status(); got.LastError != "" || got.LastErrorAt != nil || got.LastBackupAt == nil || got.LastBackupSize != 1234 {
		t.Fatalf("status after a success: %+v", got)
	}
	// A failed restore does not take the last good backup away.
	next.fail(opRestore, errors.New("download failed"))
	if got := next.Status(); got.LastBackupAt == nil || got.LastErrorOp != "restore" {
		t.Fatalf("status after a failed restore: %+v", got)
	}
}

func TestErrorCode(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"too large", fmt.Errorf("archive failed: %w", fmt.Errorf("%w: memory.db", backupdata.ErrTooLarge)), apierr.BackupTooLarge},
		{"login expired", &oauth2.RetrieveError{Response: &http.Response{Status: "400 Bad Request"}}, apierr.SyncLoginExpired},
		{"unauthorized", &googleapi.Error{Code: 401}, apierr.SyncLoginExpired},
		{"drive full", &googleapi.Error{Code: 403, Errors: []googleapi.ErrorItem{{Reason: "storageQuotaExceeded"}}}, apierr.SyncDriveFull},
		{"no network", &url.Error{Op: "Get", URL: "https://www.googleapis.com", Err: errors.New("no route to host")}, apierr.SyncOffline},
		{"something else", errors.New("disk on fire"), ""},
	} {
		if got := errorCode(fmt.Errorf("upload failed: %w", c.err)); got != c.want {
			t.Errorf("%s: code %q, want %q", c.name, got, c.want)
		}
	}
}

// TestRestoreZip_StopsWhenTheSafetyCopyFails: BeforeRestore learns what will be
// replaced and can call the restore off before anything is touched.
func TestRestoreZip_StopsWhenTheSafetyCopyFails(t *testing.T) {
	dataDir := t.TempDir()
	chat := filepath.Join(dataDir, "sessions", "one.json")
	writeBackupFixture(t, chat, []byte("newer chat"))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("sessions/one.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	stop := errors.New("no space for a copy")
	var files []string
	m := &Manager{dataDir: dataDir, persistDir: filepath.Join(dataDir, "memory")}
	m.BeforeRestore = func(f []string) error { files = f; return stop }
	if err := m.restoreZip(buf.Bytes()); !errors.Is(err, stop) {
		t.Fatalf("restoreZip = %v, want the refusal", err)
	}
	if len(files) != 1 || files[0] != chat {
		t.Errorf("told about %v, want %s", files, chat)
	}
	if got, _ := os.ReadFile(chat); string(got) != "newer chat" {
		t.Errorf("the chat was replaced anyway: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(dataDir, "sessions", ".restore-*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}
