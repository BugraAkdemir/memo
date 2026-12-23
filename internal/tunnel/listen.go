// SPDX-License-Identifier: AGPL-3.0-or-later

package tunnel

import (
	"fmt"
	"net"
	"sync"

	"memo/internal/logx"
	"tailscale.com/tsnet"
)

// tailnetPort is where the person's own Tailscale devices reach Memo. It is
// Memo's usual port on purpose: the app adds :8090 to an http address that was
// typed without one, so the name, the 100.x address and the address Memo shows
// all lead here.
const tailnetPort = 8090

// listenTailnet opens Memo on the tailnet, and with funnel also to the public
// internet (https, port 443). Without funnel two more doors are tried that an
// address typed by hand may lead to: port 80 (what a browser uses, and what
// Memo used before) and https on 443, which only works when HTTPS is switched
// on for the tailnet. Neither is needed, so a failure there is only logged.
func listenTailnet(srv *tsnet.Server, funnel bool) (net.Listener, error) {
	app, err := srv.Listen("tcp", fmt.Sprintf(":%d", tailnetPort))
	if err != nil {
		return nil, err
	}
	if funnel {
		public, err := srv.ListenFunnel("tcp", ":443")
		if err != nil {
			app.Close()
			return nil, err
		}
		return joinListeners(public, app), nil
	}
	lns := []net.Listener{app}
	if ln, err := srv.Listen("tcp", ":80"); err == nil {
		lns = append(lns, ln)
	} else {
		logx.Printf("tunnel: tailscale port 80: %v", err)
	}
	if ln, err := srv.ListenTLS("tcp", ":443"); err == nil {
		lns = append(lns, ln)
	} else {
		logx.Printf("tunnel: tailscale https is not available: %v", err)
	}
	return joinListeners(lns...), nil
}

// tailscaleURLs returns the two addresses Memo shows for a node: its name and
// its tailnet IP ("" without one). Only the public address is https.
func tailscaleURLs(dnsName, ip4 string, funnel bool) (byName, byIP string) {
	byName = fmt.Sprintf("http://%s:%d", dnsName, tailnetPort)
	if funnel {
		byName = "https://" + dnsName
	}
	if ip4 != "" {
		byIP = fmt.Sprintf("http://%s:%d", ip4, tailnetPort)
	}
	return byName, byIP
}

// joinedListener accepts from several listeners as if they were one. When one
// of them fails, all are closed: the tunnel then reconnects as a whole instead
// of going on half open.
type joinedListener struct {
	net.Listener // the first one; answers Addr
	all          []net.Listener
	conns        chan net.Conn
	done         chan struct{}
	once         sync.Once
	err          error // set before done is closed
}

func joinListeners(lns ...net.Listener) net.Listener {
	j := &joinedListener{Listener: lns[0], all: lns, conns: make(chan net.Conn), done: make(chan struct{})}
	for _, ln := range lns {
		go j.acceptFrom(ln)
	}
	return j
}

func (j *joinedListener) acceptFrom(ln net.Listener) {
	defer logx.Recover("tunnel.joinedListener")
	for {
		c, err := ln.Accept()
		if err != nil {
			j.shut(err)
			return
		}
		select {
		case j.conns <- c:
		case <-j.done:
			c.Close()
			return
		}
	}
}

func (j *joinedListener) shut(err error) {
	j.once.Do(func() {
		j.err = err
		for _, ln := range j.all {
			ln.Close()
		}
		close(j.done)
	})
}

func (j *joinedListener) Accept() (net.Conn, error) {
	select {
	case c := <-j.conns:
		return c, nil
	case <-j.done:
		return nil, j.err
	}
}

func (j *joinedListener) Close() error {
	j.shut(net.ErrClosed)
	return nil
}
