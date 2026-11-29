package importexport

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

func TestCSVImportsLiteralCellsAndPositions(t *testing.T) {
	snapshot, err := ImportCSV([]byte("\ufeff001,,cafe\u0301\r\n\r\n,,\r\n\"=2+2\",\"multi\r\nline\",TRUE\r\nnext\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []*workbook.Cell{
		{Value: "001"}, {Col: 2, Value: "café"},
		{Row: 3, Value: "=2+2"}, {Row: 3, Col: 1, Value: "multi\nline"}, {Row: 3, Col: 2, Value: "TRUE"},
		{Row: 4, Value: "next"},
	}
	if got := snapshot.Content.Sheets[0].Cells; !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected imported cells: %+v", snapshot)
	}
}

func TestCSVExportsSelectedSheetAndNeutralizesFormulas(t *testing.T) {
	env := workbook.NewEnvelope()
	sheet := workbook.NewSheet("other", "Second tab")
	env.Content.Sheets = append(env.Content.Sheets, sheet)
	sheet.Cells = []*workbook.Cell{
		{Row: 1, Value: " =2+2"}, {Row: 1, Col: 1, Value: -3},
		{Row: 1, Col: 2, Value: 7, Formula: "=SUM(A1:A2)"},
		{Row: 1, Col: 3, Value: "@user"}, {Row: 1, Col: 4, Value: "\tordinary"},
	}
	data, err := ExportCSV(env, sheet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), ",,,,\n' =2+2,-3,7,'@user,'\tordinary\n"; got != want {
		t.Fatalf("exported %q, want %q", got, want)
	}
	if data, err := ExportCSV(env, ""); err != nil || len(data) != 0 {
		t.Fatalf("empty default sheet = %q, %v", data, err)
	}
}

func TestCSVRoundTripPreservesSingleColumnBlankRows(t *testing.T) {
	env := workbook.NewEnvelope()
	env.Content.Sheets[0].Cells = []*workbook.Cell{{Row: 2, Value: "third"}}
	data, err := ExportCSV(env, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "\"\"\n\"\"\nthird\n"; got != want {
		t.Fatalf("exported %q, want %q", got, want)
	}
	imported, err := ImportCSV(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(env, imported) {
		t.Fatalf("blank rows did not round-trip: %q", data)
	}
}

func TestCSVRoundTripDistinguishesFileBOMFromCellText(t *testing.T) {
	env := workbook.NewEnvelope()
	env.Content.Sheets[0].Cells = []*workbook.Cell{{Value: "\ufefffirst"}, {Col: 1, Value: "\ufeffsecond"}}
	data, err := ExportCSV(env, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "\"\ufefffirst\",\ufeffsecond\n"; got != want {
		t.Fatalf("exported %q, want %q", got, want)
	}
	for _, input := range [][]byte{data, append([]byte("\ufeff"), data...)} {
		imported, err := ImportCSV(input)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(env, imported) {
			t.Fatalf("leading U+FEFF did not round-trip: %q", input)
		}
	}
	if got, want := safeCSVText("\ufeff=2+2"), "'\ufeff=2+2"; got != want {
		t.Fatalf("formula-like text = %q, want %q", got, want)
	}
}

func TestCSVRejectsMalformedAndExcessiveInputs(t *testing.T) {
	for _, bad := range [][]byte{[]byte(`"unclosed`), {0xff}} {
		if _, err := ImportCSV(bad); err == nil {
			t.Errorf("accepted malformed CSV %q", bad)
		}
	}
	if _, err := ImportCSV(bytes.Repeat([]byte{'a'}, MaxCSVBytes+1)); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized CSV import: %v", err)
	}
	env := workbook.NewEnvelope()
	sheet := env.Content.Sheets[0]
	sheet.Cells = []*workbook.Cell{{Value: strings.Repeat("a", MaxCSVBytes+1)}}
	if _, err := ExportCSV(env, ""); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized CSV export: %v", err)
	}
	sheet.Cells = []*workbook.Cell{{Value: "\ufeff" + strings.Repeat("a", MaxCSVBytes-len("\ufeff")-1)}}
	if _, err := ExportCSV(env, ""); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized quoted CSV export: %v", err)
	}
	sheet.Cells = []*workbook.Cell{{Row: maxCSVGridCells, Value: "large index"}}
	if _, err := ExportCSV(env, ""); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("unbounded sparse CSV export: %v", err)
	}
}
