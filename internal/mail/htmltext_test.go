// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"strings"
	"testing"
)

func TestTextFromHTML(t *testing.T) {
	got := TextFromHTML(`<html><head><title>x</title><style>p{color:red}</style></head><body>
<h1>Fatura</h1><p>Tutar:&nbsp;<b>120&nbsp;₺</b><br>Son g&uuml;n
5 Ocak</p><script>track()</script>
<a href="https://example.com/pay">Öde</a> <a href="https://t.example.com/` + strings.Repeat("z", 400) + `">Çık</a>
<table><tr><td>A</td><td>B</td></tr></table></body></html>`)
	want := "Fatura\nTutar: 120 ₺\nSon gün 5 Ocak\nÖde (https://example.com/pay) Çık\nA B"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// HTML allows a head without its end tag; the mail must not vanish.
	if got := TextFromHTML("<head><title>x</title><body><p>Merhaba"); got != "Merhaba" {
		t.Fatalf("head without an end tag: %q", got)
	}
}
