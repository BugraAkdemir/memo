// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"memo/internal/updater"
)

// fakeInstall is a V4.6.0 with an unpacked V4.7.0 waiting in .update. A "program" in
// here is a file that holds its version.
type fakeInstall struct {
	dir   string
	args  []string // what the running Memo passes to memo-updater
	calls string   // one line for every program the updater started
}

// newFakeInstall also puts stand-ins for systemd-run and systemctl on the PATH, and
// nothing else: the real ones must never be reached. runs is the shell code of
// systemd-run, "" means it is not installed. systemctl plays a memo.service that runs
// bin/memo; one that holds crashing never comes up.
func newFakeInstall(t *testing.T, cgroup, runs, crashing string) *fakeInstall {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("script-install flow is unix only")
	}
	dir := t.TempDir()
	f := &fakeInstall{dir: dir, calls: filepath.Join(t.TempDir(), "calls")}
	launcher := "#!/bin/sh\necho launcher >> '" + f.calls + "'\n"
	for rel, content := range map[string]string{
		"memo-backend":                      "V4.6.0\n",
		"bin/memo":                          "V4.6.0\n",
		"run_memo.sh":                       launcher,
		"config/config.yaml":                "user: setting\n",
		".update/staging/Memo/memo-backend": "V4.7.0\n",
		".update/staging/Memo/run_memo.sh":  launcher,
	} {
		writeFile(t, filepath.Join(dir, rel), content)
	}

	running := filepath.Join(t.TempDir(), "running")
	tools := t.TempDir()
	script := func(name, body string) {
		writeFile(t, filepath.Join(tools, name), "#!/bin/sh\necho \""+name+" $*\" >> '"+f.calls+"'\n"+body+"\n")
	}
	if runs != "" {
		script("systemd-run", runs)
	}
	script("systemctl", `
case "$*" in
  *restart*) read -r v < '`+dir+`/bin/memo'; [ "$v" != "`+crashing+`" ] || v=; echo "$v" > '`+running+`' ;;
  *stop*) echo > '`+running+`' ;;
esac`)
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, _ := os.ReadFile(running)
		if len(bytes.TrimSpace(v)) == 0 {
			http.Error(w, "not running", http.StatusBadGateway)
			return
		}
		fmt.Fprintf(w, `{"version":%q}`, bytes.TrimSpace(v))
	}))
	t.Cleanup(health.Close)

	gone := exec.Command("/bin/sh", "-c", "exit 0") // the old Memo has exited
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, ".update")
	f.args = []string{"apply",
		"--install", dir, "--work", work,
		"--staged", filepath.Join(work, "staging", "Memo"), "--backup", filepath.Join(work, "backup"),
		"--wait-pid", strconv.Itoa(gone.Process.Pid), "--expect", "V4.7.0",
		"--health", health.URL + "/api/version",
		"--launch", filepath.Join(dir, "run_memo.sh"),
		"--log", filepath.Join(dir, "update.log"),
	}

	t.Setenv("PATH", tools)
	oldCgroup, oldHealth := cgroupFile, healthTimeout
	cgroupFile, healthTimeout = filepath.Join(t.TempDir(), "cgroup"), 100*time.Millisecond
	writeFile(t, cgroupFile, cgroup)
	t.Cleanup(func() {
		cgroupFile, healthTimeout = oldCgroup, oldHealth
		signal.Reset(syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGTERM)
	})
	return f
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeInstall) started(t *testing.T) []string {
	t.Helper()
	b, _ := os.ReadFile(f.calls)
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

// check compares the installed version, and what is left behind, with what is wanted.
func (f *fakeInstall) check(t *testing.T, version string, scratch bool) {
	t.Helper()
	for _, rel := range []string{"memo-backend", "bin/memo"} {
		if b, _ := os.ReadFile(filepath.Join(f.dir, rel)); string(b) != version+"\n" {
			t.Errorf("%s holds %q, want %s", rel, b, version)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "config", "config.yaml")); string(b) != "user: setting\n" {
		t.Errorf("user config changed: %q", b)
	}
	if _, err := os.Stat(filepath.Join(f.dir, ".update")); (err == nil) != scratch {
		t.Errorf("scratch directory there = %v, want %v", err == nil, scratch)
	}
}

func (f *fakeInstall) note() string {
	return updater.ReadFailure(filepath.Join(f.dir, updater.FailureFile))
}

const inService = "0::/user.slice/user-1000.slice/user@1000.service/app.slice/memo.service\n"

func TestNamesMemoService(t *testing.T) {
	for cgroup, want := range map[string]bool{
		inService: true,
		"12:pids:/user.slice/user-1000.slice/user@1000.service\n1:name=systemd:/user.slice/user-1000.slice/user@1000.service/memo.service\n0::/user.slice\n": true,
		"0::/user.slice/user-0.slice/user@0.service/app.slice/memo.service/sub\n":                                                                            true,
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-memo@3f2a.service\n":                                                                 false,
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/run-u42.service\n":                                                                       false,
		"0::/user.slice/user-1000.slice/session-3.scope\n":                                                                                                   false,
		"0::/system.slice/memo.service\n":                                                                                                                    false, // root's, not ours to restart
		"0::/\n":                                                                                                                                             false,
		"":                                                                                                                                                   false,
	} {
		if got := namesMemoService(cgroup); got != want {
			t.Errorf("namesMemoService(%q) = %v, want %v", cgroup, got, want)
		}
	}
}

// systemd ends everything in memo.service together with the old Memo. The update has
// to be out of there by then, also when the old Memo goes in the very moment
// systemd-run is at work: both get SIGTERM then.
func TestService_TheUpdateLeavesItFirst(t *testing.T) {
	f := newFakeInstall(t, inService, "kill -TERM $PPID; kill -TERM $$", "")
	if code := run(f.args, os.Stderr); code != 0 {
		t.Errorf("exit code %d", code)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := "systemd-run --user --quiet --collect --property=Type=exec " + self + " " + strings.Join(f.args, " ") + " --service"
	if got := f.started(t); !slices.Equal(got, []string{want}) {
		t.Errorf("started:\n%s\nwant only:\n%s", strings.Join(got, "\n"), want)
	}
	f.check(t, "V4.6.0", true) // the copy outside does the work
	if f.note() != "" {
		t.Errorf("a failure was noted: %s", f.note())
	}
}

func TestService_IsStartedAgainInsteadOfTheLauncher(t *testing.T) {
	f := newFakeInstall(t, "0::/user.slice/user-1000.slice/user@1000.service/app.slice/run-u42.service\n", "exit 1", "")
	if code := run(append(f.args, "--service"), os.Stderr); code != 0 {
		t.Errorf("exit code %d", code)
	}
	if got, want := f.started(t), []string{"systemctl --user restart memo.service"}; !slices.Equal(got, want) {
		t.Errorf("started %q, want %q", got, want)
	}
	f.check(t, "V4.7.0", false)
}

func TestService_AVersionThatDoesNotStartIsRolledBack(t *testing.T) {
	f := newFakeInstall(t, "", "exit 1", "V4.7.0")
	if code := run(append(f.args, "--service"), os.Stderr); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	want := []string{
		"systemctl --user restart memo.service",
		"systemctl --user stop memo.service",
		"systemctl --user restart memo.service",
	}
	if got := f.started(t); !slices.Equal(got, want) {
		t.Errorf("started %q, want %q", got, want)
	}
	f.check(t, "V4.6.0", false)
	if !strings.Contains(f.note(), "rolled back") {
		t.Errorf("note = %q", f.note())
	}
}

// Without a way out nothing is replaced, and Memo must not be left switched off.
func TestService_RunsAgainWhenTheUpdateCannotLeaveIt(t *testing.T) {
	for name, systemdRun := range map[string]string{
		"systemd-run is not installed": "",
		"systemd-run fails":            "echo 'Failed to connect to bus: No such file or directory' >&2; exit 1",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeInstall(t, inService, systemdRun, "")
			if code := run(f.args, os.Stderr); code != 1 {
				t.Errorf("exit code %d, want 1", code)
			}
			got := f.started(t)
			if len(got) == 0 || got[len(got)-1] != "systemctl --user --no-block restart memo.service" || slices.Contains(got, "launcher") {
				t.Errorf("started %q, want the service to be restarted last, without waiting for it", got)
			}
			f.check(t, "V4.6.0", false)
			// The whole sentence in both languages: longer notes are cut.
			if n := f.note(); !strings.Contains(n, "hiçbir şey değişmedi") || !strings.HasSuffix(n, "Update in a terminal: memo --update") || !utf8.ValidString(n) {
				t.Errorf("note = %q", n)
			}
		})
	}
}

// systemd-run can fail after it has started the other copy. Then only one of the
// two may go on, whichever comes first.
func TestService_OnlyOneCopyWorksOnTheScratchDirectory(t *testing.T) {
	f := newFakeInstall(t, inService, "exit 1", "")
	taken := filepath.Join(f.dir, ".update", "taken")
	if err := os.Mkdir(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	if code := run(f.args, os.Stderr); code != 0 {
		t.Errorf("the copy in the service: exit code %d", code)
	}
	if code := run(append(f.args, "--service"), os.Stderr); code != 1 {
		t.Errorf("the copy outside: exit code %d, want 1", code)
	}
	for _, c := range f.started(t) {
		if !strings.HasPrefix(c, "systemd-run ") {
			t.Errorf("started %q", c)
		}
	}
	f.check(t, "V4.6.0", true)
}
