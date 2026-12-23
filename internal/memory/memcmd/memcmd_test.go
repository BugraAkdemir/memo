// SPDX-License-Identifier: AGPL-3.0-or-later

package memcmd

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want Command
		ok   bool
	}{
		{"/remember my dog is Zeytin", Command{Name: Remember, Text: "my dog is Zeytin"}, true},
		{"/hatırla köpeğimin adı Zeytin", Command{Name: Remember, Text: "köpeğimin adı Zeytin"}, true},
		{"/HATIRLA x", Command{Name: Remember, Text: "x"}, true},
		{"/forget ali", Command{Name: Forget, Text: "ali"}, true},
		{"/forget@memo_bot ali", Command{Name: Forget, Text: "ali"}, true},
		{"/forget! ali veli", Command{Name: Forget, Confirm: true, Text: "ali veli"}, true},
		{"/unut! ali +sohbet", Command{Name: Forget, Confirm: true, Chats: true, Text: "ali"}, true},
		{"/forget ali +chats", Command{Name: Forget, Chats: true, Text: "ali"}, true},
		{"/forget", Command{Name: Forget}, true},
		{"/unforget", Command{Name: Undo}, true},
		{"/remember a\nb", Command{Name: Remember, Text: "a\nb"}, true},
		{"/remember!", Command{}, false},
		{"/forgetful ali", Command{}, false},
		{"/unutma ali", Command{}, false},
		{"forget ali", Command{}, false},
		{"", Command{}, false},
	}
	for _, c := range cases {
		got, ok := Parse(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestSameWord(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"kedim", "kedimin", true},
		{"kedi", "kedide", true},
		{"köpek", "köpeğim", true},
		{"address", "addresses", true},
		{"kedi", "kedi", true},
		{"ev", "evim", false}, // too short to be sure
		{"kart", "karabas", false},
		{"kedi", "kelime", false},
		{"5000", "50001", false},
		{"", "kedi", false},
	}
	for _, c := range cases {
		if got := SameWord(c.a, c.b); got != c.want {
			t.Errorf("SameWord(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
		if got := SameWord(c.b, c.a); got != c.want {
			t.Errorf("SameWord(%q, %q) = %v, want %v", c.b, c.a, got, c.want)
		}
	}
}

func TestHasWords(t *testing.T) {
	cases := []struct {
		text, need string
		want       bool
	}{
		{"Ali'nin doğum günü 5 Mayıs", "ali", true},
		{"kaliteli bir kalem aldım", "ali", false}, // letters inside another word
		{"İSTANBUL'da yaşıyor", "istanbul", true},
		{"ISPARTA", "ısparta", true},
		{"lives in I\u0307stanbul", "İstanbul", true},
		{"dentist appointment on Monday", "appointment dentist", true},
		{"dentist on Monday", "appointment dentist", false},
		{"anything", "%", false}, // no wildcard, and no word at all
		{"anything", "_", false},
	}
	for _, c := range cases {
		if got := HasWords(c.text, Words(c.need)); got != c.want {
			t.Errorf("HasWords(%q, %q) = %v, want %v", c.text, c.need, got, c.want)
		}
	}
}
