package importexport

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"

	"github.com/bmeddeb/grove/core/document"
)

const docxRelAttrNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
const docxStrictRelAttrNS = "http://purl.oclc.org/ooxml/officeDocument/relationships"

type docxPart struct{ name, xml string }

type docxPage struct {
	section, contentTypes, relationships string
	runningParts                         []docxPart
}

func makeDOCXPage(setup *document.PageSetup) (docxPage, error) {
	page := docxPage{
		section: `<w:sectPr/>`, contentTypes: docxContentTypes, relationships: docxDocumentRels,
	}
	if setup == nil {
		return page, nil
	}
	if err := document.ValidatePageSetup(setup); err != nil {
		return docxPage{}, err
	}

	var section, overrides, rels strings.Builder
	section.WriteString(`<w:sectPr>`)
	for _, story := range []struct{ kind, root, id, text string }{
		{"header", "hdr", "rId3", setup.Header},
		{"footer", "ftr", "rId4", setup.Footer},
	} {
		if story.text == "" {
			continue
		}
		name := story.kind + "1.xml"
		fmt.Fprintf(&section, `<w:%sReference xmlns:r="%s" r:id="%s" w:type="default"/>`, story.kind, docxRelAttrNS, story.id)
		fmt.Fprintf(&overrides, `<Override PartName="/word/%s" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.%s+xml"/>`, name, story.kind)
		fmt.Fprintf(&rels, `<Relationship Id="%s" Type="%s%s" Target="%s"/>`, story.id, docxRelNamespace, story.kind, name)
		page.runningParts = append(page.runningParts, docxPart{"word/" + name, docxRunningTextXML(story.root, story.text)})
	}
	orientation := "portrait"
	if setup.WidthTwips > setup.HeightTwips {
		orientation = "landscape"
	}
	fmt.Fprintf(&section, `<w:pgSz w:w="%d" w:h="%d" w:orient="%s"/>`, setup.WidthTwips, setup.HeightTwips, orientation)
	fmt.Fprintf(&section, `<w:pgMar w:top="%d" w:right="%d" w:bottom="%d" w:left="%d" w:header="%d" w:footer="%d" w:gutter="0"/>`,
		setup.MarginTopTwips, setup.MarginRightTwips, setup.MarginBottomTwips, setup.MarginLeftTwips,
		min(720, setup.MarginTopTwips/2), min(720, setup.MarginBottomTwips/2))
	section.WriteString(`</w:sectPr>`)
	page.section = section.String()
	page.contentTypes = strings.TrimSuffix(docxContentTypes, `</Types>`) + overrides.String() + `</Types>`
	page.relationships = strings.TrimSuffix(docxDocumentRels, `</Relationships>`) + rels.String() + `</Relationships>`
	return page, nil
}

func docxRunningTextXML(root, text string) string {
	var b strings.Builder
	b.WriteString(docxHeader + `<w:` + root + ` ` + wNS + `><w:p><w:r>`)
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	writeDOCXRunText(&b, text)
	b.WriteString(`</w:r></w:p></w:` + root + `>`)
	return b.String()
}

type docxSection struct {
	width, height, top, right, bottom, left string
	headerID, footerID                      *string
}

func (s *docxSection) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	*s = docxSection{}
	if start.Name.Space != wordNamespace && start.Name.Space != strictWordNS {
		return d.Skip()
	}
	return wordChildren(d, func(child xml.StartElement) (bool, error) {
		switch child.Name.Local {
		case "pgSz":
			s.width = wordAttribute(child, "w")
			s.height = wordAttribute(child, "h")
		case "pgMar":
			s.top = wordAttribute(child, "top")
			s.right = wordAttribute(child, "right")
			s.bottom = wordAttribute(child, "bottom")
			s.left = wordAttribute(child, "left")
		case "headerReference", "footerReference":
			if wordAttribute(child, "type") == "default" {
				id := sectionRelationshipID(child)
				if child.Name.Local == "headerReference" {
					s.headerID = &id
				} else {
					s.footerID = &id
				}
			}
		}
		return false, d.Skip()
	})
}

// Word links an omitted default story reference to the previous section.
// An explicit reference takes precedence even if its target cannot be read.
func (s docxSection) inheritDefaultStories(previous docxSection) docxSection {
	if s.headerID == nil {
		s.headerID = previous.headerID
	}
	if s.footerID == nil {
		s.footerID = previous.footerID
	}
	return s
}

func wordAttribute(element xml.StartElement, name string) string {
	for _, attr := range element.Attr {
		if attr.Name.Local == name && (attr.Name.Space == wordNamespace || attr.Name.Space == strictWordNS) {
			return attr.Value
		}
	}
	return ""
}

func sectionRelationshipID(element xml.StartElement) string {
	for _, attr := range element.Attr {
		if attr.Name.Local == "id" && (attr.Name.Space == docxRelAttrNS || attr.Name.Space == docxStrictRelAttrNS) {
			return attr.Value
		}
	}
	return ""
}

func (s docxSection) pageSetup(pkg *docxPackage, mainPart string, rels docxRelationships) (*document.PageSetup, error) {
	setup, hasGeometry := s.pageGeometry()
	var err error
	setup.Header, err = readDOCXRunningText(pkg, rels.storyPart(mainPart, "header", s.headerID), "hdr")
	if err != nil {
		return nil, err
	}
	setup.Footer, err = readDOCXRunningText(pkg, rels.storyPart(mainPart, "footer", s.footerID), "ftr")
	if err != nil {
		return nil, err
	}
	if !hasGeometry && setup.Header == "" && setup.Footer == "" {
		return nil, nil
	}
	return &setup, nil
}

// Interpret the supported dimensions and margins as a single set. Invalid or
// incompatible geometry contributes no layout, so the body still imports.
func (s docxSection) pageGeometry() (document.PageSetup, bool) {
	setup := document.DefaultPageSetup()
	if (s.width == "") != (s.height == "") {
		return setup, false
	}
	var found bool
	for _, field := range []struct {
		raw  string
		dest *int
	}{
		{s.width, &setup.WidthTwips}, {s.height, &setup.HeightTwips},
		{s.top, &setup.MarginTopTwips}, {s.right, &setup.MarginRightTwips},
		{s.bottom, &setup.MarginBottomTwips}, {s.left, &setup.MarginLeftTwips},
	} {
		if field.raw == "" {
			continue
		}
		value, err := strconv.Atoi(field.raw)
		if err != nil {
			return document.DefaultPageSetup(), false
		}
		*field.dest = value
		found = true
	}
	if document.ValidatePageSetup(&setup) != nil {
		return document.DefaultPageSetup(), false
	}
	return setup, found
}

func (r docxRelationships) storyPart(source, kind string, id *string) string {
	if id == nil || *id == "" {
		return ""
	}
	var match *docxRelationship
	for i := range r.Items {
		rel := &r.Items[i]
		if rel.ID == *id {
			if match != nil {
				return ""
			}
			match = rel
		}
	}
	if match == nil || (match.Mode != "" && !strings.EqualFold(match.Mode, "Internal")) {
		return ""
	}
	return match.part(source, kind)
}

type docxRunningText struct {
	root string
	text string
}

func (s *docxRunningText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if start.Name.Local != s.root || (start.Name.Space != wordNamespace && start.Name.Space != strictWordNS) {
		return d.Skip()
	}
	var body docxBody
	if err := body.UnmarshalXML(d, start); err != nil {
		return err
	}
	var text strings.Builder
	for i, paragraph := range body.Paragraphs {
		if i > 0 {
			text.WriteByte('\n')
		}
		for _, run := range paragraph.Runs {
			text.WriteString(run.Text)
		}
	}
	s.text = text.String()
	return nil
}

func readDOCXRunningText(pkg *docxPackage, part, root string) (string, error) {
	if part == "" {
		return "", nil
	}
	story := docxRunningText{root: root}
	if _, err := pkg.readXML(part, &story); err != nil {
		return "", err
	}
	return story.text, nil
}
