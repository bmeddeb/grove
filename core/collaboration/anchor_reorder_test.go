package collaboration

import (
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

// A range covering two combining marks stays live when removing a mark lets NFC
// reorder them past the original endpoints; the range is the smallest contiguous
// accepted span covering both survivors, not an endpoint-derived inversion
// (GROVE-167). q,U+0315 (plain) + U+0316 (bold); remove bold -> q,U+0316,U+0315.
func TestAnchorRangeSurvivesMarkReorder(t *testing.T) {
	base := snapshot(&document.Node{
		Type: document.TypeParagraph, Attrs: map[string]any{"id": "p1"},
		Content: []*document.Node{
			document.NewText("q̕"),
			document.NewText("̖", document.Mark{Type: document.MarkBold}),
		},
	})
	cmd := document.Command{
		Type: document.CmdFormatRange, Target: document.Target{NodeID: "p1", From: 2, To: 3},
		Mark: document.MarkBold, Action: document.FormatRemove,
	}
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 1, To: 3}, []Transition{tr})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if orphaned {
		t.Fatalf("range orphaned though both marks survive: %+v", got)
	}
	if want := (Anchor{NodeID: "p1", From: 1, To: 3}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	block, _ := findBlock(tr.After, "p1")
	text := readInline(block).text
	if text[got.From] != '̖' || text[got.To-1] != '̕' {
		t.Fatalf("range covers %U..%U, want U+0316..U+0315", text[got.From], text[got.To-1])
	}
}

// A standalone combining mark keeps its own occurrence when a precomposed rune
// decomposes to an identical mark: the anchor follows the second acute, not the
// first (GROVE-168). é,U+0301,Z + insert U+0323 at 1 -> ẹ,U+0301,U+0301,Z.
func TestAnchorDuplicateAccentIdentity(t *testing.T) {
	base := snapshot(paragraph("p1", "é́Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 1, 1, "̣")
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 1, To: 2}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 2, To: 3}); got != want {
		t.Fatalf("got %+v want %+v (the standalone acute is the second)", got, want)
	}
	block, _ := findBlock(tr.After, "p1")
	text := readInline(block).text
	if text[0] != 'ẹ' || text[1] != '́' || text[2] != '́' {
		t.Fatalf("accepted text %U, want ẹ,U+0301,U+0301,Z", text)
	}
}

// An anchored precomposed rune whose surviving components spread across several
// accepted code points spans them all (GROVE-168). é,U+0323,Z + insert x ->
// ẹ,U+0301,Z,x; the é anchor covers ẹ and the released acute.
func TestAnchorPrecomposedSpansMultiple(t *testing.T) {
	base := snapshot(paragraph("p1", "ẹ́Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 3, 3, "x")
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 0, To: 1}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 0, To: 2}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}
