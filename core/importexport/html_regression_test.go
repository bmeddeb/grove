package importexport

import (
	"encoding/json"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestHTMLExportKeepsLabelOfDisallowedLink(t *testing.T) {
	env := document.NewEnvelope()
	env.Content.Content = []*document.Node{para([]*document.Node{
		document.NewText("Plain label", document.Mark{Type: document.MarkBold}, document.Mark{
			Type: document.MarkLink, Attrs: map[string]any{"href": "ftp://example.test"},
		}),
		document.NewText(" "),
		document.NewText("Safe link", document.Mark{
			Type: document.MarkLink, Attrs: map[string]any{"href": "https://example.test/?a=1&b=2"},
		}),
	})}

	want := `<p><strong>Plain label</strong> <a href="https://example.test/?a=1&amp;b=2">Safe link</a></p>`
	if got := ExportHTML(env); got != want {
		t.Fatalf("HTML = %q, want %q", got, want)
	}
}

func TestHTMLImportPreservesMixedListItemsAndWrappedBlocks(t *testing.T) {
	src := `<main><section><h2>Title</h2><p>Intro</p><ul>
		<li>Hello <strong>world</strong> and <a href="https://example.test">link</a>.<ul><li><em>Nested</em></li></ul>Tail</li>
		<li><p>First paragraph</p><p>Second paragraph</p></li>
	</ul></section></main>`
	env, err := ImportHTML(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := document.Validate(env); err != nil {
		t.Fatalf("invalid imported snapshot: %v", err)
	}

	want := `<h2>Title</h2><p>Intro</p><ul><li><p>Hello <strong>world</strong> and <a href="https://example.test">link</a>.</p><ul><li><p><em>Nested</em></p></li></ul><p>Tail</p></li><li><p>First paragraph</p><p>Second paragraph</p></li></ul>`
	if got := ExportHTML(env); got != want {
		t.Fatalf("HTML = %q, want %q", got, want)
	}
}

func TestHTMLImportKeepsOnlySupportedHTMLAndLinkAttributes(t *testing.T) {
	src := `<p id="custom">Before<svg><foreignObject><p>Vector label</p></foreignObject></svg><math><mtext>Math label</mtext></math> <strong title="formatting">bold</strong> <a href="HTTPS://example.test" title="label">safe</a> <a xlink:href="https://example.test">plain</a> <a href="https://example.test/line&#127;break">label</a></p>`
	env, err := ImportHTML(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := document.Validate(env); err != nil {
		t.Fatalf("invalid imported snapshot: %v", err)
	}
	want := `<p>Before <strong>bold</strong> <a href="HTTPS://example.test">safe</a> plain label</p>`
	if got := ExportHTML(env); got != want {
		t.Fatalf("HTML = %q, want %q", got, want)
	}
	paragraph := env.Content.Content[0]
	if len(paragraph.Attrs) != 1 || paragraph.ID() == "custom" {
		t.Fatalf("import copied source paragraph attributes: %v", paragraph.Attrs)
	}
}

func TestHTMLAndTextPreserveOrderedListStartsAfterJSONRoundTrip(t *testing.T) {
	env, err := ImportHTML(`<ol start="5"><li>First</li><li>Second</li></ol><ol start="0"><li>Zero</li></ol><ol><li>Default</li></ol><ol start="-1"><li>Fallback</li></ol><ol start="9223372036854775807"><li>Out of range</li></ol>`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := document.CanonicalJSON(env)
	if err != nil {
		t.Fatal(err)
	}
	var decoded document.Envelope
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := document.Validate(&decoded); err != nil {
		t.Fatalf("invalid imported snapshot: %v", err)
	}

	wantHTML := `<ol start="5"><li><p>First</p></li><li><p>Second</p></li></ol><ol start="0"><li><p>Zero</p></li></ol><ol><li><p>Default</p></li></ol><ol><li><p>Fallback</p></li></ol><ol><li><p>Out of range</p></li></ol>`
	if got := ExportHTML(&decoded); got != wantHTML {
		t.Fatalf("HTML = %q, want %q", got, wantHTML)
	}
	wantText := "5. First\n6. Second\n0. Zero\n1. Default\n1. Fallback\n1. Out of range"
	if got := ExportText(&decoded); got != wantText {
		t.Fatalf("text = %q, want %q", got, wantText)
	}
}

func TestHTMLRoundTripPreservesHardBreaksInsideMarks(t *testing.T) {
	env, err := ImportHTML("<p>Soft\nwrap<br>New line<br><strong>Bold<br>line</strong></p><div><br></div>")
	if err != nil {
		t.Fatal(err)
	}

	want := `<p>Soft wrap<br>New line<br><strong>Bold<br>line</strong></p><p><br></p>`
	if got := ExportHTML(env); got != want {
		t.Fatalf("HTML = %q, want %q", got, want)
	}
	roundTrip, err := ImportHTML(want)
	if err != nil {
		t.Fatal(err)
	}
	if got := ExportHTML(roundTrip); got != want {
		t.Fatalf("round-tripped HTML = %q, want %q", got, want)
	}
}
