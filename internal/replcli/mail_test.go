package replcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// mailServer has two mailboxes and records which one was asked for.
func mailServer(tt *testing.T) (*httptest.Server, *[]string) {
	tt.Helper()
	asked := &[]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/mail/accounts", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"accounts": []map[string]any{
			{"id": "acct-1", "email": "ev@example.com"},
			{"id": "acct-2", "email": "is@example.com"},
		}})
	})
	mux.HandleFunc("/api/mail/stats", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"total_evaluated": 40, "dropped_marketing": 30, "indexed_in_rag": 20, "security_blocked": 10})
	})
	mux.HandleFunc("/api/mail/inbox", func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL.Query().Get("account_id"))
		_ = json.NewEncoder(w).Encode(map[string]any{"total": 0, "messages": []any{}})
	})
	srv := httptest.NewServer(mux)
	tt.Cleanup(srv.Close)
	return srv, asked
}

// The numbers stood next to the wrong words: what was saved into memory was
// called advertising, and skipped newsletters were called spam.
func TestMail_NumbersStandNextToTheirMeaning(tt *testing.T) {
	defer SetLanguage("tr")
	srv, _ := mailServer(tt)
	for lang, want := range map[string]string{
		"en": "40 processed · 30 newsletters skipped · 20 saved to memory · 10 blocked for security",
		"tr": "40 işlendi · 30 bülten atlandı · 20 hafızaya kaydedildi · 10 güvenlik için engellendi",
	} {
		SetLanguage(lang)
		s, out := newTestSession(tt, srv)
		s.handleCommand("/mail")
		if !strings.Contains(out.String(), want) {
			tt.Errorf("%s: want %q in:\n%s", lang, want, out.String())
		}
	}
}

func TestMailUse_OpensTheOtherMailbox(tt *testing.T) {
	srv, asked := mailServer(tt)
	s, out := newTestSession(tt, srv)
	s.handleCommand("/mail")
	s.handleCommand("/mail use 2")
	s.handleCommand("/mail")
	s.handleCommand("/mail use EV@example.com")
	s.handleCommand("/mail inbox")
	s.handleCommand("/mail use 3")
	s.handleCommand("/mail")
	if want := []string{"acct-1", "acct-2", "acct-1", "acct-1"}; !reflect.DeepEqual(*asked, want) {
		tt.Errorf("mailboxes asked for: %v, want %v", *asked, want)
	}
	if !strings.Contains(out.String(), "1. ") || !strings.Contains(out.String(), "2. ") {
		tt.Errorf("the accounts are not numbered:\n%s", out.String())
	}
}
