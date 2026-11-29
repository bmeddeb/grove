package document

import (
	"slices"
	"strconv"
)

// Table nodes are supported at the document root in schema version 2.
const (
	TypeTable       = "table"
	TypeTableRow    = "tableRow"
	TypeTableCell   = "tableCell"
	TypeTableHeader = "tableHeader"

	MaxTableRows = 64
	MaxTableCols = 32
)

func isTableCell(kind string) bool {
	return kind == TypeTableCell || kind == TypeTableHeader
}

func hasInlineFields(n *Node) bool {
	return n.Text != "" || len(n.Marks) != 0
}

func validateTable(table *Node) error {
	if table.ID() == "" || len(table.Attrs) != 1 || hasInlineFields(table) {
		return errf(CodeInvalidSchema, "table requires a stable id and row content")
	}
	if rows := len(table.Content); rows < 1 || rows > MaxTableRows {
		return errf(CodeInvalidSchema, "table requires 1 to %d rows", MaxTableRows)
	}
	columns := 0
	for _, row := range table.Content {
		if row == nil || row.Type != TypeTableRow {
			return errf(CodeUnknownNode, "table children must be tableRow")
		}
		if len(row.Attrs) != 0 || hasInlineFields(row) {
			return errf(CodeInvalidSchema, "tableRow accepts cell content only")
		}
		if count := len(row.Content); count < 1 || count > MaxTableCols {
			return errf(CodeInvalidSchema, "tableRow requires 1 to %d cells", MaxTableCols)
		}
		if columns == 0 {
			columns = len(row.Content)
		} else if len(row.Content) != columns {
			return errf(CodeInvalidSchema, "table rows must have the same number of cells")
		}
		for _, cell := range row.Content {
			if cell == nil || !isTableCell(cell.Type) {
				return errf(CodeUnknownNode, "tableRow children must be tableCell or tableHeader")
			}
			if len(cell.Attrs) != 0 || hasInlineFields(cell) || len(cell.Content) == 0 {
				return errf(CodeInvalidSchema, "table cells require block content")
			}
			if err := validateContainer(cell, SchemaVersion); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Envelope) topLevelIDIndex(id string) int {
	for i, n := range e.Content.Content {
		if (n.IsBlock() || n.Type == TypeTable || n.Type == TypeImage) && n.ID() == id {
			return i
		}
	}
	return -1
}

func insertTable(e *Envelope, cmd Command) error {
	if cmd.Rows < 1 || cmd.Rows > MaxTableRows || cmd.Cols < 1 || cmd.Cols > MaxTableCols {
		return errf(CodeInvalidCommand, "insertTable requires 1 to %d rows and 1 to %d columns", MaxTableRows, MaxTableCols)
	}
	if cmd.NewID == "" {
		return errf(CodeInvalidCommand, "insertTable requires newId")
	}
	insertAt := len(e.Content.Content)
	if cmd.Target.NodeID != "" {
		idx := e.topLevelIDIndex(cmd.Target.NodeID)
		if idx < 0 {
			return errf(CodeNodeNotFound, "no addressable top-level node with id %q", cmd.Target.NodeID)
		}
		insertAt = idx + 1
	}

	used := make(map[string]bool)
	walkAddressableNodes(e.Content, func(n *Node) bool {
		used[n.ID()] = true
		return true
	})
	if used[cmd.NewID] {
		return errf(CodeInvalidCommand, "newId %q already exists", cmd.NewID)
	}
	table := &Node{
		Type: TypeTable, Attrs: map[string]any{"id": cmd.NewID}, Content: make([]*Node, cmd.Rows),
	}
	for r := range table.Content {
		row := &Node{Type: TypeTableRow, Content: make([]*Node, cmd.Cols)}
		for c := range row.Content {
			id := cmd.NewID + ":" + strconv.Itoa(r*cmd.Cols+c+1)
			if used[id] {
				return errf(CodeInvalidCommand, "generated cell block id %q already exists", id)
			}
			row.Content[c] = &Node{Type: TypeTableCell, Content: []*Node{NewParagraph(id)}}
		}
		table.Content[r] = row
	}
	e.Content.Content = slices.Insert(e.Content.Content, insertAt, table)
	e.SchemaVersion = max(e.SchemaVersion, TableSchemaVersion)
	return nil
}

func removeTable(e *Envelope, cmd Command) error {
	idx := e.topLevelIDIndex(cmd.Target.NodeID)
	if idx < 0 || e.Content.Content[idx].Type != TypeTable {
		return errf(CodeNodeNotFound, "no table with id %q", cmd.Target.NodeID)
	}
	e.Content.Content = slices.Delete(e.Content.Content, idx, idx+1)
	return nil
}
