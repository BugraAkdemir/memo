package truncate

import "testing"

func TestPart_PiecesJoinToTheWholeText(t *testing.T) {
	const s = "çığ düştü, yol kapalı"
	whole, at := "", 0
	for {
		text, from, to, total := Part(s, at, 5)
		if from != at || total != len([]rune(s)) {
			t.Fatalf("Part(%d) = %d..%d of %d", at, from, to, total)
		}
		whole += text
		if at = to; to == total {
			break
		}
	}
	if whole != s {
		t.Fatalf("joined = %q", whole)
	}
	for _, offset := range []int{-3, 500} {
		if text, from, to, total := Part(s, offset, 0); text != "" || from != to || to > total || from < 0 {
			t.Fatalf("Part(%d, 0) = %q %d..%d of %d", offset, text, from, to, total)
		}
	}
}
