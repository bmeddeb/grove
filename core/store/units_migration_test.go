package store

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/workbook"
)

func TestSQLiteUnitMigrationPreservesCatalogHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "units.db")
	legacy, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	tenant, owner, viewer := workbookStoreIdentities(t, legacy)
	book, err := legacy.CreateWorkbook(tenant, owner, "Workbook", map[string]any{"label": "keep"}, workbook.NewEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	env := document.NewEnvelope()
	env.Content.Content = []*document.Node{document.NewParagraph("p1")}
	text, err := legacy.CreateDocument(tenant, owner, "spreadsheet", "Text document", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.GrantPermission(text.ID, viewer, "viewer", owner); err != nil {
		t.Fatal(err)
	}

	bookCommand := workbookSet(0, 0, "original workbook edit")
	bookAccepted := submitWorkbook(t, legacy, book.ID, owner, 1, "book-edit", bookCommand)
	docCommand := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "original document edit"}
	docAccepted, err := legacy.SubmitCommand(text.ID, owner, 1, "doc-edit", docCommand)
	if err != nil {
		t.Fatal(err)
	}
	history := map[string]*Version{}
	for _, id := range []string{book.ID, text.ID} {
		history[id], err = legacy.GetVersion(id, 2)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Reproduce the old catalog and discriminator with the same dependent
	// tables and accepted command rows already on disk.
	if _, err := legacy.db.Exec("UPDATE unit SET kind='spreadsheet' WHERE id=?", book.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.db.Exec("ALTER TABLE unit RENAME TO document"); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	// Both openers request the older SQLite ALTER behavior. The migration must
	// still rename the foreign key targets and serialize concurrent openers.
	type opened struct {
		store *Store
		err   error
	}
	start := make(chan struct{})
	results := make(chan opened, 2)
	for range 2 {
		go func() {
			<-start
			st, err := Open(path + "?_pragma=legacy_alter_table(1)")
			results <- opened{st, err}
		}()
	}
	close(start)
	var upgraded []*Store
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Errorf("open old SQLite catalog: %v", result.err)
			continue
		}
		upgraded = append(upgraded, result.store)
		t.Cleanup(func() { _ = result.store.Close() })
	}
	if t.Failed() {
		t.FailNow()
	}
	first, second := upgraded[0], upgraded[1]

	var catalogCount int
	err = first.db.QueryRow(`SELECT count(*) FROM sqlite_schema
		WHERE type='table' AND name IN ('document','unit')`).Scan(&catalogCount)
	if err != nil || catalogCount != 1 {
		t.Fatalf("catalog table count = %d, %v; want one", catalogCount, err)
	}
	for _, table := range []string{"document_version", "document_operation", "asset_reference"} {
		var count int
		err := first.db.QueryRow(`SELECT count(*) FROM pragma_foreign_key_list(?) WHERE "table"='unit'`, table).Scan(&count)
		if err != nil || count != 2 {
			t.Fatalf("%s has %d catalog key columns, %v; want two", table, count, err)
		}
	}

	bookAfter, err := first.GetDocument(book.ID)
	if err != nil || bookAfter.Kind != workbook.Kind || bookAfter.SchemaID != workbook.SchemaName ||
		bookAfter.HeadRevision != 2 || bookAfter.Metadata["label"] != "keep" {
		t.Fatalf("migrated workbook = %+v, %v", bookAfter, err)
	}
	textAfter, err := second.GetDocument(text.ID)
	if err != nil || textAfter.Kind != "spreadsheet" || textAfter.SchemaID != document.SchemaName || textAfter.HeadRevision != 2 {
		t.Fatalf("migrated text unit = %+v, %v", textAfter, err)
	}
	for _, permission := range []struct{ id, principal, role string }{
		{book.ID, owner, "owner"}, {text.ID, viewer, "viewer"},
	} {
		role, err := second.PermissionRole(permission.id, permission.principal)
		if err != nil || role != permission.role {
			t.Fatalf("migrated permission = %q, %v; want %q", role, err, permission.role)
		}
	}
	for id, before := range history {
		after, err := second.GetVersion(id, 2)
		if err != nil || after.ID != before.ID || after.ContentHash != before.ContentHash ||
			!bytes.Equal(after.Snapshot, before.Snapshot) {
			t.Fatalf("migrated history for %s = %+v, %v; want %+v", id, after, err, before)
		}
	}
	bookReplay := submitWorkbook(t, second, book.ID, owner, 1, "book-edit", bookCommand)
	if !bookReplay.Replayed || bookReplay.Revision != 2 || bookReplay.Hash != bookAccepted.Hash {
		t.Fatalf("workbook retry = %+v", bookReplay)
	}
	docReplay, err := first.SubmitCommand(text.ID, owner, 1, "doc-edit", docCommand)
	if err != nil || !docReplay.Replayed || docReplay.Revision != 2 || docReplay.Hash != docAccepted.Hash {
		t.Fatalf("document retry = %+v, %v", docReplay, err)
	}
	if got := submitWorkbook(t, first, book.ID, owner, 2, "next-edit", workbookSet(0, 1, "next")); got.Revision != 3 {
		t.Fatalf("new command revision = %d, want 3", got.Revision)
	}
}

func TestSQLiteUnitMigrationRejectsAmbiguousCatalogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ambiguous.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
CREATE TABLE document (id TEXT);
CREATE TABLE unit (id TEXT);
INSERT INTO document VALUES ('legacy');
INSERT INTO unit VALUES ('current');
`); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path)
	if upgraded != nil {
		_ = upgraded.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "both document and unit tables") {
		t.Fatalf("open ambiguous SQLite catalog = %v, want collision error", err)
	}
	var legacy, current string
	if err := db.QueryRow("SELECT document.id, unit.id FROM document CROSS JOIN unit").Scan(&legacy, &current); err != nil ||
		legacy != "legacy" || current != "current" {
		t.Fatalf("migration altered ambiguous catalog rows: %q / %q, %v", legacy, current, err)
	}
}

func TestSQLiteUnitMigrationRollsBackFailedKindUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollback.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
CREATE TABLE document (id TEXT, kind TEXT, schema_id TEXT);
INSERT INTO document VALUES ('book', 'spreadsheet', 'grove.workbook');
CREATE TRIGGER block_kind_update BEFORE UPDATE OF kind ON document
BEGIN
  SELECT RAISE(ABORT, 'kind update was blocked');
END;
`); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path)
	if upgraded != nil {
		_ = upgraded.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "kind update was blocked") {
		t.Fatalf("open catalog with blocked update = %v, want update error", err)
	}
	var kind string
	if err := db.QueryRow("SELECT kind FROM document WHERE id='book'").Scan(&kind); err != nil || kind != "spreadsheet" {
		t.Fatalf("failed update changed legacy catalog: %q, %v", kind, err)
	}
}
