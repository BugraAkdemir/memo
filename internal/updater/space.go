// SPDX-License-Identifier: AGPL-3.0-or-later

package updater

// FreeBytes reports how much a normal user can still write to the disk dir is on.
func FreeBytes(dir string) (uint64, error) { return freeBytes(dir) }
