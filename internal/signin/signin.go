// SPDX-License-Identifier: AGPL-3.0-or-later

// Package signin is `setup login`: signing in to a subscription while the system is
// being installed, with a second device. It is a package of its own because the
// installation medium holds only this and not the rest of Memo.
package signin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"memo/internal/cliproxy"
	"memo/internal/fileutil"
)

// File is what a sign-in leaves in the state folder.
const File = "sign-in.json"

// State is its content: what `setup` takes as "state".
type State struct {
	Service    string          `json:"service"`
	File       string          `json:"file"`
	Credential json.RawMessage `json:"credential"`
}

const maxCredential = 48 << 10

// Check reports whether s can be what a sign-in to service left.
func (s State) Check(service string) error {
	var head struct {
		Type string `json:"type"`
	}
	switch {
	case s.Service != service:
		return errors.New("the sign-in is for another service")
	case len(s.Credential) > maxCredential || json.Unmarshal(s.Credential, &head) != nil || !strings.EqualFold(head.Type, service):
		return errors.New("the sign-in is damaged")
	case len(s.File) > 200 || s.File != filepath.Base(s.File) || !strings.HasPrefix(s.File, service) || !strings.HasSuffix(s.File, ".json"):
		return errors.New("the sign-in has an unusable name")
	}
	return nil
}

// catalogue is the part of setup.json that this needs.
type catalogue struct {
	Services []struct {
		ID            string `json:"id"`
		DuringInstall bool   `json:"during_install"`
	} `json:"services"`
}

type event struct {
	Event   string            `json:"event"`
	URL     string            `json:"url,omitempty"`
	Code    *string           `json:"code,omitempty"`
	Paste   *bool             `json:"paste,omitempty"`
	Expires string            `json:"expires,omitempty"`
	Account *string           `json:"account,omitempty"`
	Text    map[string]string `json:"text,omitempty"`
}

// Main runs `setup login --service ID --state DIR` and returns the exit code.
func Main(args []string, setupFile string, out io.Writer) int {
	fs := flag.NewFlagSet("setup login", flag.ContinueOnError)
	service := fs.String("service", "", "the service, an id in setup.json")
	dir := fs.String("state", "", "a folder in memory that takes the result")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 || *service == "" || !filepath.IsAbs(*dir) {
		fs.Usage()
		return 2
	}
	var c catalogue
	raw, err := os.ReadFile(setupFile)
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "setup login:", err)
		return 2
	}
	offered := false
	for _, s := range c.Services {
		offered = offered || s.ID == *service && s.DuringInstall
	}
	if !offered {
		fmt.Fprintf(os.Stderr, "setup login: %q cannot be signed in to here\n", *service)
		return 2
	}

	// The reader of the output may go away first; that must not end this before it
	// has cleaned up.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	account, err := login(ctx, *service, *dir, func(p cliproxy.DevicePage) {
		paste := false
		_ = enc.Encode(event{Event: "open", URL: p.URL, Code: &p.Code, Paste: &paste,
			Expires: time.Now().Add(cliproxy.DeviceLoginLife).UTC().Format(time.RFC3339)})
	})
	if err != nil {
		if ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "setup login:", err)
			_ = enc.Encode(event{Event: "failed", Text: failure(err)})
		}
		return 1
	}
	_ = enc.Encode(event{Event: "done", Account: &account})
	return 0
}

func failure(err error) map[string]string {
	switch {
	case errors.Is(err, cliproxy.ErrNotBundled), errors.Is(err, cliproxy.ErrUnverified):
		return map[string]string{"tr": "Giriş için gereken program eksik ya da bozuk. İlk girişten sonra yeniden deneyebilirsin.",
			"en": "The program for signing in is missing or damaged. You can try again after the first login."}
	case errors.Is(err, context.DeadlineExceeded):
		return map[string]string{"tr": "Kodun süresi doldu. Yeni bir kod al ya da girişi sonraya bırak.",
			"en": "The code has expired. Get a new one, or sign in later."}
	}
	return map[string]string{"tr": "Giriş yapılamadı. İnternet bağlantısına bak ve yeniden dene ya da girişi sonraya bırak.",
		"en": "Signing in did not work. Check the internet connection and try again, or sign in later."}
}

// login works in a folder of its own inside dir, which is gone afterwards however
// this ends. Only the result stays.
func login(ctx context.Context, service, dir string, show func(cliproxy.DevicePage)) (account string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(dir, "work-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	who, err := cliproxy.New(work).DeviceLogin(ctx, service, show)
	if err != nil {
		return "", err
	}
	name, credential, err := who.Credential()
	if err != nil {
		return "", err
	}
	state := State{Service: service, File: name, Credential: credential}
	if err := state.Check(service); err != nil {
		return "", err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	return who.Email, fileutil.AtomicWrite(filepath.Join(dir, File), raw, 0o600)
}
