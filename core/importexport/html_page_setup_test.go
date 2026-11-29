package importexport

import (
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestHTMLGrovePageSetupRoundTripAndText(t *testing.T) {
	env, err := ImportHTML(`<p>Body</p><table><tr><td>Cell</td></tr></table>`)
	if err != nil {
		t.Fatal(err)
	}
	setup := document.DefaultPageSetup()
	setup.MarginTopTwips = 901
	setup.Header = "Lead <script>\nCafe\u0301\t  text"
	setup.Footer = "Footer & notes"
	env.SchemaVersion = document.PageSetupSchemaVersion
	env.PageSetup = &setup
	markup := ExportHTML(env)
	for _, want := range []string{`data-margin-top-twips="901"`, `padding:45.05pt 72pt 72pt 72pt`, `Lead &lt;script&gt;`, `Footer &amp; notes`} {
		if !strings.Contains(markup, want) {
			t.Fatalf("export missing %q: %s", want, markup)
		}
	}
	reopened, err := ImportHTML(markup)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.SchemaVersion != document.PageSetupSchemaVersion || reopened.PageSetup == nil || *reopened.PageSetup != setup {
		t.Fatalf("reopened HTML page setup = %+v (version %d), want %+v", reopened.PageSetup, reopened.SchemaVersion, &setup)
	}
	if len(reopened.Content.Content) != 2 || reopened.Content.Content[1].Type != document.TypeTable {
		t.Fatalf("header/footer leaked into the body or the table was lost: %+v", reopened.Content.Content)
	}
	if actual := ExportHTML(reopened); actual != markup {
		t.Fatalf("reexported page differs: %s", actual)
	}
	if actual := ExportText(reopened); actual != setup.Header+"\nBody\nCell\n"+setup.Footer {
		t.Fatalf("plain-text page = %q", actual)
	}
}

func TestHTMLPageWrapperFallsBackToExistingSanitizer(t *testing.T) {
	for _, markup := range []string{
		`<section data-grove-page="1" style="width:20in"><div><p>Body</p><script>discard</script></div></section>`,
		`<section data-grove-page="1" data-width-twips="12240" data-height-twips="15840" data-margin-top-twips="0" data-margin-right-twips="0" data-margin-bottom-twips="0" data-margin-left-twips="0"><header><script>discard</script></header><div><p>Body</p></div></section>`,
	} {
		env, err := ImportHTML(markup)
		if err != nil {
			t.Fatal(err)
		}
		if env.PageSetup != nil || env.SchemaVersion != document.SchemaVersion || ExportText(env) != "Body" {
			t.Fatalf("invalid wrapper did not sanitize as ordinary HTML: %+v", env)
		}
	}
}
