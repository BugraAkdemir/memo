package doctext

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExtractPlainText(t *testing.T) {
	cases := map[string]struct {
		data []byte
		want string
	}{
		"utf-8":        {[]byte("ad;şehir\r\nAyşe;İzmir\r\n"), "ad;şehir\nAyşe;İzmir\n"},
		"utf-8 bom":    {[]byte("\xEF\xBB\xBFmerhaba"), "merhaba"},
		"utf-16 le":    {[]byte("\xFF\xFEa\x00\x5F\x01"), "aş"},
		"windows-1254": {[]byte("Ay\xFEe, \xDDzmir, 35 derece, bulutlu"), "Ayşe, İzmir, 35 derece, bulutlu"},
		"colour codes": {[]byte("\x1b[31mred\x1b[0m"), "\x1b[31mred\x1b[0m"},
	}
	for name, c := range cases {
		got, err := Extract(c.data)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, c.want)
		}
	}
}

func TestExtractRefusesBinary(t *testing.T) {
	for name, data := range map[string][]byte{
		"nul bytes": []byte("MZ\x90\x00\x03\x00\x00\x00"),
		"noise":     {0x9d, 0x81, 0xfe, 0xd0, 0x90, 0x8d, 0xaa, 0xcc, 'a'},
		"other zip": zipOf(t, map[string]string{"xl/workbook.xml": "<workbook/>"}),
	} {
		if got, err := Extract(data); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: got %q, %v; want ErrUnsupported", name, got, err)
		}
	}
	if _, err := Extract([]byte(" \n\t")); !errors.Is(err, ErrNoText) {
		t.Errorf("blank file: %v, want ErrNoText", err)
	}
}

func TestExtractDocx(t *testing.T) {
	const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"`
	doc := `<?xml version="1.0" encoding="UTF-8"?><w:document ` + ns + `><w:body>
<w:p><w:pPr><w:tabs><w:tab w:val="left"/></w:tabs></w:pPr><w:r><w:t>Kira </w:t></w:r><w:r><w:t>sözleşmesi</w:t></w:r><w:r><w:delText>eski</w:delText></w:r></w:p>
<w:p><w:r><w:t>a</w:t><w:tab/><w:t>b</w:t><w:br/><w:t>c</w:t></w:r></w:p>
<mc:AlternateContent><mc:Choice><w:p><w:r><w:t>kutu</w:t></w:r></w:p></mc:Choice><mc:Fallback><w:p><w:r><w:t>kutu</w:t></w:r></w:p></mc:Fallback></mc:AlternateContent>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Ocak</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>12</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`
	got, err := Extract(zipOf(t, map[string]string{"[Content_Types].xml": "<Types/>", "word/document.xml": doc}))
	if err != nil {
		t.Fatal(err)
	}
	want := "Kira sözleşmesi\na\tb\nc\nkutu\nOcak | 12 | \n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestExtractPDF(t *testing.T) {
	// The first line is written the way TeX does it (a space is only a gap), the
	// second as separate runs, the third moves the text matrix.
	page := "BT /F1 10 Tf 72 700 Td [(This)-333(is)-333(one)-20(line)]TJ 0 -12 Td (second) Tj ( line) Tj ET " +
		"BT /F1 10 Tf 1 0 0 1 72 640 Tm (new block) Tj ET"
	got, err := Extract(testPDF("1.4", page, "BT /F1 10 Tf 72 700 Td (page two) Tj ET"))
	if err != nil {
		t.Fatal(err)
	}
	want := "This is oneline\nsecond line\n\nnew block\n\npage two"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	// Files every viewer opens: junk around the document, and PDF 2.0.
	odd := append([]byte("\n\n"), testPDF("2.0", "BT /F1 10 Tf 72 700 Td (hello) Tj ET")...)
	if got, err := Extract(append(odd, "\n\x00\x00trailing"...)); err != nil || !strings.Contains(got, "hello") {
		t.Errorf("odd but valid file: %q, %v", got, err)
	}
}

// "Try again" reads the kept text of a document as a text file.
func TestExtractPDF_ItsTextCanBeReadAgain(t *testing.T) {
	got, err := Extract(testPDF("1.4", `BT /F1 10 Tf 72 700 Td (a long enough line of text \001\002\003\004\005 end) Tj ET`))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Extract([]byte(got)); err != nil || again != got {
		t.Errorf("read again: %q, %v; want %q", again, err, got)
	}
}

func TestExtractPDFWithoutText(t *testing.T) {
	if got, err := Extract(testPDF("1.4", "q 612 0 0 792 0 0 cm /Im1 Do Q")); !errors.Is(err, ErrNoText) {
		t.Errorf("scanned page: %q, %v; want ErrNoText", got, err)
	}
	if got, err := Extract([]byte("%PDF-1.4\nnot really a document")); !errors.Is(err, ErrDamaged) {
		t.Errorf("damaged file: %q, %v; want ErrDamaged", got, err)
	}
}

func TestCut(t *testing.T) {
	if got, percent := Cut("kısa", 100); got != "kısa" || percent != 100 {
		t.Errorf("short text was changed: %q %d", got, percent)
	}
	long := strings.Repeat("ş", 1000)
	got, percent := Cut(long, 501)
	if !utf8.ValidString(got) || len(got) != 500 || percent != 25 {
		t.Errorf("cut to %d bytes (%d%%), valid=%v", len(got), percent, utf8.ValidString(got))
	}
	lines := strings.Repeat("0123456789\n", 100)
	if got, _ := Cut(lines, 500); !strings.HasSuffix(got, "9") {
		t.Errorf("a cut near the end of a line belongs there, got ...%q", got[len(got)-5:])
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// testPDF builds a small PDF whose font gives every character a width of 500.
func testPDF(version string, pages ...string) []byte {
	var objs []string
	var kids []string
	for i := range pages {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
	}
	objs = append(objs,
		"<</Type/Catalog/Pages 2 0 R>>",
		fmt.Sprintf("<</Type/Pages/Count %d/Kids[%s]>>", len(pages), strings.Join(kids, " ")),
		"<</Type/Font/Subtype/Type1/BaseFont/Helvetica/Encoding/WinAnsiEncoding/FirstChar 32/LastChar 126/Widths["+strings.Repeat("500 ", 95)+"]>>",
	)
	for i, content := range pages {
		objs = append(objs,
			fmt.Sprintf("<</Type/Page/Parent 2 0 R/Resources<</Font<</F1 3 0 R>>>>/Contents %d 0 R>>", 5+2*i),
			fmt.Sprintf("<</Length %d>>\nstream\n%s\nendstream", len(content), content),
		)
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "%%PDF-%s\n", version)
	offsets := make([]int, len(objs))
	for i, obj := range objs {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return buf.Bytes()
}
