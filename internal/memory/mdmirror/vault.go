// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// VaultLink is one pool folder made visible inside an Obsidian vault.
type VaultLink struct {
	Pool   string `json:"pool"`
	Link   string `json:"link"`
	Target string `json:"target"`
	Status string `json:"status"` // "created", "exists", or the error
}

// LinkVault makes every pool's notes appear in an Obsidian vault as
// <vault>/<folder>/<pool name>, linking — never copying — the folders, so
// the notes stay where Memo reads them. On Windows, where a symlink needs
// developer mode or admin rights, a directory junction is used instead.
// An existing path that is not a link to the right folder is left alone.
func LinkVault(vault, folder string, pools []Pool) ([]VaultLink, error) {
	st, err := os.Stat(vault)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", vault)
	}
	base := filepath.Join(vault, folder)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	var out []VaultLink
	for _, p := range pools {
		l := VaultLink{Pool: p.Name, Link: filepath.Join(base, noteName(p.Name)), Target: p.Dir}
		if err := os.MkdirAll(p.Dir, 0o755); err != nil {
			l.Status = err.Error()
			out = append(out, l)
			continue
		}
		if cur, err := filepath.EvalSymlinks(l.Link); err == nil {
			want, _ := filepath.EvalSymlinks(p.Dir)
			if cur == want {
				l.Status = "exists"
			} else {
				l.Status = "a different folder already exists there; left alone"
			}
			out = append(out, l)
			continue
		} else if _, lerr := os.Lstat(l.Link); lerr == nil {
			l.Status = "a broken link or file already exists there; left alone"
			out = append(out, l)
			continue
		}
		if err := os.Symlink(p.Dir, l.Link); err != nil {
			if runtime.GOOS != "windows" {
				l.Status = err.Error()
				out = append(out, l)
				continue
			}
			if jerr := exec.Command("cmd", "/c", "mklink", "/J", l.Link, p.Dir).Run(); jerr != nil {
				l.Status = fmt.Sprintf("symlink: %v; junction: %v", err, jerr)
				out = append(out, l)
				continue
			}
		}
		l.Status = "created"
		out = append(out, l)
	}
	return out, nil
}
