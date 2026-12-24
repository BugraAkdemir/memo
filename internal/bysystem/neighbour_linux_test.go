// SPDX-License-Identifier: AGPL-3.0-or-later

package bysystem

import (
	"errors"
	"net"
	"os"
	"strings"
	"testing"
)

func TestListener(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if uid, ok := listener(port); !ok || uid != os.Getuid() {
		t.Errorf("own listener: uid %d, %v", uid, ok)
	}
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l.Close()
	if uid, ok := listener(port); ok {
		t.Errorf("a connection alone counts as a listener of %d", uid)
	}

	table := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F92 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1002        0 11 1
   1: 0100007F:1F91 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1001        0 12 1
`
	for port, want := range map[int]int{8081: 1001, 8082: 0} {
		if uid, _ := listenerIn(strings.NewReader(table), port); uid != want {
			t.Errorf("port %d: uid %d, want %d", port, uid, want)
		}
	}
}

func TestCheckServer(t *testing.T) {
	for _, c := range []struct {
		url    string
		uid    int
		listen bool
		want   error
	}{
		{"http://127.0.0.1:8081/v1", 4242, true, ErrAnotherPerson},
		{"http://localhost:8081/v1", 4242, true, ErrAnotherPerson},
		{"http://[::1]:8081", 4242, true, ErrAnotherPerson},
		{"http://127.0.0.1:8081/v1", 0, false, nil},          // nobody listens: refused by the kernel
		{"http://127.0.0.1:8081/v1", os.Getuid(), true, nil}, // our own
		{"http://127.0.0.1:11434", 980, true, nil},           // a service of the system
		{"http://192.168.1.4:8081/v1", 4242, true, nil},
		{"https://api.example.com/v1", 4242, true, nil},
	} {
		if err := checkServer(c.url, func(int) (int, bool) { return c.uid, c.listen }); !errors.Is(err, c.want) {
			t.Errorf("%s of %d: %v, want %v", c.url, c.uid, err, c.want)
		}
	}
	if err := CheckServer("http://127.0.0.1:8081/v1"); err != nil {
		t.Errorf("a Memo that was installed by hand asks nobody: %v", err)
	}
}
