// SPDX-License-Identifier: AGPL-3.0-or-later

package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBySystem(t *testing.T) {
	exe, err := os.Executable() // the test binary, in a folder of its own
	if err != nil {
		t.Skip(err)
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if BySystem() {
		t.Fatal("no marker, yet the system is said to update Memo")
	}
	marker := filepath.Join(filepath.Dir(exe), SystemMarker)
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Skip(err)
	}
	defer os.Remove(marker)
	if !BySystem() {
		t.Error("the marker beside the program was not seen")
	}
}
