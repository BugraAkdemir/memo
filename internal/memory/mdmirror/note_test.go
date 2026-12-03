// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"strings"
	"testing"
)

const sample = `---
üst: "[[memo]]"
---
# MCP sunucusu
Dış ajanlar Memo'yu MCP ile kullanır.

- #karar MCP araçları gruplara ayrılır ^m-2b91c0
- (ai · 2026-12-03) #ai [[Codex]] roots göndermiyor;
  çalışma klasörü X-Memo-Workdir ile gelir ^m-c03f11
- kimliksiz yeni madde

` + "```" + `
- kod bloğundaki madde değil ^m-ffffff
` + "```" + `
Son paragraf.
`

func TestParse_RoundTripIsByteForByte(t *testing.T) {
	for name, in := range map[string]string{
		"lf":        sample,
		"crlf":      strings.ReplaceAll(sample, "\n", "\r\n"),
		"bom":       "\uFEFF" + sample,
		"no-final":  strings.TrimSuffix(sample, "\n"),
		"empty":     "",
		"only-list": "- a ^m-000001\n- b\n",
	} {
		n := Parse("x", in)
		got := n.Format()
		if name == "no-final" {
			// A note always ends with a newline once written.
			in += "\n"
		}
		if name == "empty" {
			if got != "" {
				t.Fatalf("%s: %q", name, got)
			}
			continue
		}
		if got != in {
			t.Fatalf("%s round trip:\n%q\nwant\n%q", name, got, in)
		}
	}
}

func TestParse_EntriesIdsAndWhatIsNotAnEntry(t *testing.T) {
	n := Parse("memo · MCP", sample)
	es := n.Entries()
	if len(es) != 3 {
		t.Fatalf("entries = %d: %+v", len(es), es)
	}
	if es[0].ID != "m-2b91c0" || es[0].Text != "#karar MCP araçları gruplara ayrılır" {
		t.Fatalf("first = %+v", es[0])
	}
	if es[1].ID != "m-c03f11" || es[1].Text != "(ai · 2026-12-03) #ai [[Codex]] roots göndermiyor;\nçalışma klasörü X-Memo-Workdir ile gelir" {
		t.Fatalf("multi-line = %+v", es[1])
	}
	if es[2].ID != "" || es[2].Text != "kimliksiz yeni madde" {
		t.Fatalf("new = %+v", es[2])
	}
	if fm := n.Frontmatter(); fm["üst"] != "[[memo]]" {
		t.Fatalf("frontmatter = %v", fm)
	}
}

func TestNote_EditsTouchOnlyTheirEntry(t *testing.T) {
	n := Parse("memo · MCP", strings.ReplaceAll(sample, "\n", "\r\n"))
	es := n.Entries()
	es[2].SetID("m-abcdef")
	n.Remove("m-2b91c0")
	n.Append(&Entry{Text: "yeni not #kural", ID: "m-123456"})
	got := n.Format()
	want := strings.ReplaceAll(strings.Replace(strings.Replace(sample,
		"- #karar MCP araçları gruplara ayrılır ^m-2b91c0\n", "", 1),
		"- kimliksiz yeni madde\n", "- kimliksiz yeni madde ^m-abcdef\n- yeni not #kural ^m-123456\n", 1), "\n", "\r\n")
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	// Multi-line entry re-rendered keeps its continuation indent.
	es[1].SetText("bir\niki")
	if !strings.Contains(n.Format(), "- bir\r\n  iki ^m-c03f11\r\n") {
		t.Fatalf("multi-line render:\n%q", n.Format())
	}
}

func TestAppend_ToEmptyAndParagraphOnlyNotes(t *testing.T) {
	n := Parse("x", "")
	n.Append(&Entry{Text: "a", ID: "m-000001"})
	if got := n.Format(); got != "- a ^m-000001\n" {
		t.Fatalf("empty note = %q", got)
	}
	n = Parse("x", "# Başlık\nparagraf\n")
	n.Append(&Entry{Text: "a", ID: "m-000001"})
	if got := n.Format(); got != "# Başlık\nparagraf\n- a ^m-000001\n" {
		t.Fatalf("paragraph note = %q", got)
	}
}
