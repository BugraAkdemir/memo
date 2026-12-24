// SPDX-License-Identifier: AGPL-3.0-or-later

// Command system-setup is `/usr/lib/memo/setup` on an installation medium. Of
// `memo setup` it only knows `login`: the rest of Memo is not there.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"memo/internal/logx"
	"memo/internal/signin"
)

func main() {
	logx.SetOutput(os.Stderr)
	exe, err := os.Executable()
	if err != nil || len(os.Args) < 2 || os.Args[1] != "login" {
		fmt.Fprintln(os.Stderr, "usage: setup login --service ID --state DIR")
		os.Exit(2)
	}
	os.Exit(signin.Main(os.Args[2:], filepath.Join(filepath.Dir(exe), "setup.json"), os.Stdout))
}
