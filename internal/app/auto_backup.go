// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"memo/internal/backupdata"
	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"memo/internal/models"
	"memo/internal/updater"
)

// Once a day Memo copies the person's data into data/backups, next to the
// copies it makes before a restore, and keeps the last seven. It holds what an
// export without models holds. It is meant for a broken database, a wrong
// click, a bad update; it does not survive a broken disk, which is what the
// exported file and the Drive backup are for.
const (
	autoBackupPrefix = "auto_"
	autoBackupKeep   = 7
	// The first look comes once the start is over, the next ones often enough
	// that a computer that is on for an hour a day still gets its copy.
	autoBackupFirstLook = 5 * time.Minute
	autoBackupLookEvery = 30 * time.Minute
	// What has to stay free on the disk after a copy.
	autoBackupMinFree = 1 << 30
)

const (
	autoBackupDiskFull = "disk_full"
	autoBackupTooLarge = "too_large"
	autoBackupFailed   = "failed"
)

// freeDiskBytes is replaced by tests.
var freeDiskBytes = updater.FreeBytes

// autoBackupState is what one look tells the next (data/backups/auto.json).
type autoBackupState struct {
	Day         string    `json:"day"` // local date of the last look
	CheckedAt   time.Time `json:"checked_at"`
	Fingerprint string    `json:"fingerprint"` // of the data in the last copy
	Problem     string    `json:"problem,omitempty"`
}

func autoBackupStatePath() string { return filepath.Join(backupsDir(), "auto.json") }

func loadAutoBackupState() autoBackupState {
	var st autoBackupState
	data, err := os.ReadFile(autoBackupStatePath())
	if err == nil {
		err = json.Unmarshal(data, &st)
	}
	if err != nil {
		return autoBackupState{} // none yet, or unreadable: look again
	}
	return st
}

func (st autoBackupState) save() {
	data, err := json.MarshalIndent(st, "", "  ")
	if err == nil {
		err = fileutil.AtomicWrite(autoBackupStatePath(), data, 0600)
	}
	if err != nil {
		logx.Printf("backup: automatic copy: state: %v", err)
	}
}

// GetAutoBackup reports whether the daily copy is on and how the last look went.
func (a *App) GetAutoBackup() models.AutoBackupStatus {
	a.cfgMu.RLock()
	status := models.AutoBackupStatus{Enabled: a.cfg != nil && !a.cfg.Backup.AutoOff}
	a.cfgMu.RUnlock()
	if st := loadAutoBackupState(); !st.CheckedAt.IsZero() {
		status.Problem = st.Problem
		status.CheckedAt = &st.CheckedAt
	}
	return status
}

// SetAutoBackup switches the daily copy on or off. Copies that exist stay.
func (a *App) SetAutoBackup(enabled bool) error {
	return a.updateConfig(func(cfg *config.AppConfig) { cfg.Backup.AutoOff = !enabled })
}

// runAutoBackups makes the daily copies until ctx ends.
func (a *App) runAutoBackups(ctx context.Context) {
	timer := time.NewTimer(autoBackupFirstLook)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			a.autoBackup(time.Now())
			timer.Reset(autoBackupLookEvery)
		}
	}
}

// autoBackup makes today's copy when there is none yet, the data changed since
// the last one and the disk has room. A failure is written down for the Backup
// page and tried again tomorrow.
func (a *App) autoBackup(now time.Time) {
	if !a.GetAutoBackup().Enabled || !a.backupMu.TryLock() {
		return // switched off, or a restore or wipe is running
	}
	defer a.backupMu.Unlock()
	// After a restore or a wipe the files on disk and what runs in memory are
	// two different things until the restart.
	if fileutil.Held(config.ConfigFilePath()) {
		return
	}
	st := loadAutoBackupState()
	day := now.Format("2006-01-02")
	if st.Day == day {
		return
	}
	if err := os.MkdirAll(backupsDir(), 0755); err != nil {
		logx.Printf("backup: automatic copy: %v", err)
		return
	}
	fingerprint, err := a.makeAutoBackup(now, st.Fingerprint)
	st.Day, st.CheckedAt, st.Problem = day, now, ""
	switch {
	case err == nil:
		st.Fingerprint = fingerprint
	case errors.Is(err, errAutoBackupDiskFull):
		st.Problem = autoBackupDiskFull
	case errors.Is(err, backupdata.ErrTooLarge):
		st.Problem = autoBackupTooLarge
	default:
		st.Problem = autoBackupFailed
	}
	if err != nil {
		logx.Printf("backup: no automatic copy today: %v", err)
	}
	st.save()
}

var errAutoBackupDiskFull = errors.New("the disk is nearly full")

// makeAutoBackup writes one copy, unless the data is still what last stands
// for, and returns what the data stands for now.
func (a *App) makeAutoBackup(now time.Time, last string) (string, error) {
	sources, err := a.exportSources(false)
	if err != nil {
		return "", err
	}
	fingerprint, size, err := backupdata.Fingerprint(sources, config.DataDir())
	if err != nil {
		return "", err
	}
	dir := backupsDir()
	if fingerprint == last && len(autoBackupFiles(dir)) > 0 {
		return fingerprint, nil
	}
	if free, err := freeDiskBytes(dir); err == nil && free < uint64(size)+autoBackupMinFree {
		return "", errAutoBackupDiskFull
	}

	// Written straight to a file: this runs unasked on small computers, where
	// the archive in memory would be felt. What a crash left behind goes first.
	leftovers, _ := filepath.Glob(filepath.Join(dir, "auto-*.tmp"))
	for _, f := range leftovers {
		os.Remove(f)
	}
	tmp, err := os.CreateTemp(dir, "auto-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // gone already when the rename below worked
	_, err = backupdata.ArchiveImagesTo(tmp, sources, config.DataDir(), false)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, autoBackupPrefix+now.Format(importBackupTime)+importBackupSuffix)
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("automatic copy: %w", err)
	}
	logx.Printf("backup: automatic copy saved → %s", path)

	files := autoBackupFiles(dir)
	for _, old := range files[:max(0, len(files)-autoBackupKeep)] {
		if err := os.Remove(old); err != nil {
			logx.Printf("backup: old automatic copy: %v", err)
		}
	}
	return fingerprint, nil
}

// autoBackupFiles lists the automatic copies, oldest first (the time in the
// name sorts).
func autoBackupFiles(dir string) []string {
	files, _ := filepath.Glob(filepath.Join(dir, autoBackupPrefix+"*"+importBackupSuffix))
	return files // Glob returns them sorted
}
