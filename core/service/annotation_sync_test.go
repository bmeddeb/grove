package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// setupAnnotationSync builds one token-authenticated service whose document
// paragraph "p1" reads "abcdef", exposing the HTTP server so a test can drive
// mutations against the same service a sync socket is subscribed to.
func setupAnnotationSync(t *testing.T) (*httptest.Server, *store.Store, string, string, *auth.TokenService) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "ann.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tokens := auth.NewTokenService("test-only", time.Hour)
	svc := New(st)
	svc.Tokens = tokens
	svc.SyncPollInterval = 15 * time.Millisecond
	ts := httptest.NewServer(svc.Handler())
	t.Cleanup(ts.Close)
	tenant, err := st.CreateTenant("ann")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := st.CreatePrincipal("human", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMembership(tenant, owner, roleEditor); err != nil {
		t.Fatal(err)
	}
	p := document.NewParagraph("p1")
	p.Content = []*document.Node{document.NewText("abcdef")}
	env := document.NewEnvelope()
	env.Content.Content = []*document.Node{p}
	doc, err := svc.CreateDocument(tenant, owner, "document", "Ann", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	return ts, st, doc.ID, owner, tokens
}

func expectAnnotationEvent(t *testing.T, c *websocket.Conn, match func(annotationEvent) bool) annotationEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		var ev annotationEvent
		if err := wsjson.Read(ctx, c, &ev); err != nil {
			t.Fatalf("read annotation event: %v", err)
		}
		if ev.Type == "annotation" && match(ev) {
			return ev
		}
	}
}

// Comment and suggestion lifecycle events reach a live document sync socket, and
// a content acceptance pushes an anchored event with the transformed anchor so
// open panels reattach without a refetch. Annotation events carry no revision.
func TestAnnotationBroadcastsToSyncSocket(t *testing.T) {
	ts, _, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/v1/documents/" + docID + "/sync"
	conn := dialSync(t, wsURL, &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + token},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	base := "/v1/documents/" + docID

	status, thread := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create comment: %d %v", status, thread)
	}
	tid := thread["id"].(string)
	created := expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "comment" && e.Action == "created" && e.Thread != nil && e.Thread.ID == tid
	})
	if created.Thread.Anchor == nil || created.Thread.Anchor.From != 0 || created.Thread.Anchor.To != 3 {
		t.Fatalf("created anchor = %+v", created.Thread.Anchor)
	}

	// A content acceptance shifts the open anchor and broadcasts anchored.
	status, sub := doBearer(t, ts, http.MethodPost, base+"/commands", token, map[string]any{
		"baseRevision": 1, "idempotencyKey": "e1",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusOK || sub["revision"].(float64) != 2 {
		t.Fatalf("submit: %d %v", status, sub)
	}
	anchored := expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "comment" && e.Action == "anchored" && e.Thread != nil && e.Thread.ID == tid
	})
	if anchored.Thread.Anchor == nil || anchored.Thread.Anchor.From != 1 || anchored.Thread.Anchor.To != 4 {
		t.Fatalf("anchored anchor = %+v; want [1,4)", anchored.Thread.Anchor)
	}

	status, replied := doBearer(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", token, map[string]any{"body": "reply", "idempotencyKey": "rk"})
	if status != http.StatusCreated {
		t.Fatalf("reply: %d %v", status, replied)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "comment" && e.Action == "replied" && e.Thread != nil && len(e.Thread.Messages) == 2
	})

	status, sg := doBearer(t, ts, http.MethodPost, base+"/suggestions", token, map[string]any{
		"baseRevision": 2, "idempotencyKey": "sk",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 1, "to": 1}, "text": "Y"},
	})
	if status != http.StatusCreated {
		t.Fatalf("propose: %d %v", status, sg)
	}
	sid := sg["id"].(string)
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "suggestion" && e.Action == "proposed" && e.Suggestion != nil && e.Suggestion.ID == sid
	})
	status, acc := doBearer(t, ts, http.MethodPost, base+"/suggestions/"+sid+"/accept", token, map[string]any{"baseVersion": 1})
	if status != http.StatusOK {
		t.Fatalf("accept: %d %v", status, acc)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "suggestion" && e.Action == "accepted" && e.Suggestion != nil && e.Suggestion.ID == sid
	})

	// A command submitted through the socket itself also reanchors open panels.
	// Head is revision 3 ("XYabcdef"); the open comment anchor is [2,5).
	writeSyncRequest(t, conn, syncRequest{Type: "submit", BaseRevision: 3, Key: "sock-edit", Command: &document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 0, To: 0}, Text: "Z",
	}})
	expectSyncEvent(t, conn, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "sock-edit" })
	sockAnchored := expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "comment" && e.Action == "anchored" && e.Thread != nil && e.Thread.Anchor != nil && e.Thread.Anchor.From == 3
	})
	if sockAnchored.Thread.Anchor.To != 6 {
		t.Fatalf("socket anchored anchor = %+v; want [3,6)", sockAnchored.Thread.Anchor)
	}
}

// A socket that is not listening pays no annotation reads on the content path:
// broadcastAnchored is a no-op with no subscribers.
func TestBroadcastAnchoredNoSubscribersIsNoop(t *testing.T) {
	ts, st, docID, owner, tokens := setupAnnotationSync(t)
	_ = ts
	token := syncToken(t, tokens, owner)
	_ = token
	// No socket connected; a content acceptance must still succeed and not block.
	svc := New(st)
	svc.Tokens = tokens
	res, err := svc.Submit(docID, owner, 1, "k", document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 0, To: 0}, Text: "X",
	})
	if err != nil || res.Revision != 2 {
		t.Fatalf("submit with no listeners: %+v %v", res, err)
	}
	if svc.annotations.listening(docID) {
		t.Fatal("expected no annotation subscribers")
	}
}