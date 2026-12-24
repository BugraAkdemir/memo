// SPDX-License-Identifier: AGPL-3.0-or-later

// Package deskbus shows messages on the desktop that the person is logged in to,
// in the way the notification specification of freedesktop.org describes.
package deskbus

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	service = "org.freedesktop.Notifications"
	object  = dbus.ObjectPath("/org/freedesktop/Notifications")
)

// Open is the choice of a click on the message itself.
const Open = "default"

// Choice is something the person can do about a message.
type Choice struct{ Key, Label string }

// Message is what the desktop shows.
type Message struct {
	Title, Text string // plain text
	Choices     []Choice
	Stay        bool // until the person or Take ends it; the desktop decides otherwise
	// Chosen is called at most once. A window that opens because of the choice
	// comes to the front with token.
	Chosen func(key, token string)
}

// Program is what the desktop knows the sender as.
type Program struct {
	Name, Icon string
	Entry      string // the desktop file without its ending
}

// Desktop is the connection to it.
type Desktop struct {
	conn *dbus.Conn
	from Program

	mu      sync.Mutex
	waiting map[uint32]func(key, token string)
	tokens  map[uint32]string
}

// Connect reaches the desktop of the session that this program belongs to.
func Connect(from Program) (*Desktop, error) {
	address := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if address == "" {
		dir := os.Getenv("XDG_RUNTIME_DIR")
		if dir == "" {
			return nil, errors.New("there is no session")
		}
		address = "unix:path=" + filepath.Join(dir, "bus")
	}
	conn, err := dbus.Connect(address)
	if err != nil {
		return nil, err
	}
	d := &Desktop{conn: conn, from: from, waiting: map[uint32]func(string, string){}, tokens: map[uint32]string{}}
	for _, member := range []string{"ActivationToken", "ActionInvoked", "NotificationClosed"} {
		if err := conn.AddMatchSignal(dbus.WithMatchSender(service), dbus.WithMatchObjectPath(object),
			dbus.WithMatchInterface(service), dbus.WithMatchMember(member)); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	go d.hear(signals)
	return d, nil
}

// Connected reports whether the desktop is still there.
func (d *Desktop) Connected() bool { return d.conn.Connected() }

// Close ends the connection. Messages stay, but their choices do nothing.
func (d *Desktop) Close() { _ = d.conn.Close() }

// Running reports whether a program that has this name on the session bus runs.
func (d *Desktop) Running(name string) bool {
	var there bool
	err := d.conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&there)
	return err == nil && there
}

// Show puts m on the desktop and returns its number for Take.
func (d *Desktop) Show(ctx context.Context, m Message) (id uint32, err error) {
	choices := []string{}
	for _, c := range m.Choices {
		choices = append(choices, c.Key, c.Label)
	}
	expires := int32(-1) // as the desktop likes
	if m.Stay {
		expires = 0
	}
	// Held until the number is known: the choice may come very soon.
	d.mu.Lock()
	defer d.mu.Unlock()
	err = d.conn.Object(service, object).CallWithContext(ctx, service+".Notify", 0, d.from.Name, uint32(0), d.from.Icon,
		short(m.Title, 120), markup.Replace(short(m.Text, 300)), choices,
		map[string]dbus.Variant{"desktop-entry": dbus.MakeVariant(d.from.Entry)}, expires).Store(&id)
	if err == nil && m.Chosen != nil {
		d.waiting[id] = m.Chosen
	}
	return id, err
}

// Take removes a message.
func (d *Desktop) Take(id uint32) {
	d.forget(id)
	d.conn.Object(service, object).Call(service+".CloseNotification", dbus.FlagNoReplyExpected, id)
}

func (d *Desktop) forget(id uint32) (chosen func(key, token string), token string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	chosen, token = d.waiting[id], d.tokens[id]
	delete(d.waiting, id)
	delete(d.tokens, id)
	return chosen, token
}

// hear ends with the connection.
func (d *Desktop) hear(signals <-chan *dbus.Signal) {
	for s := range signals {
		if len(s.Body) != 2 {
			continue
		}
		id, _ := s.Body[0].(uint32)
		text, _ := s.Body[1].(string)
		switch s.Name {
		case service + ".ActivationToken":
			d.mu.Lock()
			if d.waiting[id] != nil {
				d.tokens[id] = text
			}
			d.mu.Unlock()
		case service + ".ActionInvoked":
			if chosen, token := d.forget(id); chosen != nil {
				go chosen(text, token)
			}
		case service + ".NotificationClosed":
			d.forget(id)
		}
	}
}

// markup: a desktop may read tags in the text, and the text may be somebody else's.
var markup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// short returns s as one line of at most limit characters that the bus accepts.
func short(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == 0 {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))), " ")
	if r := []rune(s); len(r) > limit {
		return strings.TrimSpace(string(r[:limit-1])) + "…"
	}
	return s
}
