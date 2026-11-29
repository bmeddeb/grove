package workbook_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/canonical"
	"github.com/bmeddeb/grove/core/conformance"
	"github.com/bmeddeb/grove/core/workbook"
)

// TestConformanceCorpus replays every recorded workbook case and asserts the
// resulting snapshot, content hash, and error code match the binding fixtures.
// This is the regression guard a future TypeScript grid adapter must also satisfy.
func TestConformanceCorpus(t *testing.T) {
	c, err := conformance.LoadWorkbook("testdata/corpus.json")
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}
	if len(c.Cases) == 0 {
		t.Fatal("corpus is empty")
	}
	for _, tc := range c.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			if tc.Expect == nil {
				t.Fatalf("case has no recorded expectation; run gen-workbook-corpus")
			}
			result, err := workbook.Apply(tc.Base, tc.Command)

			if tc.Expect.Error != "" {
				if err == nil {
					t.Fatalf("expected error %q, got nil", tc.Expect.Error)
				}
				var we *workbook.Error
				if !errors.As(err, &we) || we.Code != tc.Expect.Error {
					t.Fatalf("expected error code %q, got %v", tc.Expect.Error, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			gotCanonical, err := canonical.CanonicalJSON(result)
			if err != nil {
				t.Fatalf("canonical result: %v", err)
			}
			wantCanonical, err := canonical.CanonicalJSON(tc.Expect.Snapshot)
			if err != nil {
				t.Fatalf("canonical expectation: %v", err)
			}
			if !bytes.Equal(gotCanonical, wantCanonical) {
				t.Fatalf("snapshot mismatch:\n got %s\nwant %s", gotCanonical, wantCanonical)
			}
			hash, err := workbook.ContentHash(result)
			if err != nil {
				t.Fatalf("hash: %v", err)
			}
			if hash != tc.Expect.Hash {
				t.Fatalf("hash mismatch: got %s want %s", hash, tc.Expect.Hash)
			}
		})
	}
}

func baseWith(cells ...*workbook.Cell) *workbook.Envelope {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = cells
	return e
}

func TestHashStableAcrossUnicodeSpellings(t *testing.T) {
	a := baseWith(&workbook.Cell{Row: 0, Col: 0, Value: "cafe\u0301"})
	b := baseWith(&workbook.Cell{Row: 0, Col: 0, Value: "caf\u00e9"})
	ha, err := workbook.ContentHash(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, _ := workbook.ContentHash(b)
	if ha != hb {
		t.Fatalf("NFC-equivalent workbooks must hash identically: %s vs %s", ha, hb)
	}
}

func TestHashIndependentOfCellOrder(t *testing.T) {
	a := baseWith(
		&workbook.Cell{Row: 0, Col: 0, Value: "a"},
		&workbook.Cell{Row: 1, Col: 0, Value: "b"},
	)
	b := baseWith(
		&workbook.Cell{Row: 1, Col: 0, Value: "b"},
		&workbook.Cell{Row: 0, Col: 0, Value: "a"},
	)
	ha, _ := workbook.ContentHash(a)
	hb, _ := workbook.ContentHash(b)
	if ha != hb {
		t.Fatalf("cell storage order must not change hash: %s vs %s", ha, hb)
	}
}

func TestNormalizeIdempotent(t *testing.T) {
	e := baseWith(
		&workbook.Cell{Row: 2, Col: 0, Value: "c"},
		&workbook.Cell{Row: 0, Col: 0, Value: ""},
		&workbook.Cell{Row: 0, Col: 1, Value: "cafe\u0301"},
	)
	workbook.Normalize(e)
	first, _ := canonical.CanonicalJSON(e)
	workbook.Normalize(e)
	second, _ := canonical.CanonicalJSON(e)
	if !bytes.Equal(first, second) {
		t.Fatalf("normalize must be idempotent:\n%s\n%s", first, second)
	}
	if len(e.Content.Sheets[0].Cells) != 2 {
		t.Fatalf("empty cell must be dropped, got %d cells", len(e.Content.Sheets[0].Cells))
	}
}

func TestApplyDoesNotMutateInput(t *testing.T) {
	e := baseWith(&workbook.Cell{Row: 0, Col: 0, Value: "a"})
	before, _ := canonical.CanonicalJSON(e)
	_, err := workbook.Apply(e, workbook.Command{
		Type:   workbook.CmdSetCell,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0},
		Value:  "b",
	})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := canonical.CanonicalJSON(e)
	if !bytes.Equal(before, after) {
		t.Fatal("Apply must not mutate its input envelope")
	}
}

func TestInsertThenDeleteRowsRestores(t *testing.T) {
	e := baseWith(
		&workbook.Cell{Row: 0, Col: 0, Value: "a"},
		&workbook.Cell{Row: 1, Col: 0, Value: "b"},
		&workbook.Cell{Row: 2, Col: 0, Value: "c"},
	)
	want, _ := workbook.ContentHash(e)
	inserted, err := workbook.Apply(e, workbook.Command{
		Type: workbook.CmdInsertRows, Target: workbook.Target{SheetID: "s1", Row: 1, Count: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := workbook.Apply(inserted, workbook.Command{
		Type: workbook.CmdDeleteRows, Target: workbook.Target{SheetID: "s1", Row: 1, Count: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := workbook.ContentHash(restored)
	if got != want {
		t.Fatalf("insert+delete of an empty band must restore the workbook: %s vs %s", got, want)
	}
}

func TestInsertThenDeleteColsRestores(t *testing.T) {
	e := baseWith(
		&workbook.Cell{Row: 0, Col: 0, Value: "a"},
		&workbook.Cell{Row: 0, Col: 1, Value: "b"},
	)
	want, _ := workbook.ContentHash(e)
	inserted, err := workbook.Apply(e, workbook.Command{
		Type: workbook.CmdInsertCols, Target: workbook.Target{SheetID: "s1", Col: 1, Count: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := workbook.Apply(inserted, workbook.Command{
		Type: workbook.CmdDeleteCols, Target: workbook.Target{SheetID: "s1", Col: 1, Count: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := workbook.ContentHash(restored)
	if got != want {
		t.Fatalf("insert+delete of an empty column band must restore: %s vs %s", got, want)
	}
}

func TestValidateRejectsBadEnvelopes(t *testing.T) {
	cases := []struct {
		name string
		env  *workbook.Envelope
		code string
	}{
		{"nil", nil, workbook.CodeInvalidSchema},
		{"wrong schema", &workbook.Envelope{Schema: "grove.document", SchemaVersion: 1, Content: &workbook.Workbook{Sheets: []*workbook.Sheet{workbook.NewSheet("s1", "S")}}}, workbook.CodeInvalidSchema},
		{"no sheets", &workbook.Envelope{Schema: workbook.SchemaName, SchemaVersion: 1, Content: &workbook.Workbook{}}, workbook.CodeInvalidSchema},
		{"duplicate sheet id", &workbook.Envelope{Schema: workbook.SchemaName, SchemaVersion: 1, Content: &workbook.Workbook{Sheets: []*workbook.Sheet{workbook.NewSheet("s1", "A"), workbook.NewSheet("s1", "B")}}}, workbook.CodeInvalidSchema},
		{"negative cell", baseWith(&workbook.Cell{Row: -1, Col: 0, Value: "x"}), workbook.CodeInvalidOffset},
		{"object value", baseWith(&workbook.Cell{Row: 0, Col: 0, Value: map[string]any{"x": 1}}), workbook.CodeInvalidValue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := workbook.Validate(tc.env)
			var we *workbook.Error
			if !errors.As(err, &we) || we.Code != tc.code {
				t.Fatalf("expected %s, got %v", tc.code, err)
			}
		})
	}
}