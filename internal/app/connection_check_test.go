// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"net"
	"testing"
	"time"

	"memo/internal/api"
)

// A program that took the port of the model server and never answers must not make
// GET /api/status, and with it the start of Memo, wait.
func TestCheckConnectionIsQuick(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() // accepts connections, reads nothing
	a := &App{client: api.NewClient("http://"+l.Addr().String()+"/v1", 60)}
	begin := time.Now()
	if st := a.CheckConnection(); st.Connected || st.Error == "" {
		t.Errorf("status %+v of a server that says nothing", st)
	}
	if took := time.Since(begin); took > 280*time.Millisecond {
		t.Errorf("took %s, callers wait 300 ms", took)
	}
}
