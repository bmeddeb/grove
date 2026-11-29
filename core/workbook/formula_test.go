package workbook_test

import (
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

// evalFormula sets a single formula at A1 of an empty sheet and returns the computed
// value (or the error code if the command is rejected).
func evalFormula(t *testing.T, formula string) any {
	t.Helper()
	out, err := workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type:   workbook.CmdSetCell,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0},
		Value:  formula,
	})
	if err != nil {
		t.Fatalf("apply %q: %v", formula, err)
	}
	return out.Content.Sheets[0].Cells[0].Value
}

func TestFormulaArithmetic(t *testing.T) {
	cases := []struct {
		formula string
		want    any
	}{
		{"=1+2*3", float64(7)},
		{"=(1+2)*3", float64(9)},
		{"=-5+3", float64(-2)},
		{"=10/4", float64(2.5)},
		{"=1/0", "#DIV/0!"},
		{"=2>1", true},
		{"=2<=1", false},
		{"=ABS(-7)", float64(7)},
		{"=ROUND(2.5,0)", float64(3)},
		{"=ROUND(-2.5,0)", float64(-3)},
		{"=ROUND(2.345,2)", float64(2.35)},
		{"=IF(1>0,10,20)", float64(10)},
		{"=IF(1<0,10,20)", float64(20)},
		{"=FOO(1)", "#NAME?"},
	}
	for _, tc := range cases {
		t.Run(tc.formula, func(t *testing.T) {
			got := evalFormula(t, tc.formula)
			if got != tc.want {
				t.Fatalf("%s = %v (%T), want %v (%T)", tc.formula, got, got, tc.want, tc.want)
			}
		})
	}
}

func TestFormulaReferencesAndAggregates(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 1},
		{Row: 1, Col: 0, Value: 2},
		{Row: 2, Col: 0, Value: 3},
		{Row: 3, Col: 0, Value: "x"},
	}
	out, err := workbook.Apply(e, workbook.Command{
		Type:   workbook.CmdSetRange,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 1, ToRow: 3, ToCol: 1},
		Values: [][]any{{"=SUM(A1:A4)"}, {"=COUNT(A1:A4)"}, {"=AVERAGE(A1:A3)"}, {"=A1+A3"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]any{0: float64(6), 1: float64(3), 2: float64(2), 3: float64(4)}
	for _, c := range out.Content.Sheets[0].Cells {
		if c.Col != 1 {
			continue
		}
		if c.Value != want[c.Row] {
			t.Fatalf("B%d = %v, want %v", c.Row+1, c.Value, want[c.Row])
		}
	}
}

func TestFormulaCycle(t *testing.T) {
	out, err := workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type:   workbook.CmdSetRange,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0, ToRow: 0, ToCol: 1},
		Values: [][]any{{"=B1", "=A1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range out.Content.Sheets[0].Cells {
		if c.Value != "#CYCLE!" {
			t.Fatalf("cell (%d,%d) = %v, want #CYCLE!", c.Row, c.Col, c.Value)
		}
	}
}

func TestFormulaRecomputesOnDependencyEdit(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 2},
		{Row: 0, Col: 1, Formula: "=A1*3"},
	}
	out, err := workbook.Apply(e, workbook.Command{
		Type:   workbook.CmdSetCell,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0},
		Value:  5,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range out.Content.Sheets[0].Cells {
		if c.Col == 1 {
			if c.Value != float64(15) || c.Formula != "=A1*3" {
				t.Fatalf("B1 = %v formula %q, want 15 with formula retained", c.Value, c.Formula)
			}
		}
	}
}

func TestFormulaLiteralSetClearsFormula(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{{Row: 0, Col: 0, Formula: "=1+1"}}
	out, err := workbook.Apply(e, workbook.Command{
		Type:   workbook.CmdSetCell,
		Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0},
		Value:  42,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := out.Content.Sheets[0].Cells[0]
	if c.Formula != "" || c.Value != 42 {
		t.Fatalf("literal set must clear formula: got value %v formula %q", c.Value, c.Formula)
	}
}

// TestFormulaStringAndBoolLiterals covers the GROVE-132 grammar extension: quoted
// string literals (with "" escaping) and bare TRUE/FALSE boolean literals, including
// their coercion and comparison semantics.
func TestFormulaStringAndBoolLiterals(t *testing.T) {
	cases := []struct {
		formula string
		want    any
	}{
		{`="hello"`, "hello"},
		{`=""`, ""},
		{`="say ""hi"""`, `say "hi"`},
		{"=TRUE", true},
		{"=FALSE", false},
		{"=true", true},
		{"=False", false},
		{`="a"="a"`, true},
		{`="a"<>"b"`, true},
		{`="a"<"b"`, true},
		{`="b">="a"`, true},
		{"=TRUE<>FALSE", true},
		{"=TRUE=1", false},
		{`="1"=1`, false},
		{"=TRUE<FALSE", "#VALUE!"},
		{`="2"+3`, float64(5)},
		{"=TRUE+1", float64(2)},
		{"=FALSE*5", float64(0)},
		{`="abc"+1`, "#VALUE!"},
		{`=-"3"`, float64(-3)},
		{`=IF(1>0,"yes","no")`, "yes"},
		{`=IF(1<0,"yes","no")`, "no"},
		{"=IF(0,TRUE,FALSE)", false},
		{"=IF(TRUE,TRUE,FALSE)", true},
		{"=TRUE()", "#NAME?"},
		{"=FALSE(1)", "#NAME?"},
		{`=SUM("2",3)`, float64(3)},
		{`=COUNT("2",TRUE,3)`, float64(1)},
	}
	for _, tc := range cases {
		t.Run(tc.formula, func(t *testing.T) {
			got := evalFormula(t, tc.formula)
			if got != tc.want {
				t.Fatalf("%s = %v (%T), want %v (%T)", tc.formula, got, got, tc.want, tc.want)
			}
		})
	}
}

// TestFormulaLiteralsSurviveStructuralShift checks that string/bool literals are
// leaves under reference rewriting: a row insert shifts the references but renders
// the literals byte-identically (including doubled-quote escaping).
func TestFormulaLiteralsSurviveStructuralShift(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: 5},
		{Row: 0, Col: 1, Formula: `=IF(A1>0,"say ""hi""","no")`},
		{Row: 0, Col: 2, Formula: "=TRUE"},
	}
	out, err := workbook.Apply(e, workbook.Command{
		Type:   workbook.CmdInsertRows,
		Target: workbook.Target{SheetID: "s1", Row: 0, Count: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]struct {
		formula string
		value   any
	}{
		1: {`=IF((A2>0),"say ""hi""","no")`, "say \"hi\""},
		2: {"=TRUE", true},
	}
	for _, c := range out.Content.Sheets[0].Cells {
		if c.Col == 0 {
			continue
		}
		w := want[c.Col]
		if c.Formula != w.formula || c.Value != w.value {
			t.Fatalf("col %d: formula %q value %v, want %q / %v", c.Col, c.Formula, c.Value, w.formula, w.value)
		}
	}
}

func TestFormulaInvalidSyntaxRejected(t *testing.T) {
	for _, f := range []string{"=1+", "=SUM(", "=A1:", "=)", "=*2", `="abc`, `="a""`} {
		_, err := workbook.Apply(workbook.NewEnvelope(), workbook.Command{
			Type:   workbook.CmdSetCell,
			Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0},
			Value:  f,
		})
		var we *workbook.Error
		if !errors.As(err, &we) || we.Code != workbook.CodeInvalidCommand {
			t.Fatalf("%q: expected invalid_command, got %v", f, err)
		}
	}
}