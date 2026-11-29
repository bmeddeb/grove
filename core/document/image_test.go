package document

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestImageRevisionsAndStableAddresses(t *testing.T) {
	base := NewEnvelope()
	base.Content.Content = []*Node{NewParagraph("before"), NewParagraph("after")}
	oldBytes, oldHash, err := EncodeSnapshot(base)
	if err != nil {
		t.Fatal(err)
	}

	withImage, err := Apply(base, Command{
		Type: CmdInsertImage, Target: Target{NodeID: "before"},
		NewID: "photo", AssetID: "asset_01", Alt: "Cafe\u0301",
	})
	if err != nil {
		t.Fatal(err)
	}
	if withImage.SchemaVersion != ImageSchemaVersion || len(withImage.Content.Content) != 3 {
		t.Fatalf("unexpected image document: %+v", withImage)
	}
	image := withImage.Content.Content[1]
	if image.Type != TypeImage || image.ID() != "photo" || image.AssetID() != "asset_01" || image.Attrs["alt"] != "Cafe\u0301" {
		t.Fatalf("unexpected image: %+v", image)
	}
	if withImage.FindBlock(image.ID()) != nil {
		t.Fatal("image should not be a text command target")
	}

	imageBytes, imageHash, err := EncodeNewSnapshot(withImage)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSnapshot(imageBytes)
	if err != nil {
		t.Fatal(err)
	}
	encodedAgain, hashAgain, err := EncodeSnapshot(decoded)
	if err != nil || hashAgain != imageHash || !bytes.Equal(encodedAgain, imageBytes) {
		t.Fatalf("image snapshot round trip changed bytes or hash: %q, %v", hashAgain, err)
	}

	withTable, err := Apply(decoded, Command{
		Type: CmdInsertTable, Target: Target{NodeID: "photo"}, NewID: "table", Rows: 1, Cols: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if withTable.SchemaVersion != ImageSchemaVersion || withTable.Content.Content[2].Type != TypeTable {
		t.Fatalf("table insertion after image did not preserve version and position: %+v", withTable)
	}
	withoutImage, err := Apply(withTable, Command{Type: CmdRemoveImage, Target: Target{NodeID: "photo"}})
	if err != nil {
		t.Fatal(err)
	}
	if withoutImage.SchemaVersion != ImageSchemaVersion || len(withoutImage.Content.Content) != 3 ||
		withoutImage.Content.Content[1].ID() != "table" {
		t.Fatalf("removal did not preserve v3 and neighboring content: %+v", withoutImage)
	}
	reencodedBase, baseHash, err := EncodeSnapshot(base)
	if err != nil || baseHash != oldHash || !bytes.Equal(reencodedBase, oldBytes) {
		t.Fatalf("image insertion mutated original snapshot: %q, %v", baseHash, err)
	}
}

func TestImageValidation(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		change     func(*Envelope, *Node)
	}{
		{"image in v2", CodeUnknownNode, func(e *Envelope, _ *Node) { e.SchemaVersion = TableSchemaVersion }},
		{"image inside list", CodeUnknownNode, func(e *Envelope, img *Node) {
			e.Content.Content = []*Node{{Type: TypeBulletList, Content: []*Node{{Type: TypeListItem, Content: []*Node{img}}}}}
		}},
		{"missing ID", CodeInvalidSchema, func(_ *Envelope, img *Node) { delete(img.Attrs, "id") }},
		{"missing asset", CodeInvalidSchema, func(_ *Envelope, img *Node) { delete(img.Attrs, "assetId") }},
		{"asset too long", CodeInvalidSchema, func(_ *Envelope, img *Node) {
			img.Attrs["assetId"] = strings.Repeat("a", 129)
		}},
		{"URL supplied as asset ID", CodeInvalidSchema, func(_ *Envelope, img *Node) {
			img.Attrs["assetId"] = "https://example.test/image.png"
		}},
		{"non-string alt", CodeInvalidSchema, func(_ *Envelope, img *Node) { img.Attrs["alt"] = nil }},
		{"extra attribute", CodeInvalidSchema, func(_ *Envelope, img *Node) { img.Attrs["src"] = "other-asset" }},
		{"inline text", CodeInvalidSchema, func(_ *Envelope, img *Node) { img.Text = "inline" }},
		{"mark", CodeInvalidSchema, func(_ *Envelope, img *Node) { img.Marks = []Mark{{Type: MarkBold}} }},
		{"child", CodeInvalidSchema, func(_ *Envelope, img *Node) { img.Content = []*Node{NewParagraph("child")} }},
		{"duplicate ID", CodeInvalidSchema, func(e *Envelope, img *Node) {
			e.Content.Content = append(e.Content.Content, NewParagraph(img.ID()))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := NewEnvelope()
			env.SchemaVersion = ImageSchemaVersion
			image := &Node{Type: TypeImage, Attrs: map[string]any{"id": "photo", "assetId": "asset-01"}}
			env.Content.Content = []*Node{image}
			tc.change(env, image)
			err := Validate(env)
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != tc.code {
				t.Fatalf("error = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestImageAltReplacesInvalidUTF8(t *testing.T) {
	result, err := Apply(NewEnvelope(), Command{
		Type: CmdInsertImage, NewID: "photo", AssetID: "asset_01", Alt: "Cafe\u0301\xff",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Content.Content[0].Attrs["alt"]; got != "Cafe\u0301\uFFFD" {
		t.Fatalf("alt = %q, want the original decomposed accent and a replacement rune", got)
	}
}
