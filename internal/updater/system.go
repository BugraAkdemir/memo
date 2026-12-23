// SPDX-License-Identifier: AGPL-3.0-or-later

package updater

import (
	"os"
	"path/filepath"
)

// SystemMarker is an empty file beside the program. The operating system that
// brought Memo (the Hale image, a distribution's package) puts it there to say
// that it brings the next version too: Memo then never looks for a new version of
// itself and offers nothing that replaces or removes its program files. Engines
// that Memo downloaded are still kept up to date.
const SystemMarker = "updated-by-system"

// BySystem reports whether the operating system looks after this Memo.
func BySystem() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	_, err = os.Stat(filepath.Join(filepath.Dir(exe), SystemMarker))
	return err == nil
}
