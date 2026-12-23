package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP accepts mail; after says what happens once the message is complete.
func fakeSMTP(t *testing.T, after func(conn net.Conn)) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				rd := textproto.NewReader(bufio.NewReader(conn))
				fmt.Fprint(conn, "220 ready\r\n")
				for {
					line, err := rd.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						fmt.Fprint(conn, "250-x\r\n250 AUTH PLAIN\r\n")
					case strings.HasPrefix(line, "AUTH"):
						fmt.Fprint(conn, "235 ok\r\n")
					case line == "DATA":
						fmt.Fprint(conn, "354 go\r\n")
						if _, err := io.ReadAll(rd.DotReader()); err != nil {
							return
						}
						after(conn)
						return
					default:
						fmt.Fprint(conn, "250 ok\r\n")
					}
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func sendTo(port int) error {
	_, err := SendEmail(context.Background(), &Account{Email: "owner@example.com", AuthType: AuthPassword, Password: "x",
		Server: ServerConfig{SMTPHost: "localhost", SMTPPort: port}}, "", SendRequest{To: []string{"a@example.com"}, Subject: "s", Body: "b"})
	return err
}

// A server that accepts the mail and drops the line used to look like a failure,
// so the person sent it again.
func TestSendEmailAcceptedIsSentWhateverComesAfter(t *testing.T) {
	if err := sendTo(fakeSMTP(t, func(c net.Conn) { fmt.Fprint(c, "250 queued\r\n") })); err != nil {
		t.Errorf("accepted, then the line dropped: %v", err)
	}
	if err := sendTo(fakeSMTP(t, func(net.Conn) {})); !errors.Is(err, ErrSendUncertain) {
		t.Errorf("no answer after the message: %v, want ErrSendUncertain", err)
	}
	err := sendTo(fakeSMTP(t, func(c net.Conn) { fmt.Fprint(c, "554 spam\r\n") }))
	if err == nil || errors.Is(err, ErrSendUncertain) {
		t.Errorf("refused: %v, want a plain failure", err)
	}
}

// fakeSentIMAP has a Sent folder and one mail (UID 41) that is number 1 now.
type fakeSentIMAP struct {
	mu       sync.Mutex
	appended []string
	hasCopy  bool // the server filed the mail itself
}

func (f *fakeSentIMAP) serve(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(conn, "* OK ready\r\n")
	rd := bufio.NewReader(conn)
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		tag, command, _ := strings.Cut(line, " ")
		switch {
		case strings.HasPrefix(command, "LIST"):
			fmt.Fprint(conn, "* LIST () \"/\" \"Sent\"\r\n* LIST (\\HasNoChildren \\Sent) \"/\" \"Gesendet\"\r\n")
		case strings.HasPrefix(command, "SEARCH"):
			f.mu.Lock()
			if f.hasCopy {
				fmt.Fprint(conn, "* SEARCH 7\r\n")
			} else {
				fmt.Fprint(conn, "* SEARCH\r\n")
			}
			f.mu.Unlock()
		case strings.HasPrefix(command, "UID FETCH 41 "):
			raw := "From: a@example.com\r\nSubject: right one\r\n\r\nhi"
			fmt.Fprintf(conn, "* 1 FETCH (UID 41 FLAGS () BODY[] {%d}\r\n%s)\r\n", len(raw), raw)
		case strings.HasPrefix(command, "APPEND"):
			m := literalEndRegex.FindStringSubmatch(line)
			if len(m) != 2 {
				return
			}
			n, _ := strconv.Atoi(m[1])
			fmt.Fprint(conn, "+ go\r\n")
			buf := make([]byte, n+2)
			if _, err := io.ReadFull(rd, buf); err != nil {
				return
			}
			f.mu.Lock()
			f.appended = append(f.appended, command+"\n"+string(buf))
			f.mu.Unlock()
		}
		fmt.Fprintf(conn, "%s OK done\r\n", tag)
	}
}

func managerWith(t *testing.T, imap *fakeSentIMAP, provider ProviderType, smtpPort int) *Manager {
	t.Helper()
	cert, tlsCfg := generateSelfSignedCert(t)
	prev := TLSConfigHook
	TLSConfigHook = func(string) *tls.Config { return tlsCfg }
	t.Cleanup(func() { TLSConfigHook = prev })
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go imap.serve(conn)
		}
	}()
	m, err := NewManager(filepath.Join(t.TempDir(), "accounts.json"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	m.accounts["one"] = &Account{ID: "one", Email: "owner@example.com", Provider: provider, AuthType: AuthPassword, Password: "x",
		Server: ServerConfig{IMAPHost: "127.0.0.1", IMAPPort: ln.Addr().(*net.TCPAddr).Port, SMTPHost: "localhost", SMTPPort: smtpPort}}
	return m
}

func TestSendLeavesACopyWhereTheServerDoesNot(t *testing.T) {
	accept := func(c net.Conn) { fmt.Fprint(c, "250 queued\r\n") }
	req := SendRequest{AccountID: "one", To: []string{"a@example.com"}, Subject: "Teklif", Body: "Merhaba"}
	for _, tc := range []struct {
		name     string
		provider ProviderType
		hasCopy  bool
		want     int
	}{
		{"a server that files nothing", ProviderCustom, false, 1},
		{"a server that filed it itself", ProviderCustom, true, 0},
		{"Gmail files it itself", ProviderGoogle, false, 0},
	} {
		imap := &fakeSentIMAP{hasCopy: tc.hasCopy}
		m := managerWith(t, imap, tc.provider, fakeSMTP(t, accept))
		if err := m.Send(context.Background(), req); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		imap.mu.Lock()
		got := imap.appended
		imap.mu.Unlock()
		if len(got) != tc.want {
			t.Fatalf("%s: %d copies, want %d", tc.name, len(got), tc.want)
		}
		if tc.want == 1 && (!strings.HasPrefix(got[0], `APPEND "Gesendet" (\Seen) `) || !strings.Contains(got[0], "Merhaba") || !strings.Contains(got[0], "Message-ID: <")) {
			t.Errorf("copy = %q", got[0])
		}
	}
}

func TestFetchMessageByUIDNeverReturnsAnotherMail(t *testing.T) {
	m := managerWith(t, &fakeSentIMAP{}, ProviderCustom, 1)
	d, err := m.FetchMessageByUID(context.Background(), "one", 41)
	if err != nil || d.UID != 41 || d.Subject != "right one" {
		t.Fatalf("UID 41: %+v, %v", d, err)
	}
	if _, err := m.FetchMessageByUID(context.Background(), "one", 42); !errors.Is(err, ErrMessageGone) {
		t.Errorf("a deleted mail: %v, want ErrMessageGone", err)
	}
}
