// SPDX-License-Identifier: AGPL-3.0-or-later

// Package apierr gives an error a short, stable code next to its text. The
// text is English and written for a log; the code is what a client translates
// into a sentence in the person's language that says what to do (the app does
// so in frontend/lib/core/friendly_error.dart).
package apierr

import (
	"errors"
	"fmt"
)

// Codes a client may rely on. Never rename one: old apps talk to new backends.
const (
	BackupPasswordWrong = "backup_password_wrong"
	BackupPasswordShort = "backup_password_short"
	BackupInvalid       = "backup_invalid"
	BackupTooLarge      = "backup_too_large"
	BackupNotFound      = "backup_not_found"
	BackupOtherComputer = "backup_other_computer" // pictures sealed with another computer's key
	SafetyCopyFailed    = "safety_copy_failed"
	WipeIncomplete      = "wipe_incomplete"

	SyncNotConfigured = "sync_not_configured"
	SyncLoginExpired  = "sync_login_expired"
	SyncDriveFull     = "sync_drive_full"
	SyncOffline       = "sync_offline"
	SyncNoBackup      = "sync_no_backup"
	SyncBusy          = "sync_busy"

	LoginRequiredForTunnel = "login_required_for_tunnel"
	UsernameRequired       = "username_required"
	PasswordRequired       = "password_required"
	PasswordWrong          = "password_wrong"
	PasswordTooShort       = "password_too_short"
	SetupCodeRequired      = "setup_code_required"
	SetupCodeWrong         = "setup_code_wrong"
	AccountExists          = "account_exists"
	AccountNotFound        = "account_not_found"
	LastAdmin              = "last_admin"
	SetupDone              = "setup_done"
	SessionRequired        = "session_required"
	NotAdmin               = "not_admin"
	PortInUse              = "port_in_use"
)

// Error is an error with a code.
type Error struct {
	Code string
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// New wraps err with a code; a nil err stays nil.
func New(code string, err error) error {
	if err == nil {
		return nil
	}
	return &Error{Code: code, Err: err}
}

// Newf is New with a formatted text (%w works).
func Newf(code, format string, args ...any) error {
	return &Error{Code: code, Err: fmt.Errorf(format, args...)}
}

// Code returns the code of the first coded error in err's chain, or "".
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
