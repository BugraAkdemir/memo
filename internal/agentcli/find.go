// SPDX-License-Identifier: AGPL-3.0-or-later

package agentcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Find locates the program of an agent. Its maker's installer puts it below the
// home folder, which is on the PATH of a terminal but not on that of a service.
func Find(name string) (string, bool) {
	if path, err := exec.LookPath(name); err == nil {
		return path, true
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.ContainsRune(name, filepath.Separator) {
		return "", false
	}
	for _, dir := range []string{".local/bin", ".opencode/bin", ".npm-global/bin"} {
		if path, err := exec.LookPath(filepath.Join(home, filepath.FromSlash(dir), name)); err == nil {
			return path, true
		}
	}
	return "", false
}
