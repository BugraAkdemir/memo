package doctext

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

// maxDocumentXML bounds the unpacked size of a Word document's text part, so a
// small file cannot unpack into all of the memory.
const maxDocumentXML = 64 << 20

func docxText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrDamaged
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", ErrDamaged
		}
		defer rc.Close()
		return documentXMLText(io.LimitReader(rc, maxDocumentXML))
	}
	// Some other zip: a spreadsheet, a presentation, an archive.
	return "", ErrUnsupported
}

// documentXMLText reads the runs of a Word document. A paragraph is a line, a
// table row is a line with its cells separated by " | ". Text that was deleted
// under change tracking (w:delText) and field codes (w:instrText) are not text
// of the document.
func documentXMLText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	var out strings.Builder
	var path []string
	cells := 0 // depth of nested table cells
	inText := false
	for out.Len() < maxText {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if out.Len() > 0 {
				break
			}
			return "", ErrDamaged
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if name == "Fallback" { // the same content again, for older programs
				if err := dec.Skip(); err != nil {
					return "", ErrDamaged
				}
				continue
			}
			parent := ""
			if len(path) > 0 {
				parent = path[len(path)-1]
			}
			path = append(path, name)
			switch name {
			case "t":
				inText = parent == "r"
			case "tab":
				if parent == "r" { // elsewhere it defines a tab stop
					out.WriteByte('\t')
				}
			case "br", "cr":
				if parent == "r" {
					out.WriteByte('\n')
				}
			case "tc":
				cells++
			}
		case xml.EndElement:
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				if cells > 0 {
					out.WriteByte(' ')
				} else {
					out.WriteByte('\n')
				}
			case "tc":
				cells--
				out.WriteString("| ")
			case "tr":
				if cells == 0 {
					out.WriteByte('\n')
				}
			}
		case xml.CharData:
			if inText {
				out.Write(t)
			}
		}
	}
	return out.String(), nil
}
