package doctext

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/ledongthuc/pdf"
)

// pdfTimeLimit ends the reading of a PDF that would keep a small machine busy
// for minutes. What was read until then is used.
const pdfTimeLimit = 40 * time.Second

func isPDF(data []byte) bool {
	return bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-"))
}

// errPDFStop ends the reading of a page from inside the interpreter's callback.
var errPDFStop = errors.New("stop")

func pdfText(data []byte) (text string, err error) {
	defer func() {
		// The library reports a malformed file by panicking.
		if recover() != nil {
			text, err = "", ErrDamaged
		}
	}()
	data = normalizePDF(data)
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		if errors.Is(err, pdf.ErrInvalidPassword) || strings.Contains(err.Error(), "ncrypt") {
			return "", ErrProtected
		}
		return "", ErrDamaged
	}
	w := &pdfWalker{deadline: time.Now().Add(pdfTimeLimit), fonts: map[string]*pdfFont{}}
	for i := 1; i <= r.NumPage() && !w.done(); i++ {
		w.page(r, i)
	}
	text = w.out.String()
	if !readable(text) {
		return "", ErrNoText
	}
	// Single characters a font has no letter for. The kept text is read again as
	// a text file when its question is asked again, and must not look like a
	// program then.
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text), nil
}

// normalizePDF makes files readable that every viewer opens and the library
// refuses: bytes before the header or after the last %%EOF, and version 2.0.
func normalizePDF(data []byte) []byte {
	if i := bytes.Index(data[:min(len(data), 1024)], []byte("%PDF-")); i > 0 {
		data = data[i:]
	}
	if i := bytes.LastIndex(data, []byte("%%EOF")); i >= 0 {
		data = data[:i+len("%%EOF")]
	}
	const header = "%PDF-1.7\n"
	if len(data) < len(header) {
		return data
	}
	out := append([]byte(nil), data...)
	copy(out, header)
	return out
}

// pdfWalker follows the text operators of the pages. A PDF holds glyphs at
// positions, not words: a space or a new line exists only as a gap between two
// of them, so the walker keeps track of where the last text ended.
type pdfWalker struct {
	out      strings.Builder
	deadline time.Time
	fonts    map[string]*pdfFont

	// Where the last text ended, in page coordinates.
	have       bool
	endX, endY float64
}

func (w *pdfWalker) done() bool { return w.out.Len() >= maxText || time.Now().After(w.deadline) }

func (w *pdfWalker) page(r *pdf.Reader, n int) {
	// One broken page does not take the others with it.
	defer func() { _ = recover() }()
	p := r.Page(n)
	if p.V.IsNull() || p.V.Key("Contents").IsNull() {
		return
	}
	if w.out.Len() > 0 {
		w.out.WriteString("\n\n")
	}
	w.have = false
	w.stream(p.V.Key("Contents"), p.Resources(), pdfIdentity, 0)
}

type pdfMatrix [6]float64

var pdfIdentity = pdfMatrix{1, 0, 0, 1, 0, 0}

// mul returns m applied before n.
func (m pdfMatrix) mul(n pdfMatrix) pdfMatrix {
	return pdfMatrix{
		m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

type pdfState struct {
	ctm            pdfMatrix
	font           *pdfFont
	size           float64
	charSp, wordSp float64
	scale          float64
	leading, rise  float64
}

// stream walks one content stream: a page, or a form drawn by a page.
func (w *pdfWalker) stream(content, resources pdf.Value, ctm pdfMatrix, depth int) {
	g := pdfState{ctm: ctm, scale: 1}
	var saved []pdfState
	tm, line := pdfIdentity, pdfIdentity
	ops := 0

	num := func(args []pdf.Value, i int) float64 {
		if i < len(args) {
			return args[i].Float64()
		}
		return 0
	}
	moveLine := func(x, y float64) {
		line = pdfMatrix{1, 0, 0, 1, x, y}.mul(line)
		tm = line
	}
	show := func(raw string) {
		if g.font == nil || raw == "" {
			return
		}
		w.place(tm.mul(g.ctm), g.size, g.rise)
		w.out.WriteString(g.font.enc.Decode(raw))
		tm = pdfMatrix{1, 0, 0, 1, g.font.advance(raw, g.size, g.charSp, g.wordSp) * g.scale, 0}.mul(tm)
		end := pdfMatrix{1, 0, 0, 1, 0, g.rise}.mul(tm).mul(g.ctm)
		w.endX, w.endY = end[4], end[5]
	}

	pdf.Interpret(content, func(stk *pdf.Stack, op string) {
		args := make([]pdf.Value, stk.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		if ops++; ops%1000 == 0 && w.done() {
			panic(errPDFStop)
		}
		switch op {
		case "q":
			if len(saved) < 1000 {
				saved = append(saved, g)
			}
		case "Q":
			if n := len(saved); n > 0 {
				g, saved = saved[n-1], saved[:n-1]
			}
		case "cm":
			if len(args) == 6 {
				g.ctm = pdfMatrix{num(args, 0), num(args, 1), num(args, 2), num(args, 3), num(args, 4), num(args, 5)}.mul(g.ctm)
			}
		case "BT":
			tm, line = pdfIdentity, pdfIdentity
		case "Tf":
			if len(args) == 2 {
				g.font = w.font(resources, args[0].Name())
				g.size = num(args, 1)
			}
		case "Tc":
			g.charSp = num(args, 0)
		case "Tw":
			g.wordSp = num(args, 0)
		case "Tz":
			g.scale = num(args, 0) / 100
		case "TL":
			g.leading = num(args, 0)
		case "Ts":
			g.rise = num(args, 0)
		case "Td":
			moveLine(num(args, 0), num(args, 1))
		case "TD":
			g.leading = -num(args, 1)
			moveLine(num(args, 0), num(args, 1))
		case "Tm":
			if len(args) == 6 {
				line = pdfMatrix{num(args, 0), num(args, 1), num(args, 2), num(args, 3), num(args, 4), num(args, 5)}
				tm = line
			}
		case "T*":
			moveLine(0, -g.leading)
		case "Tj":
			if len(args) == 1 {
				show(args[0].RawString())
			}
		case "'":
			moveLine(0, -g.leading)
			if len(args) == 1 {
				show(args[0].RawString())
			}
		case "\"":
			g.wordSp, g.charSp = num(args, 0), num(args, 1)
			moveLine(0, -g.leading)
			if len(args) == 3 {
				show(args[2].RawString())
			}
		case "TJ":
			if len(args) != 1 {
				return
			}
			for i := 0; i < args[0].Len(); i++ {
				if x := args[0].Index(i); x.Kind() == pdf.String {
					show(x.RawString())
				} else {
					tm = pdfMatrix{1, 0, 0, 1, -x.Float64() / 1000 * g.size * g.scale, 0}.mul(tm)
				}
			}
		case "Do":
			if len(args) != 1 || depth >= 4 {
				return
			}
			form := resources.Key("XObject").Key(args[0].Name())
			if form.Key("Subtype").Name() != "Form" {
				return
			}
			m := pdfIdentity
			if mv := form.Key("Matrix"); mv.Len() == 6 {
				for i := range m {
					m[i] = mv.Index(i).Float64()
				}
			}
			res := form.Key("Resources")
			if res.IsNull() {
				res = resources
			}
			w.stream(form, res, m.mul(g.ctm), depth+1)
		}
	})
}

// place writes the space or the line break between the last text and the text
// that starts at m.
func (w *pdfWalker) place(m pdfMatrix, size, rise float64) {
	start := pdfMatrix{1, 0, 0, 1, 0, rise}.mul(m)
	x, y := start[4], start[5]
	if !w.have {
		w.have = true
		return
	}
	// Measured along the direction of writing, so that rotated text works too.
	length := math.Hypot(m[0], m[1])
	if length == 0 {
		return
	}
	ux, uy := m[0]/length, m[1]/length
	dx, dy := x-w.endX, y-w.endY
	along := dx*ux + dy*uy
	across := math.Abs(dy*ux - dx*uy)
	em := math.Abs(size) * math.Hypot(m[2], m[3])
	switch {
	case across > 2.2*em:
		w.out.WriteString("\n\n")
	case across > 0.6*em:
		w.out.WriteByte('\n')
	case along > 0.17*em || along < -em:
		w.out.WriteByte(' ')
	}
}

type pdfFont struct {
	enc    pdf.TextEncoding
	wide   bool // two bytes per character
	widths map[int]float64
	other  float64 // width of every character that is not in widths
}

func (w *pdfWalker) font(resources pdf.Value, name string) *pdfFont {
	v := resources.Key("Font").Key(name)
	if v.IsNull() {
		return nil
	}
	// An embedded subset ("ABCDEF+Calibri") is one font wherever it appears;
	// reading its tables once per page takes minutes for a long document.
	key := ""
	if base := v.Key("BaseFont").Name(); strings.Contains(base, "+") {
		key = base + "/" + v.Key("Subtype").Name() + "/" + name
		if f, ok := w.fonts[key]; ok {
			return f
		}
	}
	pf := pdf.Font{V: v}
	f := &pdfFont{enc: pf.Encoder(), widths: map[int]float64{}, other: 500}
	if v.Key("Subtype").Name() == "Type0" {
		f.wide = true
		f.other = 1000
		child := v.Key("DescendantFonts").Index(0)
		if dw := child.Key("DW"); !dw.IsNull() {
			f.other = dw.Float64()
		}
		// [first [w w w] first last w ...]
		list := child.Key("W")
		for i := 0; i+1 < list.Len() && !w.done(); {
			first := int(list.Index(i).Int64())
			if second := list.Index(i + 1); second.Kind() == pdf.Array {
				for j := 0; j < second.Len(); j++ {
					f.widths[first+j] = second.Index(j).Float64()
				}
				i += 2
				continue
			}
			last := min(int(list.Index(i+1).Int64()), 0xffff)
			for c := first; c >= 0 && c <= last; c++ {
				f.widths[c] = list.Index(i + 2).Float64()
			}
			i += 3
		}
	} else {
		first := pf.FirstChar()
		for i, width := range pf.Widths() {
			f.widths[first+i] = width
		}
	}
	if key != "" {
		w.fonts[key] = f
	}
	return f
}

// advance is how far raw moves the pen, before horizontal scaling.
func (f *pdfFont) advance(raw string, size, charSp, wordSp float64) float64 {
	total := 0.0
	step := 1
	if f.wide {
		step = 2
	}
	for i := 0; i+step <= len(raw); i += step {
		code := int(raw[i])
		if f.wide {
			code = code<<8 | int(raw[i+1])
		}
		width, ok := f.widths[code]
		if !ok {
			width = f.other
		}
		total += width/1000*size + charSp
		if !f.wide && code == ' ' {
			total += wordSp
		}
	}
	return total
}
