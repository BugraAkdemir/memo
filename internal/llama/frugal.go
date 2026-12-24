// SPDX-License-Identifier: AGPL-3.0-or-later

package llama

import (
	"strconv"
	"sync"

	"memo/internal/bysystem"
)

// A Memo that the operating system brought runs for as long as the person is logged
// in, and most of that time nobody talks to it. After sleepAfterSeconds without a
// question its engine lets go of the model, which takes half the memory of an
// ordinary computer, and loads it again with the next one.
const sleepAfterSeconds = 15 * 60

// chatCacheMB is how much the engine may keep of the chats it is not working on, so
// that it does not have to read them again. Left to itself it takes up to 8 GB,
// more than many computers have.
func chatCacheMB(ramMB int) int {
	return min(max(ramMB/8, 512), 8192)
}

var frugalFlagCache sync.Map // map[string]bool

// frugalArgs are the options for both, nil for an engine that does not know them
// and for a Memo that somebody started to use it now.
func frugalArgs(bin string) []string {
	if !bysystem.Installed() {
		return nil
	}
	args := []string{
		"--sleep-idle-seconds", strconv.Itoa(sleepAfterSeconds),
		"--cache-ram", strconv.Itoa(chatCacheMB(systemRAMMb())),
	}
	if !flagsAccepted(&frugalFlagCache, bin, args) {
		return nil
	}
	return args
}
