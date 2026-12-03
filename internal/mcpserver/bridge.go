// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// WorkdirHeader carries the working directory of the agent behind a stdio
// bridge (path-escaped: paths are not ASCII-safe header values). Clients
// such as Codex do not support MCP roots, so without it Memo could not tell
// that the agent is working inside a Memo project — and would fall back to
// the client's general memory scope there, breaking project isolation.
const WorkdirHeader = "X-Memo-Workdir"

// bearerTransport adds the client token (and the bridge's working
// directory, when known) to every request to /mcp.
type bearerTransport struct {
	token   string
	workdir string
	base    http.RoundTripper
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	if b.workdir != "" {
		r.Header.Set(WorkdirHeader, url.PathEscape(b.workdir))
	}
	return b.base.RoundTrip(r)
}

// RemoteTransport is the client side of Memo's /mcp endpoint, carrying the
// given client token and, if not empty, the agent's working directory (the
// bridge's own: an agent starts its stdio servers in its workspace).
func RemoteTransport(endpoint, token, workdir string) mcp.Transport {
	return &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: &http.Client{Transport: bearerTransport{token, workdir, http.DefaultTransport}},
	}
}

// workdirFromRequest reads WorkdirHeader; only an absolute path counts.
func workdirFromRequest(r *http.Request) string {
	raw := r.Header.Get(WorkdirHeader)
	if raw == "" {
		return ""
	}
	p, err := url.PathUnescape(raw)
	if err != nil || !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// Bridge relays MCP messages unchanged between local (normally the stdio
// transport an agent like Codex spawned `memo mcp` with) and remote (Memo's
// /mcp endpoint, see RemoteTransport) until either side closes or ctx ends.
//
// A pure relay on purpose: tool lists, groups, permissions and the audit
// log are all decided by the running backend, exactly as for an HTTP
// client — the stdio path is not a second, separately policed way in. It
// also never opens Memo's databases itself, so a bridge can never write to
// them next to the backend that owns them.
//
// A clean end of input on either side returns nil.
func Bridge(ctx context.Context, local, remote mcp.Transport) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	lc, err := local.Connect(ctx)
	if err != nil {
		return err
	}
	defer lc.Close()
	rc, err := remote.Connect(ctx)
	if err != nil {
		return err
	}
	defer rc.Close()

	var (
		once     sync.Once
		firstErr error
		wg       sync.WaitGroup
	)
	finish := func(err error) {
		once.Do(func() {
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) && !errors.Is(err, mcp.ErrConnectionClosed) {
				firstErr = err
			}
			cancel()
			// Closing both unblocks whichever Read is still waiting.
			_ = lc.Close()
			_ = rc.Close()
		})
	}
	pump := func(from, to mcp.Connection) {
		defer wg.Done()
		for {
			msg, err := from.Read(ctx)
			if err != nil {
				finish(err)
				return
			}
			if err := to.Write(ctx, msg); err != nil {
				finish(err)
				return
			}
		}
	}
	wg.Add(2)
	go pump(lc, rc)
	go pump(rc, lc)
	wg.Wait()
	return firstErr
}
