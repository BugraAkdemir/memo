package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"memo/internal/bysystem"
)

// The window starts with the address of this person's Memo and the chat the
// desktop asked for.
func TestBecomeWindow(t *testing.T) {
	memo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer memo.Close()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	address := bysystem.AddressFile()
	if err := os.MkdirAll(filepath.Dir(address), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(address, []byte(memo.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	window := filepath.Join(filepath.Dir(program), "memo_flutter")
	if err := os.WriteFile(window, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(window)
	defer func() { runWindow = execProgram }()

	for chat, want := range map[string][]string{"": nil, "a-1": {"--chat=a-1"}} {
		started := false
		runWindow = func(path string, args, env []string) error {
			started = true
			if path != window || !slices.Equal(args, want) || !slices.Contains(env, "MEMO_BACKEND_URL="+memo.URL) {
				t.Errorf("chat %q: started %s %q", chat, path, args)
			}
			return nil
		}
		if code := becomeWindow(chat); code != 0 || !started {
			t.Errorf("chat %q: exit %d, started %v", chat, code, started)
		}
	}
	if code := runGUICommand([]string{"--unknown"}); code != 2 {
		t.Errorf("unknown flag: exit %d", code)
	}
}
