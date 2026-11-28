package importexport

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"

	"github.com/bmeddeb/grove/core/document"
)

// The DOCX subset supports paragraphs, headings (1-6), bold/italic/code, and
// bullet/ordered lists. Links and other features are out of scope for this
// milestone (see IMPORT_EXPORT.md). No third-party library is used; OOXML is an
// open standard.

const wNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`

func ExportDOCX(e *document.Envelope) ([]byte, error) {
	var body strings.Builder
	var writePara func(n *document.Node, style string, numID int)
	writePara = func(n *document.Node, style string, numID int) {
		body.WriteString("<w:p><w:pPr>")
		if style != "" {
			body.WriteString(`<w:pStyle w:val="` + style + `"/>`)
		}
		if numID > 0 {
			body.WriteString(`<w:numPr><w:ilvl w:val="0"/><w:numId w:val="` + itoa(numID) + `"/></w:numPr>`)
		}
		body.WriteString("</w:pPr>")
		for _, t := range n.Content {
			if t.Type != document.TypeText {
				continue
			}
			body.WriteString("<w:r>")
			var rpr strings.Builder
			for _, m := range t.Marks {
				switch m.Type {
				case document.MarkBold:
					rpr.WriteString("<w:b/>")
				case document.MarkItalic:
					rpr.WriteString("<w:i/>")
				case document.MarkCode:
					rpr.WriteString(`<w:rStyle w:val="Code"/>`)
				}
			}
			if rpr.Len() > 0 {
				body.WriteString("<w:rPr>" + rpr.String() + "</w:rPr>")
			}
			body.WriteString(`<w:t xml:space="preserve">` + xmlEscape(t.Text) + "</w:t></w:r>")
		}
		body.WriteString("</w:p>")
	}
	var walk func(n *document.Node)
	walk = func(n *document.Node) {
		switch n.Type {
		case document.TypeParagraph:
			writePara(n, "", 0)
		case document.TypeHeading:
			writePara(n, "Heading"+itoa(n.Level()), 0)
		case document.TypeBulletList:
			for _, li := range n.Content {
				for _, c := range li.Content {
					writePara(c, "", 1)
				}
			}
		case document.TypeOrderedList:
			for _, li := range n.Content {
				for _, c := range li.Content {
					writePara(c, "", 2)
				}
			}
		}
	}
	for _, b := range e.Content.Content {
		walk(b)
	}
	docXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document ` + wNS + `><w:body>` + body.String() + `<w:sectPr/></w:body></w:document>`

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(content))
	}
	add("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/><Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/></Types>`)
	add("_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`)
	add("word/document.xml", docXML)
	add("word/styles.xml", stylesXML())
	add("word/numbering.xml", numberingXML())
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func stylesXML() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:styles ` + wNS + `>`)
	for i := 1; i <= 6; i++ {
		b.WriteString(`<w:style w:type="paragraph" w:styleId="Heading` + itoa(i) + `"><w:name w:val="heading ` + itoa(i) + `"/></w:style>`)
	}
	b.WriteString(`<w:style w:type="character" w:styleId="Code"><w:name w:val="Code"/></w:style></w:styles>`)
	return b.String()
}

func numberingXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:numbering ` + wNS + `><w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0"><w:numFmt w:val="bullet"/></w:lvl></w:abstractNum><w:abstractNum w:abstractNumId="1"><w:lvl w:ilvl="0"><w:numFmt w:val="decimal"/></w:lvl></w:abstractNum><w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num><w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num></w:numbering>`
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// ---- import ----

type docxDoc struct {
	Body struct {
		Ps []docxP `xml:"p"`
	} `xml:"body"`
}
type docxP struct {
	PPr struct {
		PStyle struct {
			Val string `xml:"val,attr"`
		} `xml:"pStyle"`
		NumPr struct {
			NumID struct {
				Val int `xml:"val,attr"`
			} `xml:"numId"`
		} `xml:"numPr"`
	} `xml:"pPr"`
	Runs []docxRun `xml:"r"`
}
type docxRun struct {
	RPr struct {
		B      *struct{} `xml:"b"`
		I      *struct{} `xml:"i"`
		RStyle struct {
			Val string `xml:"val,attr"`
		} `xml:"rStyle"`
	} `xml:"rPr"`
	T string `xml:"t"`
}

func ImportDOCX(data []byte) (*document.Envelope, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var docXML []byte
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			docXML, err = io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return nil, err
			}
		}
	}
	var d docxDoc
	if err := xml.Unmarshal(docXML, &d); err != nil {
		return nil, err
	}
	env := document.NewEnvelope()
	var blocks []*document.Node
	var curList *document.Node
	var curListType string
	flush := func() {
		if curList != nil {
			blocks = append(blocks, curList)
			curList = nil
		}
	}
	for _, p := range d.Body.Ps {
		content := []*document.Node{}
		for _, r := range p.Runs {
			if r.T == "" {
				continue
			}
			var m []document.Mark
			if r.RPr.B != nil {
				m = append(m, document.Mark{Type: document.MarkBold})
			}
			if r.RPr.I != nil {
				m = append(m, document.Mark{Type: document.MarkItalic})
			}
			if r.RPr.RStyle.Val == "Code" {
				m = append(m, document.Mark{Type: document.MarkCode})
			}
			content = append(content, &document.Node{Type: document.TypeText, Text: r.T, Marks: m})
		}
		numID := p.PPr.NumPr.NumID.Val
		if numID == 1 || numID == 2 {
			lt := document.TypeBulletList
			if numID == 2 {
				lt = document.TypeOrderedList
			}
			if curList == nil || curListType != lt {
				flush()
				curList = &document.Node{Type: lt}
				curListType = lt
			}
			curList.Content = append(curList.Content, &document.Node{Type: document.TypeListItem, Content: []*document.Node{para(content)}})
			continue
		}
		flush()
		style := p.PPr.PStyle.Val
		if strings.HasPrefix(style, "Heading") {
			level := int(style[len("Heading")] - '0')
			if level < 1 || level > 6 {
				level = 1
			}
			blocks = append(blocks, &document.Node{Type: document.TypeHeading, Attrs: map[string]any{"id": newID(), "level": level}, Content: content})
		} else {
			blocks = append(blocks, para(content))
		}
	}
	flush()
	env.Content.Content = blocks
	document.Normalize(env)
	return env, nil
}