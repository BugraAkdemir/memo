// SPDX-License-Identifier: AGPL-3.0-or-later

package components

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The three uninstallers are run for real against a throw-away home folder. The
// programs that would reach outside it are replaced by stubs.
var uninstallScripts = []string{"uninstall.sh", "uninstall-arm.sh", "uninstall-selfhosted.sh"}

type fakeInstall struct {
	home  string
	stubs string
}

func newFakeInstall(t *testing.T) fakeInstall {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the uninstall scripts are for Linux and macOS")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	f := fakeInstall{home: t.TempDir(), stubs: t.TempDir()}
	for name, body := range map[string]string{
		"systemctl": "exit 0", "docker": "exit 1", "pkill": "exit 1", "loginctl": "exit 0",
		"sleep": "exit 0", "clear": "exit 0", "update-desktop-database": "exit 0",
		// zip -qr <file> <items...>: writes down what it was asked to pack.
		"zip": "shift; out=\"$1\"; shift; printf '%s\\n' \"$@\" > \"$out\"",
	} {
		f.stub(t, name, body)
	}
	f.write(t, ".memo/memo-backend", "x")
	f.write(t, ".memo/data/memory/memory.db", "what I told Memo")
	f.write(t, ".memo/data/sessions/chat.json", "{}")
	f.write(t, ".memo/data/providers.json", "{}")
	f.write(t, ".memo/data/machine.key", "key")
	f.write(t, ".local/bin/memo", "#!/bin/bash\n")
	return f
}

func (f fakeInstall) stub(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.stubs, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f fakeInstall) write(t *testing.T, rel, body string) {
	t.Helper()
	p := filepath.Join(f.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fakeInstall) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.home, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f fakeInstall) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(f.home, rel))
	return err == nil
}

func (f fakeInstall) uninstall(t *testing.T, script string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join(scriptsDir(t), script), "--yes")
	cmd.Dir = f.home
	cmd.Env = []string{"HOME=" + f.home, "PATH=" + f.stubs + string(os.PathListSeparator) + os.Getenv("PATH"), "TERM=dumb"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestUninstallers_RemoveNothingWhenTheBackupFails(t *testing.T) {
	for _, script := range uninstallScripts {
		t.Run(script, func(t *testing.T) {
			f := newFakeInstall(t)
			f.stub(t, "zip", "echo 'No space left on device' >&2; exit 14")
			out, err := f.uninstall(t, script)
			if err == nil {
				t.Errorf("the script reports success:\n%s", out)
			}
			for _, rel := range []string{".memo/data/memory/memory.db", ".memo/data/sessions/chat.json", ".memo/memo-backend", ".local/bin/memo"} {
				if !f.exists(rel) {
					t.Errorf("%s was deleted although nothing was saved:\n%s", rel, out)
				}
			}
			if !strings.Contains(out, "nothing was removed") {
				t.Errorf("the person is not told what happened:\n%s", out)
			}
		})
	}
}

func TestUninstallers_SaveTheMemoryWithItsKeyThenRemoveMemo(t *testing.T) {
	for _, script := range uninstallScripts {
		t.Run(script, func(t *testing.T) {
			f := newFakeInstall(t)
			out, err := f.uninstall(t, script)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if f.exists(".memo") || f.exists(".local/bin/memo") {
				t.Errorf("Memo is still there:\n%s", out)
			}
			zips, _ := filepath.Glob(filepath.Join(f.home, "memo-*.zip"))
			if len(zips) != 1 {
				t.Fatalf("backups = %v, want one:\n%s", zips, out)
			}
			packed, _ := os.ReadFile(zips[0])
			for _, want := range []string{"memory", "sessions", "providers.json", "machine.key"} {
				if !strings.Contains(string(packed), want+"\n") {
					t.Errorf("%s is missing in the backup, it holds:\n%s", want, packed)
				}
			}
		})
	}
}
