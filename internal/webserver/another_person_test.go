// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux

package webserver

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

func TestMadeByAnother(t *testing.T) {
	for _, dial := range []string{"127.0.0.1", "[::ffff:127.0.0.1]"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		_, port, _ := net.SplitHostPort(l.Addr().String())
		c, err := net.Dial("tcp", dial+":"+port)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		server, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		if madeByAnother(server) {
			t.Errorf("%s: this test's own connection counts as somebody else's", dial)
		}
	}
	// The kernel's spelling of an address it lists.
	if got := procAddr(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8090}, false); got != "0100007F:1F9A" {
		t.Errorf("procAddr = %s", got)
	}
	if got := procAddr(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8090}, true); got != "0000000000000000FFFF00000100007F:1F9A" {
		t.Errorf("procAddr (v6) = %s", got)
	}
}

// Another person who is logged in at the same time must not get in without a
// credential. Needs root to become somebody else, as on the build machine.
func TestAnotherPersonIsAnotherDevice(t *testing.T) {
	defer func(was bool) { askWhoConnects = was }(askWhoConnects)
	askWhoConnects = true
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !remoteAuthOK("127.0.0.1", "token", r, func(string) bool { return false }, func(string) bool { return false }) {
			http.Error(w, "no", http.StatusUnauthorized)
		}
	}))
	srv.Config.ConnContext = withConn
	srv.Start()
	defer srv.Close()

	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("the person's own program was refused: %s", res.Status)
	}

	curl, err := exec.LookPath("curl")
	if err != nil || os.Getuid() != 0 {
		t.Skip("needs root and curl to ask as somebody else")
	}
	cmd := exec.Command(curl, "-s", "-o", "/dev/null", "-w", "%{http_code}", srv.URL)
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if code := strings.TrimSpace(string(out)); code != "401" {
		t.Errorf("somebody else's program got %s", code)
	}
}
