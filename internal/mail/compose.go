package mail

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"mime"
	netmail "net/mail"
	"strings"
	"time"
)

// composeMIME writes one plain-text message. The SMTP body, the copy in the Sent
// folder and drafts are the same bytes. from, to and cc are ready header values.
func composeMIME(from string, to, cc []string, messageID string, req SendRequest) []byte {
	var msg strings.Builder
	line := func(name, value string) {
		// A header value must stay on its line, whoever wrote it.
		value = strings.NewReplacer("\r", " ", "\n", " ").Replace(value)
		msg.WriteString(name + ": " + value + "\r\n")
	}
	line("From", from)
	if len(to) > 0 {
		line("To", strings.Join(to, ", "))
	}
	if len(cc) > 0 {
		line("Cc", strings.Join(cc, ", "))
	}
	line("Subject", mime.QEncoding.Encode("utf-8", req.Subject))
	line("Date", time.Now().Format(time.RFC1123Z))
	if messageID != "" {
		line("Message-ID", messageID)
	}
	line("MIME-Version", "1.0")
	line("Content-Type", "text/plain; charset=UTF-8")
	line("Content-Transfer-Encoding", "8bit")
	if req.InReplyTo != "" {
		line("In-Reply-To", req.InReplyTo)
		line("References", req.InReplyTo)
	}
	body := strings.ReplaceAll(req.Body, "\r\n", "\n")
	msg.WriteString("\r\n" + strings.ReplaceAll(body, "\n", "\r\n") + "\r\n")
	return []byte(msg.String())
}

// newMessageID makes the id under which the sent message can be found again.
func newMessageID(sender string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	domain := "localhost"
	if i := strings.LastIndex(sender, "@"); i >= 0 && i+1 < len(sender) {
		domain = sender[i+1:]
	}
	return fmt.Sprintf("<%s@%s>", hex.EncodeToString(b), domain)
}

// draftHeaders encodes addresses that can be read and keeps the others as they
// were typed: a draft may be unfinished.
func draftHeaders(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if addr, err := netmail.ParseAddress(strings.TrimSpace(v)); err == nil {
			v = addr.String()
		}
		out = append(out, v)
	}
	return out
}
