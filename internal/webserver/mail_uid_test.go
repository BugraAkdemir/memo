package webserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/mail"
)

// uidMailBridge holds UID 7 only; its attachment comes with a hostile name.
type uidMailBridge struct{ fakeMailBridge }

func (b *uidMailBridge) MailFetchMessageByUID(_ context.Context, _ string, uid uint32) (*mail.MessageDetail, error) {
	if uid != 7 {
		return nil, mail.ErrMessageGone
	}
	return &mail.MessageDetail{UID: 7, Subject: "by uid"}, nil
}

func (b *uidMailBridge) MailFetchAttachmentByUID(_ context.Context, _ string, uid uint32, part string) (*mail.AttachmentInfo, error) {
	if uid != 7 {
		return nil, mail.ErrMessageGone
	}
	return &mail.AttachmentInfo{PartID: part, Filename: "../..\\fatura\r\nSet-Cookie: x=1.pdf", ContentType: "text/html", Data: []byte("data")}, nil
}

func TestMailIsFoundByTheNumberThatStays(t *testing.T) {
	s := New(&uidMailBridge{})
	get := func(h http.HandlerFunc, query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, "/x?account_id=a&"+query, nil))
		return w
	}
	if w := get(s.handleMailMessage, "seq_num=1&uid=7"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "by uid") {
		t.Errorf("message by UID: %d %s", w.Code, w.Body.String())
	}
	if w := get(s.handleMailMessage, "seq_num=1&uid=8"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "mail_message_gone") {
		t.Errorf("deleted message: %d %s", w.Code, w.Body.String())
	}
	if w := get(s.handleMailMessage, "seq_num=1"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Test Mail") {
		t.Errorf("an older client: %d %s", w.Code, w.Body.String())
	}

	w := get(s.handleMailAttachment, "seq_num=1&uid=7&part=2")
	if w.Code != http.StatusOK || w.Body.String() != "data" {
		t.Fatalf("attachment: %d %s", w.Code, w.Body.String())
	}
	if d := w.Header().Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") || strings.ContainsAny(d, "\r\n/\\") {
		t.Errorf("Content-Disposition = %q", d)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("a browser may guess the type of a stranger's file")
	}
}

func TestSafeAttachmentName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Fatura Kasım.pdf", "Fatura Kasım.pdf"},
		{"../../.bashrc", "bashrc"},
		{`C:\Windows\a.exe`, "a.exe"},
		{"a\r\nb.txt", "ab.txt"},
		{"", "attachment"},
		{"...", "attachment"},
		{"invoice\xe2\x80\xaefdp.exe", "invoicefdp.exe"}, // shown as "invoiceexe.pdf"
		{`what?<is>:this|"*.txt`, "whatisthis.txt"},
	} {
		if got := safeAttachmentName(tc.in); got != tc.want {
			t.Errorf("safeAttachmentName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := safeAttachmentName(strings.Repeat("a", 400) + ".pdf"); len([]rune(got)) > 150 || !strings.HasSuffix(got, ".pdf") {
		t.Errorf("long name = %q", got)
	}
}

func TestUncertainSendHasItsOwnAnswer(t *testing.T) {
	w := httptest.NewRecorder()
	writeMailSendError(w, fmt.Errorf("%w: EOF", mail.ErrSendUncertain))
	if !strings.Contains(w.Body.String(), "mail_send_uncertain") {
		t.Errorf("body = %s", w.Body.String())
	}
}
