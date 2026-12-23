// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// minMacOS is the oldest macOS the app runs on (frontend/macos/Podfile).
const minMacOS = 14

// macOSVersion is the version of macOS on this computer ("14.5"), "" elsewhere or
// when it cannot be told. Tests replace it.
var macOSVersion = func() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, _ := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	return strings.TrimSpace(string(out))
}

// macOSTooOld is why the new version is not for this Mac, or nil. Its backend can
// still answer here, and then the update counts as good and the old version is
// deleted, whether the window opens or not. In both languages, like errStuckInService.
func macOSTooOld() error {
	v := macOSVersion()
	major, _, _ := strings.Cut(v, ".")
	if n, err := strconv.Atoi(major); err != nil || n >= minMacOS {
		return nil
	}
	return fmt.Errorf("bu sürüm macOS %d ya da daha yenisini istiyor, bu Mac'te macOS %s var; hiçbir şey değişmedi / "+
		"this version needs macOS %d or newer, this Mac has macOS %s; nothing was changed", minMacOS, v, minMacOS, v)
}
