// SPDX-License-Identifier: AGPL-3.0-or-later

package localkey

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestPublish_NewKeyForThePersonOnly(t *testing.T) {
	file := filepath.Join(t.TempDir(), "memo", "token")
	t.Setenv(EnvFile, file)
	before := ""
	for range 3 {
		key := New()
		if _, err := Publish(file, key); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(file)
		if err != nil || string(raw) != key || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(key) {
			t.Fatalf("file holds %q (%v), want the 64 hex digits %q", raw, err, key)
		}
		if key == before || Read() != key {
			t.Errorf("key %q after %q, read back %q", key, before, Read())
		}
		before = key
		if runtime.GOOS != "windows" {
			for path, want := range map[string]os.FileMode{file: 0o600, filepath.Dir(file): 0o700} {
				if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
					t.Errorf("%s: %v (%v), want %v", path, info.Mode().Perm(), err, want)
				}
			}
			if err := os.Chmod(file, 0o644); err != nil { // the next one must not inherit that
				t.Fatal(err)
			}
		}
	}
	if left, _ := os.ReadDir(filepath.Dir(file)); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := Publish(filepath.Join(file, "below a file"), New()); err == nil {
		t.Error("a key that cannot be written must be an error")
	}
}

// A Memo that ends takes its own key back, not the one of a Memo that came after it.
func TestPublish_TakesBackItsOwn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	t.Setenv(EnvFile, file)
	first, err := Publish(file, New())
	if err != nil {
		t.Fatal(err)
	}
	later := New()
	second, err := Publish(file, later)
	if err != nil {
		t.Fatal(err)
	}
	if first(); Read() != later {
		t.Error("the key of the later Memo is gone")
	}
	if second(); Read() != "" {
		t.Error("the key is still there")
	}
	second() // nothing there any more
}

func TestRead_WhereTheKeyIs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvFile, "")
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if got := Read(); got != "" {
		t.Errorf("without a file: %q", got)
	}
	key := New()
	if _, err := Publish(filepath.Join(dir, "memo", "token"), key); err != nil || Read() != key {
		t.Errorf("beside the address: %q (%v)", Read(), err)
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	if File() != "" || Read() != "" {
		t.Error("without a session there is no key")
	}
	odd := filepath.Join(dir, "odd")
	t.Setenv(EnvFile, odd)
	for _, text := range []string{"", "abc", key[:62], key + "00", strings.Repeat("x", 64), key[:32] + "\r\n" + key[32:]} {
		if err := os.WriteFile(odd, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := Read(); got != "" {
			t.Errorf("%q was taken for a key", text)
		}
	}
}

func TestTake(t *testing.T) {
	const key, other = "aa11", "token-of-an-agent"
	for _, c := range []struct {
		name, auth, header string
		want               bool
		left               string
	}{
		{"nothing", "", "", false, ""},
		{"the key", "Bearer " + key, "", true, ""},
		{"beside another credential", "Bearer " + other, key, true, "Bearer " + other},
		{"another credential alone", "Bearer " + other, "", false, "Bearer " + other},
		{"a wrong key", "Bearer aa12", "aa12", false, "Bearer aa12"},
		{"the key without its scheme", key, "", false, key},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		if c.header != "" {
			r.Header.Set(Header, c.header)
		}
		if got := Take(r, key); got != c.want || r.Header.Get("Authorization") != c.left || r.Header.Get(Header) != "" {
			t.Errorf("%s: %v, left %v", c.name, got, r.Header)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer ")
	if Take(r, "") {
		t.Error("no key, and an empty one was accepted")
	}
}

func TestTransport(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	t.Setenv(EnvFile, file)
	valid := ""
	startAnew := func() {
		valid = New()
		if _, err := Publish(file, valid); err != nil {
			t.Error(err)
		}
	}
	startAnew()
	asked, body := 0, ""
	beforeAnswer := func() {}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		beforeAnswer()
		if !Take(r, valid) {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		w.Header().Set("Had", r.Header.Get("Authorization"))
	}))
	defer srv.Close()
	client := &http.Client{Transport: Transport{}}
	ask := func(auth string) *http.Response {
		t.Helper()
		asked = 0
		req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader("hello"))
		if err != nil {
			t.Fatal(err)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if req.Header.Get(Header) != "" || req.Header.Get("Authorization") != auth {
			t.Errorf("the caller's request was changed: %v", req.Header)
		}
		return res
	}

	if res := ask(""); res.StatusCode != http.StatusOK || asked != 1 || body != "hello" {
		t.Errorf("status %d after %d requests, body %q", res.StatusCode, asked, body)
	}
	if res := ask("Bearer agent"); res.StatusCode != http.StatusOK || res.Header.Get("Had") != "Bearer agent" {
		t.Errorf("beside another credential: status %d, %q arrived", res.StatusCode, res.Header.Get("Had"))
	}
	// Memo starts anew while a request is under way.
	beforeAnswer = func() {
		if asked == 1 {
			startAnew()
		}
	}
	body = ""
	if res := ask(""); res.StatusCode != http.StatusOK || asked != 2 || body != "hello" {
		t.Errorf("after a new start: status %d after %d requests, body %q", res.StatusCode, asked, body)
	}
	beforeAnswer = func() {}
	valid = "somebody else's"
	if res := ask(""); res.StatusCode != http.StatusUnauthorized || asked != 1 {
		t.Errorf("a refusal that stays: status %d after %d requests", res.StatusCode, asked)
	}
}

// The key never leaves this computer.
func TestTransport_KeepsTheKeyHere(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	t.Setenv(EnvFile, file)
	if _, err := Publish(file, New()); err != nil {
		t.Fatal(err)
	}
	for url, want := range map[string]bool{
		"http://127.0.0.1:8090/api/status": true, "http://localhost:8090/": true, "http://[::1]:8090/": true,
		"http://192.168.1.5:8090/": false, "https://example.org/": false, "http://localhost.evil.example/": false, "http://127.0.0.1.evil.example/": false,
	} {
		var got http.Header
		client := &http.Client{Transport: Transport{Base: roundTrip(func(r *http.Request) (*http.Response, error) {
			got = r.Header
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
		})}}
		if _, err := client.Get(url); err != nil {
			t.Fatal(err)
		}
		if has := got.Get("Authorization") != "" || got.Get(Header) != ""; has != want {
			t.Errorf("%s: key sent %v, want %v", url, has, want)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
