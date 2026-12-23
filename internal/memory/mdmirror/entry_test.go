// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import "testing"

func TestInterpret(t *testing.T) {
	cases := []struct {
		text, note string
		want       Meaning
	}{
		{"#karar MCP araçları gruplara ayrılır", "memo · MCP", Meaning{Plain: "MCP araçları gruplara ayrılır", Kind: KindDecision}},
		{"(ai · 2026-12-03) #ai [[Codex]] roots göndermiyor", "memo · MCP", Meaning{Plain: "Codex roots göndermiyor", Kind: KindAI, AI: true}},
		{"(ai: claude-code · 2026-12-03) tests run on [[memo · Kurallar#^m-91be04|the rules]] #rule", "x", Meaning{Plain: "tests run on the rules", Kind: KindRule, AI: true, Agent: "claude-code"}},
		{"Editörüm Helix", "Genel hafıza · Bilgiler", Meaning{Plain: "Editörüm Helix", Kind: KindFact}},
		{"Deploy cuma yok", "memo · Kurallar", Meaning{Plain: "Deploy cuma yok", Kind: KindRule}},
		{"No deploys on Fridays", "memo · Rules", Meaning{Plain: "No deploys on Fridays", Kind: KindRule}},
		{"user wrote this in AI notes", "memo · AI notları", Meaning{Plain: "user wrote this in AI notes", Kind: KindFact}},
		{"keeps #other tags in the text", "x", Meaning{Plain: "keeps #other tags in the text", Kind: KindFact}},
		{"  extra   spaces\n  next", "x", Meaning{Plain: "extra spaces\nnext", Kind: KindFact}},
	}
	for _, c := range cases {
		if got := Interpret(c.text, c.note); got != c.want {
			t.Errorf("Interpret(%q, %q) = %+v, want %+v", c.text, c.note, got, c.want)
		}
	}
}

func TestHash_IgnoresDecorationNotMeaning(t *testing.T) {
	a := Interpret("[[Codex]] sends no roots", "n")
	b := Interpret("Codex   sends no roots", "n")
	if a.Hash() != b.Hash() {
		t.Fatal("adding a link changed the hash")
	}
	if a.Hash() == Interpret("Codex sends roots", "n").Hash() {
		t.Fatal("a text change kept the hash")
	}
	if a.Hash() == Interpret("Codex sends no roots #kural", "n").Hash() {
		t.Fatal("a kind change kept the hash")
	}
}

func TestStoreTags_KeepOriginAndSetKind(t *testing.T) {
	m := Interpret("#kural x", "n")
	if got := StoreTags(m, "auto-extracted,rule,whatever"); got != "auto-extracted,rule" {
		t.Fatalf("tags = %q", got)
	}
	if got := StoreTags(Interpret("(ai) x", "n"), ""); got != "ai" {
		t.Fatalf("ai tags = %q", got)
	}
	if got := StoreTags(Interpret("x", "n"), "mcp,dir:/work/shop"); got != "dir:/work/shop,mcp" {
		t.Fatalf("the folder a fact came from got lost: %q", got)
	}
	if got := StoreTags(Interpret("x", "n"), "mcp,mcp:c1"); got != "mcp,mcp:c1" {
		t.Fatalf("mcp tags = %q", got)
	}
	if k, ai := KindFromStore("mcp,mcp:c1,decision"); k != KindDecision || !ai {
		t.Fatalf("KindFromStore = %v %v", k, ai)
	}
	if k, ai := KindFromStore("auto-extracted"); k != KindAI || !ai {
		t.Fatalf("auto-extracted = %v %v", k, ai)
	}
}

func TestRenderText_RoundTripsThroughInterpret(t *testing.T) {
	l := LangFor("tr")
	for _, c := range []struct {
		kind Kind
		ai   bool
	}{{KindRule, false}, {KindDecision, true}, {KindFact, false}, {KindAI, true}, {KindSource, true}} {
		text := RenderText(l, "Bir şey", c.kind, c.ai, "codex", "2026-12-04")
		m := Interpret(text, "x")
		if m.Plain != "Bir şey" || m.Kind != c.kind || m.AI != c.ai {
			t.Errorf("%v/%v: %q → %+v", c.kind, c.ai, text, m)
		}
	}
	if NoteKind("Kararlar") != KindDecision || NoteKind("memo - Kurallar") != KindRule || NoteKind("AI notes") != KindAI {
		t.Fatal("short note names must carry their kind")
	}
	if NoteKind("memo · Kararlar") != KindDecision || NoteKind("memo") != "" || NoteKind("memo · MCP") != "" {
		t.Fatal("NoteKind")
	}
}

func TestNewID_Unique(t *testing.T) {
	taken := map[string]bool{}
	for i := 0; i < 2000; i++ {
		NewID(taken)
	}
	if len(taken) != 2000 {
		t.Fatal("duplicate ids")
	}
}
