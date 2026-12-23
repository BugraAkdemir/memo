package fileutil

import (
	"errors"
	"io"
	"io/fs"
	"memo/internal/logx"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var (
	heldMu sync.RWMutex
	held   map[string]bool
)

// HoldWrites makes AtomicWrite (and every writer that asks Held) leave the
// given files alone until Memo is restarted; a directory covers everything
// below it. A restored backup replaces files whose old content still lives in
// memory all over the app. Without this, the next setting that is changed, or
// just a paired phone being seen, writes that old content straight over the
// restored file.
func HoldWrites(paths ...string) {
	heldMu.Lock()
	defer heldMu.Unlock()
	if held == nil {
		held = make(map[string]bool)
	}
	for _, p := range paths {
		held[absPath(p)] = true
	}
}

// Held reports whether path must not be written before the restart. The skip
// is logged here, so a caller only has to return.
func Held(path string) bool {
	heldMu.RLock()
	defer heldMu.RUnlock()
	if len(held) == 0 {
		return false
	}
	for p := absPath(path); ; p = filepath.Dir(p) {
		if held[p] {
			logx.Printf("fileutil: %s was restored or reset; not written again before the restart", path)
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
}

// ReleaseWrites forgets every hold: before Memo itself puts new content in
// place (a wipe after a restore) and between tests (config.ResetForTests).
func ReleaseWrites() {
	heldMu.Lock()
	held = nil
	heldMu.Unlock()
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// AtomicWrite writes data to path using a sibling .tmp file followed by an
// os.Rename. Because Rename is atomic on the same filesystem, a crash between
// the write and the rename leaves the original file intact.
//
// The .tmp file is always in the same directory as path, so the rename never
// crosses a filesystem boundary.
//
// On Windows, os.Rename fails when the destination file is held open by
// another reader (ERROR_ACCESS_DENIED). We fall back to a copy-then-delete
// in that case so session saves and config writes don't fail on Windows.
//
// A path under HoldWrites is skipped without an error.
func AtomicWrite(path string, data []byte, perm fs.FileMode) error {
	if Held(path) {
		return nil
	}
	tmp := path + ".tmp"
	if err := writeSynced(tmp, data, perm); err != nil {
		// The file may have been created before the write failed partway (e.g.
		// disk full); clean up best-effort so we don't leave a partial .tmp
		// file behind.
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		if copyErr := copyFile(tmp, path, perm); copyErr != nil {
			// Best-effort cleanup; don't let a cleanup error mask the
			// original rename error.
			os.Remove(tmp)
			return err // return the original rename error
		}
		os.Remove(tmp)
	}
	return nil
}

// writeSynced is os.WriteFile that waits until the data is on the disk. The rename
// that follows may otherwise reach the disk before the data does, and a power cut
// in between leaves an empty or half-written file under the real name.
func writeSynced(path string, data []byte, perm fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	// Some network and FUSE file systems cannot sync; saving there goes on as before.
	if err := f.Sync(); err != nil && !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, syscall.EINVAL) {
		f.Close()
		return err
	}
	return f.Close()
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); cerr != nil {
			logx.Printf("fileutil: close dst %s: %v", dst, cerr)
		}
	}()

	_, err = io.Copy(out, in)
	return err
}
