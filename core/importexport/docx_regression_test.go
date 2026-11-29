package importexport

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func testDOCXArchive(t *testing.T, parts ...[2]string) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, part := range parts {
		w, err := z.Create(part[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(part[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func testDOCXDocument(body string) string {
	return `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + "</w:body></w:document>"
}

func testDOCXRelationships(relationships string) string {
	return `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + relationships + "</Relationships>"
}

func testDOCXRelationship(id int, kind, target string) string {
	return fmt.Sprintf(`<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"/>`, id, kind, target)
}

func TestDOCXRequiresWordDocumentAndBody(t *testing.T) {
	for _, body := range []string{
		`<w:document ` + wNS + `/>`,
		`<document xmlns="urn:other" ` + wNS + `><w:body/></document>`,
		`<w:document ` + wNS + `><body xmlns="urn:other"/></w:document>`,
	} {
		if _, err := ImportDOCX(testDOCXArchive(t, [2]string{"word/document.xml", body})); err == nil {
			t.Errorf("accepted malformed main document %s", body)
		}
	}
	strict := `<document xmlns="` + strictWordNS + `"><body/></document>`
	if _, err := ImportDOCX(testDOCXArchive(t, [2]string{"word/document.xml", strict})); err != nil {
		t.Fatalf("valid strict empty document: %v", err)
	}
}

func TestDOCXReadVisibleRunsAndSafeHeadingFallback(t *testing.T) {
	input := testDOCXArchive(t, [2]string{"word/document.xml", testDOCXDocument(
		`<w:p><w:pPr><w:pStyle w:val="Heading"/></w:pPr><w:r><w:t>Text before</w:t><w:br/><w:t>Text after </w:t><w:tab/><w:t>end</w:t></w:r>` +
			`<w:hyperlink><w:smartTag><w:r><w:rPr><w:i/><w:b w:val="0"/></w:rPr><w:t>Visible link</w:t></w:r></w:smartTag></w:hyperlink>` +
			`<w:del><w:r><w:delText>Removed</w:delText></w:r></w:del><w:r><w:instrText>Field instruction</w:instrText><w:t>Tail</w:t><w:cr/></w:r></w:p>` +
			`<w:p><w:pPr><w:pStyle w:val="Heading3"/></w:pPr><w:r><w:t>Real heading</w:t></w:r></w:p>`,
	)})
	got, err := ImportDOCX(input)
	if err != nil {
		t.Fatal(err)
	}
	blocks := got.Content.Content
	if len(blocks) != 2 || blocks[0].Type != document.TypeParagraph || blocks[1].Type != document.TypeHeading || blocks[1].Level() != 3 {
		t.Fatalf("incorrect blocks for heading fallback: %#v", blocks)
	}
	want := "Text before\nText after \tendVisible linkTail\n"
	if text := string(blocks[0].TextRunes()); text != want {
		t.Fatalf("imported visible text = %q, want %q", text, want)
	}
	marks := blocks[0].Content[1].Marks
	if len(marks) != 1 || marks[0].Type != document.MarkItalic {
		t.Fatalf("incorrect formatting on visible hyperlink text: %#v", marks)
	}
}

func TestDOCXReadExternalNumberingInstanceAndStyle(t *testing.T) {
	input := testDOCXArchive(t,
		[2]string{"_rels/.rels", testDOCXRelationships(testDOCXRelationship(1, "officeDocument", "text/main.xml"))},
		[2]string{"text/_rels/main.xml.rels", testDOCXRelationships(
			testDOCXRelationship(1, "numbering", "../numbering/shared.xml") + testDOCXRelationship(2, "styles", "layout.xml"),
		)},
		[2]string{"text/main.xml", testDOCXDocument(
			`<w:p><w:pPr><w:pStyle w:val="CustomOrdered"/></w:pPr><w:r><w:t>First</w:t></w:r></w:p>` +
				`<w:p><w:pPr><w:pStyle w:val="ListContinue"/></w:pPr><w:r><w:t>Continuation</w:t></w:r></w:p>` +
				`<w:p><w:pPr><w:numPr><w:numId w:val="37"/></w:numPr></w:pPr><w:r><w:t>Second</w:t></w:r></w:p>` +
				`<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Bullet</w:t></w:r></w:p>` +
				`<w:p><w:pPr><w:numPr><w:numId w:val="37"/></w:numPr></w:pPr><w:r><w:t>Continued numbering</w:t></w:r></w:p>` +
				`<w:p><w:pPr><w:numPr><w:numId w:val="2"/></w:numPr></w:pPr><w:r><w:t>Restart</w:t></w:r></w:p>`,
		)},
		[2]string{"numbering/shared.xml", `<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
			<w:abstractNum w:abstractNumId="93"><w:lvl w:ilvl="0"><w:start w:val="5"/><w:numFmt w:val="decimal"/></w:lvl></w:abstractNum>
			<w:abstractNum w:abstractNumId="4"><w:lvl w:ilvl="0"><w:numFmt w:val="bullet"/></w:lvl></w:abstractNum>
			<w:num w:numId="1"><w:abstractNumId w:val="4"/></w:num>
			<w:num w:numId="2"><w:abstractNumId w:val="93"/><w:lvlOverride w:ilvl="0"><w:lvl w:ilvl="0"><w:start w:val="18"/><w:numFmt w:val="upperRoman"/></w:lvl><w:startOverride w:val="0"/></w:lvlOverride></w:num>
			<w:num w:numId="37"><w:abstractNumId w:val="93"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="7"/></w:lvlOverride></w:num>
		</w:numbering>`},
		[2]string{"text/layout.xml", `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
			<w:style w:type="paragraph" w:styleId="CustomOrdered"><w:basedOn w:val="BaseList"/></w:style>
			<w:style w:type="paragraph" w:styleId="BaseList"><w:pPr><w:numPr><w:numId w:val="37"/></w:numPr></w:pPr></w:style>
		</w:styles>`},
	)
	got, err := ImportDOCX(input)
	if err != nil {
		t.Fatal(err)
	}
	lists := got.Content.Content
	if len(lists) != 4 {
		t.Fatalf("imported %d blocks, want four lists", len(lists))
	}
	for i, want := range []struct {
		kind  string
		start int
		items int
	}{
		{document.TypeOrderedList, 7, 2},
		{document.TypeBulletList, 1, 1},
		{document.TypeOrderedList, 9, 1},
		{document.TypeOrderedList, 0, 1},
	} {
		start, _ := orderedListStart(lists[i])
		if lists[i].Type != want.kind || start != want.start || len(lists[i].Content) != want.items {
			t.Fatalf("list %d = %s start=%d items=%d, want %+v", i, lists[i].Type, start, len(lists[i].Content), want)
		}
	}
	if c := lists[0].Content[0].Content; len(c) != 2 || string(c[1].TextRunes()) != "Continuation" {
		t.Fatalf("list item continuation is missing: %#v", c)
	}
}

func TestDOCXExportRelationshipsAndCanonicalFlatList(t *testing.T) {
	env := document.NewEnvelope()
	first := document.NewParagraph("a")
	first.Content = []*document.Node{document.NewText("caf"), document.NewText("e"), document.NewText("\u0301\nline\t2")}
	next := document.NewHeading("b", 2)
	next.Content = []*document.Node{document.NewText("Continuation", document.Mark{Type: document.MarkCode}, document.Mark{Type: document.MarkBold})}
	last := document.NewParagraph("c")
	last.Content = []*document.Node{document.NewText("Restart")}
	env.Content.Content = []*document.Node{
		{Type: document.TypeOrderedList, Attrs: map[string]any{"start": float64(5)}, Content: []*document.Node{
			{Type: document.TypeListItem, Content: []*document.Node{first, next}},
		}},
		{Type: document.TypeOrderedList, Content: []*document.Node{
			{Type: document.TypeListItem, Content: []*document.Node{last}},
		}},
	}

	data, err := ExportDOCX(env)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := openDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	var rels docxRelationships
	if present, err := pkg.readXML("word/_rels/document.xml.rels", &rels); err != nil || !present {
		t.Fatalf("missing main document relationships: %v", err)
	}
	for name, target := range map[string]string{"styles": "word/styles.xml", "numbering": "word/numbering.xml"} {
		if linked := rels.part("word/document.xml", name); linked != target || pkg.files[linked] == nil {
			t.Fatalf("package does not link %s from main document: %q", target, linked)
		}
	}
	var numbering docxNumbering
	if _, err := pkg.readXML("word/numbering.xml", &numbering); err != nil {
		t.Fatal(err)
	}
	if lists := numbering.resolve(false); len(lists) != 2 || lists[docxListKey{1, 0}].start != 5 || lists[docxListKey{2, 0}].start != 1 {
		t.Fatalf("missing independent numbering definitions: %#v", lists)
	}

	got, err := ImportDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	lists := got.Content.Content
	if len(lists) != 2 || len(lists[0].Content) != 1 || len(lists[0].Content[0].Content) != 2 {
		t.Fatalf("flat item boundaries were lost: %#v", lists)
	}
	if start, explicit := orderedListStart(lists[0]); !explicit || start != 5 {
		t.Fatalf("imported list start = %d, explicit = %t", start, explicit)
	}
	blocks := lists[0].Content[0].Content
	if text := string(blocks[0].TextRunes()); text != "café\nline\t2" || blocks[1].Level() != 2 {
		t.Fatalf("imported text = %q or continuation heading changed", text)
	}
	if len(first.Content) != 3 || first.Content[1].Text != "e" {
		t.Fatal("export changed its input")
	}
	reexport, err := ExportDOCX(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, reexport) {
		t.Fatal("flat lists and adjacent runs are not byte-stable")
	}
}

func TestDOCXImportBoundsCompressedAndAggregateXML(t *testing.T) {
	if _, err := ImportDOCX(make([]byte, MaxDOCXBytes+1)); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized archive = %v, want ErrInputTooLarge", err)
	}
	const documentPart = "<document/>"
	const auxiliaryPart = "<styles/>"
	raw := testDOCXArchive(t, [2]string{"word/document.xml", documentPart}, [2]string{"word/styles.xml", auxiliaryPart})
	pkg, err := openDOCX(raw)
	if err != nil {
		t.Fatal(err)
	}
	pkg.remaining = int64(len(documentPart) + len(auxiliaryPart) - 1)
	var doc, styles struct{}
	if _, err := pkg.readXML("word/document.xml", &doc); err != nil {
		t.Fatal(err)
	}
	if _, err := pkg.readXML("word/styles.xml", &styles); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized XML aggregate = %v, want ErrInputTooLarge", err)
	}
}

func TestDOCXLegacyUnlinkedNumberingRemainsReadable(t *testing.T) {
	raw := testDOCXArchive(t,
		[2]string{"word/document.xml", testDOCXDocument(`<w:p><w:pPr><w:numPr><w:numId w:val="2"/></w:numPr></w:pPr><w:r><w:t>Legacy list</w:t></w:r></w:p>`)},
		[2]string{"word/numbering.xml", `<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:abstractNum w:abstractNumId="1"><w:lvl w:ilvl="0"><w:numFmt w:val="decimal"/></w:lvl></w:abstractNum><w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num></w:numbering>`},
	)
	got, err := ImportDOCX(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Content.Content) != 1 || got.Content.Content[0].Type != document.TypeOrderedList || !strings.HasPrefix(ExportText(got), "1. Legacy list") {
		t.Fatalf("legacy list was not read: %q", ExportText(got))
	}
}
