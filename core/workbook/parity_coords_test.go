package workbook_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

// colLetters renders a zero-based column as A1 letters (test-local mirror of the
// core's unexported colName).
func colLetters(col int) string {
	n := col + 1
	var b []byte
	for n > 0 {
		n--
		b = append([]byte{byte('A' + n%26)}, b...)
		n /= 26
	}
	return string(b)
}

// GROVE-115: Go decodes omitted/null coordinates to zero before executing, so
// set/clear/insert address the stored {value:"old"} cell at A1. The TypeScript
// adapter must default the cloned input the same way; the corpus binds the
// outcomes and this guards the decode-time semantics.
func TestParityOmittedCoordinateMutations(t *testing.T) {
	for _, wire := range []string{
		`{"value":"old"}`,
		`{"row":null,"col":null,"value":"old"}`,
	} {
		var e workbook.Envelope
		raw := `{"schema":"grove.workbook","schemaVersion":1,"content":{"sheets":[{"id":"s1","name":"Sheet1","cells":[` + wire + `]}]}}`
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			t.Fatal(err)
		}
		out := mustApply(t, &e, workbook.Command{
			Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1"}, Value: "new",
		})
		if cells := out.Content.Sheets[0].Cells; len(cells) != 1 || cells[0].Value != "new" {
			t.Fatalf("setCell over %s: got %+v", wire, cells)
		}
		out = mustApply(t, &e, workbook.Command{
			Type: workbook.CmdClearCell, Target: workbook.Target{SheetID: "s1"},
		})
		if len(out.Content.Sheets[0].Cells) != 0 {
			t.Fatalf("clearCell over %s: cells remain", wire)
		}
		out = mustApply(t, &e, workbook.Command{
			Type: workbook.CmdInsertRows, Target: workbook.Target{SheetID: "s1", Row: 0, Count: 1},
		})
		if c := cellAt(out, 1, 0); c == nil || c.Value != "old" {
			t.Fatalf("insertRows over %s: cell did not move to (1,0)", wire)
		}
		if e.Content.Sheets[0].Cells[0].Value != "old" {
			t.Fatal("accepted command must not mutate the input envelope")
		}
	}
}

// GROVE-119: the last legal zero-based column (2^53-1, whose one-based value 2^53
// is not a JavaScript safe integer) is accepted in both target and reference
// positions; the next column and overflowing letter strings are rejected.
func TestParityLastLegalColumn(t *testing.T) {
	last := colLetters(maxCoord)
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{{Row: 0, Col: maxCoord, Value: float64(7)}}
	out := mustApply(t, e, workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1"}, Value: "=" + last + "1",
	})
	if c := cellAt(out, 0, 0); c == nil || c.Value != float64(7) {
		t.Fatalf("last legal column reference: got %+v", c)
	}
	mustApply(t, workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Row: 0, Col: maxCoord}, Value: 1,
	})
	_, err := workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1"}, Value: "=" + colLetters(maxCoord+1) + "1",
	})
	wantCode(t, err, workbook.CodeInvalidCommand)
	// Long letter strings must not wrap int64 into a seemingly valid coordinate.
	_, err = workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1"}, Value: "=" + strings.Repeat("Z", 40) + "1",
	})
	wantCode(t, err, workbook.CodeInvalidCommand)
}

// GROVE-116: an insert that would shift a formula reference — even one to a blank
// cell — past the coordinate limit is rejected before mutating, so an accepted
// snapshot always stays valid and editable. The adjacent legal insert succeeds.
func TestParityBoundaryInsertBlankRef(t *testing.T) {
	last := colLetters(maxCoord)
	mk := func(formula string) *workbook.Envelope {
		e := workbook.NewEnvelope()
		e.Content.Sheets[0].Cells = []*workbook.Cell{{Row: 0, Col: 0, Formula: formula}}
		return e
	}
	cases := []struct {
		formula string
		cmd     string
	}{
		{"=A9007199254740992", workbook.CmdInsertRows},
		{"=" + last + "1", workbook.CmdInsertCols},
		{"=A9007199254740991:A9007199254740992", workbook.CmdInsertRows},
	}
	for _, tc := range cases {
		e := mk(tc.formula)
		_, err := workbook.Apply(e, workbook.Command{
			Type: tc.cmd, Target: workbook.Target{SheetID: "s1", Count: 1},
		})
		wantCode(t, err, workbook.CodeInvalidOffset)
		if e.Content.Sheets[0].Cells[0].Formula != tc.formula {
			t.Fatal("rejected insert must not mutate the input envelope")
		}
	}
	e := mk("=A1")
	out := mustApply(t, e, workbook.Command{
		Type: workbook.CmdInsertRows, Target: workbook.Target{SheetID: "s1", Row: 1, Count: 1},
	})
	if err := workbook.Validate(out); err != nil {
		t.Fatalf("accepted adjacent insert must yield a valid snapshot: %v", err)
	}
	if c := cellAt(out, 0, 0); c == nil || c.Formula != "=A1" {
		t.Fatalf("insert below the reference must leave it intact: got %+v", c)
	}
}