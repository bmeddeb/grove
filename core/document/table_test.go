package document

import (
	"bytes"
	"errors"
	"testing"
)

func applyTableTestCommand(t *testing.T, env *Envelope, cmd Command) *Envelope {
	t.Helper()
	next, err := Apply(env, cmd)
	if err != nil {
		t.Fatalf("apply %s: %v", cmd.Type, err)
	}
	if err := Validate(next); err != nil {
		t.Fatalf("result of %s is invalid: %v", cmd.Type, err)
	}
	return next
}

func assertTableError(t *testing.T, err error, code string) {
	t.Helper()
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestTableVersionsAndStableAddresses(t *testing.T) {
	base := NewEnvelope()
	base.Content.Content = []*Node{NewParagraph("before"), NewHeading("after", 2)}
	oldBytes, oldHash, err := EncodeSnapshot(base)
	if err != nil {
		t.Fatal(err)
	}
	storedBase, err := DecodeSnapshot(oldBytes)
	if err != nil || storedBase.SchemaVersion != SchemaVersion {
		t.Fatalf("old snapshot version=%+v, err=%v", storedBase, err)
	}
	tableCmd := Command{
		Type: CmdInsertTable, Target: Target{NodeID: "before"}, NewID: "table-a", Rows: 2, Cols: 3,
	}
	next := applyTableTestCommand(t, storedBase, tableCmd)
	if next.SchemaVersion != TableSchemaVersion || len(next.Content.Content) != 3 {
		t.Fatalf("version or position not upgraded: %+v", next)
	}
	blocks := next.Content.Content
	table := blocks[1]
	if blocks[0].ID() != "before" || table.Type != TypeTable || table.ID() != "table-a" || blocks[2].ID() != "after" {
		t.Fatalf("unexpected document order: %+v", blocks)
	}
	if next.FindBlock("table-a") != nil || len(table.Content) != 2 {
		t.Fatalf("table itself is not an inline command target: %+v", table)
	}
	for _, id := range []string{"table-a:1", "table-a:2", "table-a:3", "table-a:4", "table-a:5", "table-a:6"} {
		if block := next.FindBlock(id); block == nil || block.Type != TypeParagraph {
			t.Fatalf("cell paragraph %q is missing", id)
		}
	}
	table.Content[0].Content[0].Type = TypeTableHeader
	encodedTable, tableHash, err := EncodeNewSnapshot(next)
	if err != nil || tableHash == oldHash {
		t.Fatalf("authored table encoding failed: hash=%q, err=%v", tableHash, err)
	}
	decoded, err := DecodeSnapshot(encodedTable)
	if err != nil || decoded.SchemaVersion != TableSchemaVersion {
		t.Fatalf("table read: %+v, %v", decoded, err)
	}
	encodedAgain, repeatedHash, err := EncodeSnapshot(decoded)
	if err != nil || repeatedHash != tableHash || !bytes.Equal(encodedAgain, encodedTable) {
		t.Fatalf("table bytes or hash changed after a round trip: %q, %v", repeatedHash, err)
	}

	second := tableCmd
	second.Target.NodeID, second.NewID = "table-a", "table-b"
	withTwoTables := applyTableTestCommand(t, decoded, second)
	if withTwoTables.Content.Content[2].ID() != "table-b" {
		t.Fatal("table insertion did not honor the table anchor")
	}
	withoutFirst := applyTableTestCommand(t, withTwoTables, Command{Type: CmdRemoveTable, Target: Target{NodeID: "table-a"}})
	withoutTables := applyTableTestCommand(t, withoutFirst, Command{Type: CmdRemoveTable, Target: Target{NodeID: "table-b"}})
	if withoutTables.SchemaVersion != TableSchemaVersion || len(withoutTables.Content.Content) != 2 ||
		withoutTables.FindBlock("table-a:1") != nil || withoutTables.FindBlock("table-b:1") != nil {
		t.Fatalf("unexpected result of removing tables: %+v", withoutTables)
	}
	baseBytes, baseHash, err := EncodeSnapshot(storedBase)
	if err != nil || baseHash != oldHash || !bytes.Equal(baseBytes, oldBytes) {
		t.Fatalf("editing table mutated original baseline: %q, %v", baseHash, err)
	}
}

func TestTableCellCommandsNormalizeAndStayWithinCell(t *testing.T) {
	env := applyTableTestCommand(t, NewEnvelope(), Command{Type: CmdInsertTable, NewID: "table", Rows: 1, Cols: 2})
	cellID := "table:1"
	env = applyTableTestCommand(t, env, Command{Type: CmdInsertText, Target: Target{NodeID: cellID}, Text: "Cafe"})
	env = applyTableTestCommand(t, env, Command{Type: CmdInsertText, Target: Target{NodeID: cellID, From: 4, To: 4}, Text: "́"})
	env = applyTableTestCommand(t, env, Command{Type: CmdFormatRange, Target: Target{NodeID: cellID, To: 4}, Mark: MarkBold, Action: FormatAdd})
	cellBlock := env.FindBlock(cellID)
	if len(cellBlock.Content) != 1 || cellBlock.Content[0].Text != "Café" || cellBlock.Content[0].Marks[0].Type != MarkBold {
		t.Fatalf("cell text did not normalize with marks: %+v", cellBlock)
	}

	env = applyTableTestCommand(t, env, Command{Type: CmdToggleList, Target: Target{NodeID: cellID}, ListType: TypeBulletList})
	env = applyTableTestCommand(t, env, Command{Type: CmdSplitBlock, Target: Target{NodeID: cellID, From: 2}, NewID: "remaining"})
	if got := string(env.FindBlock("remaining").TextRunes()); got != "fé" {
		t.Fatalf("split after nested table/list lookup returned %q", got)
	}
	env = applyTableTestCommand(t, env, Command{Type: CmdMergeWithPrevious, Target: Target{NodeID: "remaining"}})
	env = applyTableTestCommand(t, env, Command{Type: CmdToggleList, Target: Target{NodeID: cellID}, ListType: TypeBulletList})
	_, err := Apply(env, Command{Type: CmdMergeWithPrevious, Target: Target{NodeID: "table:2"}})
	assertTableError(t, err, CodeInvalidCommand)
	if got := string(env.FindBlock(cellID).TextRunes()); got != "Café" {
		t.Fatalf("ordinary commands changed cell boundaries: %q", got)
	}
}

func TestTableRejectsInvalidShapeAndDuplicateIDs(t *testing.T) {
	base := applyTableTestCommand(t, NewEnvelope(), Command{Type: CmdInsertTable, NewID: "t", Rows: 2, Cols: 2})
	for _, tc := range []struct {
		name, code string
		modify     func(*Envelope, *Node)
	}{
		{"table in baseline version", CodeUnknownNode, func(e *Envelope, _ *Node) { e.SchemaVersion = SchemaVersion }},
		{"missing table ID", CodeInvalidSchema, func(_ *Envelope, table *Node) { table.Attrs = nil }},
		{"extra table attribute", CodeInvalidSchema, func(_ *Envelope, table *Node) { table.Attrs["width"] = 100 }},
		{"missing rows", CodeInvalidSchema, func(_ *Envelope, table *Node) { table.Content = nil }},
		{"non row child", CodeUnknownNode, func(_ *Envelope, table *Node) { table.Content[0] = NewParagraph("p") }},
		{"ragged table", CodeInvalidSchema, func(_ *Envelope, table *Node) { table.Content[1].Content = table.Content[1].Content[:1] }},
		{"non cell child", CodeUnknownNode, func(_ *Envelope, table *Node) { table.Content[0].Content[0] = NewParagraph("p") }},
		{"empty cell", CodeInvalidSchema, func(_ *Envelope, table *Node) { table.Content[0].Content[0].Content = nil }},
		{"cell attribute", CodeInvalidSchema, func(_ *Envelope, table *Node) {
			table.Content[0].Content[0].Attrs = map[string]any{"rowspan": 2}
		}},
		{"nested table", CodeUnknownNode, func(_ *Envelope, table *Node) {
			table.Content[0].Content[0].Content = []*Node{{Type: TypeTable}}
		}},
		{"table inside list", CodeUnknownNode, func(e *Envelope, table *Node) {
			e.Content.Content = []*Node{{Type: TypeBulletList, Content: []*Node{{Type: TypeListItem, Content: []*Node{table}}}}}
		}},
		{"duplicate table and block IDs", CodeInvalidSchema, func(e *Envelope, _ *Node) {
			e.Content.Content = append(e.Content.Content, NewParagraph("t"))
		}},
		{"duplicate cell and root block IDs", CodeInvalidSchema, func(e *Envelope, _ *Node) {
			e.Content.Content = append(e.Content.Content, NewParagraph("t:1"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := base.Clone()
			tc.modify(env, env.Content.Content[0])
			assertTableError(t, Validate(env), tc.code)
		})
	}
}

func TestTableCommandsRejectUnsupportedTargetsAndIDCollisions(t *testing.T) {
	env := NewEnvelope()
	env.Content.Content = []*Node{NewParagraph("block"), NewParagraph("reserved:1")}
	env = applyTableTestCommand(t, env, Command{Type: CmdInsertTable, NewID: "t", Rows: 1, Cols: 1})
	for _, tc := range []struct {
		name, code string
		cmd        Command
	}{
		{"zero rows", CodeInvalidCommand, Command{Type: CmdInsertTable, NewID: "new", Cols: 1}},
		{"too many rows", CodeInvalidCommand, Command{Type: CmdInsertTable, NewID: "new", Rows: MaxTableRows + 1, Cols: 1}},
		{"too many columns", CodeInvalidCommand, Command{Type: CmdInsertTable, NewID: "new", Rows: 1, Cols: MaxTableCols + 1}},
		{"missing id", CodeInvalidCommand, Command{Type: CmdInsertTable, Rows: 1, Cols: 1}},
		{"table ID collision", CodeInvalidCommand, Command{Type: CmdInsertTable, NewID: "t", Rows: 1, Cols: 1}},
		{"root block ID collision", CodeInvalidCommand, Command{Type: CmdInsertTable, NewID: "block", Rows: 1, Cols: 1}},
		{"generated cell ID collision", CodeInvalidCommand, Command{Type: CmdInsertTable, NewID: "reserved", Rows: 1, Cols: 1}},
		{"nested anchor", CodeNodeNotFound, Command{Type: CmdInsertTable, Target: Target{NodeID: "t:1"}, NewID: "new", Rows: 1, Cols: 1}},
		{"remove paragraph", CodeNodeNotFound, Command{Type: CmdRemoveTable, Target: Target{NodeID: "block"}}},
		{"split to table ID", CodeInvalidCommand, Command{Type: CmdSplitBlock, Target: Target{NodeID: "t:1"}, NewID: "t"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Apply(env, tc.cmd)
			assertTableError(t, err, tc.code)
		})
	}
	if len(env.Content.Content) != 3 || env.FindBlock("t:1") == nil {
		t.Fatal("rejecting table commands altered the input")
	}
}
