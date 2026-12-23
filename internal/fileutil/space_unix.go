// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package fileutil

import "syscall"

// FreeBytes is the space this user can still write on the disk that holds dir,
// which must exist.
func FreeBytes(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
