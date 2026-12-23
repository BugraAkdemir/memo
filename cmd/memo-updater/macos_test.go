// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMacOSTooOld(t *testing.T) {
	old := macOSVersion
	t.Cleanup(func() { macOSVersion = old })
	for v, tooOld := range map[string]bool{
		"13.6.1": true, "13": true, "12.7.6": true, "10.16": true,
		"14.0": false, "14.7.1": false, "15.1": false, "26.0": false,
		"": false, "unknown": false, // not a Mac, or it cannot be told: no reason to refuse
	} {
		macOSVersion = func() string { return v }
		if err := macOSTooOld(); (err != nil) != tooOld {
			t.Errorf("macOS %q: %v", v, err)
		}
	}
}

// The number is written in two places; the Podfile decides what the app is built for.
func TestMinMacOS_IsWhatTheAppIsBuiltFor(t *testing.T) {
	b, err := os.ReadFile("../../frontend/macos/Podfile")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("platform :osx, '%d.", minMacOS); !strings.Contains(string(b), want) {
		t.Errorf("frontend/macos/Podfile does not say %s", want)
	}
}

func TestMacOS_TooOldKeepsTheOldVersionAndStartsIt(t *testing.T) {
	f := newFakeInstall(t, "", "", "")
	old := macOSVersion
	t.Cleanup(func() { macOSVersion = old })
	macOSVersion = func() string { return "13.6.1" }

	if code := run(f.args, os.Stderr); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	waitFor(t, func() bool { return slices.Equal(f.started(t), []string{"launcher"}) }, "the old Memo to be started again")
	f.check(t, "V4.6.0", false)
	if n := f.note(); !strings.Contains(n, "bu Mac'te macOS 13.6.1 var") || !strings.HasSuffix(n, "this Mac has macOS 13.6.1; nothing was changed") {
		t.Errorf("note = %q", n)
	}
	time.Sleep(50 * time.Millisecond) // and only once
	if got := f.started(t); len(got) != 1 {
		t.Errorf("started %q", got)
	}
}
