// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotesCommand_ListSyncAndVault(t *testing.T) {
	var vault string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/status":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/memory/notes":
			_, _ = w.Write([]byte(`{"pools":[{"name":"General memory","project_id":"","dir":"/d/notes"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/memory/notes/sync":
			_, _ = w.Write([]byte(`{"imported":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/memory/notes/vault":
			var b struct{ Vault string }
			_ = json.NewDecoder(r.Body).Decode(&b)
			vault = b.Vault
			_, _ = w.Write([]byte(`{"links":[{"pool":"General memory","link":"/v/Memo memory/General memory","target":"/d/notes","status":"created"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := srv.Listener.Addr().String()[strings.LastIndex(srv.Listener.Addr().String(), ":")+1:]

	for _, args := range [][]string{{"--port", port}, {"sync", "--port", port}, {"vault", "rel/vault", "--port", port}} {
		if code := runNotesCommand(args); code != 0 {
			t.Fatalf("%v: exit %d", args, code)
		}
	}
	if !strings.HasSuffix(vault, "/rel/vault") || !strings.HasPrefix(vault, "/") {
		t.Fatalf("vault path not made absolute: %q", vault)
	}
	if code := runNotesCommand([]string{"vault", "--port", port}); code != 1 {
		t.Fatal("vault without a folder accepted")
	}
	if code := runNotesCommand([]string{"frobnicate", "--port", port}); code != 1 {
		t.Fatal("unknown verb accepted")
	}
}

func TestMCPCapableProbe(t *testing.T) {
	h, ok := subcommandDispatch["--mcp-capable"]
	if !ok {
		t.Fatal("--mcp-capable is not dispatched before flag parsing")
	}
	if code := h(nil); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
