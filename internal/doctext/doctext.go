// Package doctext turns an attached document into the text a model can read.
//
// Text, code, CSV, JSON and Markdown are taken as they are, a Word document
// (.docx) and a PDF are read for their text. Anything else is refused with an
// error that says so: the raw bytes of a file mean nothing to a model.
package doctext

import (
	"bytes"
	"errors"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

var (
	// ErrUnsupported is a file that is neither text nor a kind this package reads.
	ErrUnsupported = errors.New("doctext: not a readable document")
	// ErrNoText is a document that holds no text, usually a scanned PDF.
	ErrNoText = errors.New("doctext: no text in the document")
	// ErrProtected is a document that needs a password.
	ErrProtected = errors.New("doctext: the document is protected")
	// ErrDamaged is a document that could not be read to its end.
	ErrDamaged = errors.New("doctext: the document cannot be read")
)

// maxText bounds what is taken out of one document: far more than any model
// reads at once, and small enough for a small machine.
const maxText = 8 << 20

// Extract returns the text of a document.
func Extract(data []byte) (string, error) {
	var (
		text string
		err  error
	)
	switch {
	case isPDF(data):
		text, err = pdfText(data)
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		text, err = docxText(data)
	default:
		text, err = plainText(data)
	}
	if err != nil {
		return "", err
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return "", ErrNoText
	}
	return text, nil
}

// Cut shortens s to at most maxBytes without cutting inside a character, at the
// end of a line when there is one near. percent is how much of s is left; 100
// means that nothing was cut.
func Cut(s string, maxBytes int) (cut string, percent int) {
	if len(s) <= maxBytes {
		return s, 100
	}
	if maxBytes < 0 {
		maxBytes = 0
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	if nl := strings.LastIndexByte(s[:end], '\n'); nl > end*9/10 {
		end = nl
	}
	percent = end * 100 / len(s)
	if percent < 1 {
		percent = 1
	}
	return s[:end], percent
}

func plainText(data []byte) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte("\xEF\xBB\xBF")):
		data = data[3:]
	case bytes.HasPrefix(data, []byte("\xFF\xFE")):
		return utf16Text(data[2:], false)
	case bytes.HasPrefix(data, []byte("\xFE\xFF")):
		return utf16Text(data[2:], true)
	}
	if looksBinary(data) {
		return "", ErrUnsupported
	}
	if utf8.Valid(data) {
		return string(data), nil
	}
	// Excel and older Windows programs save Turkish and western text in a
	// one-byte code page (1254 differs from 1252 only in the Turkish letters).
	high := 0
	for _, b := range data {
		if b >= 0x80 {
			high++
		}
	}
	if high*3 > len(data) {
		return "", ErrUnsupported
	}
	out, err := charmap.Windows1254.NewDecoder().Bytes(data)
	if err != nil || bytes.ContainsRune(out, utf8.RuneError) {
		return "", ErrUnsupported
	}
	return string(out), nil
}

// looksBinary reports bytes that no text has: NUL, or more than a few control
// characters (a log may hold colour codes).
func looksBinary(data []byte) bool {
	control := 0
	for _, b := range data {
		switch {
		case b == 0:
			return true
		case b < 0x20 && b != '\n' && b != '\r' && b != '\t' && b != '\f' && b != 0x1b:
			control++
		}
	}
	return control > 3 && control*100 > len(data)
}

func utf16Text(data []byte, bigEndian bool) (string, error) {
	units := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if bigEndian {
			units = append(units, uint16(data[i])<<8|uint16(data[i+1]))
		} else {
			units = append(units, uint16(data[i+1])<<8|uint16(data[i]))
		}
	}
	text := string(utf16.Decode(units))
	if strings.ContainsRune(text, 0) {
		return "", ErrUnsupported
	}
	return text, nil
}

// readable reports whether text extracted from a PDF is language and not the
// bytes of a font without a character table.
func readable(text string) bool {
	total, bad := 0, 0
	for _, r := range text {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Co, r) {
			bad++
		}
	}
	return total > 0 && bad*3 < total
}
