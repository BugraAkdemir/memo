// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"memo/internal/updater"
)

// Memo as a systemd user service (`memo service install`, cli_service.go).
//
// The running Memo starts this program, so it begins as part of that service, and
// systemd ends everything in a service together with its main program: the updater
// was gone before it had replaced a single file, and Memo stayed switched off. So it
// first starts itself again as a unit of its own (--service tells that copy so), and
// what it starts at the end is the service, not the desktop launcher.

const memoService = "memo.service"

// cgroupFile names the control group of this process (Linux). Tests replace it.
var cgroupFile = "/proc/self/cgroup"

// errStuckInService is the note for the person when leaving the service did not
// work. In both languages: the updater does not know which one Memo is set to.
var errStuckInService = errors.New("Memo bir servis olarak çalışıyor ve güncelleme servisin dışında başlatılamadı; hiçbir şey değişmedi. " +
	"Terminalde güncelle: memo --update / Memo runs as a service and the update could not be started outside of it; nothing was changed. " +
	"Update in a terminal: memo --update")

func inMemoService() bool {
	b, err := os.ReadFile(cgroupFile)
	return err == nil && namesMemoService(string(b))
}

// namesMemoService looks for .../user@1000.service/.../memo.service in the text of
// /proc/self/cgroup. A memo.service of the whole system does not count: it can only
// be restarted by root.
func namesMemoService(cgroup string) bool {
	for _, line := range strings.Split(cgroup, "\n") {
		path := strings.Split(line, "/")
		user := slices.IndexFunc(path, func(p string) bool { return strings.HasPrefix(p, "user@") })
		if user >= 0 && slices.Contains(path[user:], memoService) {
			return true
		}
	}
	return false
}

// startOutsideService starts this program again with the same arguments, as a unit
// the end of memo.service does not touch. Type=exec: only then does systemd-run also
// report a program that could not be started, and Memo would stay switched off.
func startOutsideService(args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return runTool("systemd-run", slices.Concat([]string{"--user", "--quiet", "--collect", "--property=Type=exec", self}, args, []string{"--service"})...)
}

// takenByOtherCopy settles which of the two copies goes on; the first to ask gets
// false. systemd-run can report an error although it did start the other one, and
// then one would clear the scratch directory while the other keeps its backup there.
func takenByOtherCopy(work string) bool {
	return errors.Is(os.Mkdir(filepath.Join(work, "taken"), 0o700), fs.ErrExist)
}

// restartService starts Memo again as the service it was.
func restartService(logf func(string, ...any)) (*updater.Launched, error) {
	if err := systemctl("restart", memoService); err != nil {
		return nil, err
	}
	return &updater.Launched{Stop: func() {
		if err := systemctl("stop", memoService); err != nil {
			logf("%v", err)
		}
	}}, nil
}

func systemctl(args ...string) error {
	return runTool("systemctl", append([]string{"--user"}, args...)...)
}

func runTool(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
