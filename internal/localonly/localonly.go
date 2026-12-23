// Package localonly is the switch "Only on this computer" (Settings › Privacy):
// while it is on, no words, voice or files go to a model that does not run here.
//
// Everything that talks to a model asks Check right before it does, so no caller
// can forget it: provider.NewProvider and provider.Router for the chat models,
// CLI agents and web chats, internal/stt and internal/tts for voice, internal/api
// for the client of the local engine (which can point at another computer) and
// the realtime voice sessions. internal/mcpserver asks On before it gives a
// connected agent something personal. The package imports nothing of Memo, so
// that all of them can use it.
package localonly

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
)

var on atomic.Bool

// Set turns the switch.
func Set(v bool) { on.Store(v) }

// On reports whether the switch is on.
func On() bool { return on.Load() }

// marker starts the text of an Error. Failures cross the app as text; Blocked
// finds this one again in whatever was wrapped around it.
const marker = "only-this-computer is on, nothing was sent to "

// Error says that the switch kept something from being sent. To is who would have
// received it.
type Error struct{ To string }

func (e *Error) Error() string { return marker + strconv.Quote(e.To) }

// Blocked looks for an Error in an error text and returns whom it names.
func Blocked(text string) (to string, ok bool) {
	i := strings.Index(text, marker)
	if i < 0 {
		return "", false
	}
	quoted, err := strconv.QuotedPrefix(text[i+len(marker):])
	if err != nil {
		return "", true
	}
	to, _ = strconv.Unquote(quoted)
	return to, true
}

// Check returns an Error when the switch is on and address is not on this
// computer. An empty address is somebody else's service.
func Check(to, address string) error {
	if !On() || IsHere(address) {
		return nil
	}
	return &Error{To: to}
}

// IsHere reports whether an address leads to this computer. A computer in the
// same network is not this one.
func IsHere(address string) bool {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "":
		return false
	case host == "localhost", strings.HasSuffix(host, ".localhost"),
		host == "host.docker.internal": // the computer a container runs on
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
