// SPDX-License-Identifier: AGPL-3.0-or-later

// Package download fetches large files the way a home connection needs it: an
// interrupted transfer continues where it stopped (also after a restart of
// Memo), a connection that goes silent is dropped and tried again, a disk that
// is too small is noticed before it is full, and a finished file is checked
// against the size and SHA-256 its publisher names.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"memo/internal/fileutil"
)

const (
	partSuffix  = ".downloading"
	stateSuffix = ".json"

	// Reserve is the space that has to stay free next to a finished download: a
	// disk filled to the brim breaks the databases Memo keeps on it.
	Reserve int64 = 512 << 20

	defaultIdle    = 60 * time.Second
	defaultBackoff = 2 * time.Second
	defaultRetries = 3

	// spaceCheckEvery is how many bytes pass between two looks at the free space.
	spaceCheckEvery int64 = 64 << 20

	userAgent = "Memo (https://github.com/BugraAkdemir/memo)"
)

// ErrChecksum means the bytes that arrived are not the published ones. The
// partial file is deleted: there is nothing to continue.
var ErrChecksum = errors.New("download corrupted: sha256 mismatch")

// ErrStalled means no data arrived for a minute, several times in a row.
var ErrStalled = errors.New("download stalled: no data arrives")

// SpaceError means the disk is too small for the download.
type SpaceError struct {
	Need, Free int64 // bytes; Need includes Reserve
}

func (e *SpaceError) Error() string {
	return fmt.Sprintf("not enough free disk space: %d MB needed, %d MB free", e.Need>>20, e.Free>>20)
}

// StatusError is an answer of the server that is not the file.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("download status %d", e.Code) }

// NetworkError is a transfer that broke off. What arrived is kept.
type NetworkError struct{ Err error }

func (e *NetworkError) Error() string { return "download interrupted: " + e.Err.Error() }
func (e *NetworkError) Unwrap() error { return e.Err }

// Options describes one download.
type Options struct {
	URL    string
	Dest   string            // final path; the partial file lies next to it
	Size   int64             // exact size, 0 when unknown
	SHA256 string            // hex, "" when unknown
	Tag    map[string]string // kept with the partial file, see Partial

	// Transport replaces http.DefaultTransport (a test seam).
	Transport http.RoundTripper
	// OnProgress is called about ten times a second and once at the end. total is
	// 0 while the size is unknown.
	OnProgress func(done, total int64)

	Idle    time.Duration // silence after which the connection is dropped, 0 = a minute
	Backoff time.Duration // pause before the first retry, doubled each time, 0 = 2 s
	Retries int           // attempts in a row without progress, 0 = 3
}

// state is written next to the partial file, so a later run knows whether it can
// continue it.
type state struct {
	URL    string            `json:"url"`
	Size   int64             `json:"size,omitempty"`
	SHA256 string            `json:"sha256,omitempty"`
	ETag   string            `json:"etag,omitempty"`
	Tag    map[string]string `json:"tag,omitempty"`
}

// continues reports whether a partial file described by s holds the beginning of
// the file o asks for. The hash says so for certain; without one the server is
// asked with the ETag (If-Range).
func (s state) continues(o Options) bool {
	if s.Size > 0 && o.Size > 0 && s.Size != o.Size {
		return false
	}
	if o.SHA256 != "" || s.SHA256 != "" {
		return strings.EqualFold(s.SHA256, o.SHA256)
	}
	return s.URL == o.URL && s.ETag != ""
}

func partPath(dest string) string  { return dest + partSuffix }
func statePath(dest string) string { return dest + partSuffix + stateSuffix }

func readState(dest string) (state, bool) {
	var s state
	data, err := os.ReadFile(statePath(dest))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return state{}, false
	}
	return s, true
}

// RemovePartial deletes what an unfinished download of dest left behind.
func RemovePartial(dest string) {
	_ = os.Remove(partPath(dest))
	_ = os.Remove(statePath(dest))
}

// PartialSize is how much of dest an unfinished download already holds.
func PartialSize(dest string) int64 {
	fi, err := os.Stat(partPath(dest))
	if err != nil {
		return 0
	}
	return fi.Size()
}

// Partial is an unfinished download found on disk.
type Partial struct {
	Dest string
	Have int64
	Tag  map[string]string
}

// Partials returns the unfinished downloads below dir that can be continued, and
// deletes the others: those without a description (an import that was cut off, a
// download of an older version) and those nobody continued for maxAge. It must
// not run while a download is writing there.
func Partials(dir string, maxAge time.Duration) []Partial {
	var found []Partial
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if dest, ok := strings.CutSuffix(path, partSuffix+stateSuffix); ok {
			if _, err := os.Stat(partPath(dest)); os.IsNotExist(err) {
				_ = os.Remove(path)
			}
			return nil
		}
		dest, ok := strings.CutSuffix(path, partSuffix)
		if !ok {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		s, ok := readState(dest)
		if !ok || info.Size() == 0 || time.Since(info.ModTime()) > maxAge {
			RemovePartial(dest)
			return nil
		}
		found = append(found, Partial{Dest: dest, Have: info.Size(), Tag: s.Tag})
		return nil
	})
	return found
}

// freeBytes is a seam for tests.
var freeBytes = fileutil.FreeBytes

// CheckSpace fails with a *SpaceError unless the disk that holds dir has room for
// need more bytes and Reserve. Not being able to ask is no reason to refuse.
func CheckSpace(dir string, need int64) error {
	free, err := freeBytes(dir)
	if err != nil {
		return nil
	}
	if want := need + Reserve; free < uint64(want) {
		return &SpaceError{Need: want, Free: int64(free)}
	}
	return nil
}

// WriteError turns a failed write below dir into a *SpaceError when the disk is
// full. need is what was still to be written.
func WriteError(dir string, err error, need int64) error {
	free, ferr := freeBytes(dir)
	if errors.Is(err, syscall.ENOSPC) || (ferr == nil && free < 1<<20) {
		return &SpaceError{Need: need + Reserve, Free: int64(free)}
	}
	return fmt.Errorf("write file: %w", err)
}

// Fetch downloads o.URL to o.Dest and returns nil only when the whole file is
// there and matches. When it fails, what arrived stays on disk and the next Fetch
// continues it; RemovePartial throws it away.
func Fetch(ctx context.Context, o Options) error {
	if o.Idle <= 0 {
		o.Idle = defaultIdle
	}
	if o.Backoff <= 0 {
		o.Backoff = defaultBackoff
	}
	if o.Retries <= 0 {
		o.Retries = defaultRetries
	}
	if err := os.MkdirAll(filepath.Dir(o.Dest), 0o755); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}

	s, ok := readState(o.Dest)
	if !ok || !s.continues(o) {
		RemovePartial(o.Dest)
		s = state{}
	}
	s.URL, s.Size, s.SHA256, s.Tag = o.URL, o.Size, o.SHA256, o.Tag

	f, err := os.OpenFile(partPath(o.Dest), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	t := &transfer{o: o, f: f, state: s, sum: sha256.New(), size: o.Size}
	err = t.run(ctx)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("write file: %w", cerr)
	}
	if err != nil {
		if PartialSize(o.Dest) == 0 || errors.Is(err, ErrChecksum) {
			RemovePartial(o.Dest)
		}
		return err
	}
	if err := rename(ctx, partPath(o.Dest), o.Dest); err != nil {
		return fmt.Errorf("finish file: %w", err)
	}
	_ = os.Remove(statePath(o.Dest))
	return nil
}

// rename moves the finished file into place. On Windows a virus scanner may hold
// a file that was just written for a moment.
func rename(ctx context.Context, from, to string) error {
	var err error
	for range 5 {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		if pause(ctx, 300*time.Millisecond) != nil {
			break
		}
	}
	return err
}

func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type transfer struct {
	o     Options
	f     *os.File
	state state
	sum   hash.Hash

	have      int64 // bytes in f, all of them in sum
	size      int64 // of the whole file, 0 = unknown
	nextSpace int64 // look at the free space again at this many bytes
	reported  time.Time
}

func (t *transfer) run(ctx context.Context) error {
	if err := t.readExisting(ctx); err != nil {
		return err
	}
	t.report(true)
	if err := t.checkSpace(); err != nil {
		return err
	}
	failures := 0
	for t.size == 0 || t.have < t.size {
		before := t.have
		err := t.attempt(ctx)
		t.report(true)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !worthRetrying(err) {
			return err
		}
		if t.have > before {
			failures = 0
		}
		if failures++; failures > t.o.Retries {
			return err
		}
		if err := pause(ctx, t.o.Backoff<<(failures-1)); err != nil {
			return err
		}
	}
	if want := t.o.SHA256; want != "" {
		if got := hex.EncodeToString(t.sum.Sum(nil)); !strings.EqualFold(got, want) {
			return fmt.Errorf("%w (got %s, want %s)", ErrChecksum, got, want)
		}
	}
	return nil
}

func worthRetrying(err error) bool {
	var status *StatusError
	if errors.As(err, &status) {
		return status.Code == http.StatusRequestTimeout || status.Code == http.StatusTooManyRequests || status.Code >= 500
	}
	var network *NetworkError
	return errors.As(err, &network)
}

// readExisting feeds the bytes of an earlier attempt to the checksum.
func (t *transfer) readExisting(ctx context.Context) error {
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := t.f.Read(buf)
		t.sum.Write(buf[:n])
		t.have += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read partial file: %w", err)
		}
	}
	if t.size > 0 && t.have > t.size {
		return t.restart()
	}
	return nil
}

func (t *transfer) restart() error {
	if err := t.f.Truncate(0); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	if _, err := t.f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	t.sum.Reset()
	t.have = 0
	return nil
}

func (t *transfer) checkSpace() error {
	t.nextSpace = t.have + spaceCheckEvery
	if t.size == 0 {
		return nil
	}
	return CheckSpace(filepath.Dir(t.o.Dest), t.size-t.have)
}

func (t *transfer) report(now bool) {
	if t.o.OnProgress == nil || (!now && time.Since(t.reported) < 100*time.Millisecond) {
		return
	}
	t.reported = time.Now()
	t.o.OnProgress(t.have, t.size)
}

// attempt makes one request and stores what it brings. It ends the request when
// nothing arrives for o.Idle.
func (t *transfer) attempt(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var silent atomic.Bool
	idle := time.AfterFunc(t.o.Idle, func() {
		silent.Store(true)
		cancel()
	})
	defer idle.Stop()
	err := t.receive(ctx, idle)
	if err != nil && silent.Load() && parent.Err() == nil {
		return &NetworkError{Err: ErrStalled}
	}
	return err
}

func (t *transfer) receive(ctx context.Context, idle *time.Timer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.o.URL, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Encoding", "identity") // a range of compressed bytes would be useless
	if t.have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", t.have))
		// With a hash the finished file is checked anyway. An ETag then only costs
		// restarts, because each of a download service's servers has its own.
		if t.state.SHA256 == "" && t.state.ETag != "" {
			req.Header.Set("If-Range", t.state.ETag)
		}
	}
	resp, err := (&http.Client{Transport: t.o.Transport}).Do(req)
	if err != nil {
		return &NetworkError{Err: err}
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK: // the whole file, whatever was asked for
		if t.size > 0 && resp.ContentLength > 0 && resp.ContentLength != t.size {
			return fmt.Errorf("the server has a file of %d bytes, expected %d", resp.ContentLength, t.size)
		}
		if err := t.restart(); err != nil {
			return err
		}
		if t.size == 0 && resp.ContentLength > 0 {
			t.size = resp.ContentLength
		}
	case http.StatusPartialContent:
		start, total := contentRange(resp.Header.Get("Content-Range"))
		if start != t.have || (total > 0 && t.size > 0 && total != t.size) {
			return t.startOver("the server sent another part of the file")
		}
		if t.size == 0 {
			t.size = total
		}
	case http.StatusRequestedRangeNotSatisfiable:
		return t.startOver("the server has no more of this file")
	default:
		return &StatusError{Code: resp.StatusCode}
	}

	t.state.Size, t.state.ETag = t.size, ""
	if tag := resp.Header.Get("ETag"); !strings.HasPrefix(tag, "W/") {
		t.state.ETag = tag
	}
	if data, err := json.Marshal(t.state); err == nil {
		// Without it the next run starts from zero, which is no reason to stop now.
		_ = os.WriteFile(statePath(t.o.Dest), data, 0o644)
	}
	if err := t.checkSpace(); err != nil {
		return err
	}

	buf := make([]byte, 256<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			idle.Reset(t.o.Idle)
			if t.size > 0 && t.have+int64(n) > t.size {
				return t.startOver("the server sent more than the file")
			}
			if err := t.store(buf[:n]); err != nil {
				return err
			}
			t.report(false)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return &NetworkError{Err: readErr}
		}
	}
	if t.size > 0 && t.have != t.size {
		return &NetworkError{Err: io.ErrUnexpectedEOF}
	}
	return nil
}

// startOver drops what is there and has the caller try again from zero.
func (t *transfer) startOver(why string) error {
	if err := t.restart(); err != nil {
		return err
	}
	return &NetworkError{Err: errors.New(why)}
}

func (t *transfer) store(data []byte) error {
	n, err := t.f.Write(data)
	t.sum.Write(data[:n])
	t.have += int64(n)
	dir := filepath.Dir(t.o.Dest)
	if err != nil {
		return WriteError(dir, err, max(t.size-t.have, 0))
	}
	if t.have >= t.nextSpace {
		// Something else may be filling the disk at the same time.
		t.nextSpace = t.have + spaceCheckEvery
		if free, err := freeBytes(dir); err == nil && t.size > 0 && free < uint64(t.size-t.have) {
			return &SpaceError{Need: t.size - t.have + Reserve, Free: int64(free)}
		}
	}
	return nil
}

// contentRange reads "bytes 100-199/200". start is -1 when it is not that, total
// 0 when the server does not say it.
func contentRange(header string) (start, total int64) {
	rest, ok := strings.CutPrefix(header, "bytes ")
	if !ok {
		return -1, 0
	}
	span, whole, _ := strings.Cut(rest, "/")
	first, _, _ := strings.Cut(span, "-")
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		return -1, 0
	}
	total, _ = strconv.ParseInt(whole, 10, 64) // "*" = unknown
	return start, total
}
