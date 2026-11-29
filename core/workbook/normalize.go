package workbook

import (
	"sort"

	"github.com/bmeddeb/grove/core/canonical"
)

// Normalize puts the envelope into deterministic canonical form: NFC sheet names
// and string cell values, empty cells removed, and each sheet's cells sorted by
// (row, col) with duplicate addresses collapsed to the last value. Sheet order is
// preserved (it is semantic tab order). Normalization is idempotent and is applied
// before hashing and after every command.
func Normalize(e *Envelope) {
	if e == nil || e.Content == nil {
		return
	}
	for _, s := range e.Content.Sheets {
		if s == nil {
			continue
		}
		s.Name = canonical.NormalizeString(s.Name)
		s.Cells = normalizeCells(s.Cells)
	}
}

func normalizeCells(cells []*Cell) []*Cell {
	out := make([]*Cell, 0, len(cells))
	for _, c := range cells {
		if c == nil {
			continue
		}
		if s, ok := c.Value.(string); ok {
			c.Value = canonical.NormalizeString(s)
		}
		if c.Formula != "" {
			c.Formula = canonical.NormalizeString(c.Formula)
		}
		if c.Formula == "" && isEmptyValue(c.Value) {
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Row != out[j].Row {
			return out[i].Row < out[j].Row
		}
		return out[i].Col < out[j].Col
	})
	// Collapse duplicate addresses, keeping the last value (stable sort preserves
	// input order among equals).
	dedup := out[:0]
	for _, c := range out {
		if n := len(dedup); n > 0 && dedup[n-1].Row == c.Row && dedup[n-1].Col == c.Col {
			dedup[n-1] = c
			continue
		}
		dedup = append(dedup, c)
	}
	if dedup == nil {
		dedup = []*Cell{}
	}
	return dedup
}