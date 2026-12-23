// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// ErrSendUncertain means that the whole message was handed over, but the server
// never answered. It may have been delivered, so it must not simply be sent again.
var ErrSendUncertain = errors.New("the mail server did not confirm the message; it may have been sent")

// smtpTimeout bounds one delivery. Without it a silent server kept the compose
// window waiting for ever.
const smtpTimeout = 90 * time.Second

type xoauth2SMTPAuth struct {
	user  string
	token string
}

func (a *xoauth2SMTPAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	payload := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", a.user, a.token)
	return "XOAUTH2", []byte(payload), nil
}

func (a *xoauth2SMTPAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if more {
		return []byte(""), fmt.Errorf("SMTP XOAUTH2 challenge error: %s", string(fromServer))
	}
	return nil, nil
}

// SendEmail sends an email message via SMTP (STARTTLS on 587 or implicit TLS on 465)
// using either XOAUTH2 or PLAIN authentication. It returns the message as it was
// sent, for the copy in the Sent folder.
func SendEmail(ctx context.Context, acct *Account, accessToken string, req SendRequest) ([]byte, error) {
	if len(req.To) == 0 {
		return nil, fmt.Errorf("recipient (To) is required")
	}
	// SMTP envelopes contain mailbox addresses, never display names. Validate
	// before opening a connection and encode names only in the MIME headers.
	from, err := netmail.ParseAddress(acct.Email)
	if err != nil {
		return nil, fmt.Errorf("invalid sender address: %w", err)
	}
	parseRecipients := func(values []string) ([]string, []string, error) {
		addresses, headers := []string{}, []string{}
		for _, value := range values {
			if strings.ContainsAny(value, "\r\n") {
				return nil, nil, fmt.Errorf("invalid recipient address")
			}
			address, err := netmail.ParseAddress(strings.TrimSpace(value))
			if err != nil {
				return nil, nil, fmt.Errorf("invalid recipient address: %w", err)
			}
			addresses = append(addresses, address.Address)
			headers = append(headers, address.String())
		}
		return addresses, headers, nil
	}
	to, toHeaders, err := parseRecipients(req.To)
	if err != nil {
		return nil, err
	}
	cc, ccHeaders, err := parseRecipients(req.Cc)
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(acct.Email+req.Subject+req.InReplyTo, "\r\n") {
		return nil, fmt.Errorf("invalid mail header")
	}
	host := acct.Server.SMTPHost
	port := acct.Server.SMTPPort
	if port == 0 {
		port = 587
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	tlsCfg := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}
	if TLSConfigHook != nil {
		if custom := TLSConfigHook(host); custom != nil {
			tlsCfg = custom
		}
	}

	deadline := time.Now().Add(smtpTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var client *smtp.Client

	if port == 465 {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tlsCfg}
		tlsConn, tlsErr := tlsDialer.DialContext(ctx, "tcp", addr)
		if tlsErr != nil {
			return nil, fmt.Errorf("SMTPS dial (%s): %w", addr, tlsErr)
		}
		_ = tlsConn.SetDeadline(deadline)
		client, err = smtp.NewClient(tlsConn, host)
	} else {
		conn, dialErr := dialer.DialContext(ctx, "tcp", addr)
		if dialErr != nil {
			return nil, fmt.Errorf("SMTP dial (%s): %w", addr, dialErr)
		}
		_ = conn.SetDeadline(deadline)
		client, err = smtp.NewClient(conn, host)
		if err == nil {
			if ok, _ := client.Extension("STARTTLS"); ok {
				if err = client.StartTLS(tlsCfg); err != nil {
					_ = client.Close()
					return nil, fmt.Errorf("SMTP STARTTLS failed: %w", err)
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	defer client.Close()

	var auth smtp.Auth
	if acct.AuthType == AuthOAuth2 {
		auth = &xoauth2SMTPAuth{user: acct.Email, token: accessToken}
	} else {
		auth = smtp.PlainAuth("", acct.Email, acct.Password, host)
	}

	if err := client.Auth(auth); err != nil {
		return nil, fmt.Errorf("SMTP auth failed: %w", err)
	}

	if err := client.Mail(from.Address); err != nil {
		return nil, err
	}
	allRcpts := append(to, cc...)
	for _, rcpt := range allRcpts {
		if err := client.Rcpt(rcpt); err != nil {
			return nil, err
		}
	}

	w, err := client.Data()
	if err != nil {
		return nil, err
	}

	raw := composeMIME(from.String(), toHeaders, ccHeaders, newMessageID(from.Address), req)
	if _, err := w.Write(raw); err != nil {
		return nil, err // the end of the message was never sent, so nothing was
	}
	if err := w.Close(); err != nil {
		var refused *textproto.Error
		if errors.As(err, &refused) {
			return nil, err // the server said no
		}
		return nil, fmt.Errorf("%w: %v", ErrSendUncertain, err)
	}
	// Accepted. What happens to the connection now changes nothing: reporting it
	// as a failure made people send the same mail twice.
	_ = client.Quit()
	return raw, nil
}
