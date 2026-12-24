// SPDX-License-Identifier: AGPL-3.0-or-later

// Package localkey is the key to Memo's own address on a computer where a program
// is not trusted just for running there. Every program that shares the network can
// reach 127.0.0.1, an app in a sandbox too, and Memo can do whatever the person can.
//
// Whoever starts Memo names a file in EnvFile. Memo writes a new key there at every
// start, and then answers only requests that carry it. The programs that belong to
// Memo read the file. Without EnvFile nothing changes.
package localkey

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// EnvFile names the file Memo writes its key to.
const EnvFile = "MEMO_LOCAL_TOKEN_FILE"

// Header carries the key of a request whose Authorization says something else
// already, such as the token of an agent that is connected through /mcp.
const Header = "X-Memo-Local-Key"

const (
	size   = 32 // random bytes, written as hex digits
	bearer = "Bearer "
)

// File is where the key of this person's Memo is: what EnvFile says, or else beside
// the address that a Memo of the system announces (bysystem.AddressFile). "" when
// the session has no folder for it.
func File() string {
	if file := os.Getenv(EnvFile); file != "" {
		return file
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "memo", "token")
	}
	return ""
}

// New makes a key. Every start of Memo has another one.
func New() string {
	raw := make([]byte, size)
	_, _ = rand.Read(raw) // never fails
	return hex.EncodeToString(raw)
}

// Publish writes key to file, for the person's eyes only. A reader finds the key
// before or this one, never half of it. Call it when the address is really this
// Memo's: one that lost the race for it must not replace the key of the other. The
// returned function takes the key back when Memo ends.
func Publish(file, key string) (withdraw func(), err error) {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".token-*") // 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name()) // after the rename there is nothing under that name
	_, err = f.WriteString(key)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return nil, fmt.Errorf("write %s: %w", file, err)
	}
	return func() {
		if now, err := os.ReadFile(file); err == nil && string(now) == key {
			_ = os.Remove(file)
		}
	}, nil
}

// Read returns the key in File, "" when there is none.
func Read() string {
	file := File()
	if file == "" {
		return ""
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	key := strings.TrimSpace(string(raw))
	if b, err := hex.DecodeString(key); err != nil || len(b) != size {
		return ""
	}
	return key
}

// Take reports whether r carries key and removes it from r: what comes after goes by
// Authorization too, for accounts, agents and the gateway.
func Take(r *http.Request, key string) bool {
	same := func(got string) bool {
		return key != "" && subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1
	}
	found := same(r.Header.Get(Header))
	r.Header.Del(Header)
	if got, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearer); ok && same(got) {
		found = true
		r.Header.Del("Authorization")
	}
	return found
}

// Transport adds the key to requests for an address of this computer. It reads the
// file for every request and once more after a refusal: Memo may have started anew.
type Transport struct {
	Base http.RoundTripper // nil: http.DefaultTransport
}

func (t Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !toThisComputer(r.URL) {
		return t.base().RoundTrip(r)
	}
	key := Read()
	res, err := t.base().RoundTrip(withKey(r, key))
	if err != nil || res.StatusCode != http.StatusUnauthorized || r.Body != nil && r.GetBody == nil {
		return res, err
	}
	now := Read()
	if now == "" || now == key {
		return res, nil
	}
	again := withKey(r, now)
	if r.GetBody != nil {
		if again.Body, err = r.GetBody(); err != nil {
			return res, nil
		}
	}
	res.Body.Close()
	return t.base().RoundTrip(again)
}

func (t Transport) base() http.RoundTripper {
	if t.Base == nil {
		return http.DefaultTransport
	}
	return t.Base
}

func withKey(r *http.Request, key string) *http.Request {
	r = r.Clone(r.Context())
	switch {
	case key == "":
	case r.Header.Get("Authorization") == "":
		r.Header.Set("Authorization", bearer+key)
	default:
		r.Header.Set(Header, key)
	}
	return r
}

// toThisComputer: the key is for nobody else.
func toThisComputer(u *url.URL) bool {
	host := u.Hostname()
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}
