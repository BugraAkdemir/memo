package models

import "time"

// BackupCopy is a copy of the person's data that Memo keeps in its own data
// folder (data/backups).
type BackupCopy struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // "before_restore" or "automatic"
	CreatedAt time.Time `json:"created_at"`
	Size      int64     `json:"size"`
}

// AutoBackupStatus is about the daily copies among them.
type AutoBackupStatus struct {
	Enabled bool `json:"enabled"`
	// Problem says why the last one was not made: "disk_full", "too_large" or
	// "failed"; "" when all is well.
	Problem   string     `json:"problem,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

// SyncStatus tells how the Google Drive backup is doing: what runs now, when
// the last backup worked, and what went wrong last.
type SyncStatus struct {
	Op    string `json:"op"`    // "backup", "restore" or "" when nothing runs
	Phase string `json:"phase"` // archiving, encrypting, uploading, pulling, ...

	LastBackupAt   *time.Time `json:"last_backup_at,omitempty"`
	LastBackupSize int64      `json:"last_backup_size,omitempty"`

	// The last failure; cleared by the next success of the same kind.
	LastError     string     `json:"last_error,omitempty"`
	LastErrorCode string     `json:"last_error_code,omitempty"` // see internal/apierr
	LastErrorOp   string     `json:"last_error_op,omitempty"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty"`

	// RestoredAt is set when a restore finished since Memo was started: the
	// restored settings only take effect after a restart.
	RestoredAt *time.Time `json:"restored_at,omitempty"`
}
