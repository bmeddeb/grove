package collaboration

import (
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

const (
	runeAcute      = rune(0x0301) // combining acute
	runeCommaAbove = rune(0x0315) // combining comma above right, ccc 232
	runeGraveBelow = rune(0x0316) // combining grave below, ccc 220
	runeCGJ        = rune(0x034F) // combining grapheme joiner, ccc 0
	runeAAcute     = rune(0x00E1) // precomposed a-acute
)

// Both sides of the NFC atom mapping must be canonically ordered: a precomposed
// accepted rune (á) contributes an acute that belongs after a following lower-class
// mark (U+0316), so ordering only the input misaligns provenance and widens the á
// anchor to include U+0316 (GROVE-169). á,U+0315,Z + insert U+0316 at 2 ->
// á,U+0316,U+0315,Z; the á anchor stays [0,1) and selects just á.
func TestAnchorAtomsCanonicalOrderBothSides(t *testing.T) {
	base := snapshot(paragraph("p1", string(runeAAcute)+string(runeCommaAbove)+"Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 2, 2, string(runeGraveBelow))
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 0, To: 1}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 0, To: 1}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	block, _ := findBlock(tr.After, "p1")
	text := readInline(block).text
	if sel := string(text[got.From:got.To]); sel != string(runeAAcute) {
		t.Fatalf("selected %U, want just U+00E1", []rune(sel))
	}
}

// The reordered mark itself must also keep its identity, which requires ordering
// the accepted side, not just the input (GROVE-169). Same base/edit; anchor the
// original U+0315 at [1,2) -> [2,3), selecting U+0315 after the inserted U+0316.
func TestAnchorReorderedMarkCanonicalOrder(t *testing.T) {
	base := snapshot(paragraph("p1", string(runeAAcute)+string(runeCommaAbove)+"Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 2, 2, string(runeGraveBelow))
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 1, To: 2}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 2, To: 3}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	block, _ := findBlock(tr.After, "p1")
	if text := readInline(block).text; text[got.From] != runeCommaAbove {
		t.Fatalf("selected %U, want U+0315", text[got.From])
	}
}

// Stream-safe NFC inserts a CGJ after 30 non-starters. The generated joiner has no
// source counterpart and must not collapse the segment: the original last U+0315
// follows past the joiner (GROVE-170). q,30×U+0315,Z + insert U+0315 at 1 ->
// q,30×U+0315,CGJ,U+0315,Z; anchor [30,31) -> [32,33).
func TestAnchorFollowsPastGeneratedCGJ(t *testing.T) {
	mark := string(runeCommaAbove)
	base := snapshot(paragraph("p1", "q"+strings.Repeat(mark, 30)+"Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 1, 1, mark)
	tr := accepted(t, base, cmd)
	block, _ := findBlock(tr.After, "p1")
	text := readInline(block).text
	if text[31] != runeCGJ {
		t.Fatalf("expected generated CGJ at accepted index 31, got %U", text)
	}
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 30, To: 31}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 32, To: 33}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if text[got.From] != runeCommaAbove {
		t.Fatalf("selected %U, want U+0315", text[got.From])
	}
}

// An anchor before the generated joiner still selects its original character
// (GROVE-170). Same base/edit; anchor [29,30) -> [30,31), before the CGJ at 31.
func TestAnchorBeforeGeneratedCGJ(t *testing.T) {
	mark := string(runeCommaAbove)
	base := snapshot(paragraph("p1", "q"+strings.Repeat(mark, 30)+"Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 1, 1, mark)
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 29, To: 30}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 30, To: 31}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	block, _ := findBlock(tr.After, "p1")
	if text := readInline(block).text; text[got.From] != runeCommaAbove {
		t.Fatalf("selected %U, want U+0315", text[got.From])
	}
}

// A CGJ already present in the input keeps its source ownership: it matches by
// value rather than being treated as generated, and the mark after it stays put
// (GROVE-170). q,30×U+0315,CGJ,U+0315,Z + insert x at end; anchor [32,33) unchanged.
func TestAnchorInputCGJOwnership(t *testing.T) {
	mark := string(runeCommaAbove)
	base := snapshot(paragraph("p1", "q"+strings.Repeat(mark, 30)+string(runeCGJ)+mark+"Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 34, 34, "x")
	tr := accepted(t, base, cmd)
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 32, To: 33}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 32, To: 33}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	block, _ := findBlock(tr.After, "p1")
	text := readInline(block).text
	if text[31] != runeCGJ || text[got.From] != runeCommaAbove {
		t.Fatalf("input CGJ ownership lost: %U", text)
	}
}
