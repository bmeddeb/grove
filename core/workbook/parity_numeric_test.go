package workbook_test

import (
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

// GROVE-120: cell numeric text coerces via strconv.ParseFloat(strings.TrimSpace(x)):
// hexadecimal floats with a required p exponent, Go underscore placement, unsigned
// NaN only, and Unicode whitespace (including U+0085 but not U+FEFF). The corpus
// binds these outcomes for the TypeScript adapter; this guards the Go contract.
func TestParityNumericTextGrammar(t *testing.T) {
	cases := []struct {
		text string
		want any
	}{
		{"0x1p2", float64(4)},
		{"0x1.8p2", float64(6)},
		{"0x1p-2", float64(0.25)},
		{"0x_1p2", float64(4)},
		{"0x1p2_0", float64(1048576)},
		{"0x1p-1075", float64(0)},
		{"0x1p9999", "#VALUE!"},
		{"0x1_p2", "#VALUE!"},
		{"0x1", "#VALUE!"},
		{"+NaN", "#VALUE!"},
		{"-NaN", "#VALUE!"},
		{"NaN", "#NUM!"},
		{"+Inf", "#NUM!"},
		{"\u00855\u0085", float64(5)},
		{"\ufeff5", "#VALUE!"},
		{"1_000", float64(1000)},
	}
	for _, tc := range cases {
		e := workbook.NewEnvelope()
		e.Content.Sheets[0].Cells = []*workbook.Cell{
			{Row: 0, Col: 0, Value: tc.text},
			{Row: 0, Col: 1, Formula: "=A1*1"},
		}
		out := mustApply(t, e, workbook.Command{Type: workbook.CmdRead, Target: workbook.Target{SheetID: "s1"}})
		if c := cellAt(out, 0, 1); c.Value != tc.want {
			t.Fatalf("text %q = %v, want %v", tc.text, c.Value, tc.want)
		}
	}
}