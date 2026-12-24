//go:build linux

// SPDX-License-Identifier: AGPL-3.0-or-later

package deskbus

import (
	"bufio"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// server shows messages the way a desktop does.
type server struct {
	conn  *dbus.Conn
	shown chan shown
	taken chan uint32
}

type shown struct {
	app, icon, title, text string
	actions                []string
	entry                  any
	expires                int32
}

func (s *server) Notify(app string, _ uint32, icon, title, text string, actions []string, hints map[string]dbus.Variant, expires int32) (uint32, *dbus.Error) {
	s.shown <- shown{app, icon, title, text, actions, hints["desktop-entry"].Value(), expires}
	return 7, nil
}

func (s *server) CloseNotification(id uint32) *dbus.Error {
	s.taken <- id
	return nil
}

func (s *server) emit(t *testing.T, member string, values ...any) {
	t.Helper()
	if err := s.conn.Emit(object, service+"."+member, values...); err != nil {
		t.Fatal(err)
	}
}

// session starts a message bus of its own with a desktop on it.
func session(t *testing.T) *server {
	t.Helper()
	bus, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("needs dbus-daemon")
	}
	cmd := exec.Command(bus, "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", strings.TrimSpace(address))

	conn, err := dbus.Connect(strings.TrimSpace(address))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s := &server{conn: conn, shown: make(chan shown, 4), taken: make(chan uint32, 4)}
	if err := conn.Export(s, object, service); err != nil {
		t.Fatal(err)
	}
	if reply, err := conn.RequestName(service, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal(reply, err)
	}
	return s
}

func receive[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s", what)
	}
	panic("unreachable")
}

func TestDesktop(t *testing.T) {
	s := session(t)
	d, err := Connect(Program{Name: "Memo", Icon: "memo", Entry: "org.example.Memo"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	type choice struct{ key, token string }
	chosen := make(chan choice, 4)
	id, err := d.Show(t.Context(), Message{Title: "Dişçi\nrandevusu", Text: "<b>30</b> dk & sonra", Stay: true,
		Choices: []Choice{{Key: Open}, {"done", "Tamam"}}, Chosen: func(key, token string) { chosen <- choice{key, token} }})
	if err != nil || id != 7 {
		t.Fatal(id, err)
	}
	got := receive(t, "message", s.shown)
	if got.app != "Memo" || got.icon != "memo" || got.entry != "org.example.Memo" || got.title != "Dişçi randevusu" ||
		got.text != "&lt;b&gt;30&lt;/b&gt; dk &amp; sonra" || strings.Join(got.actions, "|") != "default||done|Tamam" || got.expires != 0 {
		t.Errorf("%+v", got)
	}

	s.emit(t, "ActionInvoked", uint32(8), "done") // somebody else's message
	s.emit(t, "ActivationToken", uint32(7), "tok")
	s.emit(t, "ActionInvoked", uint32(7), "default")
	s.emit(t, "NotificationClosed", uint32(7), uint32(2))
	s.emit(t, "ActionInvoked", uint32(7), "done")
	if c := receive(t, "choice", chosen); c != (choice{"default", "tok"}) {
		t.Errorf("%+v", c)
	}
	select {
	case c := <-chosen:
		t.Errorf("a second choice: %+v", c)
	case <-time.After(100 * time.Millisecond):
	}

	if d.Running("org.example.Memo") {
		t.Error("a program that does not run")
	}
	if _, err := s.conn.RequestName("org.example.Memo", dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	if !d.Running("org.example.Memo") {
		t.Error("a program that runs")
	}

	d.Take(7)
	if id := receive(t, "end of the message", s.taken); id != 7 {
		t.Error(id)
	}
	if d.Close(); d.Connected() {
		t.Error("still connected")
	}
}

func TestNoDesktop(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	for _, dir := range []string{"", t.TempDir()} {
		t.Setenv("XDG_RUNTIME_DIR", dir)
		if d, err := Connect(Program{}); err == nil {
			d.Close()
			t.Errorf("connected with %q", dir)
		}
	}
}

func TestShort(t *testing.T) {
	for in, want := range map[string]string{
		" bir\n\tiki  üç ":  "bir iki üç",
		"a\x00b\xff":        "ab\uFFFD",
		"ığüşöçİIĞÜŞÖÇ":     "ığüşöçİIĞ…",
		"on karakter":       "on karakt…",
		"tam on kar":        "tam on kar",
		"dokuz bur aa  bbb": "dokuz bur…",
	} {
		if got := short(in, 10); got != want {
			t.Errorf("%q: %q, not %q", in, got, want)
		}
	}
}
