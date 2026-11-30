package collaboration

import (
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestTransformAnchorEmptyTransitions(t *testing.T) {
	anchor := Anchor{NodeID: "p", From: 1, To: 3}
	got, orphaned, err := TransformAnchor(anchor, nil)
	if err != nil || orphaned || got != anchor {
		t.Fatalf("no transitions: %+v orphaned=%v err=%v", got, orphaned, err)
	}
}

func TestTransformAnchorInvalidBase(t *testing.T) {
	base := snapshot(paragraph("p", "abcd"))
	tr := accepted(t, base, textCommand(document.CmdInsertText, "p", 0, 0, "x"))
	for _, anchor := range []Anchor{
		{NodeID: "", From: 0, To: 1},
		{NodeID: "missing", From: 0, To: 1},
		{NodeID: "p", From: -1, To: 2},
		{NodeID: "p", From: 3, To: 2},
		{NodeID: "p", From: 0, To: 5},
	} {
		got, _, err := TransformAnchor(anchor, []Transition{tr})
		if err == nil || got != anchor {
			t.Fatalf("invalid anchor %+v: got %+v err=%v, want error with original anchor", anchor, got, err)
		}
	}
}

func TestTransformAnchorAmbiguousID(t *testing.T) {
	// Snapshots with duplicate IDs fail Apply, so craft the transition directly;
	// legacy snapshots can still reach the transform.
	base := snapshot(paragraph("q", "zz"), paragraph("p", "abcd"), paragraph("p", "efgh"))
	tr := Transition{Before: base, After: base, Command: textCommand(document.CmdInsertText, "q", 0, 0, "x")}
	anchor := Anchor{NodeID: "p", From: 0, To: 2}
	if _, _, err := TransformAnchor(anchor, []Transition{tr}); !errors.Is(err, ErrConflict) {
		t.Fatalf("ambiguous anchor ID: err=%v, want conflict", err)
	}
}

func TestTransformAnchorSpliceMismatch(t *testing.T) {
	base := snapshot(paragraph("p", "abcd"))
	cmd := textCommand(document.CmdInsertText, "p", 1, 1, "x")
	// Fabricate an After that does not match the recorded splice.
	bad := Transition{Before: base, After: snapshot(paragraph("p", "totally different")), Command: cmd}
	anchor := Anchor{NodeID: "p", From: 0, To: 2}
	got, _, err := TransformAnchor(anchor, []Transition{bad})
	if !errors.Is(err, ErrConflict) || got != anchor {
		t.Fatalf("splice mismatch: got %+v err=%v, want conflict with original anchor", got, err)
	}
}

func TestTransformAnchorMergeAppendMismatch(t *testing.T) {
	base := snapshot(paragraph("a", "XY"), paragraph("p", "abcd"))
	cmd := document.Command{Type: document.CmdMergeWithPrevious, Target: document.Target{NodeID: "p"}}
	bad := Transition{Before: base, After: snapshot(paragraph("a", "XYzzzzzz")), Command: cmd}
	anchor := Anchor{NodeID: "p", From: 0, To: 2}
	if _, _, err := TransformAnchor(anchor, []Transition{bad}); !errors.Is(err, ErrConflict) {
		t.Fatalf("merge append mismatch: err=%v, want conflict", err)
	}
}

func TestTransformAnchorSplitPrefixMismatch(t *testing.T) {
	base := snapshot(paragraph("p", "abcd"))
	cmd := document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p", From: 2}, NewID: "q"}
	bad := Transition{Before: base, After: snapshot(paragraph("p", "zz"), paragraph("q", "cd")), Command: cmd}
	anchor := Anchor{NodeID: "p", From: 0, To: 3}
	if _, _, err := TransformAnchor(anchor, []Transition{bad}); !errors.Is(err, ErrConflict) {
		t.Fatalf("split prefix mismatch: err=%v, want conflict", err)
	}
}

func TestTransformAnchorMarkTextChanged(t *testing.T) {
	base := snapshot(paragraph("p", "abcd"))
	cmd := format("p", 0, 2, "bold")
	bad := Transition{Before: base, After: snapshot(paragraph("p", "abXX")), Command: cmd}
	anchor := Anchor{NodeID: "p", From: 0, To: 2}
	if _, _, err := TransformAnchor(anchor, []Transition{bad}); !errors.Is(err, ErrConflict) {
		t.Fatalf("mark command with text change: err=%v, want conflict", err)
	}
}

func TestValidateAnchorBounds(t *testing.T) {
	base := snapshot(paragraph("p", "A😀B"))
	if err := ValidateAnchor(Anchor{NodeID: "p", From: 0, To: 3}, base); err != nil {
		t.Fatalf("code-point bounds: %v", err)
	}
	if err := ValidateAnchor(Anchor{NodeID: "p", From: 0, To: 4}, base); err == nil {
		t.Fatal("UTF-16-length bound accepted")
	}
}

// A command aimed elsewhere that truncates the anchor block to a surviving
// prefix (a restore) keeps anchors inside the prefix, clamps ranges overlapping
// the removed suffix, and orphans anything wholly past the prefix (GROVE-179).
func TestTransformAnchorTruncatedPrefix(t *testing.T) {
	before := snapshot(paragraph("p", "abcdef"))
	after := snapshot(paragraph("p", "abcd"))
	tr := Transition{Before: before, After: after, Command: document.Command{Type: "document.restoreVersion"}}
	for _, tc := range []struct {
		name         string
		from, to     int
		wantFrom     int
		wantTo       int
		wantOrphaned bool
	}{
		{"collapsed inside prefix", 2, 2, 2, 2, false},
		{"collapsed at boundary", 4, 4, 4, 4, false},
		{"collapsed past prefix", 5, 5, 5, 5, true},
		{"range inside prefix", 1, 3, 1, 3, false},
		{"range overlapping suffix", 3, 5, 3, 4, false},
		{"range starting at boundary", 4, 6, 4, 6, true},
		{"range wholly in suffix", 5, 6, 5, 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			anchor := Anchor{NodeID: "p", From: tc.from, To: tc.to}
			got, orphaned, err := TransformAnchor(anchor, []Transition{tr})
			if err != nil {
				t.Fatalf("transform: %v", err)
			}
			if orphaned != tc.wantOrphaned || got.From != tc.wantFrom || got.To != tc.wantTo {
				t.Fatalf("[%d,%d) -> [%d,%d) orphaned=%v; want [%d,%d) orphaned=%v",
					tc.from, tc.to, got.From, got.To, orphaned, tc.wantFrom, tc.wantTo, tc.wantOrphaned)
			}
		})
	}
}
