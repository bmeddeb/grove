package document

import "testing"

func baseWithText(id, text string, marks ...Mark) *Envelope {
	e := NewEnvelope()
	p := NewParagraph(id)
	p.Content = []*Node{NewText(text, marks...)}
	e.Content.Content = []*Node{p}
	return e
}

func blockText(e *Envelope, id string) string {
	return string(e.FindBlock(id).TextRunes())
}

func TestApplyDoesNotMutateInput(t *testing.T) {
	base := baseWithText("p1", "Hello")
	before, _ := ContentHash(base)
	_, err := Apply(base, Command{Type: CmdInsertText, Target: Target{NodeID: "p1", From: 5, To: 5}, Text: "!"})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := ContentHash(base)
	if before != after {
		t.Fatal("Apply must not mutate the input envelope")
	}
	if blockText(base, "p1") != "Hello" {
		t.Fatalf("input changed: %q", blockText(base, "p1"))
	}
}

func TestEmojiCodePointOffsets(t *testing.T) {
	base := baseWithText("p1", "a😀b")
	out, err := Apply(base, Command{Type: CmdInsertText, Target: Target{NodeID: "p1", From: 2, To: 2}, Text: "X"})
	if err != nil {
		t.Fatal(err)
	}
	if got := blockText(out, "p1"); got != "a😀Xb" {
		t.Fatalf("got %q", got)
	}
}

func TestReplaceAcrossMarkBoundary(t *testing.T) {
	e := NewEnvelope()
	p := NewParagraph("p1")
	p.Content = []*Node{NewText("He", Mark{Type: MarkBold}), NewText("llo")}
	e.Content.Content = []*Node{p}
	out, err := Apply(e, Command{Type: CmdReplaceText, Target: Target{NodeID: "p1", From: 1, To: 4}, Text: "i"})
	if err != nil {
		t.Fatal(err)
	}
	if got := blockText(out, "p1"); got != "Hio" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeIdempotent(t *testing.T) {
	e := NewEnvelope()
	p := NewParagraph("p1")
	p.Content = []*Node{NewText("He", Mark{Type: MarkBold}), NewText("llo", Mark{Type: MarkBold}), NewText("")}
	e.Content.Content = []*Node{p}
	Normalize(e)
	first, _ := ContentHash(e)
	Normalize(e)
	second, _ := ContentHash(e)
	if first != second {
		t.Fatal("Normalize must be idempotent")
	}
	if len(e.FindBlock("p1").Content) != 1 {
		t.Fatalf("adjacent equal marks should merge to one node, got %d", len(e.FindBlock("p1").Content))
	}
}

func TestInsertInheritsLeftMarks(t *testing.T) {
	base := baseWithText("p1", "Hello", Mark{Type: MarkBold})
	out, err := Apply(base, Command{Type: CmdInsertText, Target: Target{NodeID: "p1", From: 5, To: 5}, Text: "!"})
	if err != nil {
		t.Fatal(err)
	}
	nodes := out.FindBlock("p1").Content
	if len(nodes) != 1 || len(nodes[0].Marks) != 1 || nodes[0].Marks[0].Type != MarkBold {
		t.Fatalf("inserted text should inherit bold: %+v", nodes)
	}
}

func TestOffsetOutOfBounds(t *testing.T) {
	base := baseWithText("p1", "Hello")
	_, err := Apply(base, Command{Type: CmdInsertText, Target: Target{NodeID: "p1", From: 99, To: 99}, Text: "X"})
	var de *Error
	if !asError(err, &de) || de.Code != CodeInvalidOffset {
		t.Fatalf("expected invalid_offset, got %v", err)
	}
}

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}