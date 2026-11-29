package workbook_test

import (
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

// maxCoord mirrors the core's unexported maxCoordinate (2^53-1), the shared Go/JS
// coordinate contract bound (GROVE-114/110).
const maxCoord = (1 << 53) - 1

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var we *workbook.Error
	if !errors.As(err, &we) || we.Code != code {
		t.Fatalf("expected error code %q, got %v", code, err)
	}
}

// GROVE-108: the lexer accepts trailing/leading-dot literals (Go ParseFloat).
func TestParityTrailingDecimal(t *testing.T) {
	cases := []struct {
		formula string
		want    any
	}{
		{"=1.+2", float64(3)},
		{"=.5+1", float64(1.5)},
	}
	for _, tc := range cases {
		out := mustApply(t, workbook.NewEnvelope(), workbook.Command{
			Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1"}, Value: tc.formula,
		})
		if got := out.Content.Sheets[0].Cells[0].Value; got != tc.want {
			t.Fatalf("%s = %v, want %v", tc.formula, got, tc.want)
		}
	}
}

// GROVE-108: numeric text operands coerce via ParseFloat (underscores, exponent).
func TestParityNumericText(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: "1_000"},
		{Row: 1, Col: 0, Value: "1e3"},
	}
	out := mustApply(t, e, workbook.Command{
		Type:   workbook.CmdSetRange,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1, ToRow: 1, ToCol: 1},
		Values: [][]any{{"=A1+1"}, {"=A2+1"}},
	})
	for _, row := range []int{0, 1} {
		if got := cellAt(out, row, 1).Value; got != float64(1001) {
			t.Fatalf("B%d = %v, want 1001", row+1, got)
		}
	}
}

// GROVE-108: string comparison orders by code point (UTF-8), not UTF-16 code unit.
// A supplementary character (U+10000) sorts after a BMP character (U+FFFF).
func TestParityCodePointOrder(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: string(rune(0x10000))},
		{Row: 1, Col: 0, Value: string(rune(0xFFFF))},
	}
	out := mustApply(t, e, workbook.Command{
		Type:   workbook.CmdSetRange,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1, ToRow: 1, ToCol: 1},
		Values: [][]any{{"=A1<A2"}, {"=A1>A2"}},
	})
	if got := cellAt(out, 0, 1).Value; got != false {
		t.Fatalf("U+10000 < U+FFFF = %v, want false", got)
	}
	if got := cellAt(out, 1, 1).Value; got != true {
		t.Fatalf("U+10000 > U+FFFF = %v, want true", got)
	}
}

// GROVE-111: empty metadata is omitted from the canonical snapshot, so an empty map
// hashes identically to no metadata; populated metadata is preserved.
func TestParityMetadataOmission(t *testing.T) {
	plain := workbook.NewEnvelope()
	empty := workbook.NewEnvelope()
	empty.Metadata = map[string]any{}
	hp, err := workbook.ContentHash(plain)
	if err != nil {
		t.Fatal(err)
	}
	he, err := workbook.ContentHash(empty)
	if err != nil {
		t.Fatal(err)
	}
	if hp != he {
		t.Fatalf("empty metadata must hash like absent metadata: %s vs %s", hp, he)
	}
	full := workbook.NewEnvelope()
	full.Metadata = map[string]any{"author": "ben"}
	hf, err := workbook.ContentHash(full)
	if err != nil {
		t.Fatal(err)
	}
	if hf == hp {
		t.Fatal("populated metadata must change the hash")
	}
}

// GROVE-114/110: coordinates beyond the safe-integer contract are rejected, and the
// boundary reference is accepted without iterating an unsafe range.
func TestParityCoordinateBoundary(t *testing.T) {
	_, err := workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Row: maxCoord + 1, Col: 0}, Value: 1,
	})
	wantCode(t, err, workbook.CodeInvalidOffset)

	ok := mustApply(t, workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1"}, Value: "=A9007199254740992",
	})
	if c := ok.Content.Sheets[0].Cells[0]; c.Value != nil || c.Formula != "=A9007199254740992" {
		t.Fatalf("boundary reference: got value %v formula %q", c.Value, c.Formula)
	}

	_, err = workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1"}, Value: "=A9007199254740993",
	})
	wantCode(t, err, workbook.CodeInvalidCommand)
}

// GROVE-110: a structural shift that would push a coordinate past the contract is
// rejected before mutating, leaving the input envelope intact.
func TestParityShiftLimit(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{{Row: maxCoord, Col: 0, Value: 1}}
	_, err := workbook.Apply(e, workbook.Command{
		Type: workbook.CmdInsertRows, Target: workbook.Target{SheetID: "s1", Row: 0, Count: 1},
	})
	wantCode(t, err, workbook.CodeInvalidOffset)
	if e.Content.Sheets[0].Cells[0].Row != maxCoord {
		t.Fatal("rejected shift must not mutate the input envelope")
	}
}