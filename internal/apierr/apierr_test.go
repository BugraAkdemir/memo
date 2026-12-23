// SPDX-License-Identifier: AGPL-3.0-or-later

package apierr

import (
	"errors"
	"fmt"
	"testing"
)

func TestCodeSurvivesWrapping(t *testing.T) {
	cause := errors.New("cipher: message authentication failed")
	err := fmt.Errorf("import: %w", Newf(BackupPasswordWrong, "wrong password: %w", cause))
	if got := Code(err); got != BackupPasswordWrong {
		t.Errorf("Code = %q, want %q", got, BackupPasswordWrong)
	}
	if !errors.Is(err, cause) {
		t.Error("the cause is lost")
	}
	if got := Code(errors.New("plain")); got != "" {
		t.Errorf("a plain error has code %q", got)
	}
	if New(LastAdmin, nil) != nil {
		t.Error("New turned no error into an error")
	}
}
