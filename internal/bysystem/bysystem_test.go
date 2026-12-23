// SPDX-License-Identifier: AGPL-3.0-or-later

package bysystem

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstalled(t *testing.T) {
	if Installed() {
		t.Fatal("no marker, yet the system is said to have brought Memo")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "lib", "memo-backend")
	link := filepath.Join(dir, "memo")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{exe, filepath.Join(filepath.Dir(exe), Marker)} {
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if !hasMarker(exe) {
		t.Error("the marker beside the program was not seen")
	}
	if err := os.Symlink(exe, link); err != nil {
		t.Skip(err)
	}
	if !hasMarker(link) {
		t.Error("the marker was not seen through a link to the program")
	}
}

func TestAnnounce(t *testing.T) {
	run := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("NOTIFY_SOCKET", filepath.Join(run, "notify"))
	manager, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(run, "notify"), Net: "unixgram"})
	if err != nil {
		t.Skip(err)
	}
	defer manager.Close()

	if got := Port(); got != DefaultPort {
		t.Errorf("without a backend: port %d", got)
	}
	withdraw := Announce(8093)
	if got := Port(); got != 8093 {
		t.Errorf("port %d, want the announced one", got)
	}
	raw, _ := os.ReadFile(AddressFile())
	if string(raw) != "http://127.0.0.1:8093\n" {
		t.Errorf("address file: %q", raw)
	}
	buf := make([]byte, 64)
	_ = manager.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := manager.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "READY=1") {
		t.Errorf("service manager heard %q, %v", buf[:n], err)
	}
	withdraw()
	if _, err := os.Stat(AddressFile()); !os.IsNotExist(err) {
		t.Errorf("the address is still there: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(AddressFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AddressFile(), []byte("not an address"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Port(); got != DefaultPort {
		t.Errorf("a broken address file gives port %d", got)
	}
}

func TestFreePort(t *testing.T) {
	first := FreePort()
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", "8090"))
	if err != nil {
		t.Skip("the usual port is taken here:", first)
	}
	defer l.Close()
	if got := FreePort(); got == DefaultPort || got > lastPort {
		t.Errorf("free port = %d while %d is taken", got, DefaultPort)
	}
}
