package service

import (
	"os"
	"reflect"
	"testing"

	"github.com/coder/websocket"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

func TestDocumentTextEditAcknowledgesCommittedSpliceOnReplay(t *testing.T) {
	testDocumentTextEditAcknowledgesCommittedSpliceOnReplay(t, setupSync(t))
}

func TestDocumentTextEditAcknowledgesCommittedSpliceOnReplayPostgres(t *testing.T) {
	testDocumentTextEditAcknowledgesCommittedSpliceOnReplay(t, setupTextEditPostgres(t))
}

func TestDocumentTextInverseRebasesAndRejectsOverlap(t *testing.T) {
	testDocumentTextInverseRebasesAndRejectsOverlap(t, setupSync(t))
}

func TestDocumentTextInverseRebasesAndRejectsOverlapPostgres(t *testing.T) {
	testDocumentTextInverseRebasesAndRejectsOverlap(t, setupTextEditPostgres(t))
}

func setupTextEditPostgres(t *testing.T) syncFixture {
	t.Helper()
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	return setupSyncStores(t, func() (*store.Store, error) { return store.OpenPostgres(dsn) })
}

func testDocumentTextEditAcknowledgesCommittedSpliceOnReplay(t *testing.T, fixture syncFixture) {
	t.Helper()
	writer, peer := connectDocumentAcceptancePeers(t, fixture)
	prefix := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "😀"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "prefix", 1, prefix), peer, 2, "😀abcdef", "")

	replace := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 3, To: 4}, Text: "X"}
	ack := submitDocumentAcceptanceEdit(t, peer, "stale-text-edit", 1, replace)
	assertSyncText(t, ack.Snapshot, "😀abcXef")
	want := document.Target{NodeID: "p1", From: 4, To: 5}
	if ack.Revision != 3 || ack.TextEdit == nil || ack.TextEdit.Target != want {
		t.Fatalf("revision %d text edit = %+v, want committed target %+v at revision 3", ack.Revision, ack.TextEdit, want)
	}
	if ack.TextEdit.Before == nil || ack.TextEdit.Before.ID() != "p1" || string(ack.TextEdit.Before.TextRunes()) != "😀abcdef" {
		t.Fatalf("text edit base block = %+v, want immediately preceding block", ack.TextEdit.Before)
	}
	remote := expectSyncEvent(t, writer, func(event syncEvent) bool { return event.Type == "snapshot" && event.Revision == 3 })
	assertSyncText(t, remote.Snapshot, "😀abcXef")
	if remote.TextEdit != nil {
		t.Fatalf("peer snapshot carried local text edit metadata: %+v", remote.TextEdit)
	}

	// Rejoin the writer's replica at a newer head before replaying the edit.
	appendText := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 7, To: 7}, Text: "!"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "later", 3, appendText), peer, 4, "😀abcXef!", "")
	_ = peer.CloseNow()
	reconnected := dialSync(t, fixture.urls[0], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, fixture.tokens, fixture.editor)},
	})
	expectSyncSnapshot(t, reconnected, 4, "😀abcXef!")
	assertTextEditReplay(t, reconnected, syncRequest{Type: "submit", Key: "stale-text-edit", BaseRevision: 1, Command: &replace}, ack)
	versions, err := fixture.stores[0].ListVersions(fixture.docID, 0, 10)
	if err != nil || len(versions) != 4 {
		t.Fatalf("history has %d revisions after replay, want 4: %v", len(versions), err)
	}
}

func testDocumentTextInverseRebasesAndRejectsOverlap(t *testing.T, fixture syncFixture) {
	t.Helper()
	writer, peer := connectDocumentAcceptancePeers(t, fixture)
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 3, To: 3}, Text: "X"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "author-insert", 1, insert), peer, 2, "abcXdef", "")
	prefix := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "Y"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, peer, "peer-prefix", 2, prefix), writer, 3, "YabcXdef", "")

	undo := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 3, To: 4}}
	accepted := submitDocumentAcceptanceEdit(t, writer, "author-undo", 2, undo)
	assertDocumentSyncPair(t, accepted, peer, 4, "Yabcdef", "")
	want := document.Target{NodeID: "p1", From: 4, To: 5}
	if accepted.TextEdit == nil || accepted.TextEdit.Target != want {
		t.Fatalf("undo acknowledgement = %+v, want committed target %+v", accepted.TextEdit, want)
	}
	if accepted.TextEdit.Before == nil || accepted.TextEdit.Before.ID() != "p1" || string(accepted.TextEdit.Before.TextRunes()) != "YabcXdef" {
		t.Fatalf("undo base block = %+v, want the immediately preceding block", accepted.TextEdit.Before)
	}

	insert.Target.From, insert.Target.To = 4, 4
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "author-redo", 4, insert), peer, 5, "YabcXdef", "")
	replace := document.Command{Type: document.CmdReplaceText, Target: want, Text: "Z"}
	shared := submitDocumentAcceptanceEdit(t, peer, "peer-overlap", 5, replace)
	assertDocumentSyncPair(t, shared, writer, 6, "YabcZdef", "")
	_ = writer.CloseNow()
	reconnected := dialSync(t, fixture.urls[1], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, fixture.tokens, fixture.owner)},
	})
	expectSyncSnapshot(t, reconnected, 6, "YabcZdef")
	assertTextEditReplay(t, reconnected, syncRequest{Type: "submit", Key: "author-undo", BaseRevision: 2, Command: &undo}, accepted)

	undo.Target = want
	expectDocumentSyncConflict(t, reconnected, "author-undo-overlap", 5, undo, shared)
	versions, err := fixture.stores[0].ListVersions(fixture.docID, 0, 10)
	if err != nil || len(versions) != 6 {
		t.Fatalf("history has %d revisions after replay and conflict, want 6: %v", len(versions), err)
	}
}

func assertTextEditReplay(t *testing.T, reconnected *websocket.Conn, request syncRequest, ack syncEvent) {
	t.Helper()
	writeSyncRequest(t, reconnected, request)
	replay := expectSyncEvent(t, reconnected, func(event syncEvent) bool { return event.Type == "ack" && event.Key == request.Key })
	if !replay.Replayed || replay.Revision != ack.Revision || replay.Hash != ack.Hash || !reflect.DeepEqual(replay.TextEdit, ack.TextEdit) {
		t.Fatalf("replayed text edit = %+v, want original acknowledgement %+v", replay, ack)
	}
	assertDocumentSyncHash(t, replay.Snapshot, ack.Hash)
}
