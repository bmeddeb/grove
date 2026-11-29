package workbook_test

import (
	"encoding/json"
	"errors"
	"strings"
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
		{`="Inf"+0`, "#NUM!"},
		{`="1e308"*10`, "#NUM!"},
		{`=-"Infinity"`, "#NUM!"},
		{`=SUM("NaN")`, float64(0)},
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

// TestFormulaStringLiteralInvalidSurrogate checks that an unpaired surrogate in a
// string literal decodes to U+FFFD (Go's encoding/json coercion), while a valid
// surrogate pair (an astral character) is preserved. The TypeScript mirror coerces
// unpaired surrogates in normalizeString so both cores store identical bytes.
func TestFormulaStringLiteralInvalidSurrogate(t *testing.T) {
	cases := []struct {
		wire        string
		wantValue   string
		wantFormula string
	}{
		{`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"\ud800\""}`, "\uFFFD", "=\"\uFFFD\""},
		{`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"\udc00\""}`, "\uFFFD", "=\"\uFFFD\""},
		{`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"a\ud800b\""}`, "a\uFFFDb", "=\"a\uFFFDb\""},
		{`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"\ud83d\ude00\""}`, "\U0001F600", "=\"\U0001F600\""},
	}
	for _, tc := range cases {
		var cmd workbook.Command
		if err := json.Unmarshal([]byte(tc.wire), &cmd); err != nil {
			t.Fatalf("decode %s: %v", tc.wire, err)
		}
		out, err := workbook.Apply(workbook.NewEnvelope(), cmd)
		if err != nil {
			t.Fatalf("apply %s: %v", tc.wire, err)
		}
		c := out.Content.Sheets[0].Cells[0]
		if c.Value != tc.wantValue || c.Formula != tc.wantFormula {
			t.Fatalf("%s: value %q formula %q, want %q / %q", tc.wire, c.Value, c.Formula, tc.wantValue, tc.wantFormula)
		}
	}
}

// TestFormulaStringLiteralStreamSafe checks that normalization applies the UAX #15
// Stream-Safe Text Format: a Combining Grapheme Joiner (U+034F) is inserted before a
// rune that would push a run of consecutive non-starters past 30. The count is driven
// by INPUT runes, so composition-shortened runs (a + 31 acutes) and Hangul's
// algorithmic trailing-Jamo accounting (an LV syllable trails 1 non-starter) are
// covered. The TypeScript mirror reproduces this in normalizeString (GROVE-139).
func TestFormulaStringLiteralStreamSafe(t *testing.T) {
	m := strings.Repeat("\u0350", 1)
	cases := []struct {
		value       string
		wantValue   string
		wantFormula string
	}{
		{"x" + strings.Repeat(m, 30), "x" + strings.Repeat(m, 30), ""},
		{"x" + strings.Repeat(m, 31), "x" + strings.Repeat(m, 30) + "\u034F" + m, ""},
		{"a" + strings.Repeat("\u0301", 31), "\u00E1" + strings.Repeat("\u0301", 29) + "\u034F" + "\u0301", ""},
		{"\uAC00" + strings.Repeat(m, 30), "\uAC00" + strings.Repeat(m, 29) + "\u034F" + m, ""},
		{`="x` + strings.Repeat(m, 31) + `"`, "x" + strings.Repeat(m, 30) + "\u034F" + m, `="x` + strings.Repeat(m, 30) + "\u034F" + m + `"`},
	}
	for _, tc := range cases {
		out, err := workbook.Apply(workbook.NewEnvelope(), workbook.Command{
			Type:   workbook.CmdSetCell,
			Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0},
			Value:  tc.value,
		})
		if err != nil {
			t.Fatalf("apply %q: %v", tc.value, err)
		}
		c := out.Content.Sheets[0].Cells[0]
		if c.Value != tc.wantValue || c.Formula != tc.wantFormula {
			t.Fatalf("%q: value %q formula %q, want %q / %q", tc.value, c.Value, c.Formula, tc.wantValue, tc.wantFormula)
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