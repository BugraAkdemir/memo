// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"net"
	"net/http"
	"sync"

	"memo/internal/bysystem"
)

// askWhoConnects: on a system that brings Memo for everybody, two people can be
// logged in at once, and each of them can reach the other's Memo on this
// computer's own address.
var askWhoConnects = bysystem.Installed()

type personKey struct{}

// withPerson remembers how to find out whose program made c. The answer is looked
// up once per connection and only when a request needs it.
func withPerson(ctx context.Context, c net.Conn) context.Context {
	if !askWhoConnects || !ConnFromThisComputer(c) {
		return ctx
	}
	return context.WithValue(ctx, personKey{}, sync.OnceValue(func() bool { return madeByAnother(c) }))
}

// fromAnotherPerson reports whether r comes from a program of another person who is
// logged in on this computer. Such a program needs a credential like any other
// device.
func fromAnotherPerson(r *http.Request) bool {
	another, ok := r.Context().Value(personKey{}).(func() bool)
	return ok && another()
}
