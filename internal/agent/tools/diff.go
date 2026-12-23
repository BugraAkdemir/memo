package tools

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// previewMaxLines bounds the diff a permission question carries. The full
	// arguments travel with the question too, so nothing is lost when it is cut;
	// the cut itself is always said, with the real counts.
	previewMaxLines = 400
	// previewMaxLineRunes bounds one line (a minified file is one huge line).
	previewMaxLineRunes = 400
	// diffContextLines is how many unchanged lines are shown around a change.
	diffContextLines = 3
	// diffMaxCells bounds the comparison table; above it the changed block is
	// shown as "all old lines removed, all new lines added".
	diffMaxCells = 1_000_000
)

type diffLine struct {
	kind  byte // ' ', '-', '+'
	text  string
	oldNo int // 1-based number in the old text (where a removed or kept line is)
	newNo int
}

// splitLines cuts text into lines; a final newline does not add an empty one.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// diffLines compares two texts line by line. It returns the changed region with
// a few unchanged lines around it, and how many lines were added and removed.
func diffLines(oldText, newText string) (lines []diffLine, added, removed int) {
	a, b := splitLines(oldText), splitLines(newText)
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	endA, endB := len(a), len(b)
	for endA > start && endB > start && a[endA-1] == b[endB-1] {
		endA--
		endB--
	}
	if start == endA && start == endB {
		return nil, 0, 0
	}

	from := max(0, start-diffContextLines)
	for i := from; i < start; i++ {
		lines = append(lines, diffLine{' ', a[i], i + 1, i + 1})
	}
	middle, added, removed := diffMiddle(a[start:endA], b[start:endB], start)
	lines = append(lines, middle...)
	for i := 0; i < diffContextLines && endA+i < len(a); i++ {
		lines = append(lines, diffLine{' ', a[endA+i], endA + i + 1, endB + i + 1})
	}
	return lines, added, removed
}

// diffMiddle is a longest-common-subsequence diff of the part that differs.
func diffMiddle(a, b []string, offset int) (lines []diffLine, added, removed int) {
	i, j := 0, 0
	drop := func() {
		lines = append(lines, diffLine{'-', a[i], offset + i + 1, offset + j + 1})
		removed++
		i++
	}
	add := func() {
		lines = append(lines, diffLine{'+', b[j], offset + i + 1, offset + j + 1})
		added++
		j++
	}
	if len(a) > 0 && len(b) > 0 && len(a) <= diffMaxCells/len(b) {
		width := len(b) + 1
		table := make([]int32, (len(a)+1)*width)
		for x := len(a) - 1; x >= 0; x-- {
			for y := len(b) - 1; y >= 0; y-- {
				if a[x] == b[y] {
					table[x*width+y] = table[(x+1)*width+y+1] + 1
				} else {
					table[x*width+y] = max(table[(x+1)*width+y], table[x*width+y+1])
				}
			}
		}
		for i < len(a) && j < len(b) {
			switch {
			case a[i] == b[j]:
				lines = append(lines, diffLine{' ', a[i], offset + i + 1, offset + j + 1})
				i++
				j++
			case table[(i+1)*width+j] >= table[i*width+j+1]:
				drop()
			default:
				add()
			}
		}
	}
	for i < len(a) {
		drop()
	}
	for j < len(b) {
		add()
	}
	return lines, added, removed
}

// renderDiff writes the diff as text: one character (+, - or blank) and the line,
// with an "@@ -old +new @@" marker where a stretch of unchanged lines is skipped.
func renderDiff(lines []diffLine, maxLines int) string {
	var out []string
	gap := true
	for i := 0; i < len(lines); i++ {
		if lines[i].kind == ' ' {
			// Skip the inside of a long unchanged stretch.
			end := i
			for end < len(lines) && lines[end].kind == ' ' {
				end++
			}
			if i > 0 && end < len(lines) && end-i > 2*diffContextLines {
				for k := i; k < i+diffContextLines; k++ {
					out = append(out, " "+cutLine(lines[k].text))
				}
				i = end - diffContextLines
				gap = true
			}
		}
		if gap {
			out = append(out, fmt.Sprintf("@@ -%d +%d @@", lines[i].oldNo, lines[i].newNo))
			gap = false
		}
		out = append(out, string(lines[i].kind)+cutLine(lines[i].text))
	}
	if maxLines > 0 && len(out) > maxLines {
		hidden := len(out) - maxLines
		out = append(out[:maxLines], fmt.Sprintf(T(
			"[Önizleme burada kesildi: %d satır daha var]",
			"[The preview is cut here: %d more lines]"), hidden))
	}
	return strings.Join(out, "\n")
}

func cutLine(s string) string {
	s = strings.TrimSuffix(s, "\r")
	if len(s) <= previewMaxLineRunes {
		return s
	}
	n := utf8.RuneCountInString(s)
	if n <= previewMaxLineRunes {
		return s
	}
	r := []rune(s)
	return string(r[:previewMaxLineRunes]) + fmt.Sprintf(T(" [satırın %d karakteri daha var]", " [%d more characters on this line]"), n-previewMaxLineRunes)
}

// DiffOf is the difference of two texts as changePreview shows it, with the
// number of added and removed lines.
func DiffOf(oldText, newText string) (diff string, added, removed int) {
	lines, added, removed := diffLines(oldText, newText)
	if len(lines) == 0 {
		return "", 0, 0
	}
	return renderDiff(lines, previewMaxLines), added, removed
}

// changePreview is what a permission question shows for a file change: the path,
// the real number of added and removed lines, and the diff.
func changePreview(path, oldText, newText string) string {
	lines, added, removed := diffLines(oldText, newText)
	if len(lines) == 0 {
		if oldText != newText {
			return fmt.Sprintf(T("%s: yalnızca dosyanın sonundaki satır sonu değişiyor", "%s: only the line break at the end of the file changes"), path)
		}
		return fmt.Sprintf(T("%s: içerik değişmiyor", "%s: the content does not change"), path)
	}
	return fmt.Sprintf(T(
		"%s: %d satır eklenecek, %d satır silinecek\n```diff\n%s\n```",
		"%s: %d lines added, %d lines removed\n```diff\n%s\n```"),
		path, added, removed, renderDiff(lines, previewMaxLines))
}
