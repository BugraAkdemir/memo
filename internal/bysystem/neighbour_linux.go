// SPDX-License-Identifier: AGPL-3.0-or-later

package bysystem

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

func ownUID() int { return os.Getuid() }

// listener returns whose program listens at port.
func listener(port int) (uid int, ok bool) {
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(table)
		if err != nil {
			continue
		}
		uid, ok = listenerIn(f, port)
		f.Close()
		if ok {
			return uid, true
		}
	}
	return 0, false
}

// listenerIn reads the kernel's list of sockets.
func listenerIn(table io.Reader, port int) (uid int, ok bool) {
	suffix := fmt.Sprintf(":%04X", port)
	const listening = "0A"
	lines := bufio.NewScanner(table)
	for lines.Scan() {
		// sl local_address rem_address st tx:rx tr:when retrnsmt uid ...
		col := strings.Fields(lines.Text())
		if len(col) > 7 && col[3] == listening && strings.HasSuffix(col[1], suffix) {
			uid, err := strconv.Atoi(col[7])
			return uid, err == nil
		}
	}
	return 0, false
}
