package importexport

import (
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestHTMLTableRoundTrip(t *testing.T) {
	const input = `<main><p>Intro</p><table id="source" style="width:100%"><thead><tr><th scope="col"><strong>Item</strong></th><th>Count</th></tr></thead><tbody><tr><td><h3>Notes</h3><p><em>Detail</em> <a href="https://example.test">link</a></p><ol start="2"><li>First</li></ol></td><td rowspan="1"><script>omit</script><svg><text>omit</text></svg><a href="file:///notes.txt">plain</a></td></tr></tbody></table><p>Tail</p></main>`
	const want = `<p>Intro</p><table><tbody><tr><th><p><strong>Item</strong></p></th><th><p>Count</p></th></tr><tr><td><h3>Notes</h3><p><em>Detail</em> <a href="https://example.test">link</a></p><ol start="2"><li><p>First</p></li></ol></td><td><p>plain</p></td></tr></tbody></table><p>Tail</p>`

	env, err := ImportHTML(input)
	if err != nil {
		t.Fatal(err)
	}
	if env.SchemaVersion != document.TableSchemaVersion {
		t.Fatalf("schema version = %d, want %d", env.SchemaVersion, document.TableSchemaVersion)
	}
	if _, _, err := document.EncodeNewSnapshot(env); err != nil {
		t.Fatalf("import did not pass authored validation: %v", err)
	}
	if len(env.Content.Content) != 3 {
		t.Fatalf("imported %d top-level blocks, want 3", len(env.Content.Content))
	}
	table := env.Content.Content[1]
	if table.Type != document.TypeTable || table.ID() == "" || table.ID() == "source" || len(table.Attrs) != 1 {
		t.Fatalf("imported table has wrong type or attributes: %+v", table)
	}
	if got := ExportHTML(env); got != want {
		t.Fatalf("HTML = %s\nwant   %s", got, want)
	}
	reopened, err := ImportHTML(want)
	if err != nil {
		t.Fatal(err)
	}
	if got := ExportHTML(reopened); got != want {
		t.Fatalf("reopened HTML = %s\nwant            %s", got, want)
	}
}

func TestHTMLTableFlattensUnsupportedStructure(t *testing.T) {
	for _, tc := range []struct {
		name string
		html string
		want string
	}{
		{"row span", `<table><tr><td rowspan="2">first</td><td>second</td></tr><tr><td>last</td></tr></table>`, "first\nsecond\nlast"},
		{"column span", `<table><tr><td colspan="2">wide</td></tr><tr><td>one</td><td>two</td></tr></table>`, "wide\none\ntwo"},
		{"ragged", `<table><tr><td>left</td><td>right</td></tr><tr><td>last</td></tr></table>`, "left\nright\nlast"},
		{"caption", `<table><caption>Legend</caption><tr><td>Cell</td></tr></table>`, "Legend\nCell"},
		{"rows over limit", "<table>" + strings.Repeat("<tr><td>row</td></tr>", document.MaxTableRows) + "<tr><td>last row</td></tr></table>", strings.Repeat("row\n", document.MaxTableRows) + "last row"},
		{"columns over limit", "<table><tr>" + strings.Repeat("<td>cell</td>", document.MaxTableCols) + "<td>last cell</td></tr></table>", strings.Repeat("cell\n", document.MaxTableCols) + "last cell"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := ImportHTML(tc.html)
			if err != nil {
				t.Fatal(err)
			}
			if env.SchemaVersion != document.SchemaVersion {
				t.Fatalf("flattened schema version = %d, want %d", env.SchemaVersion, document.SchemaVersion)
			}
			if err := document.Validate(env); err != nil {
				t.Fatalf("flattened snapshot is invalid: %v", err)
			}
			if got := ExportText(env); got != tc.want {
				t.Fatalf("flattened text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHTMLNestedTableFlattensInsideCell(t *testing.T) {
	env, err := ImportHTML(`<table><tr><td>start<table><tr><td>first</td><td>second</td></tr></table>end</td></tr></table>`)
	if err != nil {
		t.Fatal(err)
	}
	if err := document.Validate(env); err != nil {
		t.Fatalf("invalid snapshot: %v", err)
	}
	const want = `<table><tbody><tr><td><p>start</p><p>first</p><p>second</p><p>end</p></td></tr></tbody></table>`
	if got := ExportHTML(env); got != want {
		t.Fatalf("HTML = %q, want %q", got, want)
	}
}

func TestTableTextAndDOCXKeepCellContents(t *testing.T) {
	env, err := ImportHTML(`<p>Before</p><table><tr><th>First</th><th>Second</th></tr><tr><td><strong>Bold</strong><ul><li>List item</li></ul></td><td><h2>Heading</h2></td></tr></table><p>After</p>`)
	if err != nil {
		t.Fatal(err)
	}
	const wantText = "Before\nFirst\nSecond\nBold\n- List item\nHeading\nAfter"
	if got := ExportText(env); got != wantText {
		t.Fatalf("text = %q, want %q", got, wantText)
	}
	data, err := ExportDOCX(env)
	if err != nil {
		t.Fatal(err)
	}
	flat, err := ImportDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	const wantDOCX = `<p>Before</p><p>First</p><p>Second</p><p><strong>Bold</strong></p><p>List item</p><h2>Heading</h2><p>After</p>`
	if got := ExportHTML(flat); got != wantDOCX {
		t.Fatalf("flattened DOCX = %q, want %q", got, wantDOCX)
	}
}
