// SPDX-License-Identifier: AGPL-3.0-or-later

// Package bysystem knows what is different for a Memo that the operating system
// brought, like the one of Hale: the program is read-only and updated with the
// system, the backend is a service of the person's session, and several people
// may use Memo on the same computer at the same time.
package bysystem

import (
	"os"
	"os/user"
	"path/filepath"
	"sync"
)

// Marker is an empty file beside the program. Whoever builds the system puts it
// there to say that the system brings the next version too: Memo then never looks
// for a new version of itself and offers nothing that replaces or removes its
// program files. Engines that Memo downloaded are still kept up to date.
const Marker = "updated-by-system"

// Installed reports whether the operating system looks after this Memo.
var Installed = sync.OnceValue(func() bool {
	exe, err := os.Executable()
	return err == nil && hasMarker(exe)
})

func hasMarker(exe string) bool {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(exe), Marker))
	return err == nil
}

// DataDir is where such a Memo keeps what belongs to the person, whatever folder
// it was started from: the same place as a Memo installed by hand.
func DataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		if u, uerr := user.Current(); uerr == nil {
			home = u.HomeDir
		}
	}
	return filepath.Join(home, ".memo", "data")
}
