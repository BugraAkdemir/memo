// SPDX-License-Identifier: AGPL-3.0-or-later

package gguf

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParts(t *testing.T) {
	cases := map[string][]string{
		"model.gguf":                      {"model.gguf"},
		"dir/m-00002-of-00003.gguf":       {"dir/m-00001-of-00003.gguf", "dir/m-00002-of-00003.gguf", "dir/m-00003-of-00003.gguf"},
		"m-00001-of-00001.gguf":           {"m-00001-of-00001.gguf"},
		"m-00004-of-00003.gguf":           {"m-00004-of-00003.gguf"},
		"m-00001-of-99999.gguf":           {"m-00001-of-99999.gguf"},
		"m-00001-of-00002.gguf.meta.json": {"m-00001-of-00002.gguf.meta.json"},
	}
	for name, want := range cases {
		if got := Parts(name); !slices.Equal(got, want) {
			t.Errorf("Parts(%q) = %v, want %v", name, got, want)
		}
	}
	if got := SplitStem("m-Q4_K_M-00001-of-00002.gguf"); got != "m-Q4_K_M" {
		t.Errorf("SplitStem = %q", got)
	}
	if got := SplitStem("model.gguf"); got != "" {
		t.Errorf("SplitStem of one file = %q", got)
	}
}

func TestFileSize_CountsEveryPart(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "m-00001-of-00002.gguf")
	for path, content := range map[string]string{first: "12345", filepath.Join(dir, "m-00002-of-00002.gguf"): "123"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := FileSize(first); got != 8 {
		t.Fatalf("FileSize = %d, want 8", got)
	}
	if got := FileSize(filepath.Join(dir, "none.gguf")); got != 0 {
		t.Fatalf("FileSize of nothing = %d", got)
	}
}
