// Package workbook implements the Grove-owned spreadsheet model: the versioned
// grove.workbook snapshot envelope, sheets, sparse cells, and the cell/range
// command contract. It is a separate schema from grove.document — spreadsheet data
// is never forced into the document node tree — but it reuses the platform's
// canonicalization (core/canonical), intent-only command style, and error codes.
//
// This package is the authoritative contract that the Go service executes and
// hashes. A browser grid editor may map these cells onto a visual substrate, but
// the Go core defines the schema, commands, normalization, and content hash.
//
// Formula evaluation, grid navigation/editing UX, import/export, and collaboration
// are separately scoped capabilities layered on this core model (see Phase 7).
//
// # Unit types and addressing
//
// Grove has two concrete content unit types, each with its own addressing scheme.
// A document (grove.document) targets a stable node ID and Unicode code-point
// offsets within a block's text, {nodeId, from, to}, with an exclusive end. A
// workbook (grove.workbook) targets a stable sheet ID and zero-based cell
// coordinates, {sheetId, row, col, toRow, toCol, count}, with inclusive range ends.
// The two schemes are deliberately distinct: text offsets count code points, grid
// coordinates count cells. Both share the platform's canonicalization, intent-only
// commands, and stable error-code vocabulary (GROVE-52).
package workbook

// Schema identifiers for the Grove workbook envelope.
const (
	SchemaName    = "grove.workbook"
	SchemaVersion = 1
)

// Kind is the canonical unit-type name for a workbook. It is the single source of
// truth for the discriminator the platform stores alongside the snapshot (the
// store's kind column), so the schema id, HTTP routes, package name, and persisted
// kind all agree on "workbook" rather than drifting to "spreadsheet" or the generic
// "document" (GROVE-52). The document core's unit type is "document".
const Kind = "workbook"

// Cell is a single sparse spreadsheet cell addressed by zero-based row and column.
// A cell holds either a literal Value (a JSON scalar: string, number, bool, or nil)
// or a Formula (a string beginning with "="). For a formula cell, Value is the
// deterministically computed result maintained by the core's recalculation; string
// values are stored NFC-normalized. Cells with no formula and a nil or empty-string
// value are not stored.
type Cell struct {
	Row     int    `json:"row"`
	Col     int    `json:"col"`
	Value   any    `json:"value"`
	Formula string `json:"formula,omitempty"`
}

// Sheet is a named grid with a stable ID. Cells are stored sparsely and sorted by
// (row, col) in canonical form; sheet order within a workbook is significant (tab
// order) and preserved.
type Sheet struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Cells []*Cell `json:"cells"`
}

// Workbook is the top-level content node: an ordered list of sheets.
type Workbook struct {
	Sheets []*Sheet `json:"sheets"`
}

// Envelope is the versioned Grove workbook snapshot persisted by the service.
type Envelope struct {
	Schema        string         `json:"schema"`
	SchemaVersion int            `json:"schemaVersion"`
	Content       *Workbook      `json:"content"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// NewEnvelope returns a workbook envelope with one empty default sheet.
func NewEnvelope() *Envelope {
	return &Envelope{
		Schema:        SchemaName,
		SchemaVersion: SchemaVersion,
		Content:       &Workbook{Sheets: []*Sheet{NewSheet("s1", "Sheet1")}},
	}
}

// NewSheet returns an empty sheet with the given stable ID and name.
func NewSheet(id, name string) *Sheet {
	return &Sheet{ID: id, Name: name, Cells: []*Cell{}}
}

// FindSheet returns the sheet with the given stable ID, or nil.
func (e *Envelope) FindSheet(id string) *Sheet {
	if e == nil || e.Content == nil {
		return nil
	}
	for _, s := range e.Content.Sheets {
		if s != nil && s.ID == id {
			return s
		}
	}
	return nil
}

// sheetIndex returns the index of the sheet with the given ID, or -1.
func (e *Envelope) sheetIndex(id string) int {
	if e == nil || e.Content == nil {
		return -1
	}
	for i, s := range e.Content.Sheets {
		if s != nil && s.ID == id {
			return i
		}
	}
	return -1
}

// cellSearch returns the index of the cell at (row, col) and whether it exists.
// When absent, the index is the insertion point that keeps (row, col) order. Cells
// are kept sorted, so this is a binary search.
func (s *Sheet) cellSearch(row, col int) (int, bool) {
	lo, hi := 0, len(s.Cells)
	for lo < hi {
		mid := (lo + hi) / 2
		c := s.Cells[mid]
		if c.Row < row || (c.Row == row && c.Col < col) {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(s.Cells) && s.Cells[lo].Row == row && s.Cells[lo].Col == col {
		return lo, true
	}
	return lo, false
}

// cellIndex returns the index of the cell at (row, col) within a sheet, or -1.
func (s *Sheet) cellIndex(row, col int) int {
	if idx, ok := s.cellSearch(row, col); ok {
		return idx
	}
	return -1
}

// setCell stores a literal value at (row, col), replacing any existing cell and
// clearing any formula. A nil or empty-string value removes the cell. The caller
// normalizes afterwards.
func (s *Sheet) setCell(row, col int, value any) {
	idx, found := s.cellSearch(row, col)
	if isEmptyValue(value) {
		if found {
			s.Cells = append(s.Cells[:idx], s.Cells[idx+1:]...)
		}
		return
	}
	c := &Cell{Row: row, Col: col, Value: value}
	if found {
		s.Cells[idx] = c
		return
	}
	// Insert at the search position, keeping (row, col) order.
	s.Cells = append(s.Cells, nil)
	copy(s.Cells[idx+1:], s.Cells[idx:])
	s.Cells[idx] = c
}

// setFormula stores a formula at (row, col). The computed Value is filled in by
// recalculation; the cell is retained even before its value is computed.
func (s *Sheet) setFormula(row, col int, formula string) {
	idx, found := s.cellSearch(row, col)
	c := &Cell{Row: row, Col: col, Formula: formula}
	if found {
		s.Cells[idx] = c
		return
	}
	s.Cells = append(s.Cells, nil)
	copy(s.Cells[idx+1:], s.Cells[idx:])
	s.Cells[idx] = c
}

// isEmptyValue reports whether a cell value counts as empty (not stored). Zero and
// false are meaningful values and are kept; nil and "" are empty.
func isEmptyValue(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok && s == "" {
		return true
	}
	return false
}

// Clone returns a deep copy of the envelope so commands never mutate their input.
func (e *Envelope) Clone() *Envelope {
	if e == nil {
		return nil
	}
	out := &Envelope{Schema: e.Schema, SchemaVersion: e.SchemaVersion}
	if e.Content != nil {
		out.Content = &Workbook{}
		for _, s := range e.Content.Sheets {
			out.Content.Sheets = append(out.Content.Sheets, s.clone())
		}
	}
	if e.Metadata != nil {
		out.Metadata = cloneAttrs(e.Metadata)
	}
	return out
}

func (s *Sheet) clone() *Sheet {
	if s == nil {
		return nil
	}
	out := &Sheet{ID: s.ID, Name: s.Name}
	for _, c := range s.Cells {
		if c != nil {
			out.Cells = append(out.Cells, &Cell{Row: c.Row, Col: c.Col, Value: c.Value, Formula: c.Formula})
		}
	}
	if out.Cells == nil {
		out.Cells = []*Cell{}
	}
	return out
}

func cloneAttrs(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}