// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"strings"

	"golang.org/x/net/html"
)

// maxLinkChars: longer addresses are tracking links that say nothing.
const maxLinkChars = 300

// TextFromHTML turns a mail's HTML into readable text: no styles and scripts,
// one line per block, web links as "text (address)".
func TextFromHTML(source string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(source))
	skip := ""         // the element whose content is left out
	var links []string // addresses of the open <a> elements
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return tidyLines(b.String()) // the end, or HTML nobody can read on
		}
		tok := z.Token()
		if skip != "" {
			if kind == html.EndTagToken && tok.Data == skip {
				skip = ""
			}
			continue
		}
		switch kind {
		case html.TextToken:
			// A line break in the source is a space, not a new line.
			b.WriteString(strings.Map(func(r rune) rune {
				if r == '\n' || r == '\r' || r == '\t' {
					return ' '
				}
				return r
			}, tok.Data))
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			switch tok.Data {
			case "style", "script", "title": // not "head": its end tag is optional
				if kind == html.StartTagToken {
					skip = tok.Data
				}
			case "td", "th":
				b.WriteByte(' ')
			case "br", "p", "div", "tr", "li", "ul", "ol", "table", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "hr":
				b.WriteByte('\n')
			case "a":
				if kind == html.StartTagToken {
					links = append(links, linkAddress(tok))
				} else if kind == html.EndTagToken && len(links) > 0 {
					if address := links[len(links)-1]; address != "" {
						b.WriteString(" (" + address + ")")
					}
					links = links[:len(links)-1]
				}
			}
		}
	}
}

func linkAddress(tok html.Token) string {
	for _, a := range tok.Attr {
		if a.Key == "href" && len(a.Val) <= maxLinkChars && (strings.HasPrefix(a.Val, "https://") || strings.HasPrefix(a.Val, "http://")) {
			return a.Val
		}
	}
	return ""
}

// tidyLines collapses spaces and drops empty lines.
func tidyLines(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line = collapseSpaces(line); line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
