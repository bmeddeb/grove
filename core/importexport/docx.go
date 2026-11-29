package importexport

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/bmeddeb/grove/core/document"
)

const (
	// MaxDOCXBytes bounds the compressed upload before the ZIP is inspected.
	MaxDOCXBytes     = 16 << 20
	maxDOCXXMLBytes  = 32 << 20
	docxLevelCount   = 9
	wordNamespace    = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	strictWordNS     = "http://purl.oclc.org/ooxml/wordprocessingml/main"
	wNS              = `xmlns:w="` + wordNamespace + `"`
	docxHeader       = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	docxContinuation = "GroveListContinuation"
	docxRelNamespace = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	docxStrictRelNS  = "http://purl.oclc.org/ooxml/officeDocument/relationships/"
	docxPkgRelNS     = "http://schemas.openxmlformats.org/package/2006/relationships"
	docxContentTypes = docxHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/><Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/></Types>`
	docxMainRels     = docxHeader + `<Relationships xmlns="` + docxPkgRelNS + `"><Relationship Id="rId1" Type="` + docxRelNamespace + `officeDocument" Target="word/document.xml"/></Relationships>`
	docxDocumentRels = docxHeader + `<Relationships xmlns="` + docxPkgRelNS + `"><Relationship Id="rId1" Type="` + docxRelNamespace + `styles" Target="styles.xml"/><Relationship Id="rId2" Type="` + docxRelNamespace + `numbering" Target="numbering.xml"/></Relationships>`
)

// ErrInputTooLarge identifies an archive or an aggregate XML size over the import limit.
var ErrInputTooLarge = errors.New("import input is too large")

type docxListStyle struct {
	kind  string
	start int
}

type docxMarks struct {
	bold, italic, code bool
}

func ExportDOCX(e *document.Envelope) ([]byte, error) {
	if e == nil || e.Content == nil {
		return nil, errors.New("DOCX export requires a document")
	}
	var body strings.Builder
	var lists []docxListStyle
	for _, block := range e.Content.Content {
		if block.IsBlock() {
			writeDOCXParagraph(&body, block, 0, false)
			continue
		}
		if block == nil {
			continue
		}
		if block.Type == document.TypeImage {
			if alt, _ := block.Attrs["alt"].(string); alt != "" {
				p := &document.Node{Type: document.TypeParagraph, Content: []*document.Node{document.NewText(alt)}}
				writeDOCXParagraph(&body, p, 0, false)
			}
			continue
		}
		if block.Type == document.TypeTable {
			walkDOCXBlocks(block, func(p *document.Node) {
				writeDOCXParagraph(&body, p, 0, false)
			})
			continue
		}
		if !document.IsList(block.Type) {
			continue
		}
		start, _ := orderedListStart(block)
		lists = append(lists, docxListStyle{kind: block.Type, start: start})
		for _, item := range block.Content {
			first := true
			// The DOCX subset flattens nested lists, preserving their text.
			walkDOCXBlocks(item, func(p *document.Node) {
				writeDOCXParagraph(&body, p, len(lists), !first)
				first = false
			})
			if first {
				writeDOCXParagraph(&body, &document.Node{Type: document.TypeParagraph}, len(lists), false)
			}
		}
	}
	page, err := makeDOCXPage(e.PageSetup)
	if err != nil {
		return nil, err
	}
	docXML := docxHeader + `<w:document ` + wNS + `><w:body>` + body.String() + page.section + `</w:body></w:document>`

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	parts := []docxPart{
		{"[Content_Types].xml", page.contentTypes},
		{"_rels/.rels", docxMainRels},
		{"word/document.xml", docXML},
		{"word/_rels/document.xml.rels", page.relationships},
		{"word/styles.xml", stylesXML()},
		{"word/numbering.xml", numberingXML(lists)},
	}
	parts = append(parts, page.runningParts...)
	for _, part := range parts {
		w, err := zw.Create(part.name)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, part.xml); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func walkDOCXBlocks(n *document.Node, visit func(*document.Node)) {
	if n == nil {
		return
	}
	if n.IsBlock() {
		visit(n)
		return
	}
	for _, child := range n.Content {
		walkDOCXBlocks(child, visit)
	}
}

func writeDOCXParagraph(b *strings.Builder, p *document.Node, numID int, continuation bool) {
	b.WriteString("<w:p>")
	if level := p.Level(); numID > 0 || continuation || p.Type == document.TypeHeading {
		b.WriteString("<w:pPr>")
		if continuation {
			b.WriteString(`<w:pStyle w:val="` + docxContinuation + `"/>`)
		} else if p.Type == document.TypeHeading {
			b.WriteString(`<w:pStyle w:val="Heading` + strconv.Itoa(level) + `"/>`)
		}
		if numID > 0 {
			ilvl := "0"
			if continuation {
				ilvl = "1"
			}
			b.WriteString(`<w:numPr><w:ilvl w:val="` + ilvl + `"/><w:numId w:val="` + strconv.Itoa(numID) + `"/></w:numPr>`)
		}
		if continuation && p.Type == document.TypeHeading {
			b.WriteString(`<w:outlineLvl w:val="` + strconv.Itoa(level-1) + `"/>`)
		}
		b.WriteString("</w:pPr>")
	}

	// Canonicalize runs in the exported format. The projection omits links and
	// may therefore join runs that differed only by an unsupported mark.
	var text strings.Builder
	var marks docxMarks
	for _, run := range p.Content {
		if run == nil || run.Type != document.TypeText || run.Text == "" {
			continue
		}
		next := docxMarks{}
		for _, mark := range run.Marks {
			switch mark.Type {
			case document.MarkBold:
				next.bold = true
			case document.MarkItalic:
				next.italic = true
			case document.MarkCode:
				next.code = true
			}
		}
		if text.Len() > 0 && next != marks {
			writeDOCXRun(b, text.String(), marks)
			text.Reset()
		}
		marks = next
		text.WriteString(run.Text)
	}
	if text.Len() > 0 {
		writeDOCXRun(b, text.String(), marks)
	}
	b.WriteString("</w:p>")
}

func writeDOCXRun(b *strings.Builder, text string, marks docxMarks) {
	b.WriteString("<w:r>")
	if marks.bold || marks.italic || marks.code {
		b.WriteString("<w:rPr>")
		if marks.code {
			b.WriteString(`<w:rStyle w:val="Code"/>`)
		}
		if marks.bold {
			b.WriteString("<w:b/>")
		}
		if marks.italic {
			b.WriteString("<w:i/>")
		}
		b.WriteString("</w:rPr>")
	}
	text = document.NormalizeString(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	writeDOCXRunText(b, text)
	b.WriteString("</w:r>")
}

func writeDOCXRunText(b *strings.Builder, text string) {
	for text != "" {
		idx := strings.IndexAny(text, "\n\t")
		if idx == -1 {
			idx = len(text)
		}
		if idx > 0 {
			b.WriteString(`<w:t xml:space="preserve">`)
			b.WriteString(xmlEscape(text[:idx]))
			b.WriteString("</w:t>")
		}
		if idx == len(text) {
			break
		}
		if text[idx] == '\n' {
			b.WriteString("<w:br/>")
		} else {
			b.WriteString("<w:tab/>")
		}
		text = text[idx+1:]
	}
}

func stylesXML() string {
	var b strings.Builder
	b.WriteString(docxHeader + `<w:styles ` + wNS + `>`)
	b.WriteString(`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>`)
	for level := 1; level <= 6; level++ {
		n := strconv.Itoa(level)
		b.WriteString(`<w:style w:type="paragraph" w:styleId="Heading` + n + `"><w:name w:val="heading ` + n + `"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:outlineLvl w:val="` + strconv.Itoa(level-1) + `"/></w:pPr><w:rPr><w:b/><w:sz w:val="` + strconv.Itoa(38-2*level) + `"/></w:rPr></w:style>`)
	}
	b.WriteString(`<w:style w:type="paragraph" w:styleId="` + docxContinuation + `"><w:name w:val="Grove list continuation"/><w:basedOn w:val="Normal"/><w:pPr><w:ind w:left="720"/></w:pPr></w:style>`)
	b.WriteString(`<w:style w:type="character" w:styleId="Code"><w:name w:val="Code"/><w:rPr><w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/></w:rPr></w:style></w:styles>`)
	return b.String()
}

func numberingXML(lists []docxListStyle) string {
	var b strings.Builder
	b.WriteString(docxHeader + `<w:numbering ` + wNS + `>`)
	for i, list := range lists {
		format, label := "decimal", "%1."
		if list.kind == document.TypeBulletList {
			format, label = "bullet", "•"
		}
		b.WriteString(`<w:abstractNum w:abstractNumId="` + strconv.Itoa(i) + `"><w:multiLevelType w:val="multilevel"/><w:lvl w:ilvl="0"><w:start w:val="` + strconv.Itoa(list.start) + `"/><w:numFmt w:val="` + format + `"/><w:lvlText w:val="` + label + `"/><w:lvlJc w:val="left"/><w:pPr><w:tabs><w:tab w:val="num" w:pos="720"/></w:tabs><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl>`)
		// An unlabelled continuation stays in the same numbering sequence, so
		// readers do not restart the count at the next numbered paragraph.
		b.WriteString(`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="none"/><w:suff w:val="nothing"/><w:lvlText w:val=""/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="720"/></w:pPr></w:lvl></w:abstractNum>`)
	}
	for i := range lists {
		b.WriteString(`<w:num w:numId="` + strconv.Itoa(i+1) + `"><w:abstractNumId w:val="` + strconv.Itoa(i) + `"/></w:num>`)
	}
	b.WriteString("</w:numbering>")
	return b.String()
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

type docxPackage struct {
	files     map[string]*zip.File
	remaining int64
}

func openDOCX(data []byte) (*docxPackage, error) {
	if len(data) > MaxDOCXBytes {
		return nil, ErrInputTooLarge
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	pkg := &docxPackage{files: make(map[string]*zip.File, len(zr.File)), remaining: maxDOCXXMLBytes}
	for _, file := range zr.File {
		if pkg.files[file.Name] != nil {
			return nil, fmt.Errorf("duplicate DOCX part %q", file.Name)
		}
		pkg.files[file.Name] = file
	}
	return pkg, nil
}

// readXML bounds the actual inflated bytes as well as the declared size. Every
// selected part consumes the same remaining budget.
func (p *docxPackage) readXML(name string, dst any) (bool, error) {
	file := p.files[name]
	if file == nil {
		return false, nil
	}
	if file.UncompressedSize64 > uint64(p.remaining) {
		return false, ErrInputTooLarge
	}
	rc, err := file.Open()
	if err != nil {
		return false, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, p.remaining+1))
	if int64(len(raw)) > p.remaining {
		return false, ErrInputTooLarge
	}
	if err != nil {
		return false, err
	}
	p.remaining -= int64(len(raw))
	return true, xml.Unmarshal(raw, dst)
}

type docxRelationship struct {
	ID     string `xml:"Id,attr"`
	Type   string `xml:"Type,attr"`
	Target string `xml:"Target,attr"`
	Mode   string `xml:"TargetMode,attr"`
}

type docxRelationships struct {
	Items []docxRelationship `xml:"Relationship"`
}

func (r docxRelationships) part(source, kind string) string {
	for _, rel := range r.Items {
		if target := rel.part(source, kind); target != "" {
			return target
		}
	}
	return ""
}

func (rel docxRelationship) part(source, kind string) string {
	if (rel.Type != docxRelNamespace+kind && rel.Type != docxStrictRelNS+kind) || strings.EqualFold(rel.Mode, "External") {
		return ""
	}
	u, err := url.Parse(rel.Target)
	if err != nil || u.Scheme != "" || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || u.Path == "" || strings.Contains(u.Path, "\\") {
		return ""
	}
	target := path.Clean(strings.TrimPrefix(u.Path, "/"))
	if !strings.HasPrefix(u.Path, "/") {
		target = path.Join(path.Dir(source), u.Path)
	}
	if target == "." || target == ".." || strings.HasPrefix(target, "../") || strings.HasPrefix(target, "/") {
		return ""
	}
	return target
}

type docxAttr struct {
	Val string `xml:"val,attr"`
}

type docxInt struct {
	Val int `xml:"val,attr"`
}

type docxNumPr struct {
	ID    *docxInt `xml:"numId"`
	Level *docxInt `xml:"ilvl"`
}

type docxPPr struct {
	Style   docxAttr     `xml:"pStyle"`
	Outline *docxInt     `xml:"outlineLvl"`
	Num     docxNumPr    `xml:"numPr"`
	Section *docxSection `xml:"sectPr"`
}

type docxStyle struct {
	ID      string   `xml:"styleId,attr"`
	Name    docxAttr `xml:"name"`
	BasedOn docxAttr `xml:"basedOn"`
	Props   docxPPr  `xml:"pPr"`
}

type docxParagraph struct {
	Props docxPPr
	Runs  []docxRun
}

type docxRun struct {
	Marks docxMarks
	Text  string
}

type docxRunPr struct {
	Bold   *docxAttr `xml:"b"`
	Italic *docxAttr `xml:"i"`
	Style  docxAttr  `xml:"rStyle"`
}

func docxToggle(v *docxAttr) bool {
	if v == nil {
		return false
	}
	switch strings.ToLower(v.Val) {
	case "0", "false", "off":
		return false
	default:
		return true
	}
}

// wordChildren walks a Word element, letting the caller select which wrappers
// are transparent and skipping all other subtrees.
func wordChildren(d *xml.Decoder, visit func(xml.StartElement) (bool, error)) error {
	return walkWordChildren(d, func(child xml.StartElement, _ int) (bool, error) { return visit(child) })
}

func walkWordChildren(d *xml.Decoder, visit func(xml.StartElement, int) (bool, error)) error {
	for depth := 1; depth > 0; {
		token, err := d.Token()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.EndElement:
			depth--
		case xml.StartElement:
			if token.Name.Space != wordNamespace && token.Name.Space != strictWordNS {
				if err := d.Skip(); err != nil {
					return err
				}
				continue
			}
			descend, err := visit(token, depth)
			if err != nil {
				return err
			}
			if descend {
				depth++
			}
		}
	}
	return nil
}

type docxBody struct {
	Paragraphs []docxParagraph
	Section    docxSection
}

func (b *docxBody) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if start.Name.Space != wordNamespace && start.Name.Space != strictWordNS {
		return errors.New("DOCX body must use a WordprocessingML namespace")
	}
	var preceding docxSection
	return walkWordChildren(d, func(child xml.StartElement, depth int) (bool, error) {
		switch child.Name.Local {
		case "p":
			var p docxParagraph
			if err := d.DecodeElement(&p, &child); err != nil {
				return false, err
			}
			if p.Props.Section != nil {
				preceding = p.Props.Section.inheritDefaultStories(preceding)
			}
			b.Paragraphs = append(b.Paragraphs, p)
			return false, nil
		case "sectPr":
			if depth == 1 {
				if err := d.DecodeElement(&b.Section, &child); err != nil {
					return false, err
				}
				b.Section = b.Section.inheritDefaultStories(preceding)
				return false, nil
			}
			return false, d.Skip()
		case "sdt", "sdtContent", "customXml", "ins", "moveTo":
			return true, nil
		default:
			return false, d.Skip()
		}
	})
}

func (p *docxParagraph) UnmarshalXML(d *xml.Decoder, _ xml.StartElement) error {
	return wordChildren(d, func(child xml.StartElement) (bool, error) {
		switch child.Name.Local {
		case "pPr":
			return false, d.DecodeElement(&p.Props, &child)
		case "r":
			var r docxRun
			if err := d.DecodeElement(&r, &child); err != nil {
				return false, err
			}
			if r.Text != "" {
				p.Runs = append(p.Runs, r)
			}
			return false, nil
		case "hyperlink", "smartTag", "sdt", "sdtContent", "customXml", "ins", "moveTo", "fldSimple", "dir", "bdo":
			return true, nil
		default:
			return false, d.Skip()
		}
	})
}

func (r *docxRun) UnmarshalXML(d *xml.Decoder, _ xml.StartElement) error {
	var text strings.Builder
	err := wordChildren(d, func(child xml.StartElement) (bool, error) {
		switch child.Name.Local {
		case "rPr":
			var props docxRunPr
			if err := d.DecodeElement(&props, &child); err != nil {
				return false, err
			}
			r.Marks = docxMarks{docxToggle(props.Bold), docxToggle(props.Italic), props.Style.Val == "Code"}
			return false, nil
		case "t":
			var fragment string
			if err := d.DecodeElement(&fragment, &child); err != nil {
				return false, err
			}
			text.WriteString(fragment)
			return false, nil
		case "br", "cr":
			text.WriteByte('\n')
		case "tab", "ptab":
			text.WriteByte('\t')
		case "noBreakHyphen":
			text.WriteRune('\u2011')
		case "softHyphen":
			text.WriteRune('\u00ad')
		}
		return false, d.Skip()
	})
	r.Text = text.String()
	return err
}

func (p docxParagraph) block(outline int) *document.Node {
	n := document.NewParagraph(newID())
	if outline >= 1 && outline <= 6 {
		n.Type = document.TypeHeading
		n.Attrs["level"] = outline
	}
	var text strings.Builder
	var marks docxMarks
	appendRun := func() {
		if text.Len() == 0 {
			return
		}
		var inline []document.Mark
		if marks.bold {
			inline = append(inline, document.Mark{Type: document.MarkBold})
		}
		if marks.italic {
			inline = append(inline, document.Mark{Type: document.MarkItalic})
		}
		if marks.code {
			inline = append(inline, document.Mark{Type: document.MarkCode})
		}
		n.Content = append(n.Content, document.NewText(document.NormalizeString(text.String()), inline...))
		text.Reset()
	}
	for _, run := range p.Runs {
		if run.Marks != marks {
			appendRun()
			marks = run.Marks
		}
		text.WriteString(run.Text)
	}
	appendRun()
	return n
}

type docxLevel struct {
	Index  int      `xml:"ilvl,attr"`
	Format docxAttr `xml:"numFmt"`
	Start  *docxInt `xml:"start"`
}

type docxNumbering struct {
	Abstract []struct {
		ID     int         `xml:"abstractNumId,attr"`
		Levels []docxLevel `xml:"lvl"`
	} `xml:"abstractNum"`
	Instances []struct {
		ID         int      `xml:"numId,attr"`
		AbstractID *docxInt `xml:"abstractNumId"`
		Overrides  []struct {
			Index int        `xml:"ilvl,attr"`
			Start *docxInt   `xml:"startOverride"`
			Level *docxLevel `xml:"lvl"`
		} `xml:"lvlOverride"`
	} `xml:"num"`
}

type docxListKey struct{ id, level int }

func (n docxNumbering) resolve(legacy bool) map[docxListKey]docxListStyle {
	abstracts := make(map[int][docxLevelCount]docxLevel, len(n.Abstract))
	for _, abstract := range n.Abstract {
		var levels [docxLevelCount]docxLevel
		for _, level := range abstract.Levels {
			if level.Index >= 0 && level.Index < len(levels) {
				levels[level.Index] = level
			}
		}
		abstracts[abstract.ID] = levels
	}
	resolved := map[docxListKey]docxListStyle{}
	for _, instance := range n.Instances {
		if instance.AbstractID == nil || instance.ID <= 0 {
			continue
		}
		levels := abstracts[instance.AbstractID.Val]
		for _, override := range instance.Overrides {
			if override.Index < 0 || override.Index >= len(levels) {
				continue
			}
			level := levels[override.Index]
			if override.Level != nil {
				if override.Level.Format.Val != "" {
					level.Format = override.Level.Format
				}
				if override.Level.Start != nil {
					level.Start = override.Level.Start
				}
			}
			if override.Start != nil {
				level.Start = override.Start
			}
			levels[override.Index] = level
		}
		for i, level := range levels {
			format := level.Format.Val
			if format == "" || format == "none" {
				continue
			}
			if format == "bullet" {
				resolved[docxListKey{instance.ID, i}] = docxListStyle{document.TypeBulletList, 1}
				continue
			}
			start := 0 // OOXML defaults an omitted start to zero.
			if legacy {
				start = 1 // Grove's original unlinked numbering used its default of one.
			}
			if level.Start != nil {
				start = max(0, level.Start.Val)
			}
			resolved[docxListKey{instance.ID, i}] = docxListStyle{document.TypeOrderedList, start}
		}
	}
	return resolved
}

func wordHeading(style string) int {
	style = strings.ToLower(style)
	suffix, matched := strings.CutPrefix(style, "heading")
	suffix = strings.TrimSpace(suffix)
	if matched && len(suffix) == 1 && suffix[0] >= '1' && suffix[0] <= '6' {
		return int(suffix[0] - '0')
	}
	return 0
}

func continuationStyle(style string) bool {
	switch strings.ToLower(strings.ReplaceAll(style, " ", "")) {
	case "grovelistcontinuation", "listcontinue", "listcontinue2", "listcontinue3":
		return true
	default:
		return false
	}
}

type docxStyleProps struct {
	num          docxNumPr
	outline      *docxInt
	heading      int
	continuation bool
}

func (p docxStyleProps) with(own docxPPr, id, name string) docxStyleProps {
	if own.Num.ID != nil {
		p.num.ID = own.Num.ID
	}
	if own.Num.Level != nil {
		p.num.Level = own.Num.Level
	}
	if own.Outline != nil {
		p.outline = own.Outline
	}
	if heading := max(wordHeading(id), wordHeading(name)); heading != 0 {
		p.heading = heading
	}
	p.continuation = p.continuation || continuationStyle(id) || continuationStyle(name)
	return p
}

// Resolve inheritance once per style. An import with many paragraphs in the
// same style should not repeatedly traverse an identical inheritance chain.
func resolveDOCXStyles(styles []docxStyle) map[string]docxStyleProps {
	byID := make(map[string]docxStyle, len(styles))
	for _, style := range styles {
		byID[style.ID] = style
	}
	resolved := make(map[string]docxStyleProps, len(byID))
	for _, style := range styles {
		if _, ok := resolved[style.ID]; ok {
			continue
		}
		var chain []docxStyle
		seen := map[string]bool{}
		var props docxStyleProps
		for id := style.ID; id != "" && !seen[id]; {
			if existing, ok := resolved[id]; ok {
				props = existing
				break
			}
			parent, ok := byID[id]
			if !ok {
				break
			}
			seen[id] = true
			chain = append(chain, parent)
			id = parent.BasedOn.Val
		}
		for i := len(chain) - 1; i >= 0; i-- {
			part := chain[i]
			props = props.with(part.Props, part.ID, part.Name.Val)
			resolved[part.ID] = props
		}
	}
	return resolved
}

func (p docxPPr) resolve(styles map[string]docxStyleProps) (docxListKey, int, bool) {
	props := styles[p.Style.Val].with(p, p.Style.Val, "")
	if props.outline != nil && props.outline.Val >= 0 {
		props.heading = 0
		if props.outline.Val < 6 {
			props.heading = props.outline.Val + 1
		}
	}
	var key docxListKey
	if props.num.ID != nil {
		key.id = props.num.ID.Val
	}
	if props.num.Level != nil {
		key.level = props.num.Level.Val
	}
	return key, props.heading, props.continuation
}

func ImportDOCX(data []byte) (*document.Envelope, error) {
	pkg, err := openDOCX(data)
	if err != nil {
		return nil, err
	}
	var rootRels docxRelationships
	if _, err := pkg.readXML("_rels/.rels", &rootRels); err != nil {
		return nil, err
	}
	mainPart := rootRels.part("", "officeDocument")
	if mainPart == "" {
		mainPart = "word/document.xml"
	}

	var main struct {
		XMLName xml.Name  `xml:"document"`
		Body    *docxBody `xml:"body"`
	}
	found, err := pkg.readXML(mainPart, &main)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("DOCX main document part is missing")
	}
	if main.XMLName.Space != wordNamespace && main.XMLName.Space != strictWordNS {
		return nil, errors.New("DOCX main document must use a WordprocessingML namespace")
	}
	if main.Body == nil {
		return nil, errors.New("DOCX main document body is missing")
	}

	var rels docxRelationships
	relPart := path.Join(path.Dir(mainPart), "_rels", path.Base(mainPart)+".rels")
	if _, err := pkg.readXML(relPart, &rels); err != nil {
		return nil, err
	}
	numberPart := rels.part(mainPart, "numbering")
	legacy := numberPart == ""
	if legacy {
		numberPart = path.Join(path.Dir(mainPart), "numbering.xml")
	}
	var numbering docxNumbering
	if _, err := pkg.readXML(numberPart, &numbering); err != nil {
		return nil, err
	}
	stylePart := rels.part(mainPart, "styles")
	if stylePart == "" {
		stylePart = path.Join(path.Dir(mainPart), "styles.xml")
	}
	var sheet struct {
		Styles []docxStyle `xml:"style"`
	}
	if _, err := pkg.readXML(stylePart, &sheet); err != nil {
		return nil, err
	}
	env := docxEnvelope(main.Body.Paragraphs, numbering.resolve(legacy), resolveDOCXStyles(sheet.Styles))
	setup, err := main.Body.Section.pageSetup(pkg, mainPart, rels)
	if err != nil {
		return nil, err
	}
	if setup != nil {
		env.PageSetup = setup
		env.SchemaVersion = document.PageSetupSchemaVersion
	}
	document.Normalize(env)
	return env, nil
}

func docxEnvelope(paragraphs []docxParagraph, lists map[docxListKey]docxListStyle, styles map[string]docxStyleProps) *document.Envelope {
	env := document.NewEnvelope()
	var list, item *document.Node
	var current docxListKey
	counts := map[docxListKey]int{}
	for _, p := range paragraphs {
		key, heading, continuation := p.Props.resolve(styles)
		block := p.block(heading)
		if continuation && item != nil && (key.id == 0 || key.id == current.id) {
			item.Content = append(item.Content, block)
			continue
		}
		if definition, ok := lists[key]; ok {
			if list == nil || current != key {
				list = &document.Node{Type: definition.kind}
				if definition.kind == document.TypeOrderedList {
					start := definition.start + min(counts[key], math.MaxInt-definition.start)
					if start != 1 {
						list.Attrs = map[string]any{"start": start}
					}
				}
				env.Content.Content = append(env.Content.Content, list)
				current = key
			}
			item = &document.Node{Type: document.TypeListItem, Content: []*document.Node{block}}
			list.Content = append(list.Content, item)
			counts[key]++
			continue
		}
		list, item = nil, nil
		env.Content.Content = append(env.Content.Content, block)
	}
	return env
}
