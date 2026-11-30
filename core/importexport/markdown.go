package importexport

import (
	"strconv"
	"strings"

	"github.com/bmeddeb/grove/core/document"
)

// ExportMarkdown renders the supported document subset as GitHub-flavored
// Markdown. Like ExportText it is an export-only convenience (not a round-trip
// format): headings, paragraphs, bold/italic/code/link marks, nested bullet and
// ordered lists, rectangular pipe tables, and image alt text are emitted;
// unsupported features flatten to their readable text. Links respect the same
// URL allowlist as HTML export. See docs/architecture/IMPORT_EXPORT.md.
func ExportMarkdown(e *document.Envelope) string {
	var parts []string
	if setup := e.PageSetup; setup != nil && setup.Header != "" {
		parts = append(parts, markdownInlineText(setup.Header))
	}
	for _, block := range e.Content.Content {
		if s := markdownBlock(block, ""); s != "" {
			parts = append(parts, s)
		}
	}
	if setup := e.PageSetup; setup != nil && setup.Footer != "" {
		parts = append(parts, markdownInlineText(setup.Footer))
	}
	return strings.Join(parts, "\n\n")
}

// markdownEscape neutralizes inline characters that would otherwise be parsed as
// Markdown markup. Backslash is escaped first so the inserts are not re-escaped.
var markdownEscape = strings.NewReplacer(
	"\\", "\\\\",
	"`", "\\`",
	"*", "\\*",
	"_", "\\_",
	"[", "\\[",
	"]", "\\]",
	"|", "\\|",
)

// markdownHardBreak renders a Grove newline as a Markdown hard break (two
// trailing spaces before the newline).
var markdownHardBreak = strings.NewReplacer("\n", "  \n")

func markdownInlineText(s string) string {
	return markdownHardBreak.Replace(markdownEscape.Replace(s))
}

func markdownBlock(n *document.Node, indent string) string {
	switch n.Type {
	case document.TypeParagraph:
		return markdownIndentLines(markdownInline(n), indent)
	case document.TypeHeading:
		level := n.Level()
		if level < 1 {
			level = 1
		}
		if level > 6 {
			level = 6
		}
		return markdownIndentLines(strings.Repeat("#", level)+" "+markdownInline(n), indent)
	case document.TypeImage:
		if alt, _ := n.Attrs["alt"].(string); alt != "" {
			return markdownIndentLines(markdownInlineText(alt), indent)
		}
		return ""
	case document.TypeTable:
		return markdownTable(n, indent)
	case document.TypeBulletList, document.TypeOrderedList:
		return markdownList(n, indent)
	}
	return ""
}

func markdownIndentLines(s, indent string) string {
	if indent == "" || s == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = indent + line
	}
	return strings.Join(lines, "\n")
}

// markdownInline renders the text runs of a block, applying marks. Code spans
// are literal; bold/italic/link wrap outside them in a fixed order so combined
// marks are deterministic regardless of mark slice order.
func markdownInline(n *document.Node) string {
	var b strings.Builder
	for _, t := range n.Content {
		if t.Type != document.TypeText {
			continue
		}
		b.WriteString(markdownRun(t))
	}
	return b.String()
}

func markdownRun(t *document.Node) string {
	var bold, italic, code bool
	var href string
	for _, m := range t.Marks {
		switch m.Type {
		case document.MarkBold:
			bold = true
		case document.MarkItalic:
			italic = true
		case document.MarkCode:
			code = true
		case document.MarkLink:
			if h, _ := m.Attrs["href"].(string); document.ValidLinkHref(h) {
				href = h
			}
		}
	}
	var s string
	if code {
		s = markdownCodeSpan(t.Text)
	} else {
		s = markdownInlineText(t.Text)
	}
	if bold {
		s = "**" + s + "**"
	}
	if italic {
		s = "*" + s + "*"
	}
	if href != "" {
		s = "[" + s + "](" + href + ")"
	}
	return s
}

// markdownCodeSpan chooses a backtick fence longer than any run inside the text
// and pads with spaces when needed, per CommonMark. Newlines collapse to spaces.
func markdownCodeSpan(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if longest > 0 || strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

func markdownList(n *document.Node, indent string) string {
	ordered := n.Type == document.TypeOrderedList
	start, _ := orderedListStart(n)
	var items []string
	num := start
	for _, li := range n.Content {
		marker := "- "
		if ordered {
			marker = strconv.Itoa(num) + ". "
			num++
		}
		contIndent := indent + strings.Repeat(" ", len(marker))
		var blocks []string
		for _, c := range li.Content {
			blocks = append(blocks, markdownBlock(c, contIndent))
		}
		body := strings.Join(blocks, "\n\n")
		if strings.HasPrefix(body, contIndent) {
			body = indent + marker + strings.TrimPrefix(body, contIndent)
		} else {
			body = indent + marker + body
		}
		items = append(items, body)
	}
	return strings.Join(items, "\n")
}

// markdownTable renders a rectangular grid as a GitHub-flavored pipe table. The
// first row is the header (GFM requires one); cell blocks join with <br>.
func markdownTable(n *document.Node, indent string) string {
	if len(n.Content) == 0 {
		return ""
	}
	cols := 0
	for _, row := range n.Content {
		if len(row.Content) > cols {
			cols = len(row.Content)
		}
	}
	if cols == 0 {
		return ""
	}
	var lines []string
	for i, row := range n.Content {
		cells := make([]string, cols)
		for j := 0; j < cols; j++ {
			if j < len(row.Content) {
				cells[j] = markdownCell(row.Content[j])
			}
		}
		lines = append(lines, indent+"| "+strings.Join(cells, " | ")+" |")
		if i == 0 {
			sep := make([]string, cols)
			for j := range sep {
				sep[j] = "---"
			}
			lines = append(lines, indent+"| "+strings.Join(sep, " | ")+" |")
		}
	}
	return strings.Join(lines, "\n")
}

func markdownCell(cell *document.Node) string {
	var parts []string
	for _, block := range cell.Content {
		switch block.Type {
		case document.TypeParagraph, document.TypeHeading:
			parts = append(parts, markdownInline(block))
		default:
			if txt := blockText(block); txt != "" {
				parts = append(parts, markdownEscape.Replace(txt))
			}
		}
	}
	return strings.Join(parts, "<br>")
}