package workbook_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

func cellAt(e *workbook.Envelope, row, col int) *workbook.Cell {
	for _, c := range e.Content.Sheets[0].Cells {
		if c.Row == row && c.Col == col {
			return c
		}
	}
	return nil
}

func mustApply(t *testing.T, e *workbook.Envelope, cmd workbook.Command) *workbook.Envelope {
	t.Helper()
	out, err := workbook.Apply(e, cmd)
	if err != nil {
		t.Fatalf("apply %s: %v", cmd.Type, err)
	}
	return out
}

// GROVE-97: computed values must stay within the scalar contract so the snapshot
// validates, hashes, and remains editable.
func TestFormulaScalarContract(t *testing.T) {
	base := workbook.NewEnvelope()
	base.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 1},
		{Row: 1, Col: 0, Value: 2},
	}
	cases := []struct {
		formula string
		want    any
	}{
		{"=A1:A2", "#VALUE!"},          // bare range result
		{"=IF(1>0,A1:A2,0)", "#VALUE!"}, // selected IF branch returns a range
	}
	for _, tc := range cases {
		out := mustApply(t, base, workbook.Command{
			Type:   workbook.CmdSetCell,
			Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1},
			Value:  tc.formula,
		})
		c := cellAt(out, 0, 1)
		if c.Value != tc.want {
			t.Fatalf("%s = %v, want %v", tc.formula, c.Value, tc.want)
		}
		// The snapshot must remain editable: clearing the errored cell succeeds.
		mustApply(t, out, workbook.Command{
			Type:   workbook.CmdClearCell,
			Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1},
		})
		if _, err := workbook.ContentHash(out); err != nil {
			t.Fatalf("hash after %s: %v", tc.formula, err)
		}
	}
}

func TestFormulaNonFiniteResult(t *testing.T) {
	base := workbook.NewEnvelope()
	base.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: math.Pow(10, 308)},
	}
	out := mustApply(t, base, workbook.Command{
		Type:   workbook.CmdSetCell,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1},
		Value:  "=A1*A1", // overflows float64 -> +Inf
	})
	if c := cellAt(out, 0, 1); c.Value != "#NUM!" {
		t.Fatalf("overflow = %v, want #NUM!", c.Value)
	}
	mustApply(t, out, workbook.Command{
		Type:   workbook.CmdClearCell,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1},
	})
}

// GROVE-98: oversized ranges are rejected by an overflow-safe span check before any
// iteration or allocation; small ranges are unchanged.
func TestFormulaOversizedRange(t *testing.T) {
	for _, f := range []string{"=SUM(A1:A2000000)", "=SUM(A1:XFD1048576)"} {
		out := mustApply(t, workbook.NewEnvelope(), workbook.Command{
			Type:   workbook.CmdSetCell,
			Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0},
			Value:  f,
		})
		if c := cellAt(out, 0, 0); c.Value != "#VALUE!" {
			t.Fatalf("%s = %v, want #VALUE!", f, c.Value)
		}
	}
}

func TestFormulaCumulativeRangeBudget(t *testing.T) {
	// Two ranges whose combined span exceeds the per-formula budget: the second is
	// rejected even though each alone is within the single-range limit.
	out := mustApply(t, workbook.NewEnvelope(), workbook.Command{
		Type:   workbook.CmdSetCell,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1},
		Value:  "=SUM(A1:A600000)+SUM(A1:A600000)",
	})
	if c := cellAt(out, 0, 1); c.Value != "#VALUE!" {
		t.Fatalf("cumulative budget = %v, want #VALUE!", c.Value)
	}
}

// GROVE-99: structural row/column edits keep formulas attached to surviving targets.
func TestFormulaShiftInsertRow(t *testing.T) {
	base := workbook.NewEnvelope()
	base.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 7},
		{Row: 0, Col: 1, Formula: "=A1+1"},
	}
	out := mustApply(t, base, workbook.Command{
		Type:   workbook.CmdInsertRows,
		Target: workbook.Target{SheetID: "s1", Row: 0, Count: 1},
	})
	c := cellAt(out, 1, 1) // B1 moved to B2
	if c == nil || c.Value != float64(8) || c.Formula != "=(A2+1)" {
		t.Fatalf("B2 = %+v, want value 8 formula =(A2+1)", c)
	}
}

func TestFormulaShiftDeleteReferencedRow(t *testing.T) {
	base := workbook.NewEnvelope()
	base.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 7},
		{Row: 1, Col: 1, Formula: "=A1+1"},
	}
	out := mustApply(t, base, workbook.Command{
		Type:   workbook.CmdDeleteRows,
		Target: workbook.Target{SheetID: "s1", Row: 0, Count: 1},
	})
	c := cellAt(out, 0, 1) // B2 moved to B1; its target A1 was deleted
	if c == nil || c.Value != "#REF!" || c.Formula != "=(#REF!+1)" {
		t.Fatalf("B1 = %+v, want #REF! formula =(#REF!+1)", c)
	}
}

func TestFormulaShiftInsertCol(t *testing.T) {
	base := workbook.NewEnvelope()
	base.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 7},
		{Row: 0, Col: 1, Formula: "=A1+1"},
	}
	out := mustApply(t, base, workbook.Command{
		Type:   workbook.CmdInsertCols,
		Target: workbook.Target{SheetID: "s1", Col: 0, Count: 1},
	})
	c := cellAt(out, 0, 2) // B1 moved to C1
	if c == nil || c.Value != float64(8) || c.Formula != "=(B1+1)" {
		t.Fatalf("C1 = %+v, want value 8 formula =(B1+1)", c)
	}
}

func TestFormulaShiftRangeInsertRow(t *testing.T) {
	base := workbook.NewEnvelope()
	base.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 1},
		{Row: 1, Col: 0, Value: 2},
		{Row: 2, Col: 0, Value: 3},
		{Row: 0, Col: 1, Formula: "=SUM(A1:A3)"},
	}
	out := mustApply(t, base, workbook.Command{
		Type:   workbook.CmdInsertRows,
		Target: workbook.Target{SheetID: "s1", Row: 0, Count: 1},
	})
	c := cellAt(out, 1, 1)
	if c == nil || c.Value != float64(6) || c.Formula != "=SUM(A2:A4)" {
		t.Fatalf("B2 = %+v, want value 6 formula =SUM(A2:A4)", c)
	}
}

func TestFormulaShiftRangeDeletePartial(t *testing.T) {
	base := workbook.NewEnvelope()
	base.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 1},
		{Row: 1, Col: 0, Value: 2},
		{Row: 2, Col: 0, Value: 3},
		{Row: 0, Col: 1, Formula: "=SUM(A1:A3)"},
	}
	out := mustApply(t, base, workbook.Command{
		Type:   workbook.CmdDeleteRows,
		Target: workbook.Target{SheetID: "s1", Row: 1, Count: 1},
	})
	c := cellAt(out, 0, 1)
	if c == nil || c.Value != float64(4) || c.Formula != "=SUM(A1:A2)" {
		t.Fatalf("B1 = %+v, want value 4 formula =SUM(A1:A2)", c)
	}
}

// GROVE-100: every numeric representation accepted by the schema evaluates
// consistently in arithmetic, comparisons, and aggregates.
func TestFormulaNumericRepresentations(t *testing.T) {
	reps := []any{int64(7), json.Number("7"), float64(7), int(7)}
	for _, rep := range reps {
		base := workbook.NewEnvelope()
		base.Content.Sheets[0].Cells = []*workbook.Cell{{Row: 0, Col: 0, Value: rep}}
		out := mustApply(t, base, workbook.Command{
			Type:   workbook.CmdSetRange,
			Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1, ToRow: 0, ToCol: 4},
			Values: [][]any{{"=A1+1", "=SUM(A1:A1)", "=A1>6", "=A1=7"}},
		})
		want := map[int]any{1: float64(8), 2: float64(7), 3: true, 4: true}
		for col, w := range want {
			if c := cellAt(out, 0, col); c == nil || c.Value != w {
				t.Fatalf("rep %T col %d = %+v, want %v", rep, col, c, w)
			}
		}
	}
}

// GROVE-101: a circular reference on one operand is detected even when the other
// operand carries an unrelated error.
func TestFormulaMaskedCycle(t *testing.T) {
	out := mustApply(t, workbook.NewEnvelope(), workbook.Command{
		Type:   workbook.CmdSetRange,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0, ToRow: 0, ToCol: 2},
		Values: [][]any{{"=B1+C1", "=1/0", "=A1"}},
	})
	want := map[int]any{0: "#CYCLE!", 1: "#DIV/0!", 2: "#CYCLE!"}
	for col, w := range want {
		if c := cellAt(out, 0, col); c == nil || c.Value != w {
			t.Fatalf("col %d = %+v, want %v", col, c, w)
		}
	}
}