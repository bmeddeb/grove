package collaboration

import (
	"math"
	"reflect"

	"github.com/bmeddeb/grove/core/canonical"
	"github.com/bmeddeb/grove/core/workbook"
)

// WorkbookTransition describes one accepted workbook command and its effect.
// Transitions must be contiguous and ordered from oldest to newest.
type WorkbookTransition struct {
	Before, After *workbook.Envelope
	Command       workbook.Command
}

// RebaseWorkbook preserves disjoint writes and follows surviving cell ranges
// across row and column shifts. A range that overlaps an edit, crosses a new
// band, or loses cells needs user review. A sheet rename can follow other
// edits as long as the same sheet still has its original name.
//
// Stale structural commands and formula writes require resubmission from a
// current revision. Moving the destination of a formula cannot establish how
// the user intended its coordinate references to move. On failure the original
// command is returned unchanged.
func RebaseWorkbook(cmd workbook.Command, transitions []WorkbookTransition) (workbook.Command, error) {
	if len(transitions) == 0 || cmd.Type == workbook.CmdRead {
		return cmd, nil
	}
	isRename := cmd.Type == workbook.CmdRenameSheet
	var region workbookRect
	switch cmd.Type {
	case workbook.CmdSetCell, workbook.CmdClearCell, workbook.CmdSetRange, workbook.CmdClearRange:
		t := cmd.Target
		if !workbook.ValidCoordinate(t.Row) || !workbook.ValidCoordinate(t.Col) {
			return cmd, &workbook.Error{Code: workbook.CodeInvalidOffset, Message: "workbook target start is out of range"}
		}
		if isWorkbookRange(cmd.Type) && (!workbook.ValidCoordinate(t.ToRow) || !workbook.ValidCoordinate(t.ToCol)) {
			return cmd, &workbook.Error{Code: workbook.CodeInvalidOffset, Message: "workbook target end is out of range"}
		}
		var err error
		region, err = workbookRectFor(cmd)
		if err != nil {
			return cmd, err
		}
	case workbook.CmdRenameSheet:
	case workbook.CmdInsertRows, workbook.CmdDeleteRows, workbook.CmdInsertCols, workbook.CmdDeleteCols,
		workbook.CmdAddSheet, workbook.CmdRemoveSheet:
		return cmd, conflict("structural workbook command needs a current revision")
	default:
		return cmd, &workbook.Error{Code: workbook.CodeInvalidCommand, Message: "unknown workbook command"}
	}
	if isFormulaWrite(cmd) {
		return cmd, conflict("formula write needs a current workbook revision")
	}

	previous := transitions[0].Before
	if !isWorkbookSnapshot(previous) {
		return cmd, conflict("missing or invalid base workbook snapshot")
	}
	before, err := workbookSheet(previous, cmd.Target.SheetID, true)
	if err != nil {
		return cmd, err
	}
	for _, transition := range transitions {
		if !isWorkbookSnapshot(transition.After) ||
			(transition.Before != previous && !reflect.DeepEqual(transition.Before, previous)) {
			return cmd, conflict("incomplete workbook revision history")
		}
		after, err := workbookSheet(transition.After, cmd.Target.SheetID, false)
		if err != nil {
			return cmd, err
		}
		next, err := rebaseWorkbookRegion(region, before, after, transition.Command, isRename)
		if err != nil {
			return cmd, err
		}
		if !isRename && !sameWorkbookCells(before, region, after, next) {
			return cmd, conflict("affected cells changed outside the recorded workbook operation")
		}
		region, before, previous = next, after, transition.After
	}
	if !isRename {
		cmd.Target.Row, cmd.Target.Col = region.row, region.col
		if isWorkbookRange(cmd.Type) {
			cmd.Target.ToRow, cmd.Target.ToCol = region.toRow, region.toCol
		}
	}
	return cmd, nil
}

type workbookRect struct{ row, col, toRow, toCol int }

func workbookRectFor(cmd workbook.Command) (workbookRect, error) {
	t := cmd.Target
	if t.Row < 0 || t.Col < 0 {
		return workbookRect{}, &workbook.Error{Code: workbook.CodeInvalidOffset, Message: "workbook coordinates must be non-negative"}
	}
	if !isWorkbookRange(cmd.Type) {
		return workbookRect{t.Row, t.Col, t.Row, t.Col}, nil
	}
	if t.ToRow < t.Row || t.ToCol < t.Col {
		return workbookRect{}, &workbook.Error{Code: workbook.CodeInvalidTarget, Message: "workbook range end must be at or after its start"}
	}
	return workbookRect{t.Row, t.Col, t.ToRow, t.ToCol}, nil
}

func isWorkbookRange(kind string) bool {
	return kind == workbook.CmdSetRange || kind == workbook.CmdClearRange
}

func isFormulaWrite(cmd workbook.Command) bool {
	isFormula := func(value any) bool {
		s, ok := value.(string)
		return ok && workbook.IsFormula(s)
	}
	switch cmd.Type {
	case workbook.CmdSetCell:
		return isFormula(cmd.Value)
	case workbook.CmdSetRange:
		for _, row := range cmd.Values {
			for _, value := range row {
				if isFormula(value) {
					return true
				}
			}
		}
	}
	return false
}

func isWorkbookSnapshot(env *workbook.Envelope) bool {
	return env != nil && env.Schema == workbook.SchemaName && env.SchemaVersion == workbook.SchemaVersion &&
		env.Content != nil && len(env.Content.Sheets) != 0
}

func workbookSheet(env *workbook.Envelope, id string, initial bool) (*workbook.Sheet, error) {
	var found *workbook.Sheet
	for _, sheet := range env.Content.Sheets {
		if sheet == nil {
			return nil, conflict("invalid workbook sheet in revision history")
		}
		if sheet.ID != id || id == "" {
			continue
		}
		if found != nil {
			return nil, conflict("workbook sheet ID is ambiguous")
		}
		if sheet.Name == "" {
			return nil, conflict("workbook sheet has no name in revision history")
		}
		found = sheet
	}
	if found != nil {
		return found, nil
	}
	if initial {
		return nil, &workbook.Error{Code: workbook.CodeNodeNotFound, Message: "sheet does not exist at the base revision"}
	}
	return nil, conflict("workbook sheet no longer exists")
}

func rebaseWorkbookRegion(region workbookRect, before, after *workbook.Sheet, accepted workbook.Command, isRename bool) (workbookRect, error) {
	sameSheet := accepted.Target.SheetID == before.ID
	if sameSheet && accepted.Type == workbook.CmdRenameSheet {
		if isRename || after.Name != canonical.NormalizeString(accepted.Name) {
			return region, conflict("workbook sheet name changed")
		}
	} else if before.Name != after.Name {
		return region, conflict("workbook sheet name changed outside the recorded operation")
	}

	switch accepted.Type {
	case workbook.CmdRead:
		return region, nil
	case workbook.CmdAddSheet:
		if accepted.NewID == "" || accepted.NewID == before.ID {
			return region, conflict("workbook sheet identity changed")
		}
		return region, nil
	case workbook.CmdRemoveSheet:
		if sameSheet {
			return region, conflict("workbook sheet was removed")
		}
	case workbook.CmdRenameSheet, workbook.CmdSetCell, workbook.CmdClearCell, workbook.CmdSetRange, workbook.CmdClearRange,
		workbook.CmdInsertRows, workbook.CmdDeleteRows, workbook.CmdInsertCols, workbook.CmdDeleteCols:
	default:
		return region, conflict("unknown workbook operation in revision history")
	}
	if accepted.Target.SheetID == "" {
		return region, conflict("missing workbook operation target in revision history")
	}
	if !sameSheet || isRename {
		return region, nil
	}

	target := accepted.Target
	var err error
	switch accepted.Type {
	case workbook.CmdSetCell, workbook.CmdClearCell, workbook.CmdSetRange, workbook.CmdClearRange:
		written, invalid := workbookRectFor(accepted)
		if invalid != nil {
			return region, conflict("invalid write in workbook revision history")
		}
		if region.row <= written.toRow && written.row <= region.toRow &&
			region.col <= written.toCol && written.col <= region.toCol {
			return region, conflict("workbook cell writes overlap")
		}
	case workbook.CmdInsertRows, workbook.CmdDeleteRows:
		region.row, region.toRow, err = shiftWorkbookSpan(region.row, region.toRow, target.Row, target.Count, accepted.Type == workbook.CmdInsertRows)
	case workbook.CmdInsertCols, workbook.CmdDeleteCols:
		region.col, region.toCol, err = shiftWorkbookSpan(region.col, region.toCol, target.Col, target.Count, accepted.Type == workbook.CmdInsertCols)
	}
	return region, err
}

// from and to include both ends. Insertion at from shifts the entire range.
// Insertion after to leaves it unchanged. A range that straddles an insertion
// would need two rectangles to express the original intent.
func shiftWorkbookSpan(from, to, at, count int, insert bool) (int, int, error) {
	if at < 0 || count < 1 || count > math.MaxInt-at {
		return from, to, conflict("invalid row or column band in workbook revision history")
	}
	if at > to {
		return from, to, nil
	}
	if insert {
		if at > from {
			return from, to, conflict("inserted rows or columns split the target range")
		}
		if to > math.MaxInt-count || !workbook.ValidCoordinate(to+count) {
			return from, to, conflict("shifted workbook range exceeds the coordinate limit")
		}
		return from + count, to + count, nil
	}
	if at+count <= from {
		return from - count, to - count, nil
	}
	return from, to, conflict("deleted rows or columns overlap the target range")
}

type workbookOffset struct{ row, col int }

func (r workbookRect) contains(c *workbook.Cell) bool {
	return c.Row >= r.row && c.Row <= r.toRow && c.Col >= r.col && c.Col <= r.toCol
}

// Check the sparse footprint at its original and shifted addresses. Comparing
// actual cells catches ambiguous history, including an unexpected formula
// result change caused by a command on a different cell or sheet.
func sameWorkbookCells(before *workbook.Sheet, old workbookRect, after *workbook.Sheet, next workbookRect) bool {
	remaining := map[workbookOffset]*workbook.Cell{}
	for _, c := range after.Cells {
		if c == nil {
			return false
		}
		if next.contains(c) {
			key := workbookOffset{c.Row - next.row, c.Col - next.col}
			if remaining[key] != nil {
				return false
			}
			remaining[key] = c
		}
	}
	for _, c := range before.Cells {
		if c == nil {
			return false
		}
		if !old.contains(c) {
			continue
		}
		key := workbookOffset{c.Row - old.row, c.Col - old.col}
		target := remaining[key]
		if target == nil {
			return false
		}
		moved := *c
		moved.Row, moved.Col = target.Row, target.Col
		if !reflect.DeepEqual(moved, *target) {
			return false
		}
		delete(remaining, key)
	}
	return len(remaining) == 0
}
