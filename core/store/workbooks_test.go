package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/workbook"
)

func TestWorkbookDurableStorage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "workbook.db")
	testWorkbookDurableStorage(t, func() (*Store, error) { return Open(file) })
}

func TestWorkbookDurableStoragePostgres(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testWorkbookDurableStorage(t, func() (*Store, error) { return OpenPostgres(dsn) })
}

func workbookStoreIdentities(t *testing.T, s *Store) (tenant, alice, bob string) {
	t.Helper()
	tenant, err := s.CreateTenant("workbook tests")
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string) string {
		t.Helper()
		id, err := s.CreatePrincipal("human", name)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AddMembership(tenant, id, "editor"); err != nil {
			t.Fatal(err)
		}
		return id
	}
	return tenant, add("Alice"), add("Bob")
}

func workbookSet(row, col int, value any) workbook.Command {
	return workbook.Command{
		Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Row: row, Col: col}, Value: value,
	}
}

func workbookValue(t *testing.T, env *workbook.Envelope, row, col int, want any) {
	t.Helper()
	for _, c := range env.FindSheet("s1").Cells {
		if c.Row == row && c.Col == col {
			if c.Value != want {
				t.Fatalf("cell (%d,%d) = %#v, want %#v", row, col, c.Value, want)
			}
			return
		}
	}
	if want != nil {
		t.Fatalf("cell (%d,%d) is empty, want %#v", row, col, want)
	}
}

func submitWorkbook(t *testing.T, s *Store, id, actor string, base int64, key string, cmd workbook.Command) *WorkbookSubmitResult {
	t.Helper()
	res, err := s.SubmitWorkbookCommand(id, actor, base, key, cmd)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func assertWorkbookError(t *testing.T, err error, code string) {
	t.Helper()
	var e *workbook.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("error = %v, want typed workbook %s", err, code)
	}
}

func testWorkbookDurableStorage(t *testing.T, open func() (*Store, error)) {
	t.Helper()
	first, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	tenant, alice, bob := workbookStoreIdentities(t, first)

	in := workbook.NewEnvelope()
	in.Content.Sheets[0].Name = "Cafe\u0301"
	in.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 1, Value: -1, Formula: "=A1+1"},
		{Row: 0, Col: 0, Value: 7},
		{Row: 1, Col: 1, Value: ""},
	}
	in.Metadata = map[string]any{"locale": "en-US"}
	doc, err := first.CreateWorkbook(tenant, alice, "Budget", map[string]any{"product": "test"}, in)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != "spreadsheet" || doc.SchemaID != workbook.SchemaName || doc.HeadRevision != 1 {
		t.Fatalf("workbook record = %+v", doc)
	}
	stored, err := second.GetDocument(doc.ID)
	if err != nil || stored.SchemaID != workbook.SchemaName || stored.Metadata["product"] != "test" {
		t.Fatalf("stored workbook record = %+v, %v", stored, err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil || bytes.Contains(encoded, []byte(workbook.SchemaName)) {
		t.Fatalf("internal schema leaked into shared document wire metadata: %s, %v", encoded, err)
	}
	role, err := second.PermissionRole(doc.ID, alice)
	if err != nil || role != "owner" {
		t.Fatalf("creator role = %q, %v; want owner", role, err)
	}
	env, rev, err := second.WorkbookHead(doc.ID, 0)
	if err != nil || rev != 1 {
		t.Fatalf("head revision = %d, %v", rev, err)
	}
	if env.Content.Sheets[0].Name != "Café" || len(env.Content.Sheets[0].Cells) != 2 || env.Metadata["locale"] != "en-US" {
		t.Fatalf("initial snapshot was not normalized or lost content metadata: %+v", env.Content.Sheets[0])
	}
	workbookValue(t, env, 0, 1, float64(8))
	if p := in.Content.Sheets[0]; p.Name != "Cafe\u0301" || p.Cells[0].Value != -1 {
		t.Fatalf("initial normalization mutated the caller's snapshot: %+v", p)
	}
	v1, err := second.GetVersion(doc.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := workbook.ContentHash(env)
	if err != nil || v1.ContentHash != hash {
		t.Fatalf("initial stored hash = %q, want %q (%v)", v1.ContentHash, hash, err)
	}
	if !first.db.postgres {
		digest := sha256.Sum256(v1.Snapshot)
		if v1.ContentHash != hex.EncodeToString(digest[:]) {
			t.Fatalf("stored bytes do not match hash: %q", v1.Snapshot)
		}
	}

	type write struct {
		store *Store
		actor string
		cmd   workbook.Command
		res   *WorkbookSubmitResult
		err   error
	}
	writes := []*write{
		{store: first, actor: alice, cmd: workbookSet(3, 0, "left")},
		{store: second, actor: bob, cmd: workbookSet(4, 1, "right")},
	}
	const sharedKey = "same-key-different-actors"
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, w := range writes {
		wg.Go(func() {
			<-start
			w.res, w.err = w.store.SubmitWorkbookCommand(doc.ID, w.actor, 1, sharedKey, w.cmd)
		})
	}
	close(start)
	wg.Wait()
	for _, w := range writes {
		if w.err != nil || w.res.Revision < 2 || w.res.Revision > 3 {
			t.Fatalf("parallel write = %+v, %v", w.res, w.err)
		}
		replayed := submitWorkbook(t, second, doc.ID, w.actor, 1, sharedKey, w.cmd)
		if !replayed.Replayed || replayed.Revision != w.res.Revision || replayed.Hash != w.res.Hash {
			t.Fatalf("actor-scoped replay = %+v, initial = %+v", replayed, w.res)
		}
	}
	if writes[0].res.Revision == writes[1].res.Revision {
		t.Fatal("parallel writes committed the same revision")
	}
	if _, err := second.SubmitWorkbookCommand(doc.ID, alice, 3, sharedKey, writes[0].cmd); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("reused key with a different base revision = %v, want mismatch", err)
	}
	if unchanged, rev, err := second.WorkbookHead(doc.ID, 3); err != nil || rev != 3 || unchanged != nil {
		t.Fatalf("unseen-head polling = %v, %d, %v; want no snapshot at revision 3", unchanged, rev, err)
	}
	afterBoth, _, err := first.WorkbookHead(doc.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	workbookValue(t, afterBoth, 3, 0, "left")
	workbookValue(t, afterBoth, 4, 1, "right")

	insert := workbook.Command{Type: workbook.CmdInsertRows, Target: workbook.Target{SheetID: "s1", Row: 2, Count: 1}}
	submitWorkbook(t, first, doc.ID, alice, 3, "insert", insert)
	late := workbookSet(4, 2, "moved target")
	moved := submitWorkbook(t, second, doc.ID, bob, 3, "late", late)
	if moved.Revision != 5 || moved.Replayed {
		t.Fatalf("rebased write = %+v", moved)
	}
	workbookValue(t, moved.Snapshot, 4, 2, nil)
	workbookValue(t, moved.Snapshot, 5, 2, "moved target")
	if replayed := submitWorkbook(t, first, doc.ID, bob, 3, "late", late); !replayed.Replayed || replayed.Hash != moved.Hash {
		t.Fatalf("rebased replay = %+v, initial = %+v", replayed, moved)
	}
	var payload string
	err = second.db.QueryRow(`SELECT o.payload FROM document_operation o JOIN document_version v ON v.id=o.resulting_version_id
		WHERE v.document_id=? AND v.revision=5`, doc.ID).Scan(&payload)
	if err != nil {
		t.Fatal(err)
	}
	var committed workbook.Command
	if err := json.Unmarshal([]byte(payload), &committed); err != nil || committed.Target.Row != 5 {
		t.Fatalf("operation did not retain its transformed target: %s, %v", payload, err)
	}
	if _, err := first.SubmitWorkbookCommand(doc.ID, alice, 3, "overlap", late); !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping stale edit = %v, want conflict", err)
	}

	for _, key := range []string{"", " \t", "with\x00nul", "bad\xffUTF8", strings.Repeat("é", 65)} {
		_, err := second.SubmitWorkbookCommand(doc.ID, bob, 5, key, late)
		assertWorkbookError(t, err, workbook.CodeInvalidCommand)
	}
	bad := workbookSet(-1, 2, "bad coordinates")
	_, initialErr := first.SubmitWorkbookCommand(doc.ID, bob, 5, "invalid", bad)
	_, replayErr := second.SubmitWorkbookCommand(doc.ID, bob, 5, "invalid", bad)
	assertWorkbookError(t, initialErr, workbook.CodeInvalidOffset)
	assertWorkbookError(t, replayErr, workbook.CodeInvalidOffset)
	if initialErr.Error() != replayErr.Error() {
		t.Fatalf("typed rejection changed on replay: %v vs %v", initialErr, replayErr)
	}
	if _, err := first.SubmitWorkbookCommand(doc.ID, bob, 5, "invalid", late); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("reused rejected key = %v, want mismatch", err)
	}

	future := workbookSet(20, 1, "retry")
	if _, err := first.SubmitWorkbookCommand(doc.ID, bob, 6, "future", future); !errors.Is(err, ErrConflict) {
		t.Fatalf("future request = %v, want conflict", err)
	}
	submitWorkbook(t, second, doc.ID, alice, 5, "advance-head", workbookSet(21, 1, "advance"))
	if _, err := second.SubmitWorkbookCommand(doc.ID, bob, 6, "future", future); !errors.Is(err, ErrConflict) {
		t.Fatalf("old conflict at a now valid base = %v, want original outcome", err)
	}
	if recovered := submitWorkbook(t, first, doc.ID, bob, 6, "new-after-conflict", future); recovered.Revision != 7 {
		t.Fatalf("recovery after a persisted conflict = %+v", recovered)
	}

	t.Run("reject stale coordinate before rebase", func(t *testing.T) {
		doc, err := first.CreateWorkbook(tenant, alice, "Coordinate bounds", nil, workbook.NewEnvelope())
		if err != nil {
			t.Fatal(err)
		}
		deleteRow := workbook.Command{Type: workbook.CmdDeleteRows, Target: workbook.Target{SheetID: "s1", Count: 1}}
		submitWorkbook(t, first, doc.ID, alice, 1, "delete-first-row", deleteRow)

		// Deleting row zero would move this out-of-range address down to the
		// largest address that Go and JavaScript both support.
		const maxCoordinate = 1<<53 - 1
		const key = "stale-coordinate"
		cmd := workbookSet(maxCoordinate+1, 0, "out of range")
		_, initialErr := first.SubmitWorkbookCommand(doc.ID, bob, 1, key, cmd)
		assertWorkbookError(t, initialErr, workbook.CodeInvalidOffset)
		_, replayErr := second.SubmitWorkbookCommand(doc.ID, bob, 1, key, cmd)
		assertWorkbookError(t, replayErr, workbook.CodeInvalidOffset)
		if initialErr.Error() != replayErr.Error() {
			t.Fatalf("stale coordinate rejection changed on replay: %v vs %v", initialErr, replayErr)
		}
		cmd.Target.Row = maxCoordinate
		if _, err := second.SubmitWorkbookCommand(doc.ID, bob, 1, key, cmd); !errors.Is(err, ErrIdempotencyMismatch) {
			t.Fatalf("reused rejected stale key = %v, want mismatch", err)
		}
		if _, rev, err := second.WorkbookHead(doc.ID, 0); err != nil || rev != 2 {
			t.Fatalf("head revision after stale coordinate rejection = %d, %v; want 2", rev, err)
		}
	})

	legacy, err := first.CreateDocument(tenant, alice, "spreadsheet", "Doc with legacy kind", nil, document.NewEnvelope())
	if err != nil || legacy.SchemaID != document.SchemaName {
		t.Fatalf("legacy document = %+v, %v", legacy, err)
	}
	if _, _, err := first.WorkbookHead(legacy.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("workbook read by kind instead of schema: %v", err)
	}
	if _, err := second.SubmitWorkbookCommand(legacy.ID, alice, 1, "wrong-schema", late); !errors.Is(err, ErrNotFound) {
		t.Fatalf("workbook command on document = %v", err)
	}
	if _, _, err := first.SyncHead(doc.ID, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("document read of workbook = %v", err)
	}
	read := document.Command{Type: document.CmdRead}
	if _, err := second.SubmitCommand(doc.ID, alice, 7, "wrong-schema", read); !errors.Is(err, ErrNotFound) {
		t.Fatalf("document command on workbook = %v", err)
	}
	if _, err := second.SubmitCollaborativeCommand(doc.ID, alice, 7, "wrong-schema", read); !errors.Is(err, ErrNotFound) {
		t.Fatalf("collaborative document command on workbook = %v", err)
	}
	docAfter, err := second.GetDocument(doc.ID)
	if err != nil || docAfter.HeadRevision != 7 {
		t.Fatalf("unexpected workbook revision after cross-schema submissions: %+v, %v", docAfter, err)
	}
}

func TestWorkbookOwnerGrantRollsBackCreation(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "workbook.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tenant, actor, _ := workbookStoreIdentities(t, s)
	if _, err := s.db.Exec(`CREATE TRIGGER reject_owner_grant BEFORE INSERT ON document_permission
		BEGIN SELECT RAISE(ABORT, 'test owner grant failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkbook(tenant, actor, "Workbook", nil, workbook.NewEnvelope()); err == nil {
		t.Fatal("workbook created without an owner")
	}
	var docs, versions, grants int
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM document), (SELECT COUNT(*) FROM document_version),
		(SELECT COUNT(*) FROM document_permission)`).Scan(&docs, &versions, &grants); err != nil {
		t.Fatal(err)
	}
	if docs != 0 || versions != 0 || grants != 0 {
		t.Fatalf("failed owner grant left %d documents, %d revisions, and %d grants", docs, versions, grants)
	}
}
