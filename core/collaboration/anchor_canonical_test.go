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

// With two or more generated joiners the executor's incremental normalization
// (normalizeInline NFCs each run, then re-NFCs the accumulated prefix) places
// joiners differently from a single whole-group NFC pass: a long combining run
// split by an insertion gains a joiner per fragment. normalizeGroup must fold
// incrementally so the splice verify matches the accepted snapshot instead of
// falsely conflicting (GROVE-170). q,61×U+0315,Z + insert U+0315 at 1 yields three
// joiners; anchors on q, a mark, and the trailing Z keep their identities.
func TestAnchorMultipleGeneratedCGJs(t *testing.T) {
	mark := string(runeCommaAbove)
	base := snapshot(paragraph("p1", "q"+strings.Repeat(mark, 61)+"Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 1, 1, mark)
	tr := accepted(t, base, cmd)
	block, _ := findBlock(tr.After, "p1")
	text := readInline(block).text
	if n := strings.Count(string(text), string(runeCGJ)); n != 3 {
		t.Fatalf("accepted text has %d joiners, want 3: %U", n, text)
	}
	tests := []struct {
		from, to int
		want     Anchor
		sel      rune
	}{
		{0, 1, Anchor{NodeID: "p1", From: 0, To: 1}, 'q'},
		{30, 31, Anchor{NodeID: "p1", From: 32, To: 33}, runeCommaAbove},
		{62, 63, Anchor{NodeID: "p1", From: 66, To: 67}, 'Z'},
	}
	for _, tt := range tests {
		got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: tt.from, To: tt.to}, []Transition{tr})
		if err != nil || orphaned {
			t.Fatalf("anchor [%d,%d): err=%v orphaned=%v", tt.from, tt.to, err, orphaned)
		}
		if got != tt.want {
			t.Fatalf("anchor [%d,%d): got %+v want %+v", tt.from, tt.to, got, tt.want)
		}
		if text[got.From] != tt.sel {
			t.Fatalf("anchor [%d,%d) selected %U, want %U", tt.from, tt.to, text[got.From], tt.sel)
		}
	}
}

// A lower-class mark inserted after a long same-class run lands on the far side of
// a generated CGJ fence. The executor keeps it after the joiner (ccc 0 blocks
// reordering across it), so canonical ordering of the source atoms must respect the
// same fence; otherwise the source U+0316 (ccc 220) sorts before the U+0315s (ccc 232)
// across the joiner, the atom sequences diverge, and the fallback misattaches the
// anchor to the first character (GROVE-171). q,30×U+0315,Z + insert U+0316 at 31 ->
// q,30×U+0315,CGJ,U+0316,Z; the last U+0315 anchor [30,31) stays put and selects U+0315.
func TestAnchorMixedClassCGJFence(t *testing.T) {
	mark := string(runeCommaAbove)
	base := snapshot(paragraph("p1", "q"+strings.Repeat(mark, 30)+"Z"))
	cmd := textCommand(document.CmdInsertText, "p1", 31, 31, string(runeGraveBelow))
	tr := accepted(t, base, cmd)
	block, _ := findBlock(tr.After, "p1")
	text := readInline(block).text
	if text[31] != runeCGJ || text[32] != runeGraveBelow {
		t.Fatalf("expected CGJ,U+0316 at accepted indices 31,32, got %U", text)
	}
	got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 30, To: 31}, []Transition{tr})
	if err != nil || orphaned {
		t.Fatalf("err=%v orphaned=%v", err, orphaned)
	}
	if want := (Anchor{NodeID: "p1", From: 30, To: 31}); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if sel := string(text[got.From:got.To]); sel != mark {
		t.Fatalf("selected %U, want just U+0315", []rune(sel))
	}
}

// Longer combining runs and precomposed insertions also produce multiple joiners;
// the leading starter anchor must stay put and the transform must not conflict
// (GROVE-170).
func TestAnchorMultipleCGJNoConflict(t *testing.T) {
	mark := string(runeCommaAbove)
	for _, marks := range []int{61, 90, 120} {
		for _, ins := range []string{mark, "é"} {
			base := snapshot(paragraph("p1", "q"+strings.Repeat(mark, marks)+"Z"))
			cmd := textCommand(document.CmdInsertText, "p1", 1, 1, ins)
			tr := accepted(t, base, cmd)
			got, orphaned, err := TransformAnchor(Anchor{NodeID: "p1", From: 0, To: 1}, []Transition{tr})
			if err != nil || orphaned {
				t.Fatalf("marks=%d ins=%q: err=%v orphaned=%v", marks, ins, err, orphaned)
			}
			if want := (Anchor{NodeID: "p1", From: 0, To: 1}); got != want {
				t.Fatalf("marks=%d ins=%q: got %+v want %+v", marks, ins, got, want)
			}
		}
	}
}
