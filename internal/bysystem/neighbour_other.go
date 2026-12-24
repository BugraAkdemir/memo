// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package bysystem

// Only a Linux system brings Memo.
func ownUID() int { return 0 }

func listener(int) (uid int, ok bool) { return 0, false }
