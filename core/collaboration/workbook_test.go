package collaboration

import (
	"errors"
	"reflect"
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

func workbookFixture() *workbook.Envelope {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 2, Col: 2, Value: "left"},
		{Row: 2, Col: 3, Value: "right"},
		{Row: 3, Col: 2, Value: "bottom"},
	}
	e.Content.Sheets = append(e.Content.Sheets, workbook.NewSheet("s2", "Other"))
	return e
}

func workbookCell(sheet string, row, col int, value any) workbook.Command {
	return workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: sheet, Row: row, Col: col}, Value: value,
	}
}

func workbookRange(sheet string) workbook.Command {
	return workbook.Command{
		Type:   workbook.CmdSetRange,
		Target: workbook.Target{SheetID: sheet, Row: 2, Col: 2, ToRow: 3, ToCol: 3},
		Values: [][]any{{"a", "b"}, {"c", "d"}},
	}
}

func workbookBand(kind, sheet string, at, count int) workbook.Command {
	target := workbook.Target{SheetID: sheet, Count: count}
	if kind == workbook.CmdInsertRows || kind == workbook.CmdDeleteRows {
		target.Row = at
	} else {
		target.Col = at
	}
	return workbook.Command{Type: kind, Target: target}
}

func acceptWorkbook(t *testing.T, before *workbook.Envelope, cmd workbook.Command) WorkbookTransition {
	t.Helper()
	after, err := workbook.Apply(before, cmd)
	if err != nil {
		t.Fatalf("apply setup command %v: %v", cmd, err)
	}
	return WorkbookTransition{Before: before, After: after, Command: cmd}
}

func TestRebaseWorkbookDisjointWritesConverge(t *testing.T) {
	base := workbookFixture()
	rangeWrite := workbookRange("s1")
	for _, tc := range []struct {
		name    string
		oneCell workbook.Command
	}{
		{"adjacent rectangle on the same sheet", workbookCell("s1", 3, 4, "outside")},
		{"same coordinates on another sheet", workbookCell("s2", 3, 3, "other sheet")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			applyBoth := func(first, second workbook.Command) string {
				step := acceptWorkbook(t, base, first)
				rebased, err := RebaseWorkbook(second, []WorkbookTransition{step})
				if err != nil || !reflect.DeepEqual(rebased, second) {
					t.Fatalf("rebase = %v, %v; want %v unchanged", rebased, err, second)
				}
				after := acceptWorkbook(t, step.After, rebased).After
				hash, err := workbook.ContentHash(after)
				if err != nil {
					t.Fatal(err)
				}
				return hash
			}
			if a, b := applyBoth(rangeWrite, tc.oneCell), applyBoth(tc.oneCell, rangeWrite); a != b {
				t.Fatalf("independent author order diverged: %s != %s", a, b)
			}
		})
	}
}

func TestRebaseWorkbookRowAndColumnBands(t *testing.T) {
	pending := workbookRange("s1")
	for _, tc := range []struct {
		name                   string
		committed              workbook.Command
		row, col, toRow, toCol int
		conflict               bool
	}{
		{"insert rows at start", workbookBand(workbook.CmdInsertRows, "s1", 2, 2), 4, 2, 5, 3, false},
		{"insert rows after end", workbookBand(workbook.CmdInsertRows, "s1", 4, 1), 2, 2, 3, 3, false},
		{"insert rows at last included row", workbookBand(workbook.CmdInsertRows, "s1", 3, 1), 0, 0, 0, 0, true},
		{"delete rows ending immediately before start", workbookBand(workbook.CmdDeleteRows, "s1", 0, 2), 0, 2, 1, 3, false},
		{"delete rows intersecting start", workbookBand(workbook.CmdDeleteRows, "s1", 1, 2), 0, 0, 0, 0, true},
		{"insert columns at start", workbookBand(workbook.CmdInsertCols, "s1", 2, 1), 2, 3, 3, 4, false},
		{"insert columns inside the range", workbookBand(workbook.CmdInsertCols, "s1", 3, 1), 0, 0, 0, 0, true},
		{"delete columns before start", workbookBand(workbook.CmdDeleteCols, "s1", 1, 1), 2, 1, 3, 2, false},
		{"delete columns after end", workbookBand(workbook.CmdDeleteCols, "s1", 4, 2), 2, 2, 3, 3, false},
		{"delete columns intersecting end", workbookBand(workbook.CmdDeleteCols, "s1", 3, 1), 0, 0, 0, 0, true},
		{"insert rows on another sheet", workbookBand(workbook.CmdInsertRows, "s2", 2, 1), 2, 2, 3, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := acceptWorkbook(t, workbookFixture(), tc.committed)
			rebased, err := RebaseWorkbook(pending, []WorkbookTransition{step})
			if tc.conflict {
				if !errors.Is(err, ErrConflict) || !reflect.DeepEqual(rebased, pending) {
					t.Fatalf("rebase = %v, %v; want unchanged command and conflict", rebased, err)
				}
				return
			}
			want := workbook.Target{SheetID: "s1", Row: tc.row, Col: tc.col, ToRow: tc.toRow, ToCol: tc.toCol}
			if err != nil || rebased.Target != want || !reflect.DeepEqual(rebased.Values, pending.Values) {
				t.Fatalf("rebase = %v, %v; want target %v with original values", rebased, err, want)
			}
			after := acceptWorkbook(t, step.After, rebased).After
			for _, c := range after.FindSheet("s1").Cells {
				if c.Row == want.Row && c.Col == want.Col && c.Value == "a" {
					return
				}
			}
			t.Fatalf("rebased top-left value missing from %v", after.FindSheet("s1").Cells)
		})
	}
}

func TestRebaseWorkbookFollowsCoordinatesAcrossTransitions(t *testing.T) {
	first := acceptWorkbook(t, workbookFixture(), workbookBand(workbook.CmdInsertRows, "s1", 2, 2))
	second := acceptWorkbook(t, first.After.Clone(), workbookBand(workbook.CmdDeleteCols, "s1", 0, 2))
	third := acceptWorkbook(t, second.After, workbookCell("s1", 4, 0, "beside"))
	previous := workbook.Command{Type: workbook.CmdClearCell, Target: workbook.Target{SheetID: "s1", Row: 2, Col: 3}}
	next, err := RebaseWorkbook(previous, []WorkbookTransition{first, second, third})
	want := workbook.Target{SheetID: "s1", Row: 4, Col: 1}
	if err != nil || next.Target != want || next.Type != previous.Type {
		t.Fatalf("multi-step rebase = %v, %v; want %v", next, err, want)
	}
	after := acceptWorkbook(t, third.After, next).After
	for _, c := range after.FindSheet("s1").Cells {
		if c.Row == want.Row && c.Col == want.Col {
			t.Fatalf("rebased clear left a cell at the target: %v", c)
		}
	}
}

func TestRebaseWorkbookPreservesSafeSheetRenames(t *testing.T) {
	base := workbookFixture()
	rename := workbook.Command{Type: workbook.CmdRenameSheet, Target: workbook.Target{SheetID: "s1"}, Name: "New name"}
	otherRename := workbook.Command{Type: workbook.CmdRenameSheet, Target: workbook.Target{SheetID: "s2"}, Name: "Other name"}
	otherWrite := acceptWorkbook(t, base, workbookCell("s1", 2, 2, "changed"))
	renamedOther := acceptWorkbook(t, otherWrite.After, otherRename)
	if got, err := RebaseWorkbook(rename, []WorkbookTransition{otherWrite, renamedOther}); err != nil || !reflect.DeepEqual(got, rename) {
		t.Fatalf("rename rebase = %v, %v", got, err)
	}
	renamed := acceptWorkbook(t, base, rename)
	write := workbookCell("s1", 2, 2, "kept")
	if got, err := RebaseWorkbook(write, []WorkbookTransition{renamed}); err != nil || !reflect.DeepEqual(got, write) {
		t.Fatalf("write after rename rebase = %v, %v", got, err)
	}
	if _, err := RebaseWorkbook(rename, []WorkbookTransition{renamed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same-sheet rename should conflict: %v", err)
	}
}

func TestRebaseWorkbookRejectsOverlapsAndUnstableIntents(t *testing.T) {
	base := workbookFixture()
	wroteOther := acceptWorkbook(t, base, workbookCell("s2", 2, 2, "other"))
	wroteInside := acceptWorkbook(t, base, workbookCell("s1", 3, 3, "overlap"))
	cleared := acceptWorkbook(t, base, workbook.Command{
		Type: workbook.CmdClearRange, Target: workbook.Target{SheetID: "s1", Row: 2, Col: 2, ToRow: 3, ToCol: 3},
	})
	removed := acceptWorkbook(t, base, workbook.Command{Type: workbook.CmdRemoveSheet, Target: workbook.Target{SheetID: "s1"}})
	recreated := acceptWorkbook(t, removed.After, workbook.Command{Type: workbook.CmdAddSheet, NewID: "s1", Name: "Sheet1"})
	for _, tc := range []struct {
		name    string
		pending workbook.Command
		history []WorkbookTransition
	}{
		{"writes intersect at inclusive end", workbookRange("s1"), []WorkbookTransition{wroteInside}},
		{"range clear intersects a cell write", workbookCell("s1", 2, 3, "keep"), []WorkbookTransition{cleared}},
		{"sheet removal and recreation do not preserve identity", workbookRange("s1"), []WorkbookTransition{removed, recreated}},
		{"stale row command", workbookBand(workbook.CmdDeleteRows, "s1", 1, 1), []WorkbookTransition{wroteOther}},
		{"stale sheet removal", removed.Command, []WorkbookTransition{wroteOther}},
		{"stale cell formula", workbookCell("s1", 2, 2, "=A1"), []WorkbookTransition{wroteOther}},
		{"stale formula in a range", workbook.Command{
			Type: workbook.CmdSetRange, Target: workbook.Target{SheetID: "s1", Row: 2, Col: 2, ToRow: 2, ToCol: 3},
			Values: [][]any{{"literal", "=A1"}},
		}, []WorkbookTransition{wroteOther}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RebaseWorkbook(tc.pending, tc.history)
			if !errors.Is(err, ErrConflict) || !reflect.DeepEqual(got, tc.pending) {
				t.Fatalf("rebase = %v, %v; want unchanged command and conflict", got, err)
			}
		})
	}
	formula := workbookCell("s1", 2, 2, "=A1")
	if got, err := RebaseWorkbook(formula, nil); err != nil || !reflect.DeepEqual(got, formula) {
		t.Fatalf("formula at head should pass through: %v, %v", got, err)
	}
}

func TestRebaseWorkbookRejectsAmbiguousHistory(t *testing.T) {
	base := workbookFixture()
	pending := workbookRange("s1")
	first := acceptWorkbook(t, base, workbookCell("s2", 4, 4, "outside"))
	other := acceptWorkbook(t, base, workbookCell("s2", 5, 5, "missing predecessor"))

	wrongFootprint := first.After.Clone()
	wrongFootprint.FindSheet("s1").Cells[0].Value = "unrecorded change"
	duplicateSheet := first.After.Clone()
	duplicateSheet.Content.Sheets = append(duplicateSheet.Content.Sheets, workbook.NewSheet("s1", "Duplicate"))
	duplicateCell := first.After.Clone()
	sheet := duplicateCell.FindSheet("s1")
	sheet.Cells = append(sheet.Cells, &workbook.Cell{Row: 2, Col: 2, Value: "left"})
	unknownCommand := workbook.Command{Type: "workbook.other"}

	for _, tc := range []struct {
		name  string
		steps []WorkbookTransition
	}{
		{"missing history", []WorkbookTransition{{Before: base, Command: first.Command}}},
		{"discontinuous snapshots", []WorkbookTransition{first, other}},
		{"changed target outside expected command", []WorkbookTransition{{Before: base, After: wrongFootprint, Command: first.Command}}},
		{"duplicated sheet ID", []WorkbookTransition{{Before: base, After: duplicateSheet, Command: first.Command}}},
		{"duplicated cell position", []WorkbookTransition{{Before: base, After: duplicateCell, Command: first.Command}}},
		{"unknown history operation", []WorkbookTransition{{Before: base, After: first.After, Command: unknownCommand}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RebaseWorkbook(pending, tc.steps)
			if !errors.Is(err, ErrConflict) || !reflect.DeepEqual(got, pending) {
				t.Fatalf("rebase = %v, %v; want unchanged command and conflict", got, err)
			}
		})
	}
}

func TestRebaseWorkbookDetectsRecalculatedTarget(t *testing.T) {
	input := acceptWorkbook(t, workbookFixture(), workbookCell("s1", 0, 0, 3))
	formula := acceptWorkbook(t, input.After, workbookCell("s1", 2, 2, "=A1*2"))
	updatedInput := acceptWorkbook(t, formula.After, workbookCell("s1", 0, 0, 4))
	pending := workbookCell("s1", 2, 2, "overwrite")
	got, err := RebaseWorkbook(pending, []WorkbookTransition{updatedInput})
	if !errors.Is(err, ErrConflict) || !reflect.DeepEqual(got, pending) {
		t.Fatalf("write to recalculated target = %v, %v; want unchanged command and conflict", got, err)
	}
	disjoint := workbookCell("s2", 2, 2, "unrelated")
	if got, err := RebaseWorkbook(disjoint, []WorkbookTransition{updatedInput}); err != nil || !reflect.DeepEqual(got, disjoint) {
		t.Fatalf("unrelated write = %v, %v; want %v unchanged", got, err, disjoint)
	}
}

func TestRebaseWorkbookKeepsBaseValidationErrors(t *testing.T) {
	step := acceptWorkbook(t, workbookFixture(), workbookCell("s2", 4, 4, "outside"))
	for _, tc := range []struct {
		cmd  workbook.Command
		code string
	}{
		{workbookCell("absent", 0, 0, "bad sheet"), workbook.CodeNodeNotFound},
		{workbookCell("s1", -1, 0, "bad offset"), workbook.CodeInvalidOffset},
		{workbook.Command{Type: workbook.CmdClearRange, Target: workbook.Target{SheetID: "s1", Row: 1}}, workbook.CodeInvalidTarget},
	} {
		_, err := RebaseWorkbook(tc.cmd, []WorkbookTransition{step})
		var validation *workbook.Error
		if !errors.As(err, &validation) || validation.Code != tc.code {
			t.Fatalf("rebase error = %v, want %s", err, tc.code)
		}
	}
}

func TestRebaseWorkbookRejectsInvalidOriginalCoordinates(t *testing.T) {
	const limit = (1 << 53) - 1
	base := workbook.NewEnvelope()
	deleteRow := acceptWorkbook(t, base, workbookBand(workbook.CmdDeleteRows, "s1", 0, 1))
	deleteCol := acceptWorkbook(t, base, workbookBand(workbook.CmdDeleteCols, "s1", 0, 1))
	for _, test := range []struct {
		name string
		cmd  workbook.Command
		step WorkbookTransition
	}{
		{"cell start", workbookCell("s1", limit+1, 0, "outside"), deleteRow},
		{
			"range end",
			workbook.Command{Type: workbook.CmdClearRange, Target: workbook.Target{SheetID: "s1", Col: limit, ToCol: limit + 1}},
			deleteCol,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := RebaseWorkbook(test.cmd, []WorkbookTransition{test.step})
			var validation *workbook.Error
			if !errors.As(err, &validation) || validation.Code != workbook.CodeInvalidOffset || !reflect.DeepEqual(got, test.cmd) {
				t.Fatalf("rebase = %v, %v; want unchanged command and invalid_offset", got, err)
			}
		})
	}
}

func TestRebaseWorkbookEnforcesLimitAtEveryShift(t *testing.T) {
	const limit = (1 << 53) - 1
	insert := acceptWorkbook(t, workbook.NewEnvelope(), workbookBand(workbook.CmdInsertRows, "s1", 0, 1))
	remove := acceptWorkbook(t, insert.After, workbookBand(workbook.CmdDeleteRows, "s1", 0, 1))

	edge := workbook.Command{
		Type: workbook.CmdClearRange, Target: workbook.Target{SheetID: "s1", Row: limit - 2, ToRow: limit - 1},
	}
	got, err := RebaseWorkbook(edge, []WorkbookTransition{insert})
	if err != nil || got.Target.Row != limit-1 || got.Target.ToRow != limit {
		t.Fatalf("rebase at limit = %v, %v; want both endpoints within bounds", got, err)
	}

	edge.Target.ToRow = limit
	got, err = RebaseWorkbook(edge, []WorkbookTransition{insert, remove})
	if !errors.Is(err, ErrConflict) || !reflect.DeepEqual(got, edge) {
		t.Fatalf("rebase across an out-of-range shift = %v, %v; want unchanged command and conflict", got, err)
	}
}
