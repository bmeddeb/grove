package importexport

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestPDFStructureAndDeterminism(t *testing.T) {
	env, err := ImportHTML(`<h1>Café launch</h1><p><strong>Bold</strong> <em>italic</em> <code>ready()</code><br>Second line
<a href="https://example.test/plan?a=(b)">Read the plan</a></p>
<ol start="4"><li>First item<ul><li>Nested item</li></ul></li><li>Second item</li></ol>
<table><tr><th>Owner</th><th>Task</th></tr><tr><td>Maya</td><td>` + strings.Repeat("Long table cell text. ", 240) + `</td></tr></table>`)
	if err != nil {
		t.Fatal(err)
	}
	env.SchemaVersion = document.PageSetupSchemaVersion
	env.PageSetup = &document.PageSetup{
		WidthTwips: 10080, HeightTwips: 5400,
		MarginTopTwips: 720, MarginBottomTwips: 720, MarginLeftTwips: 540, MarginRightTwips: 540,
		Header: "Launch report", Footer: "For team review",
	}
	pdf, err := ExportPDF(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ExportPDF(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pdf, second) {
		t.Fatal("repeated export of the same document produced different bytes")
	}
	for _, want := range []string{"/MediaBox [ 0 0 504.00 270.00 ]", "/FontFile2", "/ToUnicode", `/URI (https://example.test/plan?a=\(b\))`} {
		if !bytes.Contains(pdf, []byte(want)) {
			t.Errorf("PDF is missing %s", want)
		}
	}
	countStart := bytes.Index(pdf, []byte("/Count "))
	if countStart < 0 {
		t.Fatal("PDF page tree has no count")
	}
	pages, err := strconv.Atoi(strings.Fields(string(pdf[countStart+len("/Count "):]))[0])
	if err != nil || pages < 2 {
		t.Fatalf("expected a paginated table, got %d pages: %v", pages, err)
	}
	assertPDFTrailer(t, pdf)
}

func TestPDFEmbedsResolvedImageAndUsesAltFallback(t *testing.T) {
	env := document.NewEnvelope()
	env.SchemaVersion = document.ImageSchemaVersion
	for i, id := range []string{"stored-image", "stored-image", "unavailable-image"} {
		env.Content.Content = append(env.Content.Content, &document.Node{
			Type: document.TypeImage, Attrs: map[string]any{
				"id": "figure-" + strconv.Itoa(i), "assetId": id, "alt": "Image description",
			},
		})
	}
	var raster bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	if err := png.Encode(&raster, img); err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	pdf, err := ExportPDF(env, func(id string) ([]byte, error) {
		calls[id]++
		if id == "stored-image" {
			return raster.Bytes(), nil
		}
		return []byte("invalid image"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdf, []byte("/Subtype /Image")) || !bytes.Contains(pdf, []byte("/FontFile2")) {
		t.Fatal("expected both an embedded image and text for the unavailable image")
	}
	if calls["stored-image"] != 1 || calls["unavailable-image"] != 1 {
		t.Fatalf("unexpected asset requests: %v", calls)
	}
	assertPDFTrailer(t, pdf)
}

func assertPDFTrailer(t *testing.T, pdf []byte) {
	t.Helper()
	trailer := bytes.LastIndex(pdf, []byte("startxref\n"))
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) || trailer == -1 || !bytes.HasSuffix(bytes.TrimSpace(pdf), []byte("%%EOF")) {
		t.Fatal("missing PDF header or trailer")
	}
	offset, err := strconv.Atoi(strings.Fields(string(pdf[trailer+len("startxref\n"):]))[0])
	if err != nil || offset < 0 || offset >= trailer || !bytes.HasPrefix(pdf[offset:], []byte("xref\n")) {
		t.Fatalf("invalid PDF xref offset %d: %v", offset, err)
	}
}
