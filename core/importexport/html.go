// Package importexport converts Grove documents to/from HTML, plain text, and a
// native OOXML (DOCX) subset. Import is sanitized via a strict allowlist; export
// emits only supported features. See docs/architecture/IMPORT_EXPORT.md for the
// fidelity boundaries.
package importexport

import (
	"crypto/rand"
	"encoding/hex"
	stdhtml "html"
	"strings"

	"golang.org/x/net/html"

	"github.com/bmeddeb/grove/core/document"
)

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func safeHref(href string) bool {
	l := strings.ToLower(href)
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "mailto:")
}

// ---- export ----

func ExportHTML(e *document.Envelope) string {
	var b strings.Builder
	for _, block := range e.Content.Content {
		writeBlockHTML(&b, block)
	}
	return b.String()
}

func writeBlockHTML(b *strings.Builder, n *document.Node) {
	switch n.Type {
	case document.TypeParagraph:
		b.WriteString("<p>")
		writeInlineHTML(b, n)
		b.WriteString("</p>")
	case document.TypeHeading:
		tag := "h" + itoa(n.Level())
		b.WriteString("<" + tag + ">")
		writeInlineHTML(b, n)
		b.WriteString("</" + tag + ">")
	case document.TypeBulletList, document.TypeOrderedList:
		tag := "ul"
		if n.Type == document.TypeOrderedList {
			tag = "ol"
		}
		b.WriteString("<" + tag + ">")
		for _, li := range n.Content {
			b.WriteString("<li>")
			for _, c := range li.Content {
				writeBlockHTML(b, c)
			}
			b.WriteString("</li>")
		}
		b.WriteString("</" + tag + ">")
	}
}

func writeInlineHTML(b *strings.Builder, n *document.Node) {
	for _, t := range n.Content {
		if t.Type != document.TypeText {
			continue
		}
		s := stdhtml.EscapeString(t.Text)
		for _, m := range t.Marks {
			switch m.Type {
			case document.MarkBold:
				s = "<strong>" + s + "</strong>"
			case document.MarkItalic:
				s = "<em>" + s + "</em>"
			case document.MarkCode:
				s = "<code>" + s + "</code>"
			case document.MarkLink:
				href, _ := m.Attrs["href"].(string)
				s = `<a href="` + stdhtml.EscapeString(href) + `">` + s + "</a>"
			}
		}
		b.WriteString(s)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for i > 0 {
		d = append([]byte{byte('0' + i%10)}, d...)
		i /= 10
	}
	return string(d)
}

func ExportText(e *document.Envelope) string {
	var lines []string
	var walk func(n *document.Node, prefix string)
	walk = func(n *document.Node, prefix string) {
		switch n.Type {
		case document.TypeParagraph, document.TypeHeading:
			lines = append(lines, prefix+blockText(n))
		case document.TypeBulletList:
			for _, li := range n.Content {
				for _, c := range li.Content {
					walk(c, "- ")
				}
			}
		case document.TypeOrderedList:
			i := 1
			for _, li := range n.Content {
				for _, c := range li.Content {
					walk(c, itoa(i)+". ")
				}
				i++
			}
		}
	}
	for _, block := range e.Content.Content {
		walk(block, "")
	}
	return strings.Join(lines, "\n")
}

func blockText(n *document.Node) string {
	var b strings.Builder
	for _, t := range n.Content {
		if t.Type == document.TypeText {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// ---- import (sanitized) ----

func ImportHTML(src string) (*document.Envelope, error) {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return nil, err
	}
	env := document.NewEnvelope()
	var body *html.Node
	var find func(*html.Node)
	find = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "body" {
			body = n
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(doc)
	if body == nil {
		body = doc
	}
	var blocks []*document.Node
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		blockFrom(c, &blocks)
	}
	env.Content.Content = blocks
	document.Normalize(env)
	return env, nil
}

var dropTags = map[string]bool{"script": true, "style": true, "iframe": true, "object": true, "embed": true, "link": true, "meta": true, "template": true}

func blockFrom(n *html.Node, out *[]*document.Node) {
	if n.Type == html.TextNode {
		if strings.TrimSpace(n.Data) != "" {
			*out = append(*out, para([]*document.Node{{Type: document.TypeText, Text: n.Data}}))
		}
		return
	}
	if n.Type != html.ElementNode || dropTags[n.Data] {
		return
	}
	switch n.Data {
	case "ul", "ol":
		listType := document.TypeBulletList
		if n.Data == "ol" {
			listType = document.TypeOrderedList
		}
		var items []*document.Node
		for li := n.FirstChild; li != nil; li = li.NextSibling {
			if li.Type != html.ElementNode || li.Data != "li" {
				continue
			}
			var blocks []*document.Node
			for c := li.FirstChild; c != nil; c = c.NextSibling {
				blockFrom(c, &blocks)
			}
			if len(blocks) == 0 {
				blocks = []*document.Node{para(inlineFrom(li, nil))}
			}
			items = append(items, &document.Node{Type: document.TypeListItem, Content: blocks})
		}
		if len(items) > 0 {
			*out = append(*out, &document.Node{Type: listType, Content: items})
		}
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.Data[1] - '0')
		*out = append(*out, &document.Node{Type: document.TypeHeading, Attrs: map[string]any{"id": newID(), "level": level}, Content: inlineFrom(n, nil)})
	case "p", "div":
		if hasBlockChild(n) {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				blockFrom(c, out)
			}
		} else {
			*out = append(*out, para(inlineFrom(n, nil)))
		}
	default:
		if in := inlineFrom(n, nil); len(in) > 0 {
			*out = append(*out, para(in))
		}
	}
}

func hasBlockChild(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			switch c.Data {
			case "p", "div", "ul", "ol", "h1", "h2", "h3", "h4", "h5", "h6":
				return true
			}
		}
	}
	return false
}

func para(content []*document.Node) *document.Node {
	return &document.Node{Type: document.TypeParagraph, Attrs: map[string]any{"id": newID()}, Content: content}
}

func inlineFrom(n *html.Node, marks []document.Mark) []*document.Node {
	var out []*document.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			if c.Data != "" {
				out = append(out, &document.Node{Type: document.TypeText, Text: c.Data, Marks: marks})
			}
			continue
		}
		if c.Type != html.ElementNode || dropTags[c.Data] {
			continue
		}
		next := marks
		switch c.Data {
		case "br":
			out = append(out, &document.Node{Type: document.TypeText, Text: "\n", Marks: marks})
			continue
		case "strong", "b":
			next = append(append([]document.Mark{}, marks...), document.Mark{Type: document.MarkBold})
		case "em", "i":
			next = append(append([]document.Mark{}, marks...), document.Mark{Type: document.MarkItalic})
		case "code":
			next = append(append([]document.Mark{}, marks...), document.Mark{Type: document.MarkCode})
		case "a":
			href := attr(c, "href")
			if safeHref(href) {
				next = append(append([]document.Mark{}, marks...), document.Mark{Type: document.MarkLink, Attrs: map[string]any{"href": href}})
			}
		}
		out = append(out, inlineFrom(c, next)...)
	}
	return out
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}