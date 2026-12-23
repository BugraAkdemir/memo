package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"memo/internal/config"
)

func useTempConfig(t *testing.T) {
	t.Helper()
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
}

// startConfigBackend is a running Memo as `memo config set` sees it. It
// returns its port and the settings it was asked to change.
func startConfigBackend(t *testing.T, answer http.HandlerFunc) (string, *[]map[string]string) {
	t.Helper()
	var asked []map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	if answer != nil {
		mux.HandleFunc("/api/config/key", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			asked = append(asked, body)
			answer(w, r)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port(), &asked
}

// The running backend has to make the change: it writes its own copy of the
// settings over the file at the next save.
func TestConfigSet_GoesThroughTheRunningBackend(t *testing.T) {
	useTempConfig(t)
	port, asked := startConfigBackend(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"key": "llama.port", "value": "9999"})
	})

	code := 0
	out := captureStdout(t, func() { code = runConfigCommand([]string{"set", "llama.port", "9999", "--port", port}) })
	if code != 0 || !strings.Contains(out, "✓ llama.port = 9999") {
		t.Errorf("exit %d, output %q", code, out)
	}
	if want := []map[string]string{{"key": "llama.port", "value": "9999"}}; !reflect.DeepEqual(*asked, want) {
		t.Errorf("asked the backend for %v, want %v", *asked, want)
	}
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Llama.Port == 9999 {
		t.Error("the file was edited behind the running backend's back")
	}
}

func TestConfigSet_ReportsWhatTheBackendRefuses(t *testing.T) {
	useTempConfig(t)
	port, _ := startConfigBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "unknown key: llama.prot"})
	})
	code := 0
	errOut := captureStderr(t, func() { code = runConfigCommand([]string{"set", "llama.prot", "1", "--port=" + port}) })
	if code == 0 || !strings.Contains(errOut, "unknown key: llama.prot") {
		t.Errorf("exit %d, output %q", code, errOut)
	}

	older, _ := startConfigBackend(t, nil) // a version without the endpoint
	errOut = captureStderr(t, func() { code = runConfigCommand([]string{"set", "llama.port", "1234", "--port", older}) })
	if code == 0 || !strings.Contains(errOut, "older version") {
		t.Errorf("exit %d, output %q", code, errOut)
	}
}

func TestConfigSet_EditsTheFileWhenNothingRuns(t *testing.T) {
	useTempConfig(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close() // a port nobody listens on

	code := 0
	out := captureStdout(t, func() { code = runConfigCommand([]string{"set", "llama.ctx_size", "8192", "--port", u.Port()}) })
	if code != 0 || !strings.Contains(out, "llama.ctx_size = 8192") {
		t.Fatalf("exit %d, output %q", code, out)
	}
	config.ResetForTests()
	got := captureStdout(t, func() { code = runConfigCommand([]string{"get", "llama.ctx_size"}) })
	if code != 0 || strings.TrimSpace(got) != "8192" {
		t.Errorf("get after set: exit %d, output %q", code, got)
	}
}

func TestConfigGet_KeepsTheAccessSectionClosed(t *testing.T) {
	useTempConfig(t)
	code := 0
	errOut := captureStderr(t, func() { code = runConfigCommand([]string{"get", "remote_access.accounts"}) })
	if code == 0 || !strings.Contains(errOut, "memo remote") {
		t.Errorf("exit %d, output %q", code, errOut)
	}
}

func TestSplitConfigArgs(t *testing.T) {
	rest, port, token, err := splitConfigArgs([]string{"set", "x.y", "-1", "--port", "9000", "--token=a=b"})
	if err != nil || port != 9000 || token != "a=b" || !reflect.DeepEqual(rest, []string{"set", "x.y", "-1"}) {
		t.Errorf("got %v %d %q %v", rest, port, token, err)
	}
	if _, port, _, err := splitConfigArgs([]string{"get", "x.y"}); err != nil || port != 8090 {
		t.Errorf("default port = %d, %v", port, err)
	}
	for _, bad := range [][]string{{"set", "a", "b", "--port"}, {"--port", "abc"}, {"--port", "70000"}} {
		if _, _, _, err := splitConfigArgs(bad); err == nil {
			t.Errorf("splitConfigArgs(%v) accepted it", bad)
		}
	}
}
