package service

import (
	"errors"
	"os"
	"testing"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
	"github.com/coder/websocket"
)

func TestSyncImagesAcrossReplicas(t *testing.T) {
	testSyncImages(t, setupSync(t))
}

func TestSyncImagesAcrossPostgresReplicas(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testSyncImages(t, setupSyncStores(t, func() (*store.Store, error) { return store.OpenPostgres(dsn) }))
}

func testSyncImages(t *testing.T, f syncFixture) {
	t.Helper()
	doc, err := f.stores[0].GetDocument(f.docID)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := f.stores[0].CreateAsset(doc.TenantID, "image-sync-test", "image/png", 12, "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.stores[0].GrantPermission(f.docID, f.editor, roleEditor, f.owner); err != nil {
		t.Fatal(err)
	}
	connect := func(replica int, actor string) *websocket.Conn {
		return dialSync(t, f.urls[replica], &websocket.DialOptions{
			Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, actor)},
		})
	}
	writer, editor := connect(0, f.owner), connect(1, f.editor)
	expectSyncSnapshot(t, writer, 1, "abcdef")
	expectSyncSnapshot(t, editor, 1, "abcdef")

	insert := document.Command{
		Type: document.CmdInsertImage, Target: document.Target{NodeID: "p1"},
		NewID: "photo", AssetID: asset.ID, Alt: "Cafe\u0301",
	}
	writeSyncRequest(t, writer, syncRequest{Type: "submit", Key: "insert-image", BaseRevision: 1, Command: &insert})
	ack := expectSyncEvent(t, writer, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "insert-image" })
	got := expectSyncEvent(t, editor, func(e syncEvent) bool { return e.Type == "snapshot" && e.Revision == 2 })
	if ack.Revision != 2 || got.Snapshot == nil || got.Snapshot.SchemaVersion != document.ImageSchemaVersion ||
		len(got.Snapshot.Content.Content) != 2 {
		t.Fatalf("image insertion = %+v / %+v", ack, got)
	}
	image := got.Snapshot.Content.Content[1]
	if image.ID() != "photo" || image.AssetID() != asset.ID || image.Attrs["alt"] != "Cafe\u0301" {
		t.Fatalf("remote image = %+v", image)
	}

	remove := document.Command{Type: document.CmdRemoveImage, Target: document.Target{NodeID: "photo"}}
	writeSyncRequest(t, editor, syncRequest{Type: "submit", Key: "remove-image", BaseRevision: 2, Command: &remove})
	ackRemove := expectSyncEvent(t, editor, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "remove-image" })
	got = expectSyncEvent(t, writer, func(e syncEvent) bool { return e.Type == "snapshot" && e.Revision == 3 })
	if ackRemove.Revision != 3 || got.Snapshot == nil || got.Snapshot.SchemaVersion != document.ImageSchemaVersion ||
		len(got.Snapshot.Content.Content) != 1 {
		t.Fatalf("image removal = %+v / %+v", ackRemove, got)
	}
	assertSyncText(t, got.Snapshot, "abcdef")

	history, err := f.stores[1].GetVersion(f.docID, 2)
	if err != nil {
		t.Fatal(err)
	}
	original, err := document.DecodeSnapshot(history.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if history.ContentHash != ack.Hash || len(original.Content.Content) != 2 ||
		original.Content.Content[1].AssetID() != asset.ID {
		t.Fatalf("image revision changed after removal: %+v", history)
	}
	pinned, err := f.stores[1].DocumentImageAsset(doc.TenantID, f.docID, asset.ID)
	if err != nil || pinned.ID != asset.ID {
		t.Fatalf("historical image pin = %+v, %v", pinned, err)
	}
	if err := f.stores[0].DeleteAsset(asset.ID); !errors.Is(err, store.ErrReferenced) {
		t.Fatalf("delete historical image asset = %v, want ErrReferenced", err)
	}
}
