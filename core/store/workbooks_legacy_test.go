package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bmeddeb/grove/core/canonical"
	"github.com/bmeddeb/grove/core/workbook"
)

func TestWorkbookLegacyCoordinates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-workbook.db")
	testWorkbookLegacyCoordinates(t, func() (*Store, error) { return Open(path) })
}

func TestWorkbookLegacyCoordinatesPostgres(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testWorkbookLegacyCoordinates(t, func() (*Store, error) { return OpenPostgres(dsn) })
}

func testWorkbookLegacyCoordinates(t *testing.T, open func() (*Store, error)) {
	t.Helper()
	writer, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	reader, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })

	tenant, author, editor := workbookStoreIdentities(t, writer)
	seed := workbook.NewEnvelope()
	seed.FindSheet("s1").Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: "clear"},
		{Row: 0, Col: 1, Value: "keep"},
	}
	doc, err := writer.CreateWorkbook(tenant, author, "Legacy workbook", nil, seed)
	if err != nil {
		t.Fatal(err)
	}

	// The older serializer could record this integer exactly even though it is
	// above JavaScript's safe-integer limit.
	const row = (1 << 53) + 2
	const col = 2
	const key = "original-accepted-write"
	const revision = 2
	legacy := seed.Clone()
	legacy.FindSheet("s1").Cells = append(legacy.FindSheet("s1").Cells, &workbook.Cell{Row: row, Col: col, Value: "legacy"})
	command := workbookSet(row, col, "legacy")
	hash := seedLegacyWorkbookSubmission(t, writer, doc.ID, author, key, command, legacy)
	before, err := reader.GetVersion(doc.ID, revision)
	if err != nil {
		t.Fatal(err)
	}
	if before.ContentHash != hash || !bytes.Contains(before.Snapshot, []byte("9007199254740994")) {
		t.Fatalf("legacy fixture lost its stored coordinate or hash: %+v", before)
	}

	t.Run("head read", func(t *testing.T) {
		head, rev, err := reader.WorkbookHead(doc.ID, 0)
		if err != nil || rev != revision {
			t.Fatalf("legacy head = revision %d, %v; want revision %d", rev, err, revision)
		}
		workbookValue(t, head, 0, 0, "clear")
		workbookValue(t, head, 0, 1, "keep")
		workbookValue(t, head, row, col, "legacy")
	})

	checkReplay := func(t *testing.T) {
		t.Helper()
		replay := submitWorkbook(t, reader, doc.ID, author, 1, key, command)
		if !replay.Replayed || replay.Revision != revision || replay.Hash != hash {
			t.Fatalf("legacy retry = %+v, want replay of revision %d and hash %s", replay, revision, hash)
		}
		workbookValue(t, replay.Snapshot, 0, 0, "clear")
		workbookValue(t, replay.Snapshot, 0, 1, "keep")
		workbookValue(t, replay.Snapshot, row, col, "legacy")
	}
	t.Run("original retry", checkReplay)

	t.Run("new workbook rejects legacy coordinates", func(t *testing.T) {
		_, err := writer.CreateWorkbook(tenant, author, "Invalid new workbook", nil, legacy)
		assertWorkbookError(t, err, workbook.CodeInvalidOffset)
	})

	t.Run("new unsafe write", func(t *testing.T) {
		_, err := writer.SubmitWorkbookCommand(doc.ID, editor, revision, "new-invalid-write", workbookSet(row, col, "replace"))
		assertWorkbookError(t, err, workbook.CodeInvalidOffset)
		docAfter, err := reader.GetDocument(doc.ID)
		if err != nil || docAfter.HeadRevision != revision {
			t.Fatalf("invalid write changed the head: %+v, %v", docAfter, err)
		}
	})

	checkCleared := func(t *testing.T, snapshot *workbook.Envelope, recordedHash string) {
		t.Helper()
		if err := workbook.ValidateStoredSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
		workbookValue(t, snapshot, 0, 0, nil)
		workbookValue(t, snapshot, 0, 1, "keep")
		workbookValue(t, snapshot, row, col, "legacy")
		computed, err := workbook.ContentHash(snapshot)
		if err != nil || computed != recordedHash {
			t.Fatalf("cleared revision hash = %q, %v; want %s", computed, err, recordedHash)
		}
	}
	clear := workbook.Command{Type: workbook.CmdClearCell, Target: workbook.Target{SheetID: "s1"}}
	const clearKey = "clear-in-range-cell"
	cleared := submitWorkbook(t, writer, doc.ID, editor, revision, clearKey, clear)
	if cleared.Revision != revision+1 || cleared.Replayed || cleared.Hash == hash {
		t.Fatalf("clear = %+v; want new revision %d with a new hash", cleared, revision+1)
	}
	checkCleared(t, cleared.Snapshot, cleared.Hash)
	current, currentRevision, err := reader.WorkbookHead(doc.ID, revision)
	if err != nil || currentRevision != cleared.Revision {
		t.Fatalf("head after clear = revision %d, %v; want revision %d", currentRevision, err, cleared.Revision)
	}
	checkCleared(t, current, cleared.Hash)
	retryClear := submitWorkbook(t, reader, doc.ID, editor, revision, clearKey, clear)
	if !retryClear.Replayed || retryClear.Revision != cleared.Revision || retryClear.Hash != cleared.Hash {
		t.Fatalf("clear retry = %+v; want replay of revision %d and hash %s", retryClear, cleared.Revision, cleared.Hash)
	}
	checkCleared(t, retryClear.Snapshot, retryClear.Hash)
	t.Run("original retry after clear", checkReplay)

	after, err := reader.GetVersion(doc.ID, revision)
	if err != nil {
		t.Fatal(err)
	}
	if after.ID != before.ID || after.ContentHash != before.ContentHash || !bytes.Equal(after.Snapshot, before.Snapshot) {
		t.Fatalf("legacy revision changed: before %+v, after %+v", before, after)
	}

	for _, kind := range []string{workbook.CmdDeleteRows, workbook.CmdDeleteCols} {
		t.Run(kind, func(t *testing.T) {
			testWorkbookLegacyBandDeletion(t, writer, reader, tenant, author, kind)
		})
	}
}

func testWorkbookLegacyBandDeletion(t *testing.T, writer, reader *Store, tenant, author, kind string) {
	t.Helper()
	snapshot := workbook.NewEnvelope()
	doc, err := writer.CreateWorkbook(tenant, author, "Legacy structural edit", nil, snapshot)
	if err != nil {
		t.Fatal(err)
	}

	address := func(index int) (int, int) {
		if kind == workbook.CmdDeleteRows {
			return index, 0
		}
		return 0, index
	}
	// Shifting either address down by one leaves it above the safe limit. The
	// canonical serializer would round both resulting addresses to the same number.
	const first = (1 << 53) + 4
	const second = first + 2
	firstRow, firstCol := address(first)
	secondRow, secondCol := address(second)
	sheet := snapshot.FindSheet("s1")
	sheet.Cells = []*workbook.Cell{{Row: firstRow, Col: firstCol, Value: "first"}}
	seedLegacyWorkbookSubmission(t, writer, doc.ID, author, "first", workbookSet(firstRow, firstCol, "first"), snapshot)
	sheet.Cells = append(sheet.Cells, &workbook.Cell{Row: secondRow, Col: secondCol, Value: "second"})
	secondWrite := workbookSet(secondRow, secondCol, "second")
	secondHash := seedLegacyWorkbookSubmission(t, writer, doc.ID, author, "second", secondWrite, snapshot)
	before, err := reader.GetVersion(doc.ID, 3)
	if err != nil {
		t.Fatal(err)
	}

	deletion := workbook.Command{Type: kind, Target: workbook.Target{SheetID: "s1", Count: 1}}
	const rejectedKey = "delete-before-legacy"
	_, rejectedErr := writer.SubmitWorkbookCommand(doc.ID, author, 3, rejectedKey, deletion)
	assertWorkbookError(t, rejectedErr, workbook.CodeInvalidOffset)
	head, revision, err := reader.WorkbookHead(doc.ID, 0)
	if err != nil || revision != 3 {
		t.Fatalf("head after rejected delete = revision %d, %v; want revision 3", revision, err)
	}
	workbookValue(t, head, firstRow, firstCol, "first")
	workbookValue(t, head, secondRow, secondCol, "second")
	after, err := reader.GetVersion(doc.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if after.ID != before.ID || after.ContentHash != before.ContentHash || !bytes.Equal(after.Snapshot, before.Snapshot) {
		t.Fatalf("rejected delete changed revision 3: before %+v, after %+v", before, after)
	}
	replayed := submitWorkbook(t, reader, doc.ID, author, 2, "second", secondWrite)
	if !replayed.Replayed || replayed.Revision != 3 || replayed.Hash != secondHash {
		t.Fatalf("legacy write retry = %+v; want replay of revision 3 and hash %s", replayed, secondHash)
	}
	workbookValue(t, replayed.Snapshot, firstRow, firstCol, "first")
	workbookValue(t, replayed.Snapshot, secondRow, secondCol, "second")

	const maxSafe = (1 << 53) - 1
	intoRange := deletion
	intoRange.Target.Count = second - maxSafe
	repaired := submitWorkbook(t, writer, doc.ID, author, 3, "shift-legacy-into-bounds", intoRange)
	if err := workbook.Validate(repaired.Snapshot); repaired.Revision != 4 || err != nil {
		t.Fatalf("repair = revision %d, %v; want valid revision 4", repaired.Revision, err)
	}
	row, col := address(maxSafe - (second - first))
	workbookValue(t, repaired.Snapshot, row, col, "first")
	row, col = address(maxSafe)
	workbookValue(t, repaired.Snapshot, row, col, "second")

	_, retryErr := reader.SubmitWorkbookCommand(doc.ID, author, 3, rejectedKey, deletion)
	assertWorkbookError(t, retryErr, workbook.CodeInvalidOffset)
	if retryErr.Error() != rejectedErr.Error() {
		t.Fatalf("replayed rejection = %v; want original %v", retryErr, rejectedErr)
	}
}

// Write the accepted operation and snapshot without the current validation, as
// a database written by the pre-limit implementation would have persisted them.
func seedLegacyWorkbookSubmission(t *testing.T, s *Store, id, author, key string, cmd workbook.Command, snapshot *workbook.Envelope) string {
	t.Helper()
	data, err := canonical.CanonicalJSON(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	hash := hex.EncodeToString(digest[:])
	payload, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	head, err := lockSnapshotHead(tx, id, workbook.SchemaName)
	if err != nil {
		t.Fatal(err)
	}
	baseID, _, err := loadRevisionSnapshot(tx, id, head.revision)
	if err != nil {
		t.Fatal(err)
	}
	revision, _, err := s.appendCommand(tx, acceptedCommand{
		head: head, baseID: baseID, actor: author, source: "editor",
		kind: cmd.Type, payload: payload, snapshot: data, hash: hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := recordCollaboration(tx, id, author, key, collaborationFingerprint(head.revision, payload), "accepted", revision, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return hash
}
