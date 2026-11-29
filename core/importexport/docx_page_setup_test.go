package importexport

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestDOCXPageSetupRoundTrip(t *testing.T) {
	env, err := ImportHTML(`<h1>Quarterly report</h1><p>Body</p>`)
	if err != nil {
		t.Fatal(err)
	}
	setup := document.PageSetup{
		WidthTwips: 15840, HeightTwips: 12240,
		MarginTopTwips: 1100, MarginRightTwips: 1800, MarginBottomTwips: 1300, MarginLeftTwips: 1600,
		Header: "Cafe\u0301 & partners\nLine <two>\tend", Footer: "Internal\nDraft",
	}
	env.SchemaVersion = document.PageSetupSchemaVersion
	env.PageSetup = &setup
	data, err := ExportDOCX(env)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := ImportDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := imported.PageSetup; imported.SchemaVersion != document.PageSetupSchemaVersion || got == nil || *got != setup {
		t.Fatalf("reopened page setup = %+v (version %d), want %+v", got, imported.SchemaVersion, &setup)
	}
	if got := ExportText(imported); got != setup.Header+"\nQuarterly report\nBody\n"+setup.Footer {
		t.Fatalf("plain-text export did not preserve header, body, and footer once in order: %q", got)
	}
	reexported, err := ExportDOCX(imported)
	if err != nil || !bytes.Equal(data, reexported) {
		t.Fatalf("DOCX page setup did not round trip byte-for-byte: %v", err)
	}
}

func TestDOCXPageSetupUsesFinalSectionAndExactDefaultHeader(t *testing.T) {
	const ref = ` xmlns:r="` + docxRelAttrNS + `"`
	const namespaces = ` ` + wNS
	data := testDOCXArchive(t,
		[2]string{"_rels/.rels", testDOCXRelationships(testDOCXRelationship(1, "officeDocument", "draft/main.xml"))},
		[2]string{"draft/main.xml", testDOCXDocument(
			`<w:p><w:pPr><w:sectPr><w:pgSz w:w="16000" w:h="15000"/></w:sectPr></w:pPr><w:r><w:t>Body</w:t></w:r></w:p>` +
				`<w:sectPr` + ref + `><w:headerReference r:id="rId1" w:type="first"/><w:headerReference r:id="rId4" w:type="default"/>` +
				`<w:footerReference r:id="rId5" w:type="default"/><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="0" w:left="600"/></w:sectPr>`,
		)},
		[2]string{"draft/_rels/main.xml.rels", testDOCXRelationships(
			testDOCXRelationship(1, "header", "first.xml") +
				testDOCXRelationship(4, "header", "../parts/default.xml") +
				`<Relationship Id="rId5" Type="` + docxRelNamespace + `footer" Target="external.xml" TargetMode="External"/>`,
		)},
		[2]string{"draft/first.xml", `<w:hdr` + namespaces + `><w:p><w:r><w:t>First page</w:t></w:r></w:p></w:hdr>`},
		[2]string{"parts/default.xml", `<w:hdr` + namespaces + `><w:p><w:r><w:t>Running</w:t></w:r></w:p><w:p/><w:p><w:r><w:t>Header</w:t></w:r></w:p></w:hdr>`},
		[2]string{"draft/external.xml", `<w:ftr` + namespaces + `><w:p><w:r><w:t>External</w:t></w:r></w:p></w:ftr>`},
	)
	env, err := ImportDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	want := document.DefaultPageSetup()
	want.WidthTwips, want.HeightTwips = 11906, 16838
	want.MarginTopTwips, want.MarginLeftTwips = 0, 600
	want.Header = "Running\n\nHeader"
	if got := env.PageSetup; got == nil || *got != want {
		t.Fatalf("final section page setup = %+v, want %+v", got, &want)
	}
}

func TestDOCXFinalSectionInheritsOnlyMissingDefaultStoryReferences(t *testing.T) {
	const ref = ` xmlns:r="` + docxRelAttrNS + `"`
	const preceding = `<w:p><w:pPr><w:sectPr` + ref + `><w:headerReference w:type="default" r:id="rId1"/><w:footerReference w:type="default" r:id="rId2"/>` +
		`<w:pgSz w:w="16000" w:h="15000"/></w:sectPr></w:pPr><w:r><w:t>First section</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:sectPr` + ref + `><w:headerReference w:type="default" r:id="rId3"/><w:pgMar w:top="400"/></w:sectPr></w:pPr></w:p>`
	const geometry = `<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1000"/>`
	for _, tc := range []struct {
		name        string
		lastSection string
		wantPage    bool
		wantFooter  string
	}{
		{"linked defaults", `<w:sectPr>` + geometry + `</w:sectPr>`, true, "Earlier footer"},
		{"explicit external footer takes precedence", `<w:sectPr` + ref + `><w:footerReference w:type="default" r:id="rId4"/>` + geometry + `</w:sectPr>`, true, ""},
		{"no final section", "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			story := func(root, text string) string {
				return `<w:` + root + ` ` + wNS + `><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:` + root + `>`
			}
			raw := testDOCXArchive(t,
				[2]string{"word/document.xml", testDOCXDocument(preceding + `<w:p/>` + tc.lastSection)},
				[2]string{"word/_rels/document.xml.rels", testDOCXRelationships(
					testDOCXRelationship(1, "header", "old.xml") +
						testDOCXRelationship(2, "footer", "footer.xml") +
						testDOCXRelationship(3, "header", "current.xml") +
						`<Relationship Id="rId4" Type="` + docxRelNamespace + `footer" Target="external.xml" TargetMode="External"/>`,
				)},
				[2]string{"word/old.xml", story("hdr", "Earlier header")},
				[2]string{"word/current.xml", story("hdr", "Latest header")},
				[2]string{"word/footer.xml", story("ftr", "Earlier footer")},
				[2]string{"word/external.xml", story("ftr", "Do not import")},
			)
			env, err := ImportDOCX(raw)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.wantPage {
				if env.PageSetup != nil || env.SchemaVersion != document.SchemaVersion {
					t.Fatalf("preceding sections changed layout without a final section: %+v", env.PageSetup)
				}
				return
			}
			want := document.DefaultPageSetup()
			want.WidthTwips, want.HeightTwips, want.MarginTopTwips = 11906, 16838, 1000
			want.Header, want.Footer = "Latest header", tc.wantFooter
			if got := env.PageSetup; got == nil || *got != want || env.SchemaVersion != document.PageSetupSchemaVersion {
				t.Fatalf("final section page setup = %+v, want %+v", got, &want)
			}
		})
	}
}

func TestDOCXInvalidPageSetupKeepsBodyReadable(t *testing.T) {
	for _, sect := range []string{
		`<w:sectPr/>`,
		`<w:sectPr><w:pgSz w:w="100" w:h="100"/></w:sectPr>`,
		`<w:sectPr><w:pgSz w:w="broken" w:h="16838"/></w:sectPr>`,
		`<w:sectPr><w:pgMar w:left="12240"/></w:sectPr>`,
	} {
		data := testDOCXArchive(t, [2]string{"word/document.xml", testDOCXDocument(`<w:p><w:r><w:t>Readable</w:t></w:r></w:p>` + sect)})
		env, err := ImportDOCX(data)
		if err != nil {
			t.Fatal(err)
		}
		if env.PageSetup != nil || env.SchemaVersion != document.SchemaVersion || ExportText(env) != "Readable" {
			t.Fatalf("unsupported layout %q altered body or version: %+v", sect, env)
		}
	}
}

func TestDOCXRunningStoryUsesArchiveXMLBudget(t *testing.T) {
	archive := testDOCXArchive(t, [2]string{"word/header.xml", `<w:hdr ` + wNS + `><w:p><w:r><w:t>` + strings.Repeat("x", 128) + `</w:t></w:r></w:p></w:hdr>`})
	pkg, err := openDOCX(archive)
	if err != nil {
		t.Fatal(err)
	}
	pkg.remaining = 100
	if _, err := readDOCXRunningText(pkg, "word/header.xml", "hdr"); err != ErrInputTooLarge {
		t.Fatalf("running story budget error = %v", err)
	}
}
