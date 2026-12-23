package logx

import "os"

// OpenFile opens a log file for appending. Only the account Memo runs under may
// read it, also when an earlier version created the file readable for everybody.
func OpenFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	// A log that somebody linked to /dev/null keeps the mode of the device.
	if st, serr := f.Stat(); serr == nil && st.Mode().IsRegular() && st.Mode().Perm() != 0o600 {
		_ = f.Chmod(0o600)
	}
	return f, nil
}
