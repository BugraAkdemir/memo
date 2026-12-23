// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type taskEventsBridge struct {
	*swarmStubBridge
	streams chan chan string // one for each client of /api/tasks/events
}

func (b taskEventsBridge) SubscribeTaskEvents() (<-chan string, func()) {
	ch := make(chan string, 1)
	b.streams <- ch
	return ch, func() {}
}

// TestCloseOtherDevices: a phone that is lost must hear nothing more once remote
// access is turned off, however long what it listens to goes on. What runs on
// the screen of this computer goes on.
func TestCloseOtherDevices(t *testing.T) {
	var phone atomic.Bool // whether a new connection counts as one of a phone
	real := ConnFromThisComputer
	ConnFromThisComputer = func(net.Conn) bool { return !phone.Load() }
	t.Cleanup(func() { ConnFromThisComputer = real })

	b := taskEventsBridge{&swarmStubBridge{}, make(chan chan string, 2)}
	s := New(b)
	if err := s.StartHTTPWithAddr(0, "0.0.0.0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	addr := fmt.Sprintf("127.0.0.1:%d", s.GetPort())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	get := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		return (&http.Transport{}).RoundTrip(req) // always a connection of its own
	}
	listen := func() (*bufio.Reader, chan string) {
		t.Helper()
		resp, err := get("/api/tasks/events")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("task events: %v, %v", resp, err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return bufio.NewReader(resp.Body), <-b.streams
	}

	phone.Store(true)
	onPhone, _ := listen()
	voice, _, err := websocket.Dial(ctx, "ws://"+addr+"/api/livemode/session", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer voice.CloseNow()
	if err := voice.Write(ctx, websocket.MessageBinary, []byte("pcm")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := voice.Read(ctx); err != nil {
		t.Fatal(err)
	}
	phone.Store(false)
	onScreen, events := listen()

	start := time.Now()
	s.CloseOtherDevices()
	if line, err := onPhone.ReadString('\n'); err == nil {
		t.Errorf("the stream on the phone went on: %q", line)
	}
	if _, _, err := voice.Read(ctx); err == nil {
		t.Error("the voice conversation on the phone went on")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the connections of the phone ended after %v", d)
	}
	phone.Store(true)
	if resp, err := get("/api/version"); err == nil {
		t.Errorf("the phone got in again: %s", resp.Status)
	}

	// Remote access is switched on again: this restarts the listener.
	port := s.GetPort()
	_ = s.Stop()
	if err := s.StartHTTPWithAddr(port, "0.0.0.0"); err != nil {
		t.Fatal(err)
	}
	if resp, err := get("/api/version"); err != nil {
		t.Errorf("the phone does not get in any more: %v", err)
	} else {
		resp.Body.Close()
	}
	events <- "step_done"
	if line, err := onScreen.ReadString('\n'); err != nil || line != "data: step_done\n" {
		t.Errorf("the stream on this computer: %q, %v", line, err)
	}
}

func TestConnFromThisComputer(t *testing.T) {
	addr := func(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 8090} }
	for _, c := range []struct {
		remote, local string
		want          bool
	}{
		{"127.0.0.1", "127.0.0.1", true},
		{"::1", "::1", true},
		{"192.168.1.5", "192.168.1.5", true}, // over its own address in the network
		{"192.168.1.20", "192.168.1.5", false},
		{"100.64.0.9", "100.64.0.1", false},
	} {
		if got := ConnFromThisComputer(addrConn{remote: addr(c.remote), local: addr(c.local)}); got != c.want {
			t.Errorf("from %s to %s: this computer %v, want %v", c.remote, c.local, got, c.want)
		}
	}
}

type addrConn struct {
	net.Conn
	remote, local net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.remote }
func (c addrConn) LocalAddr() net.Addr  { return c.local }
