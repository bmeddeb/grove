package workbook

import (
	"encoding/json"
	"math"
)

// Validate checks that the envelope conforms to the Grove workbook schema: schema
// identifiers, at least one sheet, unique stable sheet IDs, non-empty names, and
// well-formed sparse cells (non-negative integer addresses within the shared
// coordinate limit, scalar values, no duplicate addresses). It returns a typed
// Error on the first violation. New snapshots and edits must pass Validate.
func Validate(e *Envelope) error {
	return validateEnvelope(e, ValidCoordinate)
}

// ValidateStoredSnapshot checks a previously persisted snapshot with the same
// schema rules as Validate, but tolerates non-negative coordinates above the
// shared safe-integer limit. Revisions accepted before that limit existed
// (GROVE-110/114) may carry larger addresses; they remain readable and replayable
// so the immutable revision bytes and recorded hash are preserved (GROVE-118).
// It never mutates the envelope. New edits must still pass strict Validate.
func ValidateStoredSnapshot(e *Envelope) error {
	return validateEnvelope(e, ValidStoredCoordinate)
}

func validateEnvelope(e *Envelope, coordOK func(int) bool) error {
	if e == nil {
		return errf(CodeInvalidSchema, "nil envelope")
	}
	if e.Schema != SchemaName {
		return errf(CodeInvalidSchema, "schema must be %q, got %q", SchemaName, e.Schema)
	}
	if e.SchemaVersion != SchemaVersion {
		return errf(CodeInvalidSchema, "unsupported schemaVersion %d", e.SchemaVersion)
	}
	if e.Content == nil {
		return errf(CodeInvalidSchema, "content must be a workbook")
	}
	if len(e.Content.Sheets) == 0 {
		return errf(CodeInvalidSchema, "workbook must contain at least one sheet")
	}
	seen := map[string]bool{}
	for _, s := range e.Content.Sheets {
		if s == nil {
			return errf(CodeInvalidSchema, "nil sheet")
		}
		if s.ID == "" {
			return errf(CodeInvalidSchema, "sheet missing stable id")
		}
		if seen[s.ID] {
			return errf(CodeInvalidSchema, "duplicate sheet id %q", s.ID)
		}
		seen[s.ID] = true
		if s.Name == "" {
			return errf(CodeInvalidSchema, "sheet %q missing name", s.ID)
		}
		if err := validateCells(s, coordOK); err != nil {
			return err
		}
	}
	return nil
}

func validateCells(s *Sheet, coordOK func(int) bool) error {
	var prev *Cell
	for _, c := range s.Cells {
		if c == nil {
			return errf(CodeInvalidSchema, "nil cell in sheet %q", s.ID)
		}
		if !coordOK(c.Row) || !coordOK(c.Col) {
			return errf(CodeInvalidOffset, "cell address (%d,%d) out of range", c.Row, c.Col)
		}
		if !ValidValue(c.Value) {
			return errf(CodeInvalidValue, "cell (%d,%d) value must be a string, number, bool, or null", c.Row, c.Col)
		}
		if c.Formula != "" {
			if !IsFormula(c.Formula) {
				return errf(CodeInvalidSchema, "cell (%d,%d) formula must start with '='", c.Row, c.Col)
			}
			if _, err := parseFormula(c.Formula); err != nil {
				return errf(CodeInvalidSchema, "cell (%d,%d) invalid formula: %v", c.Row, c.Col, err)
			}
		}
		if prev != nil && prev.Row == c.Row && prev.Col == c.Col {
			return errf(CodeInvalidSchema, "duplicate cell address (%d,%d) in sheet %q", c.Row, c.Col, s.ID)
		}
		prev = c
	}
	return nil
}

// ValidValue reports whether v is an allowed cell value: a JSON scalar (string,
// finite number, bool) or nil. Objects and arrays are rejected; spreadsheet cells
// hold scalars in this schema version.
func ValidValue(v any) bool {
	switch x := v.(type) {
	case nil, bool, string:
		return true
	case int:
		return true
	case int64:
		return true
	case float64:
		return !math.IsNaN(x) && !math.IsInf(x, 0)
	case json.Number:
		f, err := x.Float64()
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return false
	}
}
