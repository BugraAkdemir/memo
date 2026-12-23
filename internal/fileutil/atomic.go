package fileutil

import (
	"errors"
	"io"
	"io/fs"
	"memo/internal/logx"
	"os"
	"syscall"
)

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
func AtomicWrite(path string, data []byte, perm fs.FileMode) error {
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
