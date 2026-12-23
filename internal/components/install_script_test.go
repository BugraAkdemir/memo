// SPDX-License-Identifier: AGPL-3.0-or-later

package components

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newFakeComputer is a home folder with an older Memo in it on a computer that says it
// is <system>/<machine>. The download is made up by the stubs.
func newFakeComputer(t *testing.T, system, machine string) fakeInstall {
	t.Helper()
	f := newFakeInstall(t)
	f.stub(t, "uname", "case \"$1\" in -m) echo "+machine+";; *) echo "+system+";; esac")
	f.stub(t, "getconf", "echo 64")
	f.stub(t, "sw_vers", "echo 14.0")
	f.stub(t, "xattr", "exit 0")
	// Remembers every address, "downloads" an empty file for -o, fails otherwise.
	f.stub(t, "curl", `out=""; url=""
while [ $# -gt 0 ]; do
  case "$1" in -o) out="$2"; shift;; http*) url="$1";; esac
  shift
done
echo "$url" >> "$HOME/curl.log"
[ -n "$out" ] || exit 22
: > "$out"`)
	f.stub(t, "tar", "exit 2")
	f.stub(t, "unzip", "exit 2")
	return f
}

const unpackMac = `for dir; do :; done
mkdir -p "$dir/Memo/Memo.app/Contents/MacOS"
echo new > "$dir/Memo/Memo.app/Contents/MacOS/Memo"
echo new > "$dir/Memo/run_memo.command"
echo new > "$dir/Memo/memo-backend"`

func TestInstallers_DownloadTheBuildForThisComputer(t *testing.T) {
	for _, tc := range []struct {
		script, system, machine, want string // want "" = stops before downloading
	}{
		{"get-memo.sh", "Linux", "x86_64", "/memo.tar.gz"},
		{"get-memo.sh", "Linux", "aarch64", "/memo_arm.zip"},
		{"get-memo.sh", "Darwin", "arm64", "/memo-mac.zip"},
		{"get-memo.sh", "Linux", "armv7l", ""},
		{"get-memo.sh", "Darwin", "x86_64", "/memo-mac.zip"},
		{"get-memo-beta.sh", "Linux", "aarch64", "/memo_arm_beta.zip"},
		{"get-memo-beta.sh", "Linux", "x86_64", "/memo_beta.tar.gz"},
		{"get-memo-beta.sh", "Darwin", "x86_64", "/memo-mac_beta.zip"},
		{"update.sh", "Linux", "arm64", "/memo_arm.zip"},
		{"update.sh", "Linux", "x86_64", "/memo.tar.gz"},
		{"update.sh", "Darwin", "x86_64", "/memo-mac.zip"},
		{"update.sh", "Linux", "riscv64", ""},
		{"get-memo-server.sh", "Linux", "aarch64", "/memo_arm.zip"},
		{"get-memo-server.sh", "Linux", "x86_64", "/memo.tar.gz"},
	} {
		t.Run(tc.script+"/"+tc.system+"-"+tc.machine, func(t *testing.T) {
			f := newFakeComputer(t, tc.system, tc.machine)
			out, err := f.run(t, tc.script)
			if err == nil {
				t.Fatalf("a download that cannot be unpacked counts as installed:\n%s", out)
			}
			log, _ := os.ReadFile(filepath.Join(f.home, "curl.log"))
			if tc.want == "" {
				if len(log) != 0 {
					t.Errorf("asked the server for %q on a computer Memo cannot run on", log)
				}
				return
			}
			if !strings.Contains(string(log), "data.memocpp.com"+tc.want+"?") {
				t.Errorf("downloads %q, want %s", log, tc.want)
			}
			if f.read(t, ".memo/memo-backend") != "x" {
				t.Error("the installed Memo was changed although the download failed")
			}
			if left, _ := filepath.Glob(filepath.Join(f.home, ".memo-download.*")); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

// The app does not run on macOS 13, but its backend may: nobody would notice before the
// old Memo is gone. The server is the same build, and "Update now" refuses there too.
func TestInstallers_StopOnAMacThatIsTooOld(t *testing.T) {
	for _, script := range []string{"get-memo.sh", "get-memo-beta.sh", "update.sh", "get-memo-server.sh", "get-memo-server-beta.sh"} {
		for macos, runs := range map[string]bool{"13.7.8": false, "12.0": false, "14.0": true, "26.1": true, "": true} {
			t.Run(script+"/macOS "+macos, func(t *testing.T) {
				f := newFakeComputer(t, "Darwin", "arm64")
				f.stub(t, "sw_vers", "echo "+macos)
				f.stub(t, "unzip", unpackMac)
				out, err := f.run(t, script)
				if runs {
					if err != nil || f.read(t, ".memo/memo-backend") != "new\n" {
						t.Errorf("not installed: %v\n%s", err, out)
					}
					return
				}
				if err == nil || !strings.Contains(out, "macOS 14 or newer") || !strings.Contains(out, "macOS "+macos) || !strings.Contains(out, "5.1.0") {
					t.Errorf("the person is not told what to do (err %v):\n%s", err, out)
				}
				if f.exists("curl.log") || f.read(t, ".memo/memo-backend") != "x" {
					t.Error("it went on although the app cannot run here")
				}
			})
		}
	}
}

func TestInstallers_OnAMacInstallAnAppThatStartsMemo(t *testing.T) {
	for _, script := range []string{"get-memo.sh", "get-memo-beta.sh", "update.sh"} {
		t.Run(script, func(t *testing.T) {
			f := newFakeComputer(t, "Darwin", "arm64")
			f.stub(t, "unzip", unpackMac)
			out, err := f.run(t, script)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			for _, rel := range []string{".memo/memo-backend", ".memo/bin/memo", ".memo/run_memo.command", ".memo/Memo.app/Contents/MacOS/Memo"} {
				if got := f.read(t, rel); got != "new\n" {
					t.Errorf("%s = %q, want the new one", rel, got)
				}
			}
			starter := "Applications/Memo.app/Contents/MacOS/memo-launcher"
			if got := f.read(t, starter); !strings.Contains(got, "exec \""+f.home+"/.memo/run_memo.command\"") {
				t.Errorf("the app in ~/Applications does not start Memo:\n%s", got)
			}
			if info, err := os.Stat(filepath.Join(f.home, starter)); err != nil || info.Mode()&0o111 == 0 {
				t.Errorf("%s cannot be run: %v", starter, err)
			}
			if f.exists(".local/share/applications/memo.desktop") || strings.Contains(out, "app menu") {
				t.Errorf("a Mac has no Linux app menu:\n%s", out)
			}
			if !strings.Contains(out, "Applications") {
				t.Errorf("the person is not told where the app is:\n%s", out)
			}

			if out, err := f.uninstall(t, "uninstall.sh"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if f.exists("Applications/Memo.app") {
				t.Error("uninstall.sh leaves the app behind")
			}
		})
	}
}

func TestInstallers_LeaveAnotherAppCalledMemoAlone(t *testing.T) {
	f := newFakeComputer(t, "Darwin", "arm64")
	f.stub(t, "unzip", unpackMac)
	f.write(t, "Applications/Memo.app/Contents/Info.plist", "<string>com.example.notes</string>")
	if out, err := f.run(t, "get-memo.sh"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(f.read(t, "Applications/Memo.app/Contents/Info.plist"), "com.example.notes") {
		t.Error("another program was replaced")
	}
	if !f.exists("Applications/Memo AI.app/Contents/MacOS/memo-launcher") {
		t.Error("Memo's own app is missing")
	}
}

func TestInstallers_StopWhenTheMacDownloadHasNoApp(t *testing.T) {
	f := newFakeComputer(t, "Darwin", "arm64")
	f.stub(t, "unzip", `for dir; do :; done; mkdir -p "$dir/Memo"; echo new > "$dir/Memo/memo-backend"`)
	out, err := f.run(t, "get-memo.sh")
	if err == nil || !strings.Contains(out, "nothing was installed") {
		t.Errorf("err = %v:\n%s", err, out)
	}
	if f.read(t, ".memo/memo-backend") != "x" {
		t.Error("the installed Memo was changed")
	}
}

func TestInstallers_EmbedTheSameMacAppBlock(t *testing.T) {
	block := func(name string) string {
		b, err := os.ReadFile(filepath.Join(scriptsDir(t), name))
		if err != nil {
			t.Fatal(err)
		}
		_, rest, ok := strings.Cut(string(b), "# >>> memo-mac-app")
		body, _, ok2 := strings.Cut(rest, "# <<< memo-mac-app")
		if !ok || !ok2 {
			t.Fatalf("%s has no memo-mac-app block", name)
		}
		return body
	}
	want := block("get-memo.sh")
	for _, name := range []string{"get-memo-beta.sh", "update.sh"} {
		if block(name) != want {
			t.Errorf("the memo-mac-app block of %s differs from the one in get-memo.sh", name)
		}
	}
}

// Setup puts its folder on the PATH for the `memo` command, so a program of that name has
// to be in it. An open terminal keeps that program in use: Setup must be able to end it.
func TestWindowsSetup_BringsTheMemoCommand(t *testing.T) {
	raw, err := os.ReadFile("../../installer.iss")
	if err != nil {
		t.Fatal(err)
	}
	setup := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, line := range []string{
		`Source: "build_output\stage\Memo\memo-backend.exe"; DestDir: "{app}"; DestName: "memo.exe"; Flags: ignoreversion`,
		"CloseApplications=force",
		"ChangesEnvironment=yes",
	} {
		if !strings.Contains(setup, "\n"+line+"\n") {
			t.Errorf("installer.iss lacks the line %s", line)
		}
	}
}
