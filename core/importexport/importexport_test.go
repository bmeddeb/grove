package importexport

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func sample(withLink bool) *document.Envelope {
	e := document.NewEnvelope()
	para := &document.Node{Type: document.TypeParagraph, Attrs: map[string]any{"id": "p1"}, Content: []*document.Node{
		{Type: document.TypeText, Text: "Hello "},
		{Type: document.TypeText, Text: "bold", Marks: []document.Mark{{Type: document.MarkBold}}},
		{Type: document.TypeText, Text: " it", Marks: []document.Mark{{Type: document.MarkItalic}}},
		{Type: document.TypeText, Text: " code", Marks: []document.Mark{{Type: document.MarkCode}}},
	}}
	if withLink {
		para.Content = append(para.Content, &document.Node{Type: document.TypeText, Text: " link", Marks: []document.Mark{{Type: document.MarkLink, Attrs: map[string]any{"href": "https://x.com"}}}})
	}
	head := &document.Node{Type: document.TypeHeading, Attrs: map[string]any{"id": "h1", "level": 2}, Content: []*document.Node{{Type: document.TypeText, Text: "Title"}}}
	bullet := &document.Node{Type: document.TypeBulletList, Content: []*document.Node{
		{Type: document.TypeListItem, Content: []*document.Node{{Type: document.TypeParagraph, Attrs: map[string]any{"id": "b1"}, Content: []*document.Node{{Type: document.TypeText, Text: "one"}}}}},
		{Type: document.TypeListItem, Content: []*document.Node{{Type: document.TypeParagraph, Attrs: map[string]any{"id": "b2"}, Content: []*document.Node{{Type: document.TypeText, Text: "two"}}}}},
	}}
	ordered := &document.Node{Type: document.TypeOrderedList, Content: []*document.Node{
		{Type: document.TypeListItem, Content: []*document.Node{{Type: document.TypeParagraph, Attrs: map[string]any{"id": "o1"}, Content: []*document.Node{{Type: document.TypeText, Text: "first"}}}}},
	}}
	e.Content.Content = []*document.Node{para, head, bullet, ordered}
	return e
}

func TestHTMLRoundTrip(t *testing.T) {
	env := sample(true)
	h1 := ExportHTML(env)
	imp, err := ImportHTML(h1)
	if err != nil {
		t.Fatal(err)
	}
	h2 := ExportHTML(imp)
	if h1 != h2 {
		t.Fatalf("HTML round-trip mismatch:\n%s\n%s", h1, h2)
	}
}

func TestTextExport(t *testing.T) {
	env := sample(false)
	txt := ExportText(env)
	for _, want := range []string{"Hello", "Title", "- one", "- two", "1. first"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("text missing %q:\n%s", want, txt)
		}
	}
}

func TestDOCXRoundTrip(t *testing.T) {
	env := sample(false) // DOCX subset excludes links
	d1, err := ExportDOCX(env)
	if err != nil {
		t.Fatal(err)
	}
	imp, err := ImportDOCX(d1)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := ExportDOCX(imp)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(d1, d2) {
		t.Fatal("DOCX round-trip mismatch")
	}
}

func TestImportSanitizes(t *testing.T) {
	env, err := ImportHTML(`<p>hi <strong>bold</strong> <script>alert(1)</script><a href="javascript:alert(1)">bad</a> <a href="https://ok.com">good</a></p>`)
	if err != nil {
		t.Fatal(err)
	}
	htmlOut := ExportHTML(env)
	if strings.Contains(htmlOut, "alert") {
		t.Fatalf("script survived: %s", htmlOut)
	}
	if strings.Contains(htmlOut, "javascript:") {
		t.Fatalf("unsafe link survived: %s", htmlOut)
	}
	if !strings.Contains(htmlOut, "https://ok.com") {
		t.Fatalf("safe link dropped: %s", htmlOut)
	}
}