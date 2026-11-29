package workbook

import (
	"strconv"
	"strings"
)

// formulaError is a cell-level evaluation error. It propagates through dependent
// formulas and is stored as its token string in the cell's Value. These are values,
// not command failures: a command that produces a circular reference still succeeds,
// and the affected cells display the error token (as in a spreadsheet).
type formulaError string

const (
	errDiv0  formulaError = "#DIV/0!"
	errCycle formulaError = "#CYCLE!"
	errRef   formulaError = "#REF!"
	errValue formulaError = "#VALUE!"
	errName  formulaError = "#NAME?"
)

func (e formulaError) Error() string { return string(e) }

func isFormulaError(v any) bool {
	_, ok := v.(formulaError)
	return ok
}

// IsFormula reports whether a cell value string is a formula literal (begins with
// "="). The core stores such strings as Cell.Formula and computes their value.
func IsFormula(s string) bool {
	return strings.HasPrefix(s, "=")
}

// parseA1 converts an A1-style reference (column letters + 1-based row, e.g. "A1",
// "AB12") to zero-based (row, col). It returns ok=false for malformed references.
func parseA1(ref string) (row, col int, ok bool) {
	ref = strings.ToUpper(strings.TrimSpace(ref))
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		i++
	}
	if i == 0 || i == len(ref) {
		return 0, 0, false
	}
	letters, digits := ref[:i], ref[i:]
	c := 0
	for _, ch := range letters {
		c = c*26 + int(ch-'A') + 1
	}
	r, err := strconv.Atoi(digits)
	if err != nil || r < 1 {
		return 0, 0, false
	}
	return r - 1, c - 1, true
}

// cellKey addresses a cell within a sheet for recalculation lookups.
type cellKey struct{ row, col int }

// Recalculate recomputes every formula cell's stored value across the workbook.
// References are same-sheet A1 cells/ranges. Evaluation is deterministic and detects
// circular references (yielding #CYCLE!). Literal cells are left untouched. It is
// applied after every command so accepted snapshots always carry current values.
func Recalculate(e *Envelope) {
	if e == nil || e.Content == nil {
		return
	}
	for _, s := range e.Content.Sheets {
		if s != nil {
			recalcSheet(s)
		}
	}
}

func recalcSheet(s *Sheet) {
	cells := make(map[cellKey]*Cell, len(s.Cells))
	for _, c := range s.Cells {
		cells[cellKey{c.Row, c.Col}] = c
	}
	memo := make(map[cellKey]any)
	visiting := make(map[cellKey]bool)

	var evalCell func(c *Cell) any
	evalCell = func(c *Cell) any {
		k := cellKey{c.Row, c.Col}
		if v, ok := memo[k]; ok {
			return v
		}
		if c.Formula == "" {
			memo[k] = c.Value
			return c.Value
		}
		if visiting[k] {
			return errCycle
		}
		visiting[k] = true
		var result any
		ast, err := parseFormula(c.Formula)
		if err != nil {
			result = errRef
		} else {
			result = evalNode(ast, func(row, col int) any {
				ref := cells[cellKey{row, col}]
				if ref == nil {
					return nil // empty cell
				}
				return evalCell(ref)
			})
		}
		visiting[k] = false
		memo[k] = result
		return result
	}

	for _, c := range s.Cells {
		if c.Formula == "" {
			continue
		}
		v := evalCell(c)
		if fe, ok := v.(formulaError); ok {
			c.Value = string(fe)
		} else {
			c.Value = v
		}
	}
}

// toNumber coerces a value to a float64 for arithmetic. Empty cells count as 0,
// booleans as 1/0, and numeric strings parse; other text is #VALUE!. Errors
// propagate.
func toNumber(v any) (float64, formulaError) {
	switch x := v.(type) {
	case nil:
		return 0, ""
	case float64:
		return x, ""
	case int:
		return float64(x), ""
	case bool:
		if x {
			return 1, ""
		}
		return 0, ""
	case formulaError:
		return 0, x
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return f, ""
		}
		return 0, errValue
	default:
		return 0, errValue
	}
}

// numericOnly reports whether v is a number (not bool/text/empty) for aggregates.
func numericOnly(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	default:
		return 0, false
	}
}