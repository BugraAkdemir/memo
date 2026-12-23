// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"net"
	"sync"
)

// ConnFromThisComputer reports whether a connection was made on the computer Memo
// runs on. A variable because in tests every connection is.
var ConnFromThisComputer = func(c net.Conn) bool {
	remote, _ := c.RemoteAddr().(*net.TCPAddr)
	local, _ := c.LocalAddr().(*net.TCPAddr)
	return remote != nil && (remote.IP.IsLoopback() || local != nil && remote.IP.Equal(local.IP))
}

// CloseOtherDevices ends what other devices have open, streams and web sockets
// included, and lets none in until the server listens on the network again. For
// turning remote access off: a login is only checked when a request begins, and
// Stop lets running ones finish, so a lost phone would go on listening.
// Connections of this computer are left alone.
func (s *Server) CloseOtherDevices() {
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	s.devices.refuse = true
	for c := range s.devices.open {
		_ = c.TCPConn.Close()
	}
	s.devices.open = nil
}

// otherDevices are the open connections of other devices. They belong to the
// Server and not to one listener: a connection outlives a rebind.
type otherDevices struct {
	mu     sync.Mutex
	open   map[*deviceConn]struct{}
	refuse bool
}

type deviceListener struct {
	net.Listener
	devices *otherDevices
}

func (l deviceListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	tcp, ok := c.(*net.TCPConn)
	if err != nil || !ok || ConnFromThisComputer(c) {
		return c, err
	}
	dc := &deviceConn{TCPConn: tcp, devices: l.devices}
	l.devices.mu.Lock()
	defer l.devices.mu.Unlock()
	if l.devices.refuse {
		_ = tcp.Close()
		return dc, nil
	}
	if l.devices.open == nil {
		l.devices.open = map[*deviceConn]struct{}{}
	}
	l.devices.open[dc] = struct{}{}
	return dc, nil
}

// deviceConn is a TCPConn and not just a net.Conn, because the HTTP server uses
// more of it (CloseWrite, ReadFrom).
type deviceConn struct {
	*net.TCPConn
	devices *otherDevices
}

func (c *deviceConn) Close() error {
	c.devices.mu.Lock()
	delete(c.devices.open, c)
	c.devices.mu.Unlock()
	return c.TCPConn.Close()
}
