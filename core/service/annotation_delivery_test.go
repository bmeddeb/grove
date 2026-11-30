package service

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func dialAnnotationTestSocket(t *testing.T, f syncFixture, configure func(*syncBackend[document.Envelope, document.Command, document.Target])) *websocket.Conn {
	t.Helper()
	replica := New(f.stores[1])
	replica.Tokens = f.tokens
	replica.SyncPollInterval = 15 * time.Millisecond
	backend := syncBackend[document.Envelope, document.Command, document.Target]{
		authorize:        replica.authorize,
		head:             replica.Store.SyncHead,
		listPeers:        replica.Store.SyncPeers,
		upsertPeer:       replica.Store.UpsertSyncPeer,
		annotationCursor: replica.Store.AnnotationEventCursor,
		annotationEvents: replica.Store.ListAnnotationEvents,
	}
	configure(&backend)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/documents/{id}/sync", func(w http.ResponseWriter, r *http.Request) {
		serveCollaboration(replica, w, r, backend)
	})
	server := newSyncTestServer(t, mux)
	return dialSync(t, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/documents/"+f.docID+"/sync",
		&websocket.DialOptions{Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.viewer)}})
}

func pauseFirstAnnotationPoll(ctx context.Context, entered, release chan struct{}) func(*syncBackend[document.Envelope, document.Command, document.Target]) {
	return func(backend *syncBackend[document.Envelope, document.Command, document.Target]) {
		list := backend.annotationEvents
		firstPoll := true
		backend.annotationEvents = func(id string, after int64, limit int) ([]store.AnnotationEventRow, error) {
			if firstPoll {
				firstPoll = false
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return list(id, after, limit)
		}
	}
}

func TestAnnotationPollRechecksRevokedAccessAtDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "annotation-permissions.db")
	f := setupSyncStores(t, func() (*store.Store, error) { return store.Open(path) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	conn := dialAnnotationTestSocket(t, f, pauseFirstAnnotationPoll(ctx, entered, release))
	expectSyncSnapshot(t, conn, 1, "abcdef")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("socket did not start its annotation poll")
	}

	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("DELETE FROM tenant_membership WHERE principal_id=?", f.viewer); err != nil {
		t.Fatal(err)
	}
	writer := New(f.stores[0])
	if _, err := writer.ListComments(f.docID, f.viewer, "all"); err == nil {
		t.Fatal("viewer still has document access")
	}
	if _, err := writer.CreateComment(f.docID, f.owner, nil, "new comment", "", 0); err != nil {
		t.Fatal(err)
	}
	close(release)

	ev := expectSyncEvent(t, conn, func(ev syncEvent) bool {
		return ev.Type == "error" || ev.Type == "annotation"
	})
	if ev.Type != "error" || ev.Code != "permission_denied" {
		t.Fatalf("want permission_denied before any annotation data, got %q (%q)", ev.Type, ev.Code)
	}
}

func TestAnnotationPollWithholdsQueuedReplyBodyAfterDeletion(t *testing.T) {
	f := setupSync(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	conn := dialAnnotationTestSocket(t, f, pauseFirstAnnotationPoll(ctx, entered, release))
	expectSyncSnapshot(t, conn, 1, "abcdef")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("socket did not start its annotation poll")
	}

	writer := New(f.stores[0])
	thread, err := writer.CreateComment(f.docID, f.owner, nil, "root", "thread", 0)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := writer.ReplyComment(f.docID, thread.ID, f.owner, "original reply", "reply")
	if err != nil {
		t.Fatal(err)
	}
	message := reply.Messages[1]
	updated, err := writer.EditComment(f.docID, thread.ID, message.ID, f.owner, "edited reply", message.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.DeleteComment(f.docID, thread.ID, message.ID, f.owner, updated.Messages[1].Version); err != nil {
		t.Fatal(err)
	}
	close(release)
	for _, action := range []string{"created", "replied", "edited", "deleted"} {
		ev := expectAnnotationEvent(t, conn, func(ev annotationEvent) bool { return ev.Thread != nil && ev.Thread.ID == thread.ID })
		if ev.Action != action {
			t.Fatalf("event action = %q, want %q", ev.Action, action)
		}
		if action != "created" {
			msgs := ev.Thread.Messages
			if len(msgs) != 2 || msgs[0].Body != "root" || msgs[1].ID != message.ID || !msgs[1].Deleted || msgs[1].Body != "" {
				t.Fatalf("%s event did not preserve the ordered tombstone: %+v", action, msgs)
			}
		}
	}
}

func TestAnnotationPollWaitsForAnchorContent(t *testing.T) {
	f := setupSync(t)
	writer := New(f.stores[0])
	comment, err := writer.CreateComment(f.docID, f.owner, &annotation.Anchor{NodeID: "p1", From: 0, To: 3}, "anchor", "", 0)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	conn := dialAnnotationTestSocket(t, f, func(backend *syncBackend[document.Envelope, document.Command, document.Target]) {
		head := backend.head
		paused := false
		backend.head = func(id string, after int64) (*document.Envelope, int64, error) {
			snapshot, revision, err := head(id, after)
			if after == 1 && !paused {
				paused = true
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, 0, ctx.Err()
				}
			}
			return snapshot, revision, err
		}
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("socket did not read the old head")
	}
	if _, err := writer.Submit(f.docID, f.owner, 1, "insert", document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "X",
	}); err != nil {
		t.Fatal(err)
	}
	close(release)

	first := expectSyncEvent(t, conn, func(ev syncEvent) bool { return ev.Type == "snapshot" || ev.Type == "annotation" })
	if first.Type != "snapshot" || first.Revision != 2 {
		t.Fatalf("first frame after commit = %q at revision %d, want revision 2 snapshot", first.Type, first.Revision)
	}
	var event struct {
		annotationEvent
		Revision *int64 `json:"revision"`
	}
	if err := wsjson.Read(ctx, conn, &event); err != nil {
		t.Fatal(err)
	}
	if event.Type != "annotation" || event.Action != "anchored" || event.Revision != nil ||
		event.Thread == nil || event.Thread.ID != comment.ID || event.Thread.Anchor == nil || event.Thread.Anchor.From != 1 {
		t.Fatalf("unexpected wire frame after snapshot: %+v", event)
	}
}
