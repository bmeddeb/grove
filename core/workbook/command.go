package workbook

// Command types understood by the Go workbook core. All are intent-only: the
// service executes them against a base snapshot; clients never submit snapshots.
const (
	CmdRead        = "workbook.read"
	CmdSetCell     = "workbook.setCell"
	CmdClearCell   = "workbook.clearCell"
	CmdSetRange    = "workbook.setRange"
	CmdClearRange  = "workbook.clearRange"
	CmdInsertRows  = "workbook.insertRows"
	CmdDeleteRows  = "workbook.deleteRows"
	CmdInsertCols  = "workbook.insertCols"
	CmdDeleteCols  = "workbook.deleteCols"
	CmdAddSheet    = "workbook.addSheet"
	CmdRemoveSheet = "workbook.removeSheet"
	CmdRenameSheet = "workbook.renameSheet"
)

// Target addresses a sheet and a cell, a rectangular range, or a row/column band.
//   - setCell/clearCell: Row, Col name the cell.
//   - setRange/clearRange: Row, Col are the top-left and ToRow, ToCol the
//     bottom-right (inclusive) of the range.
//   - insertRows/deleteRows: Row is the start index and Count the band size.
//   - insertCols/deleteCols: Col is the start index and Count the band size.
//   - removeSheet/renameSheet: SheetID names the sheet.
//
// Addresses are zero-based. Insertions shift existing cells; deletions remove a
// band and close the gap.
//
// This is the workbook unit-type addressing scheme: cell coordinates with inclusive
// range ends. It differs from the document unit type, which uses Unicode code-point
// text offsets with an exclusive end (see the package doc, GROVE-52).
type Target struct {
	SheetID string `json:"sheetId,omitempty"`
	Row     int    `json:"row,omitempty"`
	Col     int    `json:"col,omitempty"`
	ToRow   int    `json:"toRow,omitempty"`
	ToCol   int    `json:"toCol,omitempty"`
	Count   int    `json:"count,omitempty"`
}

// Command is an intent-only Grove workbook command. Optional fields carry the
// parameters of specific command types and are omitted otherwise.
type Command struct {
	Type   string  `json:"type"`
	Target Target  `json:"target"`
	Value  any     `json:"value,omitempty"`  // setCell
	Values [][]any `json:"values,omitempty"` // setRange, row-major
	Name   string  `json:"name,omitempty"`   // addSheet / renameSheet
	NewID  string  `json:"newId,omitempty"`  // addSheet: stable ID of the new sheet
}

// Apply validates the base envelope, executes the command on a copy, normalizes the
// result, and returns it. The input envelope is never mutated. New snapshots and
// edits use Apply, which enforces the shared coordinate limit on the base.
func Apply(e *Envelope, cmd Command) (*Envelope, error) {
	return apply(e, cmd, Validate)
}

// ApplyStored applies a command to a previously persisted snapshot, tolerating
// pre-limit coordinates already present in the base (GROVE-118). Command targets
// are still bounded by ValidCoordinate, so a new edit cannot introduce an
// above-limit address; grandfathered cells survive normalization byte-for-byte, so
// a head read or idempotent replay keeps the canonical snapshot and recorded hash.
// The store uses this for reads, clearing edits, and replay against legacy heads.
func ApplyStored(e *Envelope, cmd Command) (*Envelope, error) {
	return apply(e, cmd, ValidateStoredSnapshot)
}

func apply(e *Envelope, cmd Command, validateBase func(*Envelope) error) (*Envelope, error) {
	if err := validateBase(e); err != nil {
		return nil, err
	}
	out := e.Clone()

	var err error
	switch cmd.Type {
	case CmdRead:
		return finish(out), nil
	case CmdSetCell:
		err = setCell(out, cmd)
	case CmdClearCell:
		err = clearCell(out, cmd)
	case CmdSetRange:
		err = setRange(out, cmd)
	case CmdClearRange:
		err = clearRange(out, cmd)
	case CmdInsertRows:
		err = shiftRows(out, cmd, true)
	case CmdDeleteRows:
		err = shiftRows(out, cmd, false)
	case CmdInsertCols:
		err = shiftCols(out, cmd, true)
	case CmdDeleteCols:
		err = shiftCols(out, cmd, false)
	case CmdAddSheet:
		err = addSheet(out, cmd)
	case CmdRemoveSheet:
		err = removeSheet(out, cmd)
	case CmdRenameSheet:
		err = renameSheet(out, cmd)
	default:
		return nil, errf(CodeInvalidCommand, "unknown command %q", cmd.Type)
	}
	if err != nil {
		return nil, err
	}
	return finish(out), nil
}

// finish normalizes the envelope, recomputes every formula cell against the current
// sheet contents, and normalizes again so the result is canonical and stable.
func finish(out *Envelope) *Envelope {
	Normalize(out)
	Recalculate(out)
	Normalize(out)
	return out
}

// requireSheet resolves the target sheet or returns a node_not_found error.
func requireSheet(e *Envelope, id string) (*Sheet, error) {
	s := e.FindSheet(id)
	if s == nil {
		return nil, errf(CodeNodeNotFound, "no sheet with id %q", id)
	}
	return s, nil
}