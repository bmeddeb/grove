package document

import (
	"testing"
)

func TestCanonicalSortsKeys(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{"b": 1, "a": 2, "c": 3})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":2,"b":1,"c":3}` {
		t.Fatalf("got %s", got)
	}
}

func TestCanonicalStringEscaping(t *testing.T) {
	got, err := CanonicalJSON("a\"b\\c\nd\u0001")
	if err != nil {
		t.Fatal(err)
	}
	want := `"a\"b\\c\nd\u0001"`
	if string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestCanonicalIntegers(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{"n": 1, "z": 0})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"n":1,"z":0}` {
		t.Fatalf("got %s", got)
	}
}

func TestCanonicalNoWhitespace(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{"a": []any{1, 2}, "b": map[string]any{"x": true}})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":[1,2],"b":{"x":true}}` {
		t.Fatalf("got %s", got)
	}
}

func TestHashStableAcrossUnicodeSpellings(t *testing.T) {
	a := NewEnvelope()
	a.Content.Content = []*Node{NewParagraph("p1")}
	a.Content.Content[0].Content = []*Node{NewText("cafe\u0301")} // decomposed

	b := NewEnvelope()
	b.Content.Content = []*Node{NewParagraph("p1")}
	b.Content.Content[0].Content = []*Node{NewText("caf\u00e9")} // composed

	ha, err := ContentHash(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := ContentHash(b)
	if err != nil {
		t.Fatal(err)
	}
	if ha != hb {
		t.Fatalf("NFC-equivalent documents must hash identically: %s vs %s", ha, hb)
	}
}

func TestHashChangesWithContent(t *testing.T) {
	a := NewEnvelope()
	a.Content.Content = []*Node{NewParagraph("p1")}
	a.Content.Content[0].Content = []*Node{NewText("Hello")}

	b := a.Clone()
	b.Content.Content[0].Content = []*Node{NewText("World")}

	ha, _ := ContentHash(a)
	hb, _ := ContentHash(b)
	if ha == hb {
		t.Fatal("different content must produce different hashes")
	}
}