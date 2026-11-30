package service

import (
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bmeddeb/grove/core/document"
)

func TestDocumentCollaborationConvergesAcrossUnicodeAndDisjointEdits(t *testing.T) {
	f := setupSync(t)
	writer, peer := connectDocumentAcceptancePeers(t, f)
	split := document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p1", From: 3, To: 3}, NewID: "p2"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "split", 1, split), peer, 2, "abc", "def")

	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 1, To: 1}, Text: "😀"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "same-point-first", 2, insert), peer, 3, "a😀bc", "def")
	insert.Text = "e\u0301"
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, peer, "same-point-second", 2, insert), writer, 4, "a😀ébc", "def")

	// Both remaining intents were made against revision 2. The replacement is
	// in another block and the insertion follows the original end of p1.
	disjoint := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p2", From: 0, To: 1}, Text: "D"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "separate-block", 2, disjoint), peer, 5, "a😀ébc", "Def")
	insert.Target.From, insert.Target.To, insert.Text = 3, 3, "!"
	last := submitDocumentAcceptanceEdit(t, peer, "same-block-disjoint", 2, insert)
	assertDocumentSyncPair(t, last, writer, 6, "a😀ébc!", "Def")
	for _, replica := range f.stores {
		version, err := replica.GetVersion(f.docID, 6)
		if err != nil {
			t.Fatal(err)
		}
		if version.ContentHash != last.Hash {
			t.Fatalf("stored hash = %q, want %q", version.ContentHash, last.Hash)
		}
	}
}

func TestDocumentCollaborationReturnsTypedConflictsForUnsafeEdits(t *testing.T) {
	f := setupSync(t)
	writer, peer := connectDocumentAcceptancePeers(t, f)
	split := document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p1", From: 3, To: 3}, NewID: "p2"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "split", 1, split), peer, 2, "abc", "def")
	replace := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 1, To: 3}, Text: "X"}
	accepted := submitDocumentAcceptanceEdit(t, writer, "shared-edit", 2, replace)
	assertDocumentSyncPair(t, accepted, peer, 3, "aX", "def")

	replace.Target.From, replace.Text = 2, "local draft"
	expectDocumentSyncConflict(t, peer, "overlapping-edit", 2, replace, accepted)
	staleStructure := document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p2", From: 1, To: 1}, NewID: "p3"}
	expectDocumentSyncConflict(t, peer, "stale-structure", 2, staleStructure, accepted)

	merge := document.Command{Type: document.CmdMergeWithPrevious, Target: document.Target{NodeID: "p2"}}
	merged := submitDocumentAcceptanceEdit(t, writer, "peer-removes-target", 3, merge)
	assertDocumentSyncPair(t, merged, peer, 4, "aXdef", "")
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p2", From: 1, To: 1}, Text: "local draft"}
	expectDocumentSyncConflict(t, peer, "deleted-target", 3, insert, merged)
	versions, err := f.stores[1].ListVersions(f.docID, 0, 10)
	if err != nil || len(versions) != 4 {
		t.Fatalf("history has %d revisions, want the initial revision and the three accepted edits: %v", len(versions), err)
	}
}

func TestDocumentCollaborationReplaysUnreadAcknowledgementAfterHeadAdvances(t *testing.T) {
	f := setupSync(t)
	writer, peer := connectDocumentAcceptancePeers(t, f)
	request := syncRequest{Type: "submit", Key: "unread-ack", BaseRevision: 1, Command: &document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "😀",
	}}
	writeSyncRequest(t, writer, request)
	// The peer seeing revision 2 proves the original write committed. The
	// sender closes without reading its acknowledgement.
	expectSyncSnapshot(t, peer, 2, "😀abcdef")
	_ = writer.CloseNow()
	original, err := f.stores[1].GetVersion(f.docID, 2)
	if err != nil {
		t.Fatal(err)
	}
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 7, To: 7}, Text: "!"}
	latest := submitDocumentAcceptanceEdit(t, peer, "advance-head", 2, insert)
	if latest.Revision != 3 {
		t.Fatalf("peer advanced to revision %d, want 3", latest.Revision)
	}
	reconnected := dialSync(t, f.urls[1], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.owner)},
	})
	expectSyncSnapshot(t, reconnected, 3, "😀abcdef!")
	writeSyncRequest(t, reconnected, request)
	replay := expectSyncEvent(t, reconnected, func(event syncEvent) bool { return event.Type == "ack" && event.Key == request.Key })
	if !replay.Replayed || replay.Revision != original.Revision || replay.Hash == "" || replay.Hash != original.ContentHash {
		t.Fatalf("replayed acknowledgement = %+v, want original revision %d and hash %s", replay, original.Revision, original.ContentHash)
	}
	assertSyncText(t, replay.Snapshot, "😀abcdef")
	operations, err := f.stores[0].ListOperations(f.docID, "", 10)
	if err != nil || len(operations) != 2 {
		t.Fatalf("operation log has %d entries, want one per edit: %v", len(operations), err)
	}
	head, revision, err := f.stores[0].HeadSnapshot(f.docID)
	if err != nil || revision != 3 {
		t.Fatalf("head after replay = %d, want 3: %v", revision, err)
	}
	assertSyncText(t, head, "😀abcdef!")
}

func connectDocumentAcceptancePeers(t *testing.T, fixture syncFixture) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	// The HTTP server does not join hijacked socket handlers on close. Wait for
	// the sockets' final presence writes before the fixture closes its stores.
	t.Cleanup(func() {
		deadline := time.Now().Add(3 * time.Second)
		for {
			peers, err := fixture.stores[0].SyncPeers(fixture.docID)
			if err != nil {
				t.Errorf("read presence during teardown: %v", err)
				return
			}
			if len(peers) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("%d sockets still publishing presence during teardown", len(peers))
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	connect := func(replica int, actor string) *websocket.Conn {
		conn := dialSync(t, fixture.urls[replica], &websocket.DialOptions{
			Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, fixture.tokens, actor)},
		})
		expectSyncSnapshot(t, conn, 1, "abcdef")
		return conn
	}
	return connect(0, fixture.owner), connect(1, fixture.editor)
}

func submitDocumentAcceptanceEdit(t *testing.T, writer *websocket.Conn, key string, base int64, command document.Command) syncEvent {
	t.Helper()
	writeSyncRequest(t, writer, syncRequest{Type: "submit", Key: key, BaseRevision: base, Command: &command})
	ack := expectSyncEvent(t, writer, func(event syncEvent) bool { return event.Type == "ack" && event.Key == key })
	if ack.Replayed || ack.Hash == "" || ack.Snapshot == nil {
		t.Fatalf("expected a fresh acknowledgement for %q: %+v", key, ack)
	}
	return ack
}

func assertDocumentSyncPair(t *testing.T, ack syncEvent, peer *websocket.Conn, revision int64, first, second string) {
	t.Helper()
	if ack.Revision != revision {
		t.Fatalf("acknowledgement revision = %d, want %d", ack.Revision, revision)
	}
	remote := expectSyncEvent(t, peer, func(event syncEvent) bool { return event.Type == "snapshot" && event.Revision == revision })
	for _, event := range []syncEvent{ack, remote} {
		assertSyncText(t, event.Snapshot, first)
		block := event.Snapshot.FindBlock("p2")
		if second == "" && block != nil {
			t.Fatalf("%s at revision %d still contains the removed second block", event.Type, revision)
		}
		if second != "" && (block == nil || string(block.TextRunes()) != second) {
			t.Fatalf("%s at revision %d has unexpected second block %+v, want %q", event.Type, revision, block, second)
		}
		assertDocumentSyncHash(t, event.Snapshot, ack.Hash)
	}
}

func expectDocumentSyncConflict(t *testing.T, peer *websocket.Conn, key string, base int64, command document.Command, head syncEvent) {
	t.Helper()
	writeSyncRequest(t, peer, syncRequest{Type: "submit", Key: key, BaseRevision: base, Command: &command})
	reply := expectSyncEvent(t, peer, func(event syncEvent) bool { return event.Type == "error" && event.Key == key })
	if reply.Code != "conflict" || reply.Revision != head.Revision || reply.Snapshot == nil {
		t.Fatalf("%s returned %+v, want typed conflict at revision %d", key, reply, head.Revision)
	}
	assertDocumentSyncHash(t, reply.Snapshot, head.Hash)
}

func assertDocumentSyncHash(t *testing.T, snapshot *document.Envelope, want string) {
	t.Helper()
	got, err := document.ContentHash(snapshot)
	if err != nil || got != want {
		t.Fatalf("snapshot hash = %q, want %q: %v", got, want, err)
	}
}
