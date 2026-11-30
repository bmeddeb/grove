package service

import (
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestDocumentResolutionRequiresReviewedHeadAndReplays(t *testing.T) {
	fixture := setupSync(t)
	writer, peer := connectDocumentAcceptancePeers(t, fixture)
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "!"}
	head := submitDocumentAcceptanceEdit(t, writer, "peer-edit", 1, insert)
	assertDocumentSyncPair(t, head, peer, 2, "!abcdef", "")

	// The normal collaboration path could rebase this disjoint edit. A reviewed
	// resolution instead has to match the revision shown to the editor.
	command := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 5, To: 6}, Text: "F"}
	stale := syncRequest{Type: "resolve", Key: "stale-review", BaseRevision: 1, Command: &command}
	writeSyncRequest(t, peer, stale)
	conflict := expectSyncEvent(t, peer, func(event syncEvent) bool { return event.Type == "error" && event.Key == stale.Key })
	if conflict.Code != "conflict" || conflict.Revision != 2 || conflict.Snapshot == nil {
		t.Fatalf("stale resolution = %+v, want conflict with revision 2", conflict)
	}
	assertSyncText(t, conflict.Snapshot, "!abcdef")

	command.Target.From, command.Target.To = 6, 7
	request := syncRequest{Type: "resolve", Key: "current-review", BaseRevision: 2, Command: &command}
	writeSyncRequest(t, peer, request)
	resolved := expectSyncEvent(t, peer, func(event syncEvent) bool { return event.Type == "ack" && event.Key == request.Key })
	assertDocumentSyncPair(t, resolved, writer, 3, "!abcdeF", "")
	insert.Text = "+"
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "advance-after-review", 3, insert), peer, 4, "+!abcdeF", "")

	writeSyncRequest(t, peer, request)
	replay := expectSyncEvent(t, peer, func(event syncEvent) bool { return event.Type == "ack" && event.Key == request.Key })
	if !replay.Replayed || replay.Revision != resolved.Revision || replay.Hash != resolved.Hash {
		t.Fatalf("replayed resolution = %+v, want original acknowledgement %+v", replay, resolved)
	}
	request.Type = "submit"
	writeSyncRequest(t, peer, request)
	mismatch := expectSyncEvent(t, peer, func(event syncEvent) bool { return event.Type == "error" && event.Key == request.Key })
	if mismatch.Code != "idempotency_mismatch" {
		t.Fatalf("same key in a different submission mode = %s, want idempotency_mismatch", mismatch.Code)
	}
	versions, err := fixture.stores[0].ListVersions(fixture.docID, 0, 10)
	if err != nil || len(versions) != 4 || versions[2].AuthorID != fixture.editor {
		t.Fatalf("document versions = %+v, want one attributed resolution: %v", versions, err)
	}
}
