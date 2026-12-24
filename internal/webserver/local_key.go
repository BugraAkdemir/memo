// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"net/http"
	"strings"

	"memo/internal/localkey"
)

type localKeyShown struct{}

func showedLocalKey(r *http.Request) bool { return r.Context().Value(localKeyShown{}) != nil }

// RequireLocalKey makes this server answer a program on this computer only when it
// shows key (package localkey). Call it before the server starts. "" is how Memo
// works elsewhere: whoever runs on this computer is trusted.
func (s *Server) RequireLocalKey(key string) { s.localKey = key }

// localKeyMiddleware comes before everything else, so that nothing of Memo can be
// had without the key: no page, no login, no first setup, no gateway. Other devices
// pass; the rules for them follow in remoteAuthMiddleware.
func (s *Server) localKeyMiddleware(next http.Handler) http.Handler {
	if s.localKey == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		shown := localkey.Take(r, s.localKey)
		if !s.fromAnotherDevice(r) {
			if !shown && !s.hasOwnCredential(r) {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "unauthorized: Memo answers the programs that belong to it (its key is in $"+localkey.EnvFile+")", http.StatusUnauthorized)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), localKeyShown{}, true))
		}
		next.ServeHTTP(w, r)
	})
}

// fromAnotherDevice reports whether r can come from outside this computer. A relay
// connects from here, and says so in the headers. Any program can write those, so
// they only count while something is open to the outside: the network or a tunnel.
func (s *Server) fromAnotherDevice(r *http.Request) bool {
	if !isLoopbackIP(requestIP(r)) {
		return true
	}
	if !isForwardedRequest(r) {
		return false
	}
	if !isLoopbackListen(s.GetListenAddr()) {
		return true
	}
	b, ok := s.fullBridge.(interface{ TunnelUp() bool })
	return ok && b.TunnelUp()
}

// hasOwnCredential: the gateway for other programs and the server for other agents
// have keys of their own. The person makes one for each program, it opens nothing
// else, and it stays the same when Memo starts anew.
func (s *Server) hasOwnCredential(r *http.Request) bool {
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1/"):
		return s.fullBridge != nil && devGatewayAuthOK(r, true, s.fullBridge.GetDevGatewayToken())
	case r.URL.Path == "/mcp":
		b, ok := s.bridge.(interface{ MCPTokenValid(string) bool })
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		return ok && bearer && b.MCPTokenValid(token)
	}
	return false
}

// strangerHere reports whether a program on this computer sent r without the key.
// Nothing is granted to it for its address.
func (s *Server) strangerHere(r *http.Request) bool {
	return s.localKey != "" && !showedLocalKey(r) && !s.fromAnotherDevice(r)
}

// mayDecideForItself reports whether r may ask for tools to run without a question
// (options.auto_permission). Where Memo has a key, a visitor without any credential
// may not.
func (s *Server) mayDecideForItself(r *http.Request) bool {
	return s.localKey == "" || showedLocalKey(r) || !s.strangerHere(r) && remoteCredential(r) != ""
}
