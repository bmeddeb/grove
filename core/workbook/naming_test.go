package workbook_test

import (
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

// GROVE-52: the workbook unit type has one canonical name, and the workbook-local
// error aliases must stay equal to the stable generic wire codes so Go/TS corpus
// parity and persisted clients are unaffected by the readability rename.
func TestUnitTypeNamingContract(t *testing.T) {
	if workbook.Kind != "workbook" {
		t.Fatalf("Kind = %q, want \"workbook\"", workbook.Kind)
	}
	if workbook.SchemaName != "grove.workbook" {
		t.Fatalf("SchemaName = %q, want \"grove.workbook\"", workbook.SchemaName)
	}

	// Aliases are the same values as the generic codes (no wire change).
	if workbook.CodeSheetNotFound != workbook.CodeNodeNotFound {
		t.Fatalf("CodeSheetNotFound must equal CodeNodeNotFound")
	}
	if workbook.CodeInvalidCoordinate != workbook.CodeInvalidOffset {
		t.Fatalf("CodeInvalidCoordinate must equal CodeInvalidOffset")
	}

	// The wire strings themselves are a bound cross-unit contract; guard against an
	// accidental rename that would break the corpus and existing clients.
	stable := map[string]string{
		workbook.CodeInvalidSchema:  "invalid_schema",
		workbook.CodeInvalidCommand: "invalid_command",
		workbook.CodeInvalidTarget:  "invalid_target",
		workbook.CodeInvalidOffset:  "invalid_offset",
		workbook.CodeNodeNotFound:   "node_not_found",
		workbook.CodeInvalidValue:   "invalid_value",
	}
	for got, want := range stable {
		if got != want {
			t.Fatalf("wire code changed: got %q want %q", got, want)
		}
	}
}

// The aliases must match the codes the core actually emits, so a call site can use
// the workbook-local name and still switch on the same wire value.
func TestErrorAliasesMatchEmittedCodes(t *testing.T) {
	_, err := workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "absent"}, Value: 1,
	})
	wantCode(t, err, workbook.CodeSheetNotFound)

	_, err = workbook.Apply(workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Row: maxCoord + 1, Col: 0}, Value: 1,
	})
	wantCode(t, err, workbook.CodeInvalidCoordinate)
}