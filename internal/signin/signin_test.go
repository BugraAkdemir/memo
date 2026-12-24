// SPDX-License-Identifier: AGPL-3.0-or-later

package signin

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const services = `{"services":[{"id":"codex","during_install":true},{"id":"claude","during_install":false}]}`

// pretend puts a stand-in for the sidecar where Memo looks for it. Its "vendor" says
// yes after rest has run.
func pretend(t *testing.T, rest string) (setupFile, state string) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	bin := filepath.Join(dir, "binaries", "linux", "cliproxy")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	program := "#!/bin/sh\n[ \"$3\" = -codex-device-login ] || exit 9\necho 'Codex device URL: https://auth.example/codex/device'\necho 'Codex device code: ABCD-12345'\n" + rest
	if err := os.WriteFile(filepath.Join(bin, "cli-proxy-api"), []byte(program), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x  cli-proxy-api\n", sha256.Sum256([]byte(program)))
	if err := os.WriteFile(filepath.Join(bin, "SHA256"), []byte(sum), 0o644); err != nil {
		t.Fatal(err)
	}
	setupFile = filepath.Join(dir, "setup.json")
	if err := os.WriteFile(setupFile, []byte(services), 0o644); err != nil {
		t.Fatal(err)
	}
	return setupFile, filepath.Join(dir, "state")
}

const saysYes = `echo '{"type":"codex","email":"deniz@example.org","access_token":"SECRET"}' > auth/codex-deniz@example.org.json` + "\n"

func events(t *testing.T, out string) (list []map[string]any) {
	t.Helper()
	for line := range strings.Lines(out) {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		list = append(list, e)
	}
	return list
}

func TestLogin_ShowsTheCodeAndLeavesOneFile(t *testing.T) {
	setup, state := pretend(t, saysYes)
	var out bytes.Buffer
	if code := Main([]string{"--service", "codex", "--state", state}, setup, &out); code != 0 {
		t.Fatalf("exit code %d: %s", code, out.String())
	}
	got := events(t, out.String())
	if len(got) != 2 || got[0]["url"] != "https://auth.example/codex/device" || got[0]["code"] != "ABCD-12345" || got[0]["paste"] != false ||
		got[1]["event"] != "done" || got[1]["account"] != "deniz@example.org" {
		t.Fatalf("events = %v", got)
	}
	if until, err := time.Parse(time.RFC3339, got[0]["expires"].(string)); err != nil || time.Until(until) < 10*time.Minute {
		t.Errorf("expires = %v", got[0]["expires"])
	}
	if strings.Contains(out.String(), "SECRET") {
		t.Error("the credential was printed")
	}
	left, _ := os.ReadDir(state)
	if len(left) != 1 || left[0].Name() != File {
		t.Fatalf("left behind: %v", left)
	}
	for path, want := range map[string]os.FileMode{state: 0o700, filepath.Join(state, File): 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v", path, info.Mode(), err)
		}
	}
	var s State
	raw, _ := os.ReadFile(filepath.Join(state, File))
	if err := json.Unmarshal(raw, &s); err != nil || s.Check("codex") != nil {
		t.Errorf("the state cannot be used: %v %v", err, s.Check("codex"))
	}
}

func TestLogin_AFailureSaysSoAndLeavesNothing(t *testing.T) {
	setup, state := pretend(t, "echo 'denied' >&2; exit 1\n")
	var out bytes.Buffer
	if code := Main([]string{"--service", "codex", "--state", state}, setup, &out); code != 1 {
		t.Errorf("exit code %d", code)
	}
	got := events(t, out.String())
	text, _ := got[len(got)-1]["text"].(map[string]any)
	if got[len(got)-1]["event"] != "failed" || text["tr"] == "" || text["en"] == "" {
		t.Errorf("events = %v", got)
	}
	if left, _ := os.ReadDir(state); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestLogin_SIGTERMGivesUpAndLeavesNothing(t *testing.T) {
	setup, state := pretend(t, "sleep 60\n")
	r, w := io.Pipe()
	done := make(chan int, 1)
	go func() { done <- Main([]string{"--service", "codex", "--state", state}, setup, w) }()
	if line, err := bufio.NewReader(r).ReadString('\n'); err != nil || !strings.Contains(line, "open") {
		t.Fatalf("%q %v", line, err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 1 {
			t.Errorf("exit code %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it did not end")
	}
	if left, _ := os.ReadDir(state); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestLogin_RefusesWhatItCannotDo(t *testing.T) {
	setup, state := pretend(t, saysYes)
	for _, args := range [][]string{
		{"--service", "claude", "--state", state}, {"--service", "codex"}, {"--service", "codex", "--state", "here"}, {"--service", "../x", "--state", state},
	} {
		if code := Main(args, setup, io.Discard); code != 2 {
			t.Errorf("%v: exit code %d", args, code)
		}
	}
}

func TestState_Check(t *testing.T) {
	good := State{Service: "codex", File: "codex-a.json", Credential: json.RawMessage(`{"type":"codex"}`)}
	if err := good.Check("codex"); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*State){
		"path":    func(s *State) { s.File = "codex/../../x.json" },
		"service": func(s *State) { s.Service = "claude" },
		"type":    func(s *State) { s.Credential = json.RawMessage(`{"type":"claude"}`) },
		"no json": func(s *State) { s.Credential = json.RawMessage(`x`) },
		"empty":   func(s *State) { *s = State{} },
	} {
		s := good
		change(&s)
		if s.Check("codex") == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
