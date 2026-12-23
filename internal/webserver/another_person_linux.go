// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// madeByAnother reports whether the other end of c belongs to neither this person
// nor the administrator, who can read everything anyway. An owner that cannot be
// found counts as another person.
func madeByAnother(c net.Conn) bool {
	remote, _ := c.RemoteAddr().(*net.TCPAddr)
	local, _ := c.LocalAddr().(*net.TCPAddr)
	if remote == nil || local == nil {
		return true
	}
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		if uid, ok := socketOwner(table, remote, local); ok {
			return uid != 0 && uid != os.Getuid()
		}
	}
	return true
}

// socketOwner looks for the socket at address from that is connected to address to.
func socketOwner(table string, from, to *net.TCPAddr) (uid int, ok bool) {
	f, err := os.Open(table)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	six := strings.HasSuffix(table, "6")
	want := [2]string{procAddr(from, six), procAddr(to, six)}
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		// sl local_address rem_address st tx:rx tr:when retrnsmt uid ...
		col := strings.Fields(lines.Text())
		if len(col) > 7 && col[1] == want[0] && col[2] == want[1] {
			uid, err := strconv.Atoi(col[7])
			return uid, err == nil
		}
	}
	return 0, false
}

// procAddr writes an address the way the kernel lists it: each group of four bytes
// as one number in the byte order of the processor, then the port.
func procAddr(a *net.TCPAddr, six bool) string {
	ip := a.IP.To16()
	if !six {
		if ip = a.IP.To4(); ip == nil {
			return ""
		}
	}
	out := make([]byte, 0, len(ip))
	for i := 0; i+4 <= len(ip); i += 4 {
		out = append(out, ip[i+3], ip[i+2], ip[i+1], ip[i]) // little-endian: x86-64, arm64
	}
	return fmt.Sprintf("%s:%04X", strings.ToUpper(hex.EncodeToString(out)), a.Port)
}
