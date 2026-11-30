package store

import (
	"bytes"
	"testing"
)

func TestVersionPreviewsWithMissingHistoricalMetadata(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	doc, err := st.CreateDocument(tenant, actor, "document", "History", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	before, err := st.GetVersion(doc.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE document_version SET author_id=NULL, source=NULL, created_at=NULL
		WHERE document_id=? AND revision=1`, doc.ID); err != nil {
		t.Fatal(err)
	}
	summaries, err := st.ListVersionSummaries(doc.ID, 0, 10)
	if err != nil || len(summaries) != 1 || summaries[0] != (VersionSummary{Revision: 1}) {
		t.Fatalf("legacy version summary: %+v, %v", summaries, err)
	}
	after, err := st.GetVersion(doc.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if after.Source != "" || after.AuthorID != "" || after.ContentHash != before.ContentHash || !bytes.Equal(after.Snapshot, before.Snapshot) {
		t.Fatalf("legacy pinned version: %+v", after)
	}
}
