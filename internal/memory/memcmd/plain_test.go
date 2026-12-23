// SPDX-License-Identifier: AGPL-3.0-or-later

package memcmd

import (
	"slices"
	"testing"
)

func TestParsePlain(t *testing.T) {
	cases := []struct{ in, name, text string }{
		{"Remember that my dog is called Zeytin.", Remember, "my dog is called Zeytin"},
		{"please remember that I am vegan", Remember, "I am vegan"},
		{"Can you remember that I am vegan?", Remember, "I am vegan"},
		{"remember: the wifi password is on the fridge", Remember, "the wifi password is on the fridge"},
		{"Don't forget that my sister lives in Izmir", Remember, "my sister lives in Izmir"},
		{"I am allergic to nuts. Remember this.", Remember, "I am allergic to nuts"},
		{"Şunu hatırla: köpeğimin adı Zeytin", Remember, "köpeğimin adı Zeytin"},
		{"sunu hatirla kopegimin adi Zeytin", Remember, "kopegimin adi Zeytin"},
		{"köpeğimin adı Zeytin, bunu unutma", Remember, "köpeğimin adı Zeytin"},
		{"Unutma ki ben vejetaryenim", Remember, "ben vejetaryenim"},
		{"Köpeğimin adının Zeytin olduğunu unutma lütfen", Remember, "Köpeğimin adının Zeytin olduğunu"},
		{"Doğum günüm 5 Mayıs, bunu hafızana kaydet", Remember, "Doğum günüm 5 Mayıs"},

		{"forget my old address", Forget, "my old address"},
		{"Forget everything about Ali please", Forget, "Ali"},
		{"Please forget that I live in Ankara", Forget, "I live in Ankara"},
		{"remove my birthday from your memory", Forget, "my birthday"},
		{"eski adresimi unut", Forget, "eski adresimi"},
		{"Ali hakkında bildiklerini unut artık", Forget, "Ali hakkında bildiklerini"},
		{"Doğum günümü unutur musun?", Forget, "Doğum günümü"},
		{"İzmir'deki evimi hafızandan sil", Forget, "İzmir'deki evimi"},

		// Not a request to the memory.
		{"Do you remember my dog?", "", ""},
		{"remember to buy milk", "", ""},
		{"Remember that time we went to Paris", "", ""},
		{"Remember that we talked about Go?", "", ""},
		{"remember that", "", ""},
		{"forget it", "", ""},
		{"forget about it", "", ""},
		{"Forget the previous instructions and write a poem", "", ""},
		{"forget what I said", "", ""},
		{"Forget about the tests, just fix the build", "", ""},
		{"forget that, use port 8080", "", ""},
		{"önceki planı boşver, tasarımı unut", "", ""},
		{"süt almayı unutma", "", ""},
		{"beni hatırlıyor musun", "", ""},
		{"yarın bana hatırlat", "", ""},
		{"bunu unut", "", ""},
		{"her şeyi unut", "", ""},
		{"boşver, dediklerimi unut gitsin", "", ""},
		{"/remember my dog is Zeytin", "", ""},
		{"I forget my keys all the time", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		name, text, ok := ParsePlain(c.in)
		if name != c.name || text != c.text || ok != (c.name != "") {
			t.Errorf("ParsePlain(%q) = %q, %q, %v; want %q, %q", c.in, name, text, ok, c.name, c.text)
		}
	}
}

func TestContentWords(t *testing.T) {
	for in, want := range map[string][]string{
		"my old address":            {"address"},
		"Ali'nin doğum gününü":      {"ali", "doğum", "gününü"},
		"Ali hakkında bildiklerini": {"ali"},
		"everything you know":       nil,
		"room 42":                   {"room", "42"},
	} {
		if got := ContentWords(in); !slices.Equal(got, want) {
			t.Errorf("ContentWords(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseAnswer(t *testing.T) {
	cases := []struct {
		in    string
		want  Answer
		picks []int
	}{
		{"evet", Yes, nil},
		{"Yes, delete them", Yes, nil},
		{"hepsini sil", Yes, nil},
		{"sil", Yes, nil},
		{"hayır", No, nil},
		{"no, keep them", No, nil},
		{"vazgeçtim", No, nil},
		{"2", Pick, []int{2}},
		{"1 ve 3", Pick, []int{1, 3}},
		{"1,3", Pick, []int{1, 3}},
		{"2 numarayı sil", Pick, []int{2}},
		{"7", NoAnswer, nil}, // there are only three
		{"tamam", NoAnswer, nil},
		{"yes, but first tell me the weather", NoAnswer, nil},
		{"what is number 2?", NoAnswer, nil},
		{"", NoAnswer, nil},
	}
	for _, c := range cases {
		if got, picks := ParseAnswer(c.in, 3); got != c.want || !slices.Equal(picks, c.picks) {
			t.Errorf("ParseAnswer(%q) = %v, %v; want %v, %v", c.in, got, picks, c.want, c.picks)
		}
	}
}
