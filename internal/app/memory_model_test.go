// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/download"
	"memo/internal/modelstore"
)

// fakeHub answers for Hugging Face: one repository with one file.
type fakeHub struct {
	file, content string
	down          atomic.Bool
	hold          chan struct{} // when set, the file waits for it
	asked         atomic.Int32  // requests for the file
}

func (h *fakeHub) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := func(code int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if strings.HasSuffix(r.URL.Path, "/tree/main") {
			return answer(http.StatusOK, `[{"path":"`+h.file+`"}]`)
		}
		return answer(http.StatusOK, "{}")
	}
	h.asked.Add(1)
	if h.down.Load() {
		return answer(http.StatusNotFound, "gone")
	}
	if h.hold != nil {
		select {
		case <-h.hold:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return answer(http.StatusOK, h.content)
}

// onWait runs then when somebody starts to wait on it: the file arrives only once
// the second caller has joined the running download, however busy the machine is.
type onWait struct {
	context.Context
	once sync.Once
	then func()
}

func (c *onWait) Done() <-chan struct{} {
	c.once.Do(c.then)
	return c.Context.Done()
}

func newMemoryModelApp(t *testing.T, hub *fakeHub) (*App, string) {
	t.Helper()
	root := t.TempDir()
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	cfg, err := config.Load(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Memory.MemoryEnabled, cfg.Memory.EmbeddingAutoStart = true, true
	models := filepath.Join(root, "models")
	store := modelstore.New(models)
	store.SetTransport(hub)
	return &App{cfg: cfg, modelStore: store}, filepath.Join(models, hub.file)
}

func TestFetchMemoryModel_IsAnOrdinaryDownload(t *testing.T) {
	hub := &fakeHub{file: "nomic-embed.gguf", content: "weights", hold: make(chan struct{})}
	a, path := newMemoryModelApp(t, hub)
	// Somebody pressed Download while Memo wants it too: one writer, not two.
	if err := a.DownloadModel("a/b", hub.file, 0); err != nil {
		t.Fatal(err)
	}
	if err := a.DownloadModel("a/b", hub.file, 0); err != nil {
		t.Fatalf("second request: %v", err)
	}
	if rows := a.GetDownloadProgress(); len(rows) != 1 || rows[0].Filename != hub.file {
		t.Fatalf("rows: %+v", rows)
	}
	if !a.fetchMemoryModel(&onWait{Context: context.Background(), then: func() { close(hub.hold) }}, "a/b", hub.file) {
		t.Fatal("not fetched")
	}
	if got, _ := os.ReadFile(path); string(got) != "weights" {
		t.Fatalf("content %q", got)
	}
	if n := hub.asked.Load(); n != 1 {
		t.Fatalf("asked for the file %d times", n)
	}
}

func TestFetchMemoryModel_WaitsForTheSetup(t *testing.T) {
	hub := &fakeHub{file: "nomic-embed.gguf", content: "weights"}
	a, _ := newMemoryModelApp(t, hub)
	a.startedAt = time.Now()
	if a.fetchMemoryModel(context.Background(), "a/b", hub.file) || hub.asked.Load() != 0 {
		t.Fatal("downloaded right after the start, before a setup could ask")
	}
	a.startedAt = time.Now().Add(-time.Hour)
	a.GetOnboardingState() // the wizard is open
	if a.fetchMemoryModel(context.Background(), "a/b", hub.file) || hub.asked.Load() != 0 {
		t.Fatal("downloaded while the setup was asking")
	}
	if err := a.SetOnboardingComplete(true); err != nil {
		t.Fatal(err)
	}
	if !a.fetchMemoryModel(context.Background(), "a/b", hub.file) {
		t.Fatal("not downloaded after the setup")
	}
}

func TestFetchMemoryModel_PausesAfterAFailure(t *testing.T) {
	hub := &fakeHub{file: "nomic-embed.gguf", content: "weights"}
	hub.down.Store(true)
	a, _ := newMemoryModelApp(t, hub)
	for range 3 {
		if a.fetchMemoryModel(context.Background(), "a/b", hub.file) {
			t.Fatal("fetched from a hub that is down")
		}
	}
	if n := hub.asked.Load(); n != 1 {
		t.Fatalf("asked %d times in a row, want one attempt and then a pause", n)
	}
	if rows := a.GetDownloadProgress(); len(rows) != 1 || !strings.Contains(rows[0].Error, "no longer on Hugging Face") {
		t.Fatalf("rows: %+v", rows)
	}
	hub.down.Store(false)
	a.memoryModelNext = time.Time{}
	if !a.fetchMemoryModel(context.Background(), "a/b", hub.file) {
		t.Fatal("not fetched after the pause")
	}
}

// Cancelling the download is an answer; it used to start again 30 seconds later.
func TestFetchMemoryModel_CancelMeansNo(t *testing.T) {
	hub := &fakeHub{file: "nomic-embed.gguf", content: "weights", hold: make(chan struct{})}
	a, _ := newMemoryModelApp(t, hub)
	done := make(chan bool, 1)
	go func() { done <- a.fetchMemoryModel(context.Background(), "a/b", hub.file) }()
	waitFor(t, "the download", func() bool { return hub.asked.Load() > 0 })
	a.CancelDownload("a/b", hub.file)
	if <-done {
		t.Fatal("cancelled download reported as done")
	}
	if a.memoryModelWanted() {
		t.Fatal("the download would start again")
	}
	// Downloading it on purpose turns it on again.
	close(hub.hold)
	if err := a.DownloadModel("a/b", hub.file, 0); err != nil {
		t.Fatal(err)
	}
	if !a.memoryModelWanted() {
		t.Fatal("a chosen memory model is not started")
	}
	if err := a.modelStore.WaitDownload(context.Background(), "a/b", hub.file); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadError_SaysWhatToDo(t *testing.T) {
	a := &App{}
	cases := []struct {
		err        error
		code, want string
	}{
		{&download.SpaceError{Need: 5 << 30, Free: 300 << 20}, "disk_full", "5.0 GB free and has 300 MB"},
		{&download.StatusError{Code: 401}, "download_not_allowed", "Pick another model"},
		{&download.StatusError{Code: 503}, "download_server", "503"},
		{&download.NetworkError{Err: errors.New("connection reset")}, "download_offline", "Check your internet"},
		{&download.NetworkError{Err: download.ErrStalled}, "download_stalled", "went silent"},
		{modelstore.ErrInterrupted, "download_interrupted", "continue it"},
	}
	for _, tc := range cases {
		var worded *WordedError
		if err := a.downloadError(tc.err); !errors.As(err, &worded) || worded.ErrorCode() != tc.code || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: got %v, want %s with %q", tc.err, err, tc.code, tc.want)
		}
	}
	if err := a.downloadError(context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
}
