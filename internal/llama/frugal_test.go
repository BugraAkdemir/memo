// SPDX-License-Identifier: AGPL-3.0-or-later

package llama

import (
	"slices"
	"testing"

	"memo/internal/bysystem"
)

func TestFrugalArgs(t *testing.T) {
	requireLinux(t)
	installed := bysystem.Installed
	t.Cleanup(func() { bysystem.Installed = installed })
	accepting := probeBinary(t, t.TempDir(), "cpu", noGPU, true)
	rejecting := probeBinary(t, t.TempDir(), "cpu", noGPU, false) // an older build: unknown flag

	bysystem.Installed = func() bool { return true }
	if got := frugalArgs(accepting); len(got) != 4 || !slices.Contains(got, "--sleep-idle-seconds") || !slices.Contains(got, "--cache-ram") {
		t.Errorf("a Memo of the system starts its engine with %q", got)
	}
	if got := frugalArgs(rejecting); got != nil {
		t.Errorf("an engine that knows neither option gets %q", got)
	}
	bysystem.Installed = func() bool { return false }
	if got := frugalArgs(accepting); got != nil {
		t.Errorf("a Memo installed by hand starts its engine with %q", got)
	}
}

func TestChatCacheMB(t *testing.T) {
	for ram, want := range map[int]int{0: 512, 3800: 512, 7800: 975, 15800: 1975, 64000: 8000, 128000: 8192} {
		if got := chatCacheMB(ram); got != want {
			t.Errorf("%d MB of memory: %d, want %d", ram, got, want)
		}
	}
}
