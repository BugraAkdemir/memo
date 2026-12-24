// SPDX-License-Identifier: AGPL-3.0-or-later

package bysystem

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"memo/internal/fileutil"
)

// DefaultPort is where Memo listens unless something else has the port.
const DefaultPort = 8090

// lastPort ends the search for a free one; each person who is logged in needs one.
const lastPort = DefaultPort + 100

// AddressFile is where the backend writes its address, "" when the session has no
// folder for that. Only the person can read the folder.
func AddressFile() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "memo", "address")
}

// Port returns the port the person's backend announced, or DefaultPort.
func Port() int {
	if port, ok := announced(); ok {
		return port
	}
	return DefaultPort
}

func announced() (int, bool) {
	raw, err := os.ReadFile(AddressFile())
	if err != nil {
		return 0, false
	}
	u, err := url.Parse(strings.TrimSpace(string(raw)))
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(u.Port())
	return port, err == nil && port > 0
}

// FreePort returns the first port from DefaultPort on that nobody listens on. On a
// computer with two people logged in the first one has the usual port.
func FreePort() int {
	for port := DefaultPort; port <= lastPort; port++ {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			_ = l.Close()
			return port
		}
	}
	return DefaultPort
}

// Announce writes the address of the backend and tells the service manager that
// it answers. The returned function takes the address back.
func Announce(port int) (withdraw func()) {
	file := AddressFile()
	if file != "" {
		err := os.MkdirAll(filepath.Dir(file), 0o700)
		if err == nil {
			err = fileutil.AtomicWrite(file, fmt.Appendf(nil, "http://127.0.0.1:%d\n", port), 0o600)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "WARN: the address of the backend could not be written: %v\n", err)
			file = ""
		}
	}
	notify("READY=1")
	return func() {
		if file != "" {
			_ = os.Remove(file)
		}
	}
}

// notify speaks to the service manager (sd_notify), if one started Memo.
func notify(state string) {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return
	}
	if path[0] == '@' {
		path = "\x00" + path[1:]
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(state))
}

// Service is the unit the system runs the backend as.
const Service = "memo.service"

// Window is what the desktop knows Memo's window as: its desktop file, and its name
// on the message bus while it is open (frontend/linux/CMakeLists.txt).
const Window = "com.memo.memo_flutter"

// OpenWindow shows the window. It becomes a program of its own like any other the
// person starts, so it stays when the service ends. token brings it to the front, and
// what says which part of it to show, in the words of `memo gui`.
func OpenWindow(token string, what ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"--user", "--quiet", "--collect", "--slice=app.slice",
		fmt.Sprintf("--unit=app-%s@%d.service", Window, time.Now().UnixNano())}
	if token != "" {
		args = append(args, "--setenv=XDG_ACTIVATION_TOKEN="+token)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args = append(append(args, "--", exe, "gui"), what...)
	out, err := exec.CommandContext(ctx, "systemd-run", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemd-run: %w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// StartService starts the backend as the service of the session and waits until
// it answers. An error means that this session has no such service.
func StartService() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "--quiet", "start", Service).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w %s", Service, err, strings.TrimSpace(string(out)))
	}
	return nil
}
