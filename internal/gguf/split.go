// SPDX-License-Identifier: AGPL-3.0-or-later

package gguf

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
)

// Large models are published in several files, "name-00001-of-00003.gguf" and so
// on. llama.cpp opens the first one and finds the others next to it, so the
// first file stands for the model everywhere in Memo.
var splitName = regexp.MustCompile(`(?i)-(\d{5})-of-(\d{5})\.gguf$`)

// maxParts is far above what is published; a larger figure is not a split model.
const maxParts = 1000

// Parts returns the names of all files of the model that name belongs to, the
// first part first, or just name when the model is one file. name may be a path.
func Parts(name string) []string {
	m := splitName.FindStringSubmatchIndex(name)
	if m == nil {
		return []string{name}
	}
	part, _ := strconv.Atoi(name[m[2]:m[3]])
	total, _ := strconv.Atoi(name[m[4]:m[5]])
	if part < 1 || part > total || total > maxParts {
		return []string{name}
	}
	parts := make([]string, total)
	for i := range parts {
		parts[i] = fmt.Sprintf("%s%05d%s", name[:m[2]], i+1, name[m[3]:])
	}
	return parts
}

// SplitStem is name without the part number and ".gguf", or "" for a model in one
// file.
func SplitStem(name string) string {
	m := splitName.FindStringIndex(name)
	if m == nil {
		return ""
	}
	return name[:m[0]]
}

// FileSize is the size of a model on disk, all parts together. Parts that are not
// there count nothing; it is 0 when there is no file at all.
func FileSize(path string) int64 {
	var size int64
	for _, p := range Parts(path) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			size += fi.Size()
		}
	}
	return size
}
