package webserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"memo/internal/mail"
)

type forgetfulMailBridge struct {
	fakeMailBridge
	calls []string
}

func (b *forgetfulMailBridge) MailRemoveAccount(id string) error {
	b.calls = append(b.calls, "remove "+id)
	return nil
}
func (b *forgetfulMailBridge) DeleteMailHistory(_ context.Context, id string) error {
	b.calls = append(b.calls, "forget "+id)
	return nil
}

// Stored messages go only when the person asked for it.
func TestRemovingAMailAccountDeletesItsMessagesOnlyWhenAsked(t *testing.T) {
	b := &forgetfulMailBridge{fakeMailBridge: fakeMailBridge{accounts: []mail.Account{{ID: "one"}}}}
	s := New(b)
	for _, query := range []string{"?id=one", "?id=one&delete_messages=1"} {
		w := httptest.NewRecorder()
		s.handleMailAccounts(w, httptest.NewRequest(http.MethodDelete, "/api/mail/accounts"+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
		}
	}
	if !slices.Equal(b.calls, []string{"remove one", "forget one", "remove one"}) {
		t.Fatalf("calls = %v", b.calls)
	}
}

type forgetfulWhatsAppBridge struct {
	*swarmStubBridge
	forgot int
}

func (b *forgetfulWhatsAppBridge) DeleteWhatsAppHistory(context.Context) error {
	b.forgot++
	return nil
}

func TestWhatsAppLogoutDeletesMessagesOnlyWhenAsked(t *testing.T) {
	b := &forgetfulWhatsAppBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}
	for body, want := range map[string]int{"": 0, `{"delete_messages":false}`: 0, `{"delete_messages":true}`: 1} {
		b.forgot = 0
		w := httptest.NewRecorder()
		s.handleWhatsAppLogout(w, httptest.NewRequest(http.MethodPost, "/api/whatsapp/logout", strings.NewReader(body)))
		if w.Code != http.StatusOK || b.forgot != want {
			t.Errorf("%q: status %d, deleted %d times, want %d", body, w.Code, b.forgot, want)
		}
	}
}
