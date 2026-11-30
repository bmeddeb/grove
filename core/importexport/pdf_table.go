package importexport

import (
	"math"
	"strconv"

	"github.com/bmeddeb/grove/core/document"
)

type pdfTableCell struct {
	header bool
	lines  []pdfLine
}

func (p *pdfRenderer) table(table *document.Node, x float64) {
	if len(table.Content) == 0 || table.Content[0] == nil || len(table.Content[0].Content) == 0 {
		return
	}
	colWidth := (p.right - x) / float64(len(table.Content[0].Content))
	padding := min(4*p.scale, colWidth/8)
	size := min(9*p.scale, (colWidth-2*padding)/2)
	lineHeight := size * 1.35
	maxLines := max(1, int(math.Floor((p.bottom-p.top-2*padding)/lineHeight)))

	for _, row := range table.Content {
		if row == nil || p.err != nil {
			continue
		}
		cells := make([]pdfTableCell, 0, len(row.Content))
		count := 1
		for _, cell := range row.Content {
			if cell == nil {
				cells = append(cells, pdfTableCell{})
				continue
			}
			header := cell.Type == document.TypeTableHeader
			lines := p.wrap(pdfCellSpans(cell.Content, header, ""), size, colWidth-2*padding)
			count = max(count, len(lines))
			cells = append(cells, pdfTableCell{header, lines})
		}

		// Keep normal rows together. Oversized rows use the remaining space
		// on this page before continuing at the next line on a fresh page.
		if count <= maxLines {
			p.reserve(2*padding + float64(count)*lineHeight)
		}
		for start := 0; start < count; {
			available := int(math.Floor((p.bottom - p.y - 2*padding + 0.000001) / lineHeight))
			if available < 1 {
				p.addPage()
				available = maxLines
			}
			stop := min(start+available, count)
			height := 2*padding + float64(stop-start)*lineHeight
			for col, cell := range cells {
				left := x + float64(col)*colWidth
				p.pdf.SetStrokeColor(170, 182, 171)
				p.pdf.SetLineWidth(.5 * p.scale)
				style := "D"
				if cell.header {
					p.pdf.SetFillColor(234, 241, 234)
					style = "DF"
				}
				p.pdf.RectFromUpperLeftWithStyle(left, p.y, colWidth, height, style)
				for i := start; i < stop && i < len(cell.lines); i++ {
					y := p.y + padding + float64(i-start)*lineHeight
					p.drawLine(cell.lines[i], left+padding, y, size, lineHeight)
				}
			}
			p.y += height
			start = stop
		}
	}
	p.y += 5 * p.scale
}

func pdfCellSpans(blocks []*document.Node, bold bool, indent string) []pdfSpan {
	var spans []pdfSpan
	for _, block := range blocks {
		if block == nil {
			continue
		}
		if len(spans) > 0 {
			spans = append(spans, pdfSpan{text: "\n"})
		}
		if document.IsList(block.Type) {
			start, _ := orderedListStart(block)
			for i, item := range block.Content {
				if i != 0 {
					spans = append(spans, pdfSpan{text: "\n"})
				}
				marker := "• "
				if block.Type == document.TypeOrderedList {
					marker = strconv.Itoa(start+i) + ". "
				}
				spans = append(spans, pdfSpan{text: indent + marker})
				spans = append(spans, pdfCellSpans(item.Content, bold, indent+"  ")...)
			}
			continue
		}
		spans = append(spans, pdfSpans(block, bold || block.Type == document.TypeHeading)...)
	}
	return spans
}
