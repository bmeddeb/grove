package collaboration

import (
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

// A collapsed anchor at the start of a non-empty replacement stays immediately
// before it, while a pure insertion at the same point still follows the inserted
// text (GROVE-163 vs GROVE-161).
func TestAnchorCollapsedAtReplacementStart(t *testing.T) {
	base := snapshot(paragraph("p1", "abcd"))
	replace := textCommand(document.CmdReplaceText, "p1", 1, 3, "XY")
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 1, To: 1}, []Transition{accepted(t, base, replace)})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 1, To: 1}); got != want {
		t.Fatalf("replacement start: got %+v want %+v", got, want)
	}

	insert := textCommand(document.CmdInsertText, "p1", 1, 1, "XY")
	got, orphaned, err = TransformAnchor(Anchor{NodeID: "p1", From: 1, To: 1}, []Transition{accepted(t, base, insert)})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 3, To: 3}); got != want {
		t.Fatalf("pure insertion: got %+v want %+v", got, want)
	}
}

// Runs whose marks are the same set in a different order — as a historical
// decoded snapshot preserves — compose like the executor's sorted marks, while
// genuinely different marks stay separate (GROVE-164).
func TestAnchorHistoricalMarkOrder(t *testing.T) {
	marked := func(text string, types ...string) *document.Node {
		var marks []document.Mark
		for _, ty := range types {
			marks = append(marks, document.Mark{Type: ty})
		}
		return document.NewText(text, marks...)
	}
	base := snapshot(&document.Node{
		Type: document.TypeParagraph, Attrs: map[string]any{"id": "p1"},
		Content: []*document.Node{
			marked("e", document.MarkBold, document.MarkItalic),
			marked("́Z", document.MarkItalic, document.MarkBold),
		},
	})
	cmd := textCommand(document.CmdInsertText, "p1", 3, 3, "x")
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 2, To: 3}, []Transition{accepted(t, base, cmd)})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 1, To: 2}); got != want {
		t.Fatalf("equal reordered marks: got %+v want %+v", got, want)
	}

	different := snapshot(&document.Node{
		Type: document.TypeParagraph, Attrs: map[string]any{"id": "p1"},
		Content: []*document.Node{
			marked("e", document.MarkBold),
			marked("́Z", document.MarkItalic),
		},
	})
	got, orphaned, err = TransformAnchor(Anchor{NodeID: "p1", From: 2, To: 3}, []Transition{accepted(t, different, cmd)})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 2, To: 3}); got != want {
		t.Fatalf("different marks: got %+v want %+v", got, want)
	}
}

// When NFC canonically reorders combining marks, the anchor stays on its
// original surviving code point, not whichever mark now occupies the old offset
// (GROVE-165). q,U+0315,Z + insert U+0316 -> q,U+0316,U+0315,Z.
func TestAnchorCombiningReorderIdentity(t *testing.T) {
	base := snapshot(paragraph("p1", "q̕Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 2, 2, "̖")
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 1, To: 2}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 2, To: 3}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	block, ambiguous := findBlock(tr.After, "p1")
	if ambiguous || block == nil {
		t.Fatal("block lost")
	}
	text := readInline(block).text
	if text[got.From] != '̕' {
		t.Fatalf("anchor selects %U, want the original U+0315", text[got.From])
	}
}
