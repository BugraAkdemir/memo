package e2e

import (
	"bufio"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	netmail "net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/mail"
	"memo/internal/twin"
)

// Real HTTP/SSE -> native tool -> permission HTTP -> App.MailSend -> real SMTP.
// No email leaves loopback; the fixture checks the actual transmitted message.
func TestCommunicationMailSendWithAgentOffKeepsPermissionsAndNativeTransport(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	delivered := make(chan string, 1)
	envelope := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(15 * time.Second))
		r := textproto.NewReader(bufio.NewReader(conn))
		fmt.Fprint(conn, "220 localhost fixture\r\n")
		for {
			line, err := r.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				fmt.Fprint(conn, "250-localhost\r\n250 AUTH PLAIN\r\n")
			case strings.HasPrefix(line, "AUTH"):
				fmt.Fprint(conn, "235 authenticated\r\n")
			case strings.HasPrefix(line, "MAIL"):
				fmt.Fprint(conn, "250 ok\r\n")
			case strings.HasPrefix(line, "RCPT"):
				envelope <- line
				fmt.Fprint(conn, "250 ok\r\n")
			case line == "DATA":
				fmt.Fprint(conn, "354 send data\r\n")
				body, err := io.ReadAll(r.DotReader())
				if err != nil {
					return
				}
				delivered <- string(body)
				fmt.Fprint(conn, "250 accepted\r\n")
			case line == "QUIT":
				fmt.Fprint(conn, "221 bye\r\n")
				return
			default:
				fmt.Fprint(conn, "500 unsupported\r\n")
			}
		}
	}()
	h := newHarness(t, func(cfg *config.AppConfig) {
		cfg.Mail.Enabled = false // no polling competes with this send fixture
		v := mail.NewVault(config.DataPath("mail", "accounts.json"), nil)
		if err := v.Save([]*mail.Account{{ID: "custom:owner@example.com", Email: "owner@example.com", AuthType: mail.AuthPassword, Password: "NEVER_EXPOSE_SMTP_PASSWORD", Server: mail.ServerConfig{SMTPHost: "localhost", SMTPPort: listener.Addr().(*net.TCPAddr).Port}}}); err != nil {
			t.Fatal(err)
		}
	})
	h.SetAgentEnabled(false)
	// What was written to whom is kept only for the follow-up radar or for
	// reply automation.
	var before struct {
		Preferences twin.Preferences `json:"preferences"`
	}
	decodeInto(t, h.getJSON("/api/twin/state"), &before)
	before.Preferences.Radar.Enabled = true
	saved := h.postJSON("/api/twin/preferences", before.Preferences)
	saved.Body.Close()
	if saved.StatusCode != http.StatusOK {
		t.Fatalf("switch the radar on: %d", saved.StatusCode)
	}
	sawAccounts, sawSend := false, false
	h.Fake.Script = func(_ int, req FakeChatRequest) FakeChatResponse {
		if len(req.Tools) == 0 {
			return FakeChatResponse{Text: "title"}
		}
		schema := string(req.Raw)
		if !strings.Contains(schema, `"name":"mail_send"`) {
			t.Error("mail tool absent with Agent off")
		}
		if strings.Contains(schema, `"name":"run_command"`) {
			t.Error("ordinary chat acquired shell")
		}
		if strings.Contains(schema, "NEVER_EXPOSE_SMTP_PASSWORD") {
			t.Error("mail credentials sent to model")
		}
		for _, msg := range req.Messages {
			s := string(msg)
			if strings.Contains(s, `"role":"tool"`) && strings.Contains(s, `"tool_call_id":"accounts"`) {
				sawAccounts = true
			}
			if strings.Contains(s, `"role":"tool"`) && strings.Contains(s, `"tool_call_id":"send"`) {
				if !strings.Contains(s, `\"sent\":true`) {
					t.Errorf("send failed: %s", s)
				}
				sawSend = true
			}
		}
		if sawSend {
			return FakeChatResponse{Text: "Gönderildi."}
		}
		if !sawAccounts {
			return FakeChatResponse{ToolCalls: []FakeToolCall{{ID: "accounts", Name: "mail_accounts", Arguments: `{}`}}}
		}
		return FakeChatResponse{ToolCalls: []FakeToolCall{{ID: "send", Name: "mail_send", Arguments: `{"account_id":"custom:owner@example.com","to":["Buğra <friend@example.com>"],"subject":"Re: acil toplantı","body":"Sorun ne, detay verebilir misin?","in_reply_to":"<original@example.com>"}`}}}
	}
	asked, executed, done := false, false, false
	for ev := range h.SendMessageStreamAsync(h.NewChat(), "Konuştuğumuz e-postayı sen at") {
		if ev.FinishReason == "agent_event" {
			for _, ae := range AgentEvents(t, []SSEEvent{ev}) {
				if ae.Type == "permission_request" && ae.ToolName == "mail_send" {
					asked = true
					h.ResolveAgentPermission(ae.RequestID, "allow_once")
				}
				if ae.Type == "tool_executing" && ae.ToolName == "mail_send" {
					executed = true
				}
			}
		}
		if ev.Done {
			done = true
		}
	}
	if !asked || !executed || !sawSend || !done {
		t.Fatalf("broken lifecycle: permission=%v executed=%v result=%v done=%v", asked, executed, sawSend, done)
	}
	if h.App.GetAgentEnabled() {
		t.Fatal("changed Agent toggle")
	}
	select {
	case body := <-delivered:
		message, err := netmail.ReadMessage(strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		recipients, err := message.Header.AddressList("To")
		if err != nil || len(recipients) != 1 || recipients[0].Address != "friend@example.com" {
			t.Fatalf("wrong MIME recipient: %v, %v", recipients, err)
		}
		subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
		if err != nil || subject != "Re: acil toplantı" {
			t.Fatalf("wrong decoded subject: %q, %v", subject, err)
		}
		text, err := io.ReadAll(message.Body)
		if err != nil || strings.TrimSpace(string(text)) != "Sorun ne, detay verebilir misin?" || message.Header.Get("In-Reply-To") != "<original@example.com>" || message.Header.Get("References") != "<original@example.com>" {
			t.Fatalf("lost mail body/thread: %s, %v", body, err)
		}
	case <-time.After(time.Second):
		t.Fatal("SMTP received no mail")
	}
	select {
	case recipient := <-envelope:
		if recipient != "RCPT TO:<friend@example.com>" {
			t.Fatalf("invalid SMTP envelope: %q", recipient)
		}
	default:
		t.Fatal("SMTP received no envelope recipient")
	}
	var state struct {
		Contacts []twin.Contact `json:"contacts"`
	}
	decodeInto(t, h.getJSON("/api/twin/state"), &state)
	if len(state.Contacts) != 1 || state.Contacts[0].Aliases[0].Address != "friend@example.com" {
		t.Fatalf("sent mail absent from twin: %+v", state)
	}
	var timeline []twin.Message
	decodeInto(t, h.postJSON("/api/twin/contact_timeline", map[string]string{"contact_id": state.Contacts[0].ID}), &timeline)
	if len(timeline) != 1 || !timeline[0].Outgoing || timeline[0].Body != "Sorun ne, detay verebilir misin?" || timeline[0].SentAt.IsZero() {
		t.Fatalf("wrong sent-mail evidence: %+v", timeline)
	}

}
