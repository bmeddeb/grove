package importexport

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/gomonobolditalic"
	"golang.org/x/image/font/gofont/gomonoitalic"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/bmeddeb/grove/core/document"
)

const twipsPerPoint = 20

// PDFImageSource resolves encoded raster assets for the document being exported.
// A nil byte slice means the renderer should use the image's alt text.
type PDFImageSource func(assetID string) ([]byte, error)

// ExportPDF lays out a Grove document with embedded fonts. The optional asset
// source is the only way the exporter obtains image bytes.
func ExportPDF(e *document.Envelope, images PDFImageSource) ([]byte, error) {
	if err := document.Validate(e); err != nil {
		return nil, err
	}
	setup := document.DefaultPageSetup()
	if e.PageSetup != nil {
		setup = *e.PageSetup
	}
	p := newPDFRenderer(setup, images)
	p.addPage()
	p.blocks(e.Content.Content, p.left, "")
	if p.err != nil {
		return nil, p.err
	}
	var output bytes.Buffer
	if _, err := p.pdf.WriteTo(&output); err != nil {
		return nil, fmt.Errorf("write document PDF: %w", err)
	}
	return output.Bytes(), nil
}

type pdfRenderer struct {
	pdf           gopdf.GoPdf
	fonts         map[string]bool
	images        PDFImageSource
	imageCache    map[string]pdfImage
	err           error
	left, right   float64
	top, bottom   float64
	height, scale float64
	y             float64
	header        []pdfLine
	footer        []pdfLine
	runningSize   float64
}

func newPDFRenderer(setup document.PageSetup, images PDFImageSource) *pdfRenderer {
	points := func(twips int) float64 { return float64(twips) / twipsPerPoint }
	width, height := points(setup.WidthTwips), points(setup.HeightTwips)
	p := &pdfRenderer{
		fonts: make(map[string]bool), images: images, imageCache: make(map[string]pdfImage),
		left: points(setup.MarginLeftTwips), right: width - points(setup.MarginRightTwips),
		top: points(setup.MarginTopTwips), bottom: height - points(setup.MarginBottomTwips),
		height: height,
	}
	p.pdf.Start(gopdf.Config{PageSize: gopdf.Rect{W: width, H: height}})
	// Leave the optional creation metadata unset for deterministic exports.

	// Running text consumes at most a quarter of the drawable height. Where a
	// margin cannot hold it, reserve the minimum extra space above/below body.
	p.runningSize = min(9, (p.right-p.left)/2, height/18)
	p.header = p.runningLines(setup.Header)
	p.footer = p.runningLines(setup.Footer)
	p.top = max(p.top, p.runningHeight(p.header))
	p.bottom = min(p.bottom, height-p.runningHeight(p.footer))
	if p.bottom <= p.top {
		// A narrow authored body takes precedence if its margins leave no
		// extra room for running text.
		p.header, p.footer = nil, nil
		p.top, p.bottom = points(setup.MarginTopTwips), height-points(setup.MarginBottomTwips)
	}
	p.scale = min(1, (p.right-p.left)/36, (p.bottom-p.top)/36)
	return p
}

func (p *pdfRenderer) runningLines(text string) []pdfLine {
	if text == "" {
		return nil
	}
	lines := p.wrap([]pdfSpan{{text: text}}, p.runningSize, p.right-p.left)
	limit := max(1, int((p.height/4-p.runningSize)/(1.35*p.runningSize)))
	if len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = p.wrap([]pdfSpan{{text: "…"}}, p.runningSize, p.right-p.left)[0]
	}
	return lines
}

func (p *pdfRenderer) runningHeight(lines []pdfLine) float64 {
	if len(lines) == 0 {
		return 0
	}
	return (float64(len(lines))*1.35 + 1) * p.runningSize
}

func (p *pdfRenderer) addPage() {
	p.pdf.AddPage()
	lineHeight := p.runningSize * 1.35
	if len(p.header) != 0 {
		start := (p.top - float64(len(p.header))*lineHeight) / 2
		for i, line := range p.header {
			p.drawLine(line, p.left, start+float64(i)*lineHeight, p.runningSize, lineHeight)
		}
	}
	if len(p.footer) != 0 {
		start := (p.bottom + p.height - float64(len(p.footer))*lineHeight) / 2
		for i, line := range p.footer {
			p.drawLine(line, p.left, start+float64(i)*lineHeight, p.runningSize, lineHeight)
		}
	}
	p.y = p.top
}

func (p *pdfRenderer) reserve(height float64) {
	if p.y > p.top && p.y+height > p.bottom+0.000001 {
		p.addPage()
	}
}

type pdfStyle struct {
	bold, italic, code bool
	href               string
}

type pdfSpan struct {
	text string
	pdfStyle
}

type pdfPiece struct {
	pdfSpan
	width float64
}

type pdfLine struct {
	pieces []pdfPiece
	width  float64
}

func (p *pdfRenderer) font(style pdfStyle, size float64) {
	if p.err != nil {
		return
	}
	variant := 0
	if style.bold {
		variant += 1
	}
	if style.italic {
		variant += 2
	}
	family := "go"
	data := [4][]byte{goregular.TTF, gobold.TTF, goitalic.TTF, gobolditalic.TTF}
	if style.code {
		family = "go-mono"
		data = [4][]byte{gomono.TTF, gomonobold.TTF, gomonoitalic.TTF, gomonobolditalic.TTF}
	}
	name := family + strconv.Itoa(variant)
	if !p.fonts[name] {
		p.err = p.pdf.AddTTFFontDataWithOption(name, data[variant], gopdf.TtfOption{
			OnGlyphNotFoundSubstitute: func(rune) rune { return '?' },
		})
		if p.err != nil {
			return
		}
		p.fonts[name] = true
	}
	p.err = p.pdf.SetFont(name, "", size)
}

func (p *pdfRenderer) measure(style pdfStyle, size float64, text string) float64 {
	p.font(style, size)
	if p.err != nil {
		return 0
	}
	width, err := p.pdf.MeasureTextWidth(text)
	p.err = err
	return width
}

var pdfTextReplacer = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", "    ")

func (p *pdfRenderer) wrap(spans []pdfSpan, size, width float64) []pdfLine {
	var lines []pdfLine
	var line pdfLine
	flush := func() {
		lines = append(lines, line)
		line = pdfLine{}
	}
	put := func(text string, style pdfStyle, measured float64) {
		line.pieces = append(line.pieces, pdfPiece{pdfSpan{text, style}, measured})
		line.width += measured
	}
	for _, span := range spans {
		text := pdfTextReplacer.Replace(span.text)
		for len(text) > 0 && p.err == nil {
			token, rest := nextPDFToken(text)
			text = rest
			if token == "\n" {
				flush()
				continue
			}
			measured := p.measure(span.pdfStyle, size, token)
			if line.width+measured > width && len(line.pieces) > 0 {
				flush()
				if strings.TrimSpace(token) == "" {
					continue
				}
			}
			if measured <= width {
				put(token, span.pdfStyle, measured)
				continue
			}
			// An unbroken token can span multiple lines. Walk its runes
			// once so long identifiers do not require growing re-measures.
			start, segmentWidth := 0, 0.0
			for i, r := range token {
				glyphWidth := p.measure(span.pdfStyle, size, string(r))
				if i > start && line.width+segmentWidth+glyphWidth > width {
					put(token[start:i], span.pdfStyle, segmentWidth)
					flush()
					start, segmentWidth = i, 0
				}
				segmentWidth += glyphWidth
			}
			put(token[start:], span.pdfStyle, segmentWidth)
		}
	}
	return append(lines, line)
}

func nextPDFToken(text string) (string, string) {
	first, size := utf8.DecodeRuneInString(text)
	if first == '\n' {
		return text[:size], text[size:]
	}
	space := unicode.IsSpace(first)
	for i, r := range text {
		if r == '\n' || unicode.IsSpace(r) != space {
			return text[:i], text[i:]
		}
	}
	return text, ""
}

func (p *pdfRenderer) drawLine(line pdfLine, x, y, size, height float64) {
	for i := 0; i < len(line.pieces); {
		style := line.pieces[i].pdfStyle
		var text strings.Builder
		var width float64
		for i < len(line.pieces) && line.pieces[i].pdfStyle == style {
			text.WriteString(line.pieces[i].text)
			width += line.pieces[i].width
			i++
		}
		p.font(style, size)
		if p.err != nil {
			return
		}
		p.pdf.SetTextColor(27, 37, 32)
		if style.href != "" {
			p.pdf.SetTextColor(21, 75, 118)
		}
		p.pdf.SetXY(x, y+size)
		if err := p.pdf.Text(text.String()); err != nil {
			p.err = err
			return
		}
		if style.href != "" && width > 0 {
			p.pdf.AddExternalLink(style.href, x, y, width, height)
		}
		x += width
	}
}

func pdfSpans(block *document.Node, bold bool) []pdfSpan {
	var spans []pdfSpan
	for _, run := range block.Content {
		if run == nil || run.Type != document.TypeText {
			continue
		}
		style := pdfStyle{bold: bold}
		for _, mark := range run.Marks {
			switch mark.Type {
			case document.MarkBold:
				style.bold = true
			case document.MarkItalic:
				style.italic = true
			case document.MarkCode:
				style.code = true
			case document.MarkLink:
				href, _ := mark.Attrs["href"].(string)
				if document.ValidLinkHref(href) {
					style.href = href
				}
			}
		}
		spans = append(spans, pdfSpan{run.Text, style})
	}
	return spans
}

func (p *pdfRenderer) paragraph(spans []pdfSpan, x, size float64, marker string) {
	size *= p.scale
	lineHeight := size * 1.35
	lines := p.wrap(spans, size, p.right-x)
	for i, line := range lines {
		p.reserve(lineHeight)
		if i == 0 && marker != "" {
			width := p.measure(pdfStyle{}, size, marker)
			label := pdfLine{pieces: []pdfPiece{{pdfSpan{text: marker}, width}}}
			p.drawLine(label, max(p.left, x-width-3*p.scale), p.y, size, lineHeight)
		}
		p.drawLine(line, x, p.y, size, lineHeight)
		p.y += lineHeight
	}
	p.y += 5 * p.scale
}

func (p *pdfRenderer) blocks(blocks []*document.Node, x float64, marker string) {
	for _, block := range blocks {
		if block == nil || p.err != nil {
			continue
		}
		switch block.Type {
		case document.TypeParagraph, document.TypeHeading:
			size := 11.0
			if block.Type == document.TypeHeading {
				size = float64(22 - 2*max(0, block.Level()-1))
			}
			p.paragraph(pdfSpans(block, block.Type == document.TypeHeading), x, size, marker)
		case document.TypeBulletList, document.TypeOrderedList:
			p.list(block, x)
		case document.TypeTable:
			p.table(block, x)
		case document.TypeImage:
			p.image(block, x)
		}
		marker = ""
	}
}

func (p *pdfRenderer) list(list *document.Node, x float64) {
	start, _ := orderedListStart(list)
	for i, item := range list.Content {
		if item == nil {
			continue
		}
		marker := "•"
		if list.Type == document.TypeOrderedList {
			marker = strconv.Itoa(start+i) + "."
		}
		markerWidth := p.measure(pdfStyle{}, 11*p.scale, marker)
		indent := min(max(16*p.scale, markerWidth+5*p.scale), (p.right-x)/2)
		p.blocks(item.Content, x+indent, marker)
	}
}
