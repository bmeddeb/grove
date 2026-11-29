package importexport

import (
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestImageExportsPreserveAltText(t *testing.T) {
	base := document.NewEnvelope()
	p := document.NewParagraph("title")
	p.Content = []*document.Node{document.NewText("Before")}
	base.Content.Content = []*document.Node{p}
	const alt = "Label <img> & details"
	env, err := document.Apply(base, document.Command{
		Type: document.CmdInsertImage, NewID: "figure", AssetID: "asset", Alt: alt,
	})
	if err != nil {
		t.Fatal(err)
	}
	const wantText = "Before\n" + alt
	if got := ExportText(env); got != wantText {
		t.Fatalf("text export = %q, want %q", got, wantText)
	}
	const wantHTML = "<p>Before</p><p>Label &lt;img&gt; &amp; details</p>"
	if got := ExportHTML(env); got != wantHTML {
		t.Fatalf("HTML export = %q, want %q", got, wantHTML)
	}
	data, err := ExportDOCX(env)
	if err != nil {
		t.Fatal(err)
	}
	converted, err := ImportDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := ExportText(converted); got != wantText {
		t.Fatalf("DOCX text = %q, want %q", got, wantText)
	}
}
