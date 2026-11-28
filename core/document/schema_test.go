package document

import "testing"

func TestValidateAcceptsMinimalDocument(t *testing.T) {
	e := NewEnvelope()
	e.Content.Content = []*Node{NewParagraph("p1")}
	if err := Validate(e); err != nil {
		t.Fatalf("valid document rejected: %v", err)
	}
}

func TestValidateRejectsBadSchema(t *testing.T) {
	e := NewEnvelope()
	e.Schema = "other"
	if err := Validate(e); err == nil {
		t.Fatal("expected invalid_schema")
	}
}

func TestValidateRejectsUnknownNode(t *testing.T) {
	e := NewEnvelope()
	e.Content.Content = []*Node{{Type: "table", Attrs: map[string]any{"id": "t1"}}}
	err := Validate(e)
	var de *Error
	if !asError(err, &de) || de.Code != CodeUnknownNode {
		t.Fatalf("expected unknown_node, got %v", err)
	}
}

func TestValidateRejectsUnknownMark(t *testing.T) {
	e := baseWithText("p1", "x", Mark{Type: "underline"})
	err := Validate(e)
	var de *Error
	if !asError(err, &de) || de.Code != CodeUnknownMark {
		t.Fatalf("expected unknown_mark, got %v", err)
	}
}

func TestValidateRejectsMissingID(t *testing.T) {
	e := NewEnvelope()
	e.Content.Content = []*Node{{Type: TypeParagraph}}
	if err := Validate(e); err == nil {
		t.Fatal("expected invalid_schema for missing id")
	}
}

func TestValidateRejectsBadHeadingLevel(t *testing.T) {
	e := NewEnvelope()
	e.Content.Content = []*Node{NewHeading("h1", 9)}
	if err := Validate(e); err == nil {
		t.Fatal("expected invalid_schema for heading level 9")
	}
}

func TestValidateRejectsLinkWithoutHref(t *testing.T) {
	e := baseWithText("p1", "x", Mark{Type: MarkLink})
	err := Validate(e)
	var de *Error
	if !asError(err, &de) || de.Code != CodeUnknownMark {
		t.Fatalf("expected unknown_mark for link without href, got %v", err)
	}
}