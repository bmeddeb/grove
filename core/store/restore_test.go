package store

import (
	"bytes"
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestDocumentRestoreRetainsImagesAndDoesNotLowerSchema(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	doc, err := st.CreateDocument(tenant, actor, "document", "restore", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := st.CreateAsset(tenant, "restore-image", "image/png", 10, "image-hash")
	if err != nil {
		t.Fatal(err)
	}
	page := document.DefaultPageSetup()
	for index, cmd := range []document.Command{
		{Type: document.CmdInsertImage, NewID: "img", AssetID: asset.ID},
		{Type: document.CmdRemoveImage, Target: document.Target{NodeID: "img"}},
		{Type: document.CmdSetPageSetup, PageSetup: &page},
	} {
		if _, err := st.SubmitCommand(doc.ID, actor, int64(index+1), "", cmd); err != nil {
			t.Fatal(err)
		}
	}
	prior, err := st.GetVersion(doc.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	withImage, err := st.RestoreDocumentVersion(doc.ID, actor, RestoreDocumentRequest{Revision: 2, BaseRevision: 4, IdempotencyKey: "image"})
	if err != nil || withImage.Revision != 5 || withImage.Snapshot.SchemaVersion != document.PageSetupSchemaVersion || withImage.Snapshot.PageSetup != nil {
		t.Fatalf("restored image snapshot = %+v, %v", withImage, err)
	}
	blocks := withImage.Snapshot.Content.Content
	if len(blocks) != 2 || blocks[1].AssetID() != asset.ID || blocks[1].ID() != "img" {
		t.Fatalf("restored image missing from %+v", blocks)
	}
	if err := st.DeleteAsset(asset.ID); !errors.Is(err, ErrReferenced) {
		t.Fatalf("restored image no longer pinned: %v", err)
	}
	withoutImage, err := st.RestoreDocumentVersion(doc.ID, actor, RestoreDocumentRequest{Revision: 1, BaseRevision: 5, IdempotencyKey: "no-image"})
	if err != nil || withoutImage.Revision != 6 || withoutImage.Snapshot.SchemaVersion != document.PageSetupSchemaVersion || len(withoutImage.Snapshot.Content.Content) != 1 {
		t.Fatalf("restored v1 snapshot = %+v, %v", withoutImage, err)
	}
	stored, err := st.GetVersion(doc.ID, 2)
	if err != nil || !bytes.Equal(prior.Snapshot, stored.Snapshot) || prior.ContentHash != stored.ContentHash {
		t.Fatalf("original revision changed: %+v, %v", stored, err)
	}
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "draft"}
	if _, err := st.SubmitCollaborativeCommand(doc.ID, actor, 5, "stale", cmd); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale draft across restore with unchanged target = %v, want conflict", err)
	}
}

func TestDocumentRestoreRejectsHistoricalContentOutsideCurrentPolicies(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	doc, err := st.CreateDocument(tenant, actor, "document", "restore", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := st.CreateAsset(tenant, "restore-image", "image/png", 10, "image-hash")
	if err != nil {
		t.Fatal(err)
	}
	insert := document.Command{Type: document.CmdInsertImage, NewID: "img", AssetID: asset.ID}
	if _, err := st.SubmitCommand(doc.ID, actor, 1, "", insert); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SubmitCommand(doc.ID, actor, 2, "", document.Command{Type: document.CmdRemoveImage, Target: document.Target{NodeID: "img"}}); err != nil {
		t.Fatal(err)
	}
	// A raster record alone cannot restore access if its historic pin is gone.
	if _, err := st.db.Exec("DELETE FROM asset_reference WHERE asset_id=? AND document_id=?", asset.ID, doc.ID); err != nil {
		t.Fatal(err)
	}
	assertRejected := func(revision int64, key, code string) {
		t.Helper()
		_, err := st.RestoreDocumentVersion(doc.ID, actor, RestoreDocumentRequest{Revision: revision, BaseRevision: 3, IdempotencyKey: key})
		var typed *document.Error
		if !errors.As(err, &typed) || typed.Code != code {
			t.Fatalf("restore %s error = %v, want %s", key, err, code)
		}
	}
	assertRejected(2, "missing-pin", document.CodeInvalidCommand)
	setHistoricalSnapshot := func(raw []byte) {
		t.Helper()
		if _, err := st.db.Exec("UPDATE document_version SET content_snapshot=? WHERE document_id=? AND revision=1", string(raw), doc.ID); err != nil {
			t.Fatal(err)
		}
	}
	legacy := env.Clone()
	legacy.FindBlock("p1").Content[0].Marks = []document.Mark{{Type: document.MarkLink, Attrs: map[string]any{"href": "https:example.test"}}}
	data, _, err := document.EncodeSnapshot(legacy)
	if err != nil {
		t.Fatal(err)
	}
	setHistoricalSnapshot(data)
	assertRejected(1, "legacy-link", document.CodeUnknownMark)
	setHistoricalSnapshot([]byte(`{"schema":"grove.document","schemaVersion":99,"content":{"type":"doc"}}`))
	assertRejected(1, "invalid-schema", document.CodeInvalidSchema)
	versions, err := st.ListVersions(doc.ID, 0, 10)
	if err != nil || len(versions) != 3 {
		t.Fatalf("rejected restores wrote versions: %+v, %v", versions, err)
	}
	operations, err := st.ListOperations(doc.ID, "", 10)
	if err != nil || len(operations) != 2 {
		t.Fatalf("rejected restores wrote audit entries: %+v, %v", operations, err)
	}
}
