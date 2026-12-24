// SPDX-License-Identifier: AGPL-3.0-or-later

package bysystem

import (
	"errors"
	"net"
	"net/url"
	"strconv"
)

// ErrAnotherPerson means that a server on this computer belongs to somebody else
// who uses it.
var ErrAnotherPerson = errors.New("the server at this address belongs to another person who is logged in")

// firstPerson is the first user id that belongs to a person and not to the system.
const firstPerson = 1000

// CheckServer returns ErrAnotherPerson when baseURL is an address of this computer
// where another person's program listens. Everybody's Memo looks for its model
// server at the same port; what one person writes must not reach the server of
// another one. Only a system that brings Memo has several of them at once.
func CheckServer(baseURL string) error {
	if !Installed() {
		return nil
	}
	return checkServer(baseURL, listener)
}

func checkServer(baseURL string, listener func(port int) (uid int, ok bool)) error {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil // the request itself will say so
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return nil
	}
	if uid, ok := listener(port); ok && uid >= firstPerson && uid != ownUID() {
		return ErrAnotherPerson
	}
	return nil
}
