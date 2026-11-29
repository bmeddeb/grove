package workbook_test

import (
	"encoding/json"
	"testing"

	"github.com/bmeddeb/grove/core/canonical"
	"github.com/bmeddeb/grove/core/workbook"
)

// legacySnapshot builds a normalized snapshot carrying a coordinate above the
// shared safe-integer limit, exactly as a revision accepted before the limit
// existed would (GROVE-118). The above-limit cell is grandfathered: it must stay
// readable, clearable around, and replayable without changing its bytes or hash.
func legacySnapshot(t *testing.T) *workbook.Envelope {
	t.Helper()
	e := baseWith(
		&workbook.Cell{Row: 0, Col: 0, Value: "keep"},
		&workbook.Cell{Row: maxCoord + 1, Col: 0, Value: "legacy"},
	)
	workbook.Normalize(e)
	return e
}

// GROVE-118: stored snapshots tolerate pre-limit coordinates; new snapshots do not.
// Negative addresses remain invalid in both paths.
func TestStoredSnapshotToleratesPreLimitCoordinates(t *testing.T) {
	e := legacySnapshot(t)
	wantCode(t, workbook.Validate(e), workbook.CodeInvalidOffset)
	if err := workbook.ValidateStoredSnapshot(e); err != nil {
		t.Fatalf("ValidateStoredSnapshot must tolerate a pre-limit coordinate: %v", err)
	}
	neg := baseWith(&workbook.Cell{Row: -1, Col: 0, Value: "x"})
	wantCode(t, workbook.Validate(neg), workbook.CodeInvalidOffset)
	wantCode(t, workbook.ValidateStoredSnapshot(neg), workbook.CodeInvalidOffset)
}

// GROVE-118: a head read of a pre-limit revision succeeds through the stored path
// and preserves the immutable canonical bytes and recorded hash; strict Apply still
// rejects the legacy base. Reading is idempotent.
func TestStoredHeadReadPreservesRevisionBytes(t *testing.T) {
	e := legacySnapshot(t)
	before, err := canonical.CanonicalJSON(e)
	if err != nil {
		t.Fatal(err)
	}
	hashBefore, err := workbook.ContentHash(e)
	if err != nil {
		t.Fatal(err)
	}

	_, err = workbook.Apply(e, workbook.Command{Type: workbook.CmdRead})
	wantCode(t, err, workbook.CodeInvalidOffset)

	out, err := workbook.ApplyStored(e, workbook.Command{Type: workbook.CmdRead})
	if err != nil {
		t.Fatalf("stored head read: %v", err)
	}
	after, err := canonical.CanonicalJSON(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("stored head read must preserve the canonical snapshot bytes")
	}
	hashAfter, err := workbook.ContentHash(out)
	if err != nil {
		t.Fatal(err)
	}
	if hashBefore != hashAfter {
		t.Fatalf("recorded hash changed: %s vs %s", hashBefore, hashAfter)
	}
	out2, err := workbook.ApplyStored(out, workbook.Command{Type: workbook.CmdRead})
	if err != nil {
		t.Fatal(err)
	}
	if h2, _ := workbook.ContentHash(out2); h2 != hashAfter {
		t.Fatal("stored head read must be idempotent")
	}
}

// GROVE-118: a clearing edit on a legacy head succeeds through the stored path,
// removes the targeted normal cell, and keeps the grandfathered above-limit cell.
// The repaired output validates as a stored snapshot. Strict Apply rejects the base.
func TestStoredClearingEditKeepsGrandfatheredCell(t *testing.T) {
	e := legacySnapshot(t)
	clear := workbook.Command{Type: workbook.CmdClearCell, Target: workbook.Target{SheetID: "s1", Row: 0, Col: 0}}
	_, err := workbook.Apply(e, clear)
	wantCode(t, err, workbook.CodeInvalidOffset)

	out, err := workbook.ApplyStored(e, clear)
	if err != nil {
		t.Fatalf("stored clearing edit: %v", err)
	}
	if cellAt(out, 0, 0) != nil {
		t.Fatal("the cleared cell must be removed")
	}
	legacy := cellAt(out, maxCoord+1, 0)
	if legacy == nil || legacy.Value != "legacy" {
		t.Fatal("the grandfathered above-limit cell must survive a clearing edit")
	}
	if err := workbook.ValidateStoredSnapshot(out); err != nil {
		t.Fatalf("repaired output must validate as a stored snapshot: %v", err)
	}
}

// GROVE-118: the stored path still enforces the shared coordinate limit on NEW
// edits — above-limit targets and limit-exceeding structural shifts are rejected,
// while a normal new edit on a legacy head succeeds.
func TestStoredApplyStillBoundsNewEdits(t *testing.T) {
	e := legacySnapshot(t)
	_, err := workbook.ApplyStored(e, workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Row: maxCoord + 1, Col: 1}, Value: 1,
	})
	wantCode(t, err, workbook.CodeInvalidOffset)

	_, err = workbook.ApplyStored(workbook.NewEnvelope(), workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Row: maxCoord + 1, Col: 0}, Value: 1,
	})
	wantCode(t, err, workbook.CodeInvalidOffset)

	out, err := workbook.ApplyStored(e, workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Row: 1, Col: 0}, Value: 2,
	})
	if err != nil {
		t.Fatalf("normal new edit on a legacy head: %v", err)
	}
	if cellAt(out, 1, 0) == nil {
		t.Fatal("the new cell must be present")
	}

	shiftBase := baseWith(&workbook.Cell{Row: maxCoord, Col: 0, Value: 1})
	_, err = workbook.ApplyStored(shiftBase, workbook.Command{
		Type: workbook.CmdInsertRows, Target: workbook.Target{SheetID: "s1", Row: 0, Count: 1},
	})
	wantCode(t, err, workbook.CodeInvalidOffset)
}

// GROVE-118: replay decodes the persisted revision bytes and validates them
// leniently, preserving the recorded hash. This mirrors the store's replay path
// (decodeWorkbookSnapshot), which must not reject a pre-limit revision.
func TestStoredReplayPreservesRecordedHash(t *testing.T) {
	e := legacySnapshot(t)
	data, err := canonical.CanonicalJSON(e)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := workbook.ContentHash(e)
	if err != nil {
		t.Fatal(err)
	}
	var decoded workbook.Envelope
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := workbook.ValidateStoredSnapshot(&decoded); err != nil {
		t.Fatalf("stored decode must tolerate a pre-limit revision: %v", err)
	}
	got, err := workbook.ContentHash(&decoded)
	if err != nil {
		t.Fatal(err)
	}
	if got != recorded {
		t.Fatalf("replay hash mismatch: %s vs %s", got, recorded)
	}
	wantCode(t, workbook.Validate(&decoded), workbook.CodeInvalidOffset)
}