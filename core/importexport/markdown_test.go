package importexport

import (
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func mdPara(runs ...*document.Node) *document.Node {
	return &document.Node{Type: document.TypeParagraph, Attrs: map[string]any{"id": "p"}, Content: runs}
}

func mdText(s string, marks ...document.Mark) *document.Node {
	return &document.Node{Type: document.TypeText, Text: s, Marks: marks}
}

func mdEnvelope(blocks ...*document.Node) *document.Envelope {
	e := document.NewEnvelope()
	e.Content.Content = blocks
	return e
}

func TestMarkdownExport(t *testing.T) {
	bold := document.Mark{Type: document.MarkBold}
	italic := document.Mark{Type: document.MarkItalic}
	code := document.Mark{Type: document.MarkCode}
	link := document.Mark{Type: document.MarkLink, Attrs: map[string]any{"href": "https://x.com"}}

	listItem := func(blocks ...*document.Node) *document.Node {
		return &document.Node{Type: document.TypeListItem, Content: blocks}
	}
	nested := &document.Node{Type: document.TypeBulletList, Content: []*document.Node{
		listItem(mdPara(mdText("deep"))),
	}}
	bullet := &document.Node{Type: document.TypeBulletList, Content: []*document.Node{
		listItem(mdPara(mdText("one"))),
		listItem(mdPara(mdText("two")), nested),
	}}
	ordered := &document.Node{Type: document.TypeOrderedList, Attrs: map[string]any{"start": 3}, Content: []*document.Node{
		listItem(mdPara(mdText("first"))),
		listItem(mdPara(mdText("second"))),
	}}
	table := &document.Node{Type: document.TypeTable, Content: []*document.Node{
		{Type: document.TypeTableRow, Content: []*document.Node{
			{Type: document.TypeTableHeader, Content: []*document.Node{mdPara(mdText("Name"))}},
			{Type: document.TypeTableHeader, Content: []*document.Node{mdPara(mdText("Value"))}},
		}},
		{Type: document.TypeTableRow, Content: []*document.Node{
			{Type: document.TypeTableCell, Content: []*document.Node{mdPara(mdText("Grove"))}},
			{Type: document.TypeTableCell, Content: []*document.Node{mdPara(mdText("1"))}},
		}},
	}}
	image := &document.Node{Type: document.TypeImage, Attrs: map[string]any{"id": "i", "assetId": "a1", "alt": "A diagram"}}

	cases := []struct {
		name string
		env  *document.Envelope
		want string
	}{
		{
			name: "headings_and_paragraph",
			env: mdEnvelope(
				&document.Node{Type: document.TypeHeading, Attrs: map[string]any{"id": "h", "level": 1}, Content: []*document.Node{mdText("Title")}},
				mdPara(mdText("Hello world")),
			),
			want: "# Title\n\nHello world",
		},
		{
			name: "marks",
			env: mdEnvelope(mdPara(
				mdText("Hello "), mdText("bold", bold), mdText(" "), mdText("it", italic),
				mdText(" "), mdText("code", code), mdText(" "), mdText("link", link),
			)),
			want: "Hello **bold** *it* `code` [link](https://x.com)",
		},
		{
			name: "nested_lists",
			env:  mdEnvelope(bullet, ordered),
			want: "- one\n- two\n\n  - deep\n\n3. first\n4. second",
		},
		{
			name: "table",
			env:  mdEnvelope(table),
			want: "| Name | Value |\n| --- | --- |\n| Grove | 1 |",
		},
		{
			name: "image_alt",
			env:  mdEnvelope(image),
			want: "A diagram",
		},
		{
			name: "hard_break",
			env:  mdEnvelope(mdPara(mdText("line1\nline2"))),
			want: "line1  \nline2",
		},
		{
			name: "escaping",
			env:  mdEnvelope(mdPara(mdText("a*b_c`d[e]|f\\g"))),
			want: "a\\*b\\_c\\`d\\[e\\]\\|f\\\\g",
		},
		{
			name: "code_with_backticks",
			env:  mdEnvelope(mdPara(mdText("a`b", code))),
			want: "`` a`b ``",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExportMarkdown(tc.env)
			if got != tc.want {
				t.Fatalf("markdown mismatch:\n got %q\nwant %q", got, tc.want)
			}
		})
	}

	t.Run("page_header_footer", func(t *testing.T) {
		env := mdEnvelope(mdPara(mdText("Body")))
		env.PageSetup = &document.PageSetup{Header: "Top", Footer: "Bottom"}
		got := ExportMarkdown(env)
		want := "Top\n\nBody\n\nBottom"
		if got != want {
			t.Fatalf("page setup markdown: got %q want %q", got, want)
		}
	})
}

func TestMarkdownDeterminismAndLinks(t *testing.T) {
	env := sample(true)
	first := ExportMarkdown(env)
	for i := 0; i < 8; i++ {
		if got := ExportMarkdown(env); got != first {
			t.Fatalf("nondeterministic markdown on call %d:\n%q\n%q", i, got, first)
		}
	}

	unsafe := mdEnvelope(mdPara(mdText("bad", document.Mark{Type: document.MarkLink, Attrs: map[string]any{"href": "javascript:alert(1)"}})))
	got := ExportMarkdown(unsafe)
	if got != "bad" || strings.Contains(got, "javascript:") {
		t.Fatalf("unsafe link not stripped: %q", got)
	}

	safe := mdEnvelope(mdPara(mdText("good", document.Mark{Type: document.MarkLink, Attrs: map[string]any{"href": "https://ok.com"}})))
	if got := ExportMarkdown(safe); got != "[good](https://ok.com)" {
		t.Fatalf("safe link dropped: %q", got)
	}

	pipeTable := &document.Node{Type: document.TypeTable, Content: []*document.Node{
		{Type: document.TypeTableRow, Content: []*document.Node{
			{Type: document.TypeTableHeader, Content: []*document.Node{mdPara(mdText("a|b"))}},
		}},
	}}
	if got := ExportMarkdown(mdEnvelope(pipeTable)); !strings.Contains(got, "a\\|b") {
		t.Fatalf("table pipe not escaped: %q", got)
	}
}