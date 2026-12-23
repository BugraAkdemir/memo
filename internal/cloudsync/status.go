package cloudsync

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"

	"memo/internal/apierr"
	"memo/internal/backupdata"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"memo/internal/models"
)

const (
	opBackup  = "backup"
	opRestore = "restore"

	// statusFileName keeps the last success and failure across restarts. It
	// belongs to this computer and is not part of a backup.
	statusFileName = "sync_status.json"
)

// Status returns what the pipeline does now and how the last runs ended.
func (m *Manager) Status() models.SyncStatus {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	return m.status
}

// loadStatus picks up the last success and failure from the data directory.
func (m *Manager) loadStatus(dataDir string) {
	data, err := os.ReadFile(filepath.Join(dataDir, statusFileName))
	if err != nil {
		return
	}
	var s models.SyncStatus
	if err := json.Unmarshal(data, &s); err != nil {
		logx.Printf("cloudsync: %s is unreadable: %v", statusFileName, err)
		return
	}
	s.Op, s.Phase, s.RestoredAt = "", "", nil // true only for the run that wrote them
	m.statusMu.Lock()
	m.status = s
	m.statusMu.Unlock()
}

// saveStatusLocked writes the status file. Callers hold statusMu.
func (m *Manager) saveStatusLocked(dataDir string) {
	if dataDir == "" {
		return
	}
	data, err := json.MarshalIndent(m.status, "", "  ")
	if err != nil {
		return
	}
	if err := fileutil.AtomicWrite(filepath.Join(dataDir, statusFileName), data, 0600); err != nil {
		logx.Printf("cloudsync: save status: %v", err)
	}
}

func (m *Manager) begin(op string) {
	m.statusMu.Lock()
	m.status.Op, m.status.Phase = op, ""
	m.statusMu.Unlock()
}

// idle clears a run that ended without reporting (a panic), so the app does
// not show it as running forever.
func (m *Manager) idle() {
	m.statusMu.Lock()
	m.status.Op, m.status.Phase = "", ""
	m.statusMu.Unlock()
}

func (m *Manager) setPhase(phase string) {
	logx.Printf("cloudsync: %s", phase)
	m.statusMu.Lock()
	m.status.Phase = phase
	m.statusMu.Unlock()
}

// succeed ends op; size is the uploaded size of a backup.
func (m *Manager) succeed(op string, size int64) {
	dataDir := m.statusDir()
	now := time.Now()
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	m.status.Op, m.status.Phase = "", ""
	if op == opBackup {
		m.status.LastBackupAt, m.status.LastBackupSize = &now, size
	} else {
		m.status.RestoredAt = &now
	}
	if m.status.LastErrorOp == op {
		m.status.LastError, m.status.LastErrorCode = "", ""
		m.status.LastErrorOp, m.status.LastErrorAt = "", nil
	}
	m.saveStatusLocked(dataDir)
}

// fail ends op with an error the person will be shown.
func (m *Manager) fail(op string, err error) {
	logx.Printf("cloudsync ERROR: %s: %v", op, err)
	dataDir := m.statusDir()
	now := time.Now()
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	m.status.Op, m.status.Phase = "", ""
	m.status.LastError, m.status.LastErrorCode = err.Error(), errorCode(err)
	m.status.LastErrorOp, m.status.LastErrorAt = op, &now
	m.saveStatusLocked(dataDir)
}

func (m *Manager) statusDir() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dataDir
}

// errorCode sorts a failure into the few cases a person can do something
// about; "" when it is none of them.
func errorCode(err error) string {
	if code := apierr.Code(err); code != "" {
		return code
	}
	if errors.Is(err, backupdata.ErrTooLarge) {
		return apierr.BackupTooLarge
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		return apierr.SyncLoginExpired
	}
	var api *googleapi.Error
	if errors.As(err, &api) {
		for _, item := range api.Errors {
			if strings.Contains(strings.ToLower(item.Reason), "storagequota") {
				return apierr.SyncDriveFull
			}
		}
		if api.Code == 401 {
			return apierr.SyncLoginExpired
		}
		return ""
	}
	var netErr net.Error
	var urlErr *url.Error
	if errors.As(err, &netErr) || errors.As(err, &urlErr) {
		return apierr.SyncOffline
	}
	return ""
}
