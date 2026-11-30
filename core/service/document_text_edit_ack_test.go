package service

import (
	"reflect"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestDocumentTextEditAcknowledgesCommittedSpliceOnReplay(t *testing.T) {
	fixture := setupSync(t)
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

	// A later revision must not change the target or before block on an old replay.
	appendText := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 7, To: 7}, Text: "!"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "later", 3, appendText), peer, 4, "😀abcXef!", "")
	writeSyncRequest(t, peer, syncRequest{Type: "submit", Key: "stale-text-edit", BaseRevision: 1, Command: &replace})
	replay := expectSyncEvent(t, peer, func(event syncEvent) bool { return event.Type == "ack" && event.Key == "stale-text-edit" })
	if !replay.Replayed || replay.Revision != ack.Revision || replay.Hash != ack.Hash || !reflect.DeepEqual(replay.TextEdit, ack.TextEdit) {
		t.Fatalf("replayed text edit = %+v, want original acknowledgement %+v", replay, ack)
	}
	versions, err := fixture.stores[0].ListVersions(fixture.docID, 0, 10)
	if err != nil || len(versions) != 4 {
		t.Fatalf("history has %d revisions after replay, want 4: %v", len(versions), err)
	}
}

func TestDocumentTextInverseRebasesAndRejectsOverlap(t *testing.T) {
	fixture := setupSync(t)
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

	insert.Target.From, insert.Target.To = 4, 4
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "author-redo", 4, insert), peer, 5, "YabcXdef", "")
	replace := document.Command{Type: document.CmdReplaceText, Target: want, Text: "Z"}
	shared := submitDocumentAcceptanceEdit(t, peer, "peer-overlap", 5, replace)
	assertDocumentSyncPair(t, shared, writer, 6, "YabcZdef", "")
	undo.Target = want
	expectDocumentSyncConflict(t, writer, "author-undo-overlap", 5, undo, shared)
}
