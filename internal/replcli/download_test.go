package replcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// downloadServer is a backend with one repository of two files. done decides
// whether a started download has ended.
type downloadServer struct {
	mu        sync.Mutex
	started   map[string]any
	cancelled map[string]any
	polls     int
	polled    chan struct{} // closed at the first question about progress
	done      func(polls int) bool
	fail      string
	loaded    []string
}

func (d *downloadServer) serve(tt *testing.T) *httptest.Server {
	tt.Helper()
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	body := func(r *http.Request) map[string]any {
		m := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/models/search", func(w http.ResponseWriter, r *http.Request) {
		reply(w, []HFModel{{ID: "org/qwen-GGUF", Downloads: 10}})
	})
	mux.HandleFunc("/api/models/files", func(w http.ResponseWriter, r *http.Request) {
		reply(w, []GGUFFile{{Filename: "qwen-Q2_K.gguf", Size: 1e9}, {Filename: "qwen-Q4_K_M.gguf", Size: 2e9}})
	})
	mux.HandleFunc("/api/models/download", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.started = body(r)
		reply(w, map[string]string{"ok": "true"})
	})
	mux.HandleFunc("/api/models/download/cancel", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.cancelled = body(r)
		reply(w, map[string]string{"ok": "true"})
	})
	mux.HandleFunc("/api/models/download/progress", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.polls++; d.polls == 1 && d.polled != nil {
			close(d.polled)
		}
		if d.done(d.polls) {
			reply(w, []ModelDownloadProgress{})
			return
		}
		reply(w, []ModelDownloadProgress{{Active: true, RepoID: "org/qwen-GGUF", Filename: "qwen-Q4_K_M.gguf", Percent: 50, Error: d.fail}})
	})
	mux.HandleFunc("/api/models/local", func(w http.ResponseWriter, r *http.Request) {
		reply(w, []LocalModel{{Filename: "qwen-Q4_K_M.gguf", Path: "/m/qwen-Q4_K_M.gguf", SupportsTools: true}})
	})
	mux.HandleFunc("/api/models/start", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		path, _ := body(r)["path"].(string)
		d.loaded = append(d.loaded, path)
		reply(w, map[string]string{"ok": "true"})
	})
	srv := httptest.NewServer(mux)
	tt.Cleanup(srv.Close)
	return srv
}

// lateKeys gives the menu keys at once and the rest once the wait has begun.
type lateKeys struct {
	first io.Reader
	then  io.Reader
	gate  <-chan struct{}
}

func (k *lateKeys) Read(p []byte) (int, error) {
	if n, err := k.first.Read(p); err == nil {
		return n, nil
	}
	<-k.gate
	return k.then.Read(p)
}

func downloadSession(url string, keys io.Reader, typed string) (*session, *lockedBuffer) {
	out := &lockedBuffer{}
	return &session{
		client:  NewClient(url),
		ctx:     context.Background(),
		out:     out,
		scanner: bufio.NewScanner(strings.NewReader(typed)),
		keys:    newKeySource(keys),
	}, out
}

func fastDownloadPoll(tt *testing.T) {
	old := downloadPoll
	downloadPoll = 5 * time.Millisecond
	tt.Cleanup(func() { downloadPoll = old })
}

func TestModelDownload_SearchPickWaitAndStart(tt *testing.T) {
	fastDownloadPoll(tt)
	d := &downloadServer{done: func(polls int) bool { return polls > 2 }}
	srv := d.serve(tt)
	// Enter in the repository menu, Enter in the file menu, then "y" to start it.
	s, out := downloadSession(srv.URL, strings.NewReader("\r\r"), "y\n")
	s.handleCommand("/model-download qwen")

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started["repo_id"] != "org/qwen-GGUF" || d.started["filename"] != "qwen-Q4_K_M.gguf" {
		tt.Errorf("downloaded %v, want the usual file, which comes first in the menu", d.started)
	}
	if !strings.Contains(out.String(), "✓ İndirildi: qwen-Q4_K_M.gguf") {
		tt.Errorf("no word that it arrived:\n%s", out.String())
	}
	if len(d.loaded) != 1 || d.loaded[0] != "/m/qwen-Q4_K_M.gguf" {
		tt.Errorf("started %v", d.loaded)
	}
}

// The old in-terminal download was removed because nothing could end the wait.
func TestModelDownload_EscLeavesTheWaitAndCanCancel(tt *testing.T) {
	fastDownloadPoll(tt)
	for _, c := range []struct {
		answer     string
		wantCancel bool
	}{{"n\n", true}, {"y\n", false}} {
		d := &downloadServer{done: func(int) bool { return false }, polled: make(chan struct{})}
		srv := d.serve(tt)
		keys := &lateKeys{first: strings.NewReader("\r\r"), then: strings.NewReader("\x1b"), gate: d.polled}
		s, out := downloadSession(srv.URL, keys, c.answer)

		finished := make(chan struct{})
		go func() { defer close(finished); s.handleCommand("/model-download qwen") }()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			tt.Fatal("Esc did not end the wait")
		}
		d.mu.Lock()
		if got := d.cancelled != nil; got != c.wantCancel {
			tt.Errorf("answer %q: cancelled = %v, want %v\n%s", c.answer, got, c.wantCancel, out.String())
		}
		d.mu.Unlock()
	}
}

func TestModelDownload_SaysWhyItFailed(tt *testing.T) {
	fastDownloadPoll(tt)
	d := &downloadServer{done: func(int) bool { return false }, fail: "disk full"}
	srv := d.serve(tt)
	s, out := downloadSession(srv.URL, strings.NewReader("\r\r"), "")
	s.handleCommand("/model-download qwen")
	if !strings.Contains(out.String(), "disk full") {
		tt.Errorf("output:\n%s", out.String())
	}
}

func TestConnect_AsksOneByOneOnATerminal(tt *testing.T) {
	srv, starts := newModelsTestServer(tt)
	defer srv.Close()
	s, out := downloadSession(srv.URL, strings.NewReader(""), "localhost:11434/v1\n\nqwen3\n")
	s.handleCommand("/connect")
	if len(*starts) != 2 || (*starts)[0]["base_url"] != "http://localhost:11434/v1" || (*starts)[0]["model"] != "qwen3" {
		tt.Errorf("requests = %+v\n%s", *starts, out.String())
	}
}

func TestEditor_MaskedInputNeverShowsTheKey(tt *testing.T) {
	var out bytes.Buffer
	e := &editor{out: &out, keys: newKeySource(strings.NewReader("sk-geheim\r")), masked: true}
	line, ok := e.readLinePlain("key: ")
	if !ok || line != "sk-geheim" {
		tt.Fatalf("read %q, %v", line, ok)
	}
	if strings.Contains(out.String(), "geheim") || !strings.Contains(out.String(), "•••") {
		tt.Errorf("on screen: %q", out.String())
	}
}
