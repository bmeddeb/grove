// Package importexport converts Grove documents to/from HTML, plain text, and a
// native OOXML (DOCX) subset. Import is sanitized via a strict allowlist; export
// emits only supported features. See docs/architecture/IMPORT_EXPORT.md for the
// fidelity boundaries.
package importexport

import (
	"crypto/rand"
	"encoding/hex"
	stdhtml "html"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/bmeddeb/grove/core/document"
)

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var hardBreakHTML = strings.NewReplacer("\r\n", "<br>", "\r", "<br>", "\n", "<br>")

// ---- export ----

func ExportHTML(e *document.Envelope) string {
	var b strings.Builder
	for _, block := range e.Content.Content {
		writeBlockHTML(&b, block)
	}
	if setup := e.PageSetup; setup != nil && document.ValidatePageSetup(setup) == nil {
		return exportHTMLPage(b.String(), setup)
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
	case document.TypeImage:
		if alt, _ := n.Attrs["alt"].(string); alt != "" {
			b.WriteString("<p>")
			b.WriteString(hardBreakHTML.Replace(stdhtml.EscapeString(alt)))
			b.WriteString("</p>")
		}
	case document.TypeTable:
		b.WriteString("<table><tbody>")
		for _, row := range n.Content {
			b.WriteString("<tr>")
			for _, cell := range row.Content {
				tag := "td"
				if cell.Type == document.TypeTableHeader {
					tag = "th"
				}
				b.WriteString("<" + tag + ">")
				for _, block := range cell.Content {
					writeBlockHTML(b, block)
				}
				b.WriteString("</" + tag + ">")
			}
			b.WriteString("</tr>")
		}
		b.WriteString("</tbody></table>")
	case document.TypeBulletList, document.TypeOrderedList:
		tag := "ul"
		if n.Type == document.TypeOrderedList {
			tag = "ol"
		}
		b.WriteString("<" + tag)
		if n.Type == document.TypeOrderedList {
			if start, explicit := orderedListStart(n); explicit {
				b.WriteString(` start="` + strconv.Itoa(start) + `"`)
			}
		}
		b.WriteString(">")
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
		s := hardBreakHTML.Replace(stdhtml.EscapeString(t.Text))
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
				if document.ValidLinkHref(href) {
					s = `<a href="` + stdhtml.EscapeString(href) + `">` + s + "</a>"
				}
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

// orderedListStart supports both Go-created and JSON-decoded snapshot attributes.
func orderedListStart(n *document.Node) (int, bool) {
	switch start := n.Attrs["start"].(type) {
	case int:
		if start >= 0 {
			return start, true
		}
	case float64:
		// Guard the conversion at the upper limit since float64 rounds MaxInt
		// up on 64-bit platforms.
		if start >= 0 && start < float64(uint(1)<<(strconv.IntSize-1)) {
			if i := int(start); float64(i) == start {
				return i, true
			}
		}
	}
	return 1, false
}

func ExportText(e *document.Envelope) string {
	var lines []string
	if setup := e.PageSetup; setup != nil && setup.Header != "" {
		lines = append(lines, setup.Header)
	}
	var walk func(n *document.Node, prefix string)
	walk = func(n *document.Node, prefix string) {
		switch n.Type {
		case document.TypeParagraph, document.TypeHeading:
			lines = append(lines, prefix+blockText(n))
		case document.TypeImage:
			if alt, _ := n.Attrs["alt"].(string); alt != "" {
				lines = append(lines, prefix+alt)
			}
		case document.TypeTable, document.TypeTableRow, document.TypeTableCell, document.TypeTableHeader:
			for _, child := range n.Content {
				walk(child, prefix)
			}
		case document.TypeBulletList:
			for _, li := range n.Content {
				for _, c := range li.Content {
					walk(c, "- ")
				}
			}
		case document.TypeOrderedList:
			start, _ := orderedListStart(n)
			i := uint64(start)
			for _, li := range n.Content {
				for _, c := range li.Content {
					walk(c, strconv.FormatUint(i, 10)+". ")
				}
				i++
			}
		}
	}
	for _, block := range e.Content.Content {
		walk(block, "")
	}
	if setup := e.PageSetup; setup != nil && setup.Footer != "" {
		lines = append(lines, setup.Footer)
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
		if n.Type == html.ElementNode {
			if n.Namespace != "" {
				return
			}
			if n.Data == "body" {
				body = n
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(doc)
	if body == nil {
		body = doc
	}
	if content, setup := readHTMLPage(body); setup != nil {
		body = content
		env.PageSetup = setup
		env.SchemaVersion = document.PageSetupSchemaVersion
	}
	env.Content.Content = htmlBlocksFrom(body, nil, true)
	for _, node := range env.Content.Content {
		if node.Type == document.TypeTable {
			env.SchemaVersion = max(env.SchemaVersion, document.TableSchemaVersion)
			break
		}
	}
	document.Normalize(env)
	return env, nil
}

var dropTags = map[string]bool{"script": true, "style": true, "iframe": true, "object": true, "embed": true, "link": true, "meta": true, "base": true, "title": true, "template": true}

func para(content []*document.Node) *document.Node {
	return &document.Node{Type: document.TypeParagraph, Attrs: map[string]any{"id": newID()}, Content: content}
}

// Text newlines in ordinary HTML collapse to spaces. Only a br should produce
// the Grove newline that the exporter renders as a hard break.
var htmlTextWhitespace = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ", "\f", " ")

func htmlBlocksFrom(parent *html.Node, marks []document.Mark, allowTables bool) []*document.Node {
	var blocks, pending []*document.Node
	flush := func() {
		for _, run := range pending {
			if strings.Trim(run.Text, " ") != "" {
				blocks = append(blocks, para(pending))
				break
			}
		}
		pending = nil
	}
	addInline := func(run *document.Node) {
		pending = append(pending, run)
	}
	addBlock := func(n *html.Node, marks []document.Mark) bool {
		switch n.Data {
		case "p":
			flush()
			blocks = append(blocks, para(inlineFrom(n, marks)))
		case "h1", "h2", "h3", "h4", "h5", "h6":
			flush()
			heading := document.NewHeading(newID(), int(n.Data[1]-'0'))
			heading.Content = inlineFrom(n, marks)
			blocks = append(blocks, heading)
		case "ul", "ol":
			flush()
			if list := htmlListFrom(n, marks); len(list.Content) > 0 {
				blocks = append(blocks, list)
			}
		case "table":
			flush()
			if allowTables {
				if table := htmlTableFrom(n, marks); table != nil {
					blocks = append(blocks, table)
					return true
				}
			}
			blocks = append(blocks, htmlBlocksFrom(n, marks, false)...)
		case "address", "article", "aside", "blockquote", "div", "figcaption",
			"figure", "footer", "header", "main", "nav", "section",
			"caption", "thead", "tbody", "tfoot", "tr", "td", "th":
			flush()
			children := htmlBlocksFrom(n, marks, allowTables)
			if n.Data == "div" && len(children) == 0 {
				children = []*document.Node{para(nil)}
			}
			blocks = append(blocks, children...)
		default:
			return false
		}
		return true
	}
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		walkHTML(child, marks, addInline, addBlock)
	}
	flush()
	return blocks
}

func htmlListFrom(n *html.Node, marks []document.Mark) *document.Node {
	list := &document.Node{Type: document.TypeBulletList}
	if n.Data == "ol" {
		list.Type = document.TypeOrderedList
		// Keep starts that survive Grove's JavaScript-compatible canonical JSON.
		const maxSafeStart = 1<<53 - 1
		if start, err := strconv.Atoi(strings.TrimSpace(attr(n, "start"))); err == nil && start >= 0 && int64(start) <= maxSafeStart {
			list.Attrs = map[string]any{"start": start}
		}
	}
	for item := n.FirstChild; item != nil; item = item.NextSibling {
		if item.Type != html.ElementNode || item.Namespace != "" || item.Data != "li" {
			continue
		}
		blocks := htmlBlocksFrom(item, marks, false)
		if len(blocks) == 0 {
			blocks = []*document.Node{para(nil)}
		}
		list.Content = append(list.Content, &document.Node{Type: document.TypeListItem, Content: blocks})
	}
	return list
}

// Import one rectangular grid from parsed HTML. A nil result lets the caller
// preserve unsupported table content as ordinary document blocks.
func htmlTableFrom(n *html.Node, marks []document.Mark) *document.Node {
	rows := htmlTableCells(n)
	if len(rows) == 0 {
		return nil
	}
	table := &document.Node{Type: document.TypeTable, Attrs: map[string]any{"id": newID()}}
	for _, cells := range rows {
		row := &document.Node{Type: document.TypeTableRow}
		for _, cell := range cells {
			kind := document.TypeTableCell
			if cell.Data == "th" {
				kind = document.TypeTableHeader
			}
			blocks := htmlBlocksFrom(cell, marks, false)
			if len(blocks) == 0 {
				blocks = []*document.Node{para(nil)}
			}
			row.Content = append(row.Content, &document.Node{Type: kind, Content: blocks})
		}
		table.Content = append(table.Content, row)
	}
	return table
}

// Check the entire shape before allocating Grove blocks and copying cell text.
func htmlTableCells(table *html.Node) [][]*html.Node {
	var rows [][]*html.Node
	addRow := func(row *html.Node) bool {
		if row.Type != html.ElementNode || row.Data != "tr" || len(rows) == document.MaxTableRows {
			return false
		}
		var cells []*html.Node
		for cell := row.FirstChild; cell != nil; cell = cell.NextSibling {
			if skipTableNode(cell) {
				continue
			}
			if !isUnspannedCell(cell) || len(cells) == document.MaxTableCols {
				return false
			}
			cells = append(cells, cell)
		}
		if len(cells) == 0 || (len(rows) > 0 && len(cells) != len(rows[0])) {
			return false
		}
		rows = append(rows, cells)
		return true
	}
	for child := table.FirstChild; child != nil; child = child.NextSibling {
		if skipTableNode(child) {
			continue
		}
		if child.Type != html.ElementNode {
			return nil
		}
		switch child.Data {
		case "colgroup":
			continue
		case "thead", "tbody", "tfoot":
			for row := child.FirstChild; row != nil; row = row.NextSibling {
				if !skipTableNode(row) && !addRow(row) {
					return nil
				}
			}
		default:
			if !addRow(child) {
				return nil
			}
		}
	}
	return rows
}

func skipTableNode(n *html.Node) bool {
	switch n.Type {
	case html.ElementNode:
		return n.Namespace != "" || dropTags[n.Data]
	case html.TextNode:
		return strings.TrimSpace(n.Data) == ""
	default:
		return true
	}
}

func isUnspannedCell(n *html.Node) bool {
	if n.Type != html.ElementNode || (n.Data != "td" && n.Data != "th") {
		return false
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && (a.Key == "rowspan" || a.Key == "colspan") {
			if value, err := strconv.Atoi(strings.TrimSpace(a.Val)); err != nil || value != 1 {
				return false
			}
		}
	}
	return true
}

func inlineFrom(n *html.Node, marks []document.Mark) []*document.Node {
	var out []*document.Node
	addInline := func(run *document.Node) {
		out = append(out, run)
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		walkHTML(child, marks, addInline, nil)
	}
	return out
}

// walkHTML strips unsupported elements while walking their content, except for
// dropped subtrees. In a block container, addBlock consumes supported blocks and
// flushes preceding inline content before appending them.
func walkHTML(n *html.Node, marks []document.Mark, addInline func(*document.Node), addBlock func(*html.Node, []document.Mark) bool) {
	if n.Type == html.TextNode {
		if n.Data != "" {
			addInline(document.NewText(htmlTextWhitespace.Replace(n.Data), marks...))
		}
		return
	}
	if n.Type != html.ElementNode || n.Namespace != "" || dropTags[n.Data] {
		return
	}
	if n.Data == "br" {
		addInline(document.NewText("\n", marks...))
		return
	}
	if addBlock != nil && addBlock(n, marks) {
		return
	}
	var mark document.Mark
	switch n.Data {
	case "strong", "b":
		mark.Type = document.MarkBold
	case "em", "i":
		mark.Type = document.MarkItalic
	case "code":
		mark.Type = document.MarkCode
	case "a":
		if href := attr(n, "href"); document.ValidLinkHref(href) {
			mark = document.Mark{Type: document.MarkLink, Attrs: map[string]any{"href": href}}
		}
	}
	if mark.Type != "" {
		marks = append(append([]document.Mark(nil), marks...), mark)
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		walkHTML(child, marks, addInline, addBlock)
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val
		}
	}
	return ""
}
