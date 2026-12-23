package sessions

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func newFindManager(t *testing.T) *Manager {
	t.Helper()
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	return m
}

func TestPinnedSurvivesAReloadAndKeepsTheDate(t *testing.T) {
	m := newFindManager(t)
	id := m.NewChat()
	m.AddMessageToSession(id, "user", "hello", "", "")
	m.sessions[id].UpdatedAt = "2020-01-02 03:04"
	if err := m.SetPinned(id, true); err != nil {
		t.Fatalf("SetPinned() error = %v", err)
	}

	again, err := NewManager(m.Dir())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	chats := again.ListChats()
	if len(chats) != 1 || !chats[0].Pinned || chats[0].UpdatedAt != "2020-01-02 03:04" {
		t.Fatalf("after a reload: %+v", chats)
	}
	if err := again.SetPinned(id, false); err != nil {
		t.Fatal(err)
	}
	if again.ListChats()[0].Pinned {
		t.Error("still pinned")
	}
	if err := again.SetPinned("nope", true); err == nil {
		t.Error("pinning an unknown chat did not fail")
	}
}

func TestSearchMessages(t *testing.T) {
	m := newFindManager(t)
	bank := m.NewChat()
	m.AddMessageToSession(bank, "user", "Bankanın ŞİFRESİNİ unuttum", "", "")
	m.AddMessageToSession(bank, "assistant", "Şifre sıfırlama sayfasını aç", "", "")
	other := m.NewChat()
	m.AddMessageToSession(other, "user", "a recipe\nfor   lentil soup", "", "")

	for _, q := range []string{"sifre", "ŞİFRE", "şifre"} {
		hits := m.SearchMessages(q)
		if len(hits) != 1 || hits[0].ChatID != bank || hits[0].MessageIndex != 1 {
			t.Errorf("%q: %+v", q, hits)
		} else if hits[0].Snippet != "Şifre sıfırlama sayfasını aç" {
			t.Errorf("%q: snippet %q", q, hits[0].Snippet)
		}
	}
	if hits := m.SearchMessages("unuttum"); len(hits) != 1 || hits[0].MessageIndex != 0 {
		t.Errorf("unuttum: %+v", hits)
	}
	if hits := m.SearchMessages("  recipe for "); len(hits) != 1 || hits[0].Snippet != "a recipe for lentil soup" {
		t.Errorf("across a line break: %+v", hits)
	}
	for _, q := range []string{"", " ", "s", " s ", "not in any chat"} {
		if hits := m.SearchMessages(q); hits == nil || len(hits) != 0 {
			t.Errorf("%q: %#v", q, hits)
		}
	}
}

func TestSearchSnippetIsShortAndWhole(t *testing.T) {
	m := newFindManager(t)
	id := m.NewChat()
	m.AddMessageToSession(id, "user", strings.Repeat("öğe ", 500)+"NEEDLE"+strings.Repeat(" çiçek", 500), "", "")
	hits := m.SearchMessages("needle")
	if len(hits) != 1 {
		t.Fatalf("hits: %+v", hits)
	}
	s := hits[0].Snippet
	if !strings.Contains(s, "NEEDLE") || !utf8.ValidString(s) {
		t.Errorf("snippet %q", s)
	}
	if !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") {
		t.Errorf("not marked as cut: %q", s)
	}
	if n := utf8.RuneCountInString(s); n > snippetBefore+snippetAfter+len("NEEDLE")+2 {
		t.Errorf("%d letters: %q", n, s)
	}
}
