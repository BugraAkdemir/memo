package replcli

import (
	"os"
	"path/filepath"
	"testing"
)

// Updating a server ran the desktop installer, which put the desktop app on a
// machine without a screen.
func TestIsServerInstall(tt *testing.T) {
	home := tt.TempDir()
	memo := filepath.Join(home, "bin", "memo")
	if !isServerInstall(memo) {
		tt.Error("an install without the desktop app is a server install")
	}
	if isServerInstall(filepath.Join(home, "src", "memo")) {
		tt.Error("a build in a source folder is not an install")
	}
	gui := filepath.Join(home, guiBinaryName())
	if err := os.MkdirAll(filepath.Dir(gui), 0o755); err != nil {
		tt.Fatal(err)
	}
	if err := os.WriteFile(gui, []byte("x"), 0o755); err != nil {
		tt.Fatal(err)
	}
	if isServerInstall(memo) {
		tt.Error("with the desktop app next to it, it is a desktop install")
	}
}
