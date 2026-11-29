package workbook

import "github.com/bmeddeb/grove/core/canonical"

func setCell(e *Envelope, cmd Command) error {
	t := cmd.Target
	if !ValidCoordinate(t.Row) || !ValidCoordinate(t.Col) {
		return errf(CodeInvalidOffset, "cell address (%d,%d) out of range", t.Row, t.Col)
	}
	if !ValidValue(cmd.Value) {
		return errf(CodeInvalidValue, "cell value must be a string, number, bool, or null")
	}
	s, err := requireSheet(e, t.SheetID)
	if err != nil {
		return err
	}
	return applyCellValue(s, t.Row, t.Col, cmd.Value)
}

// applyCellValue stores a cell value, treating a "=" -prefixed string as a formula
// (validated for syntax here; its value is computed by recalculation). Other values
// are stored as NFC-normalized literals.
func applyCellValue(s *Sheet, row, col int, value any) error {
	if str, ok := value.(string); ok && IsFormula(str) {
		f := canonical.NormalizeString(str)
		if _, err := parseFormula(f); err != nil {
			return errf(CodeInvalidCommand, "invalid formula: %v", err)
		}
		s.setFormula(row, col, f)
		return nil
	}
	s.setCell(row, col, normalizeValue(value))
	return nil
}

func clearCell(e *Envelope, cmd Command) error {
	t := cmd.Target
	if !ValidCoordinate(t.Row) || !ValidCoordinate(t.Col) {
		return errf(CodeInvalidOffset, "cell address (%d,%d) out of range", t.Row, t.Col)
	}
	s, err := requireSheet(e, t.SheetID)
	if err != nil {
		return err
	}
	s.setCell(t.Row, t.Col, nil)
	return nil
}

func setRange(e *Envelope, cmd Command) error {
	t := cmd.Target
	if err := validateRange(t); err != nil {
		return err
	}
	rows := t.ToRow - t.Row + 1
	cols := t.ToCol - t.Col + 1
	if len(cmd.Values) != rows {
		return errf(CodeInvalidTarget, "setRange expects %d rows of values, got %d", rows, len(cmd.Values))
	}
	for i, row := range cmd.Values {
		if len(row) != cols {
			return errf(CodeInvalidTarget, "setRange row %d expects %d values, got %d", i, cols, len(row))
		}
		for _, v := range row {
			if !ValidValue(v) {
				return errf(CodeInvalidValue, "range value must be a string, number, bool, or null")
			}
		}
	}
	s, err := requireSheet(e, t.SheetID)
	if err != nil {
		return err
	}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if err := applyCellValue(s, t.Row+r, t.Col+c, cmd.Values[r][c]); err != nil {
				return err
			}
		}
	}
	return nil
}

func clearRange(e *Envelope, cmd Command) error {
	t := cmd.Target
	if err := validateRange(t); err != nil {
		return err
	}
	s, err := requireSheet(e, t.SheetID)
	if err != nil {
		return err
	}
	kept := s.Cells[:0]
	for _, c := range s.Cells {
		if c.Row >= t.Row && c.Row <= t.ToRow && c.Col >= t.Col && c.Col <= t.ToCol {
			continue
		}
		kept = append(kept, c)
	}
	s.Cells = kept
	return nil
}

// validateRange checks a rectangular range target: coordinates within the shared
// contract and a bottom-right at or after the top-left (inclusive bounds).
func validateRange(t Target) error {
	if !ValidCoordinate(t.Row) || !ValidCoordinate(t.Col) {
		return errf(CodeInvalidOffset, "range start (%d,%d) out of range", t.Row, t.Col)
	}
	if !ValidCoordinate(t.ToRow) || !ValidCoordinate(t.ToCol) {
		return errf(CodeInvalidOffset, "range end (%d,%d) out of range", t.ToRow, t.ToCol)
	}
	if t.ToRow < t.Row || t.ToCol < t.Col {
		return errf(CodeInvalidTarget, "range end (%d,%d) must be at or after start (%d,%d)", t.ToRow, t.ToCol, t.Row, t.Col)
	}
	return nil
}

// shiftRows inserts (insert=true) or deletes (insert=false) a band of Count rows
// starting at Row. Insertion moves cells at or below Row down; deletion removes the
// band and moves cells below it up.
func shiftRows(e *Envelope, cmd Command, insert bool) error {
	t := cmd.Target
	if t.Count < 1 || !ValidCoordinate(t.Count) {
		return errf(CodeInvalidCommand, "row count must be in [1, 2^53-1]")
	}
	if !ValidCoordinate(t.Row) {
		return errf(CodeInvalidOffset, "row index %d out of range", t.Row)
	}
	s, err := requireSheet(e, t.SheetID)
	if err != nil {
		return err
	}
	if insert {
		// Reject before mutating if any shifted cell would leave the coordinate
		// contract; this keeps Go and TypeScript from rounding distinct addresses
		// together (GROVE-110).
		for _, c := range s.Cells {
			if c.Row >= t.Row && c.Row+t.Count > maxCoordinate {
				return errf(CodeInvalidOffset, "row insert would exceed the coordinate limit")
			}
		}
		if err := checkShiftedInsertRefs(s, "row", t.Row, t.Count); err != nil {
			return err
		}
		for _, c := range s.Cells {
			if c.Row >= t.Row {
				c.Row += t.Count
			}
		}
		rewriteFormulas(s, "row", t.Row, t.Count, true)
		return nil
	}
	if t.Row+t.Count > maxCoordinate {
		return errf(CodeInvalidOffset, "row delete band exceeds the coordinate limit")
	}
	kept := s.Cells[:0]
	for _, c := range s.Cells {
		switch {
		case c.Row >= t.Row && c.Row < t.Row+t.Count:
			// removed band
		case c.Row >= t.Row+t.Count:
			c.Row -= t.Count
			kept = append(kept, c)
		default:
			kept = append(kept, c)
		}
	}
	s.Cells = kept
	rewriteFormulas(s, "row", t.Row, t.Count, false)
	return nil
}

// shiftCols inserts or deletes a band of Count columns starting at Col, mirroring
// shiftRows along the column axis.
func shiftCols(e *Envelope, cmd Command, insert bool) error {
	t := cmd.Target
	if t.Count < 1 || !ValidCoordinate(t.Count) {
		return errf(CodeInvalidCommand, "column count must be in [1, 2^53-1]")
	}
	if !ValidCoordinate(t.Col) {
		return errf(CodeInvalidOffset, "column index %d out of range", t.Col)
	}
	s, err := requireSheet(e, t.SheetID)
	if err != nil {
		return err
	}
	if insert {
		for _, c := range s.Cells {
			if c.Col >= t.Col && c.Col+t.Count > maxCoordinate {
				return errf(CodeInvalidOffset, "column insert would exceed the coordinate limit")
			}
		}
		if err := checkShiftedInsertRefs(s, "col", t.Col, t.Count); err != nil {
			return err
		}
		for _, c := range s.Cells {
			if c.Col >= t.Col {
				c.Col += t.Count
			}
		}
		rewriteFormulas(s, "col", t.Col, t.Count, true)
		return nil
	}
	if t.Col+t.Count > maxCoordinate {
		return errf(CodeInvalidOffset, "column delete band exceeds the coordinate limit")
	}
	kept := s.Cells[:0]
	for _, c := range s.Cells {
		switch {
		case c.Col >= t.Col && c.Col < t.Col+t.Count:
			// removed band
		case c.Col >= t.Col+t.Count:
			c.Col -= t.Count
			kept = append(kept, c)
		default:
			kept = append(kept, c)
		}
	}
	s.Cells = kept
	rewriteFormulas(s, "col", t.Col, t.Count, false)
	return nil
}

func addSheet(e *Envelope, cmd Command) error {
	if cmd.NewID == "" {
		return errf(CodeInvalidCommand, "addSheet requires newId")
	}
	if cmd.Name == "" {
		return errf(CodeInvalidCommand, "addSheet requires a name")
	}
	if e.FindSheet(cmd.NewID) != nil {
		return errf(CodeInvalidCommand, "sheet id %q already exists", cmd.NewID)
	}
	e.Content.Sheets = append(e.Content.Sheets, NewSheet(cmd.NewID, canonical.NormalizeString(cmd.Name)))
	return nil
}

func removeSheet(e *Envelope, cmd Command) error {
	idx := e.sheetIndex(cmd.Target.SheetID)
	if idx < 0 {
		return errf(CodeNodeNotFound, "no sheet with id %q", cmd.Target.SheetID)
	}
	if len(e.Content.Sheets) == 1 {
		return errf(CodeInvalidCommand, "cannot remove the last sheet")
	}
	e.Content.Sheets = append(e.Content.Sheets[:idx], e.Content.Sheets[idx+1:]...)
	return nil
}

func renameSheet(e *Envelope, cmd Command) error {
	if cmd.Name == "" {
		return errf(CodeInvalidCommand, "renameSheet requires a name")
	}
	s, err := requireSheet(e, cmd.Target.SheetID)
	if err != nil {
		return err
	}
	s.Name = canonical.NormalizeString(cmd.Name)
	return nil
}

// normalizeValue NFC-normalizes string cell values; other scalars pass through.
func normalizeValue(v any) any {
	if s, ok := v.(string); ok {
		return canonical.NormalizeString(s)
	}
	return v
}
