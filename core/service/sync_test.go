package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type syncFixture struct {
	stores [2]*store.Store
	urls   [2]string
	docID  string
	owner  string
	editor string
	viewer string
	tokens *auth.TokenService
}

func setupSync(t *testing.T) syncFixture {
	t.Helper()
	file := filepath.Join(t.TempDir(), "sync.db")
	return setupSyncStores(t, func() (*store.Store, error) { return store.Open(file) })
}

func setupSyncStores(t *testing.T, open func() (*store.Store, error)) syncFixture {
	t.Helper()
	tokens := auth.NewTokenService("test-only", time.Hour)
	f := syncFixture{tokens: tokens}
	for i := range f.stores {
		st, err := open()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		f.stores[i] = st
		svc := New(st)
		svc.Tokens = tokens
		svc.SyncPollInterval = 15 * time.Millisecond
		if i == 0 {
			svc.SyncOrigins = []string{"https://app.grove.test"}
		}
		ts := newSyncTestServer(t, svc.Handler())
		f.urls[i] = "ws" + strings.TrimPrefix(ts.URL, "http")
	}
	st := f.stores[0]
	tenant, err := st.CreateTenant("sync")
	if err != nil {
		t.Fatal(err)
	}
	createPrincipal := func(name, role string) string {
		id, err := st.CreatePrincipal("human", name)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.AddMembership(tenant, id, role); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.owner = createPrincipal("owner", roleEditor)
	f.editor = createPrincipal("editor", roleEditor)
	f.viewer = createPrincipal("viewer", roleViewer)
	p := document.NewParagraph("p1")
	p.Content = []*document.Node{document.NewText("abcdef")}
	env := document.NewEnvelope()
	env.Content.Content = []*document.Node{p}
	doc, err := New(st).CreateDocument(tenant, f.owner, "document", "Sync", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	f.docID = doc.ID
	for i := range f.urls {
		f.urls[i] += "/v1/documents/" + doc.ID + "/sync"
	}
	return f
}

func newSyncTestServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	var handlers sync.WaitGroup
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		ts.Close()
		// Socket cleanups close the connections first. Wait for their
		// handlers to remove presence before closing the shared stores.
		handlers.Wait()
	})
	return ts
}

func syncToken(t *testing.T, svc *auth.TokenService, principal string) string {
	t.Helper()
	token, err := svc.Issue(principal)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func dialSync(t *testing.T, url string, opts *websocket.DialOptions) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, url, opts)
	if err != nil {
		t.Fatalf("dial collaboration: %v (response %v)", err, resp)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	if conn.Subprotocol() != syncProtocol {
		t.Fatalf("negotiated collaboration protocol %q, want %q", conn.Subprotocol(), syncProtocol)
	}
	return conn
}

func expectSyncEvent(t *testing.T, c *websocket.Conn, match func(syncEvent) bool) syncEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		var event syncEvent
		if err := wsjson.Read(ctx, c, &event); err != nil {
			t.Fatalf("read collaboration event: %v", err)
		}
		if match(event) {
			return event
		}
		if event.Type == "error" {
			t.Fatalf("unexpected collaboration error %s: %s", event.Code, event.Message)
		}
	}
}

func writeSyncRequest(t *testing.T, c *websocket.Conn, req syncRequest) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, c, req); err != nil {
		t.Fatalf("write collaboration request: %v", err)
	}
}

func expectSyncSnapshot(t *testing.T, c *websocket.Conn, revision int64, want string) {
	t.Helper()
	got := expectSyncEvent(t, c, func(e syncEvent) bool { return e.Type == "snapshot" && e.Revision == revision })
	assertSyncText(t, got.Snapshot, want)
}

func assertSyncText(t *testing.T, snapshot *document.Envelope, want string) {
	t.Helper()
	if snapshot == nil {
		t.Fatal("collaboration event is missing the snapshot")
	}
	p := snapshot.FindBlock("p1")
	if p == nil || len(p.Content) != 1 || p.Content[0].Text != want {
		t.Fatalf("collaboration document = %#v, want %q", p, want)
	}
}

func TestSyncConvergesAndReplaysAcrossReplicas(t *testing.T) {
	testSyncConvergence(t, setupSync(t))
}

func TestSyncTableEditsAcrossReplicas(t *testing.T) {
	testSyncTableEdits(t, setupSync(t))
}

func TestSyncTableEditsAcrossPostgresReplicas(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testSyncTableEdits(t, setupSyncStores(t, func() (*store.Store, error) { return store.OpenPostgres(dsn) }))
}

func testSyncTableEdits(t *testing.T, f syncFixture) {
	t.Helper()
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

	table := document.Command{Type: document.CmdInsertTable, NewID: "t1", Rows: 1, Cols: 2}
	writeSyncRequest(t, writer, syncRequest{Type: "submit", Key: "table", BaseRevision: 1, Command: &table})
	ack := expectSyncEvent(t, writer, func(event syncEvent) bool { return event.Type == "ack" && event.Key == "table" })
	got := expectSyncEvent(t, editor, func(event syncEvent) bool { return event.Type == "snapshot" && event.Revision == 2 })
	if ack.Revision != 2 || got.Snapshot.SchemaVersion != 2 || got.Snapshot.FindBlock("t1:2") == nil {
		t.Fatalf("table sync = %+v / %+v", ack, got)
	}
	text := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "t1:2"}, Text: "Cell"}
	writeSyncRequest(t, editor, syncRequest{Type: "submit", Key: "cell", BaseRevision: 2, Command: &text})
	expectSyncEvent(t, editor, func(event syncEvent) bool { return event.Type == "ack" && event.Key == "cell" })
	got = expectSyncEvent(t, writer, func(event syncEvent) bool { return event.Type == "snapshot" && event.Revision == 3 })
	if block := got.Snapshot.FindBlock("t1:2"); block == nil || string(block.TextRunes()) != "Cell" {
		t.Fatalf("remote cell = %+v, want Cell", block)
	}
}

func TestSyncConvergesAndReplaysAcrossPostgresReplicas(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	f := setupSyncStores(t, func() (*store.Store, error) { return store.OpenPostgres(dsn) })
	testSyncConvergence(t, f)
}

func testSyncConvergence(t *testing.T, f syncFixture) {
	t.Helper()
	ownerToken := syncToken(t, f.tokens, f.owner)
	editorToken := syncToken(t, f.tokens, f.editor)
	a := dialSync(t, f.urls[0], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + ownerToken},
		HTTPHeader:   http.Header{"Origin": {"https://app.grove.test"}},
	})
	expectSyncSnapshot(t, a, 1, "abcdef")
	bOpts := &websocket.DialOptions{
		Subprotocols: []string{syncProtocol},
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + editorToken}},
	}
	b := dialSync(t, f.urls[1], bOpts)
	expectSyncSnapshot(t, b, 1, "abcdef")

	selection := &document.Target{NodeID: "p1", From: 1, To: 4}
	writeSyncRequest(t, b, syncRequest{Type: "presence", Selection: selection})
	expectSyncEvent(t, a, func(e syncEvent) bool {
		return e.Type == "presence" && e.Peers != nil && len(*e.Peers) == 1 &&
			(*e.Peers)[0].PrincipalID == f.editor && (*e.Peers)[0].Selection != nil &&
			*(*e.Peers)[0].Selection == *selection
	})
	assertSyncHistoryCounts(t, f, 0)
	writeSyncRequest(t, b, syncRequest{Type: "presence"})
	expectSyncEvent(t, a, func(e syncEvent) bool {
		return e.Type == "presence" && e.Peers != nil && len(*e.Peers) == 1 &&
			(*e.Peers)[0].PrincipalID == f.editor && (*e.Peers)[0].Selection == nil
	})
	assertSyncHistoryCounts(t, f, 0)

	reqA := syncRequest{Type: "submit", BaseRevision: 1, Key: "edit-a", Command: &document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "X",
	}}
	writeSyncRequest(t, a, reqA)
	ackA := expectSyncEvent(t, a, func(e syncEvent) bool { return e.Type == "ack" })
	if ackA.Key != reqA.Key || ackA.Revision != 2 || ackA.Hash == "" || ackA.Replayed {
		t.Fatalf("unexpected first acknowledgement: %+v", ackA)
	}
	assertSyncText(t, ackA.Snapshot, "Xabcdef")
	expectSyncSnapshot(t, b, 2, "Xabcdef")

	reqB := syncRequest{Type: "submit", BaseRevision: 1, Key: "edit-b", Command: &document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 6, To: 6}, Text: "Y",
	}}
	writeSyncRequest(t, b, reqB)
	ackB := expectSyncEvent(t, b, func(e syncEvent) bool { return e.Type == "ack" })
	if ackB.Key != reqB.Key || ackB.Revision != 3 || ackB.Replayed {
		t.Fatalf("unexpected rebased acknowledgement: %+v", ackB)
	}
	assertSyncText(t, ackB.Snapshot, "XabcdefY")
	expectSyncSnapshot(t, a, 3, "XabcdefY")

	// Disconnect the sender and retry via another replica. The same durable key
	// acknowledges its original revision and cannot append the edit again.
	_ = b.CloseNow()
	expectSyncEvent(t, a, func(e syncEvent) bool {
		return e.Type == "presence" && e.Peers != nil && len(*e.Peers) == 0
	})
	assertSyncHistoryCounts(t, f, 2)
	reconnected := dialSync(t, f.urls[0], bOpts)
	expectSyncSnapshot(t, reconnected, 3, "XabcdefY")
	writeSyncRequest(t, reconnected, reqB)
	ackRetry := expectSyncEvent(t, reconnected, func(e syncEvent) bool { return e.Type == "ack" })
	if ackRetry.Key != reqB.Key || !ackRetry.Replayed || ackRetry.Revision != 3 || ackRetry.Hash != ackB.Hash {
		t.Fatalf("unexpected replay: %+v", ackRetry)
	}
	reqB.Command.Text = "different input"
	writeSyncRequest(t, reconnected, reqB)
	mismatch := expectSyncEvent(t, reconnected, func(e syncEvent) bool { return e.Type == "error" })
	if mismatch.Key != reqB.Key || mismatch.Code != "idempotency_mismatch" {
		t.Fatalf("unexpected key reuse response: %+v", mismatch)
	}
	assertSyncHistoryCounts(t, f, 2)
}

func assertSyncHistoryCounts(t *testing.T, f syncFixture, edits int) {
	t.Helper()
	for replica, st := range f.stores {
		versions, err := st.ListVersions(f.docID, 0, 20)
		if err != nil {
			t.Fatalf("list versions on replica %d: %v", replica, err)
		}
		if len(versions) != edits+1 {
			t.Fatalf("replica %d has %d versions, want %d", replica, len(versions), edits+1)
		}
		operations, err := st.ListOperations(f.docID, "", 20)
		if err != nil {
			t.Fatalf("list operations on replica %d: %v", replica, err)
		}
		if len(operations) != edits {
			t.Fatalf("replica %d has %d operations, want %d", replica, len(operations), edits)
		}
	}
}

func TestSyncChecksCredentialsOriginAndWriteAccess(t *testing.T) {
	f := setupSync(t)
	ownerToken := syncToken(t, f.tokens, f.owner)
	outsider, err := f.stores[0].CreatePrincipal("human", "outsider")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		protocols []string
		headers   http.Header
		status    int
	}{
		{"missing version", nil, http.Header{"Authorization": {"Bearer " + ownerToken}}, http.StatusBadRequest},
		{"unverified header", []string{syncProtocol}, http.Header{"X-Grove-Principal": {f.owner}}, http.StatusUnauthorized},
		{"invalid bearer", []string{syncProtocol, syncAuthPrefix + "invalid"}, nil, http.StatusUnauthorized},
		{"outsider", []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, outsider)}, nil, http.StatusForbidden},
		{"foreign origin", []string{syncProtocol, syncAuthPrefix + ownerToken}, http.Header{"Origin": {"https://other.test"}}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			opts := &websocket.DialOptions{Subprotocols: tc.protocols, HTTPHeader: tc.headers}
			conn, resp, err := websocket.Dial(ctx, f.urls[0], opts)
			if conn != nil {
				_ = conn.CloseNow()
			}
			if err == nil || resp == nil || resp.StatusCode != tc.status {
				t.Fatalf("handshake err = %v, response = %v, want HTTP %d", err, resp, tc.status)
			}
		})
	}

	viewer := dialSync(t, f.urls[0], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.viewer)},
	})
	expectSyncSnapshot(t, viewer, 1, "abcdef")
	writeSyncRequest(t, viewer, syncRequest{Type: "submit", BaseRevision: 1, Key: "viewer-edit", Command: &document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "X",
	}})
	denied := expectSyncEvent(t, viewer, func(e syncEvent) bool { return e.Type == "error" })
	if denied.Code != "permission_denied" || denied.Key != "viewer-edit" {
		t.Fatalf("viewer submission not rejected correctly: %+v", denied)
	}

	// A viewer can still read revisions committed through the existing service.
	command := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "X"}
	if _, err := New(f.stores[1]).Submit(f.docID, f.owner, 1, "ordinary-command", command); err != nil {
		t.Fatal(err)
	}
	expectSyncSnapshot(t, viewer, 2, "Xabcdef")

	if err := New(f.stores[1]).Delete(f.docID, f.owner); err != nil {
		t.Fatal(err)
	}
	removed := expectSyncEvent(t, viewer, func(e syncEvent) bool { return e.Type == "error" })
	if removed.Code != "not_found" || removed.Key != "" {
		t.Fatalf("document removal not detected by open connection: %+v", removed)
	}
}

func TestSyncConflictReturnsCurrentSnapshot(t *testing.T) {
	f := setupSync(t)
	opts := &websocket.DialOptions{Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.editor)}}
	c := dialSync(t, f.urls[0], opts)
	expectSyncSnapshot(t, c, 1, "abcdef")

	command := document.Command{
		Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 1, To: 4}, Text: "X",
	}
	if _, err := New(f.stores[1]).Submit(f.docID, f.owner, 1, "remote-edit", command); err != nil {
		t.Fatal(err)
	}
	writeSyncRequest(t, c, syncRequest{Type: "submit", BaseRevision: 1, Key: "overlap", Command: &document.Command{
		Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 2, To: 5}, Text: "Y",
	}})
	conflict := expectSyncEvent(t, c, func(e syncEvent) bool { return e.Type == "error" })
	if conflict.Key != "overlap" || conflict.Code != "conflict" || conflict.Revision != 2 {
		t.Fatalf("expected recoverable conflict at revision 2: %+v", conflict)
	}
	assertSyncText(t, conflict.Snapshot, "aXef")
}

func TestSyncUsesDocumentLinkPolicy(t *testing.T) {
	f := setupSync(t)
	opts := &websocket.DialOptions{Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.editor)}}
	conn := dialSync(t, f.urls[0], opts)
	expectSyncSnapshot(t, conn, 1, "abcdef")

	req := syncRequest{Type: "submit", BaseRevision: 1, Key: "invalid-link", Command: &document.Command{
		Type: document.CmdSetLink, Target: document.Target{NodeID: "p1", To: 1}, Href: "https://example.test/line\nbreak",
	}}
	writeSyncRequest(t, conn, req)
	rejected := expectSyncEvent(t, conn, func(e syncEvent) bool { return e.Type == "error" })
	if rejected.Code != "unsafe_content" || rejected.Key != req.Key {
		t.Fatalf("invalid link was not rejected at the socket boundary: %+v", rejected)
	}

	req.Key = "valid-link"
	req.Command.Href = "HTTPS://example.test"
	writeSyncRequest(t, conn, req)
	accepted := expectSyncEvent(t, conn, func(e syncEvent) bool { return e.Type == "ack" })
	if accepted.Key != req.Key || accepted.Revision != 2 || accepted.Snapshot == nil {
		t.Fatalf("valid link did not append the next revision: %+v", accepted)
	}
}
