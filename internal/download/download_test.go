// SPDX-License-Identifier: AGPL-3.0-or-later

package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL + "/file"
}

func setFree(t *testing.T, bytes uint64) {
	t.Helper()
	old := freeBytes
	freeBytes = func(string) (uint64, error) { return bytes, nil }
	t.Cleanup(func() { freeBytes = old })
}

// cutOff announces the whole body from the requested offset and ends after n
// bytes of it, like a connection that drops.
func cutOff(w http.ResponseWriter, body []byte, from, n int) {
	w.Header().Set("Content-Length", strconv.Itoa(len(body)-from))
	if from > 0 {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(body)-1, len(body)))
		w.WriteHeader(http.StatusPartialContent)
	}
	_, _ = w.Write(body[from : from+n])
}

func rangeStart(r *http.Request) int {
	v := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-")
	n, _ := strconv.Atoi(v)
	return n
}

func TestFetch_ContinuesWhereTheConnectionBroke(t *testing.T) {
	setFree(t, 1<<40)
	body := bytes.Repeat([]byte("0123456789"), 100)
	var requests atomic.Int32
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		from := rangeStart(r)
		if requests.Add(1) == 1 {
			cutOff(w, body, 0, 400)
			return
		}
		if from != 400 {
			t.Errorf("second request starts at %d, want 400", from)
		}
		cutOff(w, body, from, len(body)-from)
	})
	dest := filepath.Join(t.TempDir(), "sub", "model.gguf")
	var last, total int64
	err := Fetch(context.Background(), Options{
		URL: url, Dest: dest, Size: int64(len(body)), SHA256: hexSum(body), Backoff: time.Millisecond,
		OnProgress: func(done, all int64) { last, total = done, all },
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("wrong content (%d bytes): %v", len(got), err)
	}
	if last != int64(len(body)) || total != int64(len(body)) {
		t.Fatalf("last progress %d of %d", last, total)
	}
	entries, _ := os.ReadDir(filepath.Dir(dest))
	if len(entries) != 1 {
		t.Fatalf("left files behind: %v", entries)
	}
}

// A download that Memo was closed in the middle of continues in the next run.
func TestFetch_ContinuesInANewRun(t *testing.T) {
	setFree(t, 1<<40)
	body := bytes.Repeat([]byte("abcdefgh"), 64)
	var broken atomic.Bool
	broken.Store(true)
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		from := rangeStart(r)
		if broken.Load() {
			if from >= 100 {
				http.Error(w, "away", http.StatusServiceUnavailable)
				return
			}
			cutOff(w, body, from, 100)
			return
		}
		if from != 100 {
			t.Errorf("continued at %d, want 100", from)
		}
		cutOff(w, body, from, len(body)-from)
	})
	dir := t.TempDir()
	dest := filepath.Join(dir, "model.gguf")
	o := Options{URL: url, Dest: dest, Size: int64(len(body)), SHA256: hexSum(body), Backoff: time.Millisecond, Tag: map[string]string{"repo": "a/b"}}
	var status *StatusError
	if err := Fetch(context.Background(), o); !errors.As(err, &status) || status.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %v", err)
	}
	if n := PartialSize(dest); n != 100 {
		t.Fatalf("kept %d bytes, want 100", n)
	}
	found := Partials(dir, time.Hour)
	if len(found) != 1 || found[0].Dest != dest || found[0].Have != 100 || found[0].Tag["repo"] != "a/b" {
		t.Fatalf("partials: %+v", found)
	}
	broken.Store(false)
	if err := Fetch(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, body) {
		t.Fatal("wrong content after continuing")
	}
}

func TestFetch_StartsOverWhenTheFileIsAnotherOne(t *testing.T) {
	setFree(t, 1<<40)
	dest := filepath.Join(t.TempDir(), "model.gguf")
	body := []byte("the new content")
	if err := os.WriteFile(partPath(dest), []byte("the old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath(dest), []byte(`{"url":"x","size":15,"sha256":"aa"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			t.Error("continued a different file")
		}
		_, _ = w.Write(body)
	})
	if err := Fetch(context.Background(), Options{URL: url, Dest: dest, Size: int64(len(body)), SHA256: hexSum(body)}); err != nil {
		t.Fatal(err)
	}
}

// Without a hash the server decides with the ETag whether the rest still fits.
func TestFetch_UsesTheETagWhenThereIsNoHash(t *testing.T) {
	setFree(t, 1<<40)
	body := bytes.Repeat([]byte("x"), 300)
	var requests atomic.Int32
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if requests.Add(1) == 1 {
			cutOff(w, body, 0, 200)
			return
		}
		if r.Header.Get("If-Range") != `"v1"` {
			t.Errorf("If-Range = %q", r.Header.Get("If-Range"))
		}
		_, _ = w.Write(body) // "it changed": the whole file again
	})
	dest := filepath.Join(t.TempDir(), "f")
	if err := Fetch(context.Background(), Options{URL: url, Dest: dest, Backoff: time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, body) {
		t.Fatalf("got %d bytes", len(got))
	}
}

func TestFetch_GivesUpOnASilentConnection(t *testing.T) {
	setFree(t, 1<<40)
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	err := Fetch(context.Background(), Options{
		URL: url, Dest: filepath.Join(t.TempDir(), "f"), Idle: 30 * time.Millisecond, Backoff: time.Millisecond, Retries: 1,
	})
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("got %v, want ErrStalled", err)
	}
}

func TestFetch_DamagedFileIsNotKept(t *testing.T) {
	setFree(t, 1<<40)
	dir := t.TempDir()
	url := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("wrong")) })
	err := Fetch(context.Background(), Options{URL: url, Dest: filepath.Join(dir, "f"), Size: 5, SHA256: hexSum([]byte("right"))})
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("got %v, want ErrChecksum", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left files behind: %v", entries)
	}
}

func TestFetch_RefusesWhenTheDiskIsTooSmall(t *testing.T) {
	setFree(t, uint64(Reserve)+10)
	url := serve(t, func(w http.ResponseWriter, r *http.Request) { t.Error("asked for a file that does not fit") })
	err := Fetch(context.Background(), Options{URL: url, Dest: filepath.Join(t.TempDir(), "f"), Size: 1000})
	var space *SpaceError
	if !errors.As(err, &space) || space.Need != Reserve+1000 || space.Free != Reserve+10 {
		t.Fatalf("got %v", err)
	}
}

func TestFetch_DoesNotRetryAMissingFile(t *testing.T) {
	setFree(t, 1<<40)
	var requests atomic.Int32
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	})
	dir := t.TempDir()
	err := Fetch(context.Background(), Options{URL: url, Dest: filepath.Join(dir, "f"), Backoff: time.Millisecond})
	var status *StatusError
	if !errors.As(err, &status) || status.Code != http.StatusNotFound || requests.Load() != 1 {
		t.Fatalf("got %v after %d requests", err, requests.Load())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left files behind: %v", entries)
	}
}

func TestPartials_ThrowsAwayWhatNobodyContinues(t *testing.T) {
	dir := t.TempDir()
	put := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put("unknown.gguf"+partSuffix, "half")
	put("alone.gguf"+partSuffix+stateSuffix, "{}")
	old := put("old.gguf"+partSuffix, "half")
	put("old.gguf"+partSuffix+stateSuffix, "{}")
	put("fresh.gguf"+partSuffix, "half")
	put("fresh.gguf"+partSuffix+stateSuffix, "{}")
	put("model.gguf", "whole")
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	found := Partials(dir, 24*time.Hour)
	if len(found) != 1 || filepath.Base(found[0].Dest) != "fresh.gguf" {
		t.Fatalf("found %+v", found)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 3 { // fresh, its description and the finished model
		t.Fatalf("left on disk: %v", entries)
	}
}
