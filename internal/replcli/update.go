package replcli

import (
	"os"
	"path/filepath"
	"runtime"
)

// UpdateScript is the installer line that brings this installation up to date
// and the program that runs it. It is the one-liner the README documents; the
// script finds the existing install and updates it in place. A server
// installation has its own script: the other one would add the desktop app to
// a machine without a screen.
func UpdateScript() (script, shell string, args []string) {
	if runtime.GOOS == "windows" {
		script = "irm https://data.memocpp.com/get-memo.ps1 | iex"
		return script, "powershell", []string{"-Command", script}
	}
	name := "get-memo.sh"
	if exe, err := os.Executable(); err == nil && isServerInstall(exe) {
		name = "get-memo-server.sh"
	}
	script = "curl -fsSL https://data.memocpp.com/" + name + " | bash"
	return script, "bash", []string{"-c", script}
}

// isServerInstall reports whether exePath is an installed Memo (…/bin/memo)
// without the desktop app next to it. A build in a source folder is neither.
func isServerInstall(exePath string) bool {
	if filepath.Base(filepath.Dir(exePath)) != "bin" {
		return false
	}
	for _, dir := range guiSearchDirs(exePath) {
		if _, err := os.Stat(filepath.Join(dir, guiBinaryName())); err == nil {
			return false
		}
	}
	return true
}
