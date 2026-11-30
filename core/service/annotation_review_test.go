package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Regression coverage for the GROVE-152 review findings GROVE-187…192.

func annotationEvents(t *testing.T, st *store.Store, docID string) []store.AnnotationEventRow {
	t.Helper()
	events, err := st.ListAnnotationEvents(docID, 0, 1000)
	if err != nil {
		t.Fatalf("list annotation events: %v", err)
	}
	return events
}

func annotationHTTPBase(wsURL, docID string) string {
	return "http" + strings.TrimSuffix(strings.TrimPrefix(wsURL, "ws"), "/v1/documents/"+docID+"/sync")
}

// GROVE-187: queued annotation data is withheld once the socket's credential
// expires; the refresh revalidates read access before delivery and closes the
// connection with an error instead of pushing the queued frame.
func TestAnnotationWithheldAfterCredentialExpiry(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ann-expiry.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tokens := auth.NewTokenService("test-only", time.Second)
	svc := New(st)
	svc.Tokens = tokens
	svc.SyncPollInterval = 15 * time.Millisecond
	ts := newSyncTestServer(t, svc.Handler())
	tenant, err := st.CreateTenant("ann-expiry")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := st.CreatePrincipal("human", "owner")
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := st.CreatePrincipal("human", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMembership(tenant, owner, roleEditor); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMembership(tenant, viewer, roleViewer); err != nil {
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
	conn := dialSync(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/v1/documents/"+doc.ID+"/sync", &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + syncToken(t, tokens, viewer)},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	time.Sleep(1100 * time.Millisecond) // the viewer credential expires (second-granularity claims)

	// A committed mutation queues the frame after expiry; it must never reach
	// the expired socket.
	status, thread := doBearer(t, ts, http.MethodPost, "/v1/documents/"+doc.ID+"/comments", syncToken(t, tokens, owner), map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create comment: %d %v", status, thread)
	}
	if events := annotationEvents(t, st, doc.ID); len(events) != 1 {
		t.Fatalf("queued events = %d, want 1", len(events))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sawError := false
	for {
		var raw json.RawMessage
		if err := wsjson.Read(ctx, conn, &raw); err != nil {
			break // the service closed the connection
		}
		var probe struct {
			Type string `json:"type"`
			Code string `json:"code"`
		}
		_ = json.Unmarshal(raw, &probe)
		if probe.Type == "annotation" {
			t.Fatal("queued annotation delivered after credential expiry")
		}
		if probe.Type == "error" {
			sawError = true
			if probe.Code != "unauthenticated" {
				t.Fatalf("expiry error code = %q, want unauthenticated", probe.Code)
			}
		}
	}
	if !sawError {
		t.Fatal("expected an unauthenticated error before the connection closed")
	}
}

// GROVE-188: a mutation committed on one replica reaches a socket connected to
// another replica, including lifecycle mutations that leave the content
// revision unchanged and anchor updates after a content acceptance.
func TestAnnotationEventsAcrossReplicas(t *testing.T) {
	testAnnotationCrossReplica(t, setupSync(t))
}

func TestAnnotationEventsAcrossPostgresReplicas(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testAnnotationCrossReplica(t, setupSyncStores(t, func() (*store.Store, error) { return store.OpenPostgres(dsn) }))
}

func testAnnotationCrossReplica(t *testing.T, f syncFixture) {
	t.Helper()
	ownerToken := syncToken(t, f.tokens, f.owner)
	conn := dialSync(t, f.urls[1], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + ownerToken},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	replica0 := &httptest.Server{URL: annotationHTTPBase(f.urls[0], f.docID)}
	base := "/v1/documents/" + f.docID

	// Comment creation commits no content revision; the socket on replica 1
	// must still receive the lifecycle frame.
	status, thread := doBearer(t, replica0, http.MethodPost, base+"/comments", ownerToken, map[string]any{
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
		t.Fatalf("cross-replica created anchor = %+v", created.Thread.Anchor)
	}

	status, sub := doBearer(t, replica0, http.MethodPost, base+"/commands", ownerToken, map[string]any{
		"baseRevision": 1, "idempotencyKey": "e1",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusOK || sub["revision"].(float64) != 2 {
		t.Fatalf("submit: %d %v", status, sub)
	}
	expectSyncSnapshot(t, conn, 2, "Xabcdef")
	anchored := expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "comment" && e.Action == "anchored" && e.Thread != nil && e.Thread.ID == tid
	})
	if anchored.Thread.Anchor == nil || anchored.Thread.Anchor.From != 1 || anchored.Thread.Anchor.To != 4 {
		t.Fatalf("cross-replica anchored anchor = %+v; want [1,4)", anchored.Thread.Anchor)
	}

	status, replied := doBearer(t, replica0, http.MethodPost, base+"/comments/"+tid+"/messages", ownerToken, map[string]any{"body": "reply", "idempotencyKey": "rk"})
	if status != http.StatusCreated {
		t.Fatalf("reply: %d %v", status, replied)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Kind == "comment" && e.Action == "replied" && e.Thread != nil && len(e.Thread.Messages) == 2
	})
}

// GROVE-190: exact keyed retries replay the stored HTTP outcome but queue no
// duplicate or stale event, even after a later mutation changed the live entity.
// A genuinely new reply still emits.
func TestKeyedAnnotationRetriesEmitNoDuplicateEvents(t *testing.T) {
	ts, st, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	base := "/v1/documents/" + docID
	status, thread := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, thread)
	}
	tid := thread["id"].(string)
	status, replied := doBearer(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", token, map[string]any{"body": "reply", "idempotencyKey": "rk"})
	if status != http.StatusCreated {
		t.Fatalf("reply: %d %v", status, replied)
	}
	// A second distinct reply commits at the same thread version (replying does
	// not bump it); both replies must emit their own event.
	status, second := doBearer(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", token, map[string]any{"body": "second", "idempotencyKey": "rk2"})
	if status != http.StatusCreated {
		t.Fatalf("second reply: %d %v", status, second)
	}
	status, sg := doBearer(t, ts, http.MethodPost, base+"/suggestions", token, map[string]any{
		"baseRevision": 1, "idempotencyKey": "sk",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 1, "to": 1}, "text": "Y"},
	})
	if status != http.StatusCreated {
		t.Fatalf("propose: %d %v", status, sg)
	}
	sid := sg["id"].(string)
	// A later committed mutation advances the live thread past the stored
	// creation- and reply-time state.
	status, resolved := doBearer(t, ts, http.MethodPost, base+"/comments/"+tid+"/resolve", token, map[string]any{"baseVersion": replied["version"]})
	if status != http.StatusOK {
		t.Fatalf("resolve: %d %v", status, resolved)
	}
	before := annotationEvents(t, st, docID)
	if len(before) != 5 {
		t.Fatalf("queued events = %d, want 5 (created, replied, replied, proposed, resolved)", len(before))
	}

	status, replayCreate := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated || replayCreate["id"] != tid || replayCreate["version"] != thread["version"] {
		t.Fatalf("create replay: %d %v", status, replayCreate)
	}
	status, replayReply := doBearer(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", token, map[string]any{"body": "reply", "idempotencyKey": "rk"})
	if status != http.StatusCreated || replayReply["id"] != tid {
		t.Fatalf("reply replay: %d %v", status, replayReply)
	}
	status, replayPropose := doBearer(t, ts, http.MethodPost, base+"/suggestions", token, map[string]any{
		"baseRevision": 1, "idempotencyKey": "sk",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 1, "to": 1}, "text": "Y"},
	})
	if status != http.StatusCreated || replayPropose["id"] != sid {
		t.Fatalf("propose replay: %d %v", status, replayPropose)
	}
	status, replayReply2 := doBearer(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", token, map[string]any{"body": "second", "idempotencyKey": "rk2"})
	if status != http.StatusCreated || replayReply2["id"] != tid {
		t.Fatalf("second reply replay: %d %v", status, replayReply2)
	}
	if after := annotationEvents(t, st, docID); len(after) != len(before) {
		t.Fatalf("retries queued %d events, want %d", len(after), len(before))
	}
}

// GROVE-191: an accepted restore reanchors open panels on connected sockets;
// an exact restore retry replays without queuing another event.
func TestRestoreBroadcastsAnchoredAndSuppressesReplay(t *testing.T) {
	ts, st, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	conn := dialSync(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/v1/documents/"+docID+"/sync", &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + token},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	base := "/v1/documents/" + docID
	status, thread := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, thread)
	}
	tid := thread["id"].(string)
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool { return e.Action == "created" })
	status, sub := doBearer(t, ts, http.MethodPost, base+"/commands", token, map[string]any{
		"baseRevision": 1, "idempotencyKey": "e1",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusOK || sub["revision"].(float64) != 2 {
		t.Fatalf("submit: %d %v", status, sub)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Action == "anchored" && e.Thread != nil && e.Thread.Anchor != nil && e.Thread.Anchor.From == 1
	})

	status, restored := doBearer(t, ts, http.MethodPost, base+"/versions/1/restore", token, map[string]any{"baseRevision": 2, "idempotencyKey": "r1"})
	if status != http.StatusOK || restored["revision"].(float64) != 3 {
		t.Fatalf("restore: %d %v", status, restored)
	}
	// The restore removes the inserted prefix, so the committed anchor orphans
	// at its frozen range (GROVE-179). The broadcast must match that committed
	// state, not the pre-restore live anchor.
	threads, err := st.ListThreads(docID, "all")
	if err != nil {
		t.Fatal(err)
	}
	var committed *annotation.Thread
	for i := range threads {
		if threads[i].ID == tid {
			committed = &threads[i]
		}
	}
	if committed == nil || committed.Anchor == nil || !committed.Orphaned {
		t.Fatalf("committed post-restore thread = %+v, want an orphaned anchor", committed)
	}
	anchored := expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Action == "anchored" && e.Thread != nil && e.Thread.ID == tid
	})
	if anchored.Thread.Anchor == nil || *anchored.Thread.Anchor != *committed.Anchor || anchored.Thread.Orphaned != committed.Orphaned {
		t.Fatalf("restored broadcast = %+v, want committed anchor %+v orphaned=%v", anchored.Thread, committed.Anchor, committed.Orphaned)
	}
	before := annotationEvents(t, st, docID)
	status, replay := doBearer(t, ts, http.MethodPost, base+"/versions/1/restore", token, map[string]any{"baseRevision": 2, "idempotencyKey": "r1"})
	if status != http.StatusOK || replay["replayed"] != true {
		t.Fatalf("restore replay: %d %v", status, replay)
	}
	if after := annotationEvents(t, st, docID); len(after) != len(before) {
		t.Fatalf("restore replay queued %d events, want %d", len(after), len(before))
	}
}

// GROVE-191: a direct agent edit through /v1/agent/apply reanchors open panels;
// an exact retry replays without queuing another event.
func TestAgentApplyBroadcastsAnchoredAndSuppressesReplay(t *testing.T) {
	ts, st, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	conn := dialSync(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/v1/documents/"+docID+"/sync", &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + token},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	base := "/v1/documents/" + docID
	status, thread := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, thread)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool { return e.Action == "created" })
	agent, err := st.CreatePrincipal("agent", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(docID, agent, roleEditor, owner); err != nil {
		t.Fatal(err)
	}
	scoped, err := tokens.IssueAgent(agent, docID)
	if err != nil {
		t.Fatal(err)
	}
	apply := map[string]any{
		"documentId": docID, "baseRevision": 1, "idempotencyKey": "ak",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"},
	}
	status, res := doBearer(t, ts, http.MethodPost, "/v1/agent/apply", scoped, apply)
	if status != http.StatusOK || res["revision"].(float64) != 2 {
		t.Fatalf("agent apply: %d %v", status, res)
	}
	anchored := expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Action == "anchored" && e.Thread != nil && e.Thread.Anchor != nil && e.Thread.Anchor.From == 1
	})
	if anchored.Thread.Anchor.To != 4 {
		t.Fatalf("agent anchored anchor = %+v; want [1,4)", anchored.Thread.Anchor)
	}
	before := annotationEvents(t, st, docID)
	status, replay := doBearer(t, ts, http.MethodPost, "/v1/agent/apply", scoped, apply)
	if status != http.StatusOK || replay["replayed"] != true {
		t.Fatalf("agent apply replay: %d %v", status, replay)
	}
	if after := annotationEvents(t, st, docID); len(after) != len(before) {
		t.Fatalf("agent replay queued %d events, want %d", len(after), len(before))
	}
}

// GROVE-191: an approved agent proposal reanchors open panels; a rejected
// proposal queues nothing.
func TestAgentProposalReviewBroadcastsAnchored(t *testing.T) {
	ts, st, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	conn := dialSync(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/v1/documents/"+docID+"/sync", &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + token},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	base := "/v1/documents/" + docID
	status, thread := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, thread)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool { return e.Action == "created" })
	agent, err := st.CreatePrincipal("agent", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(docID, agent, roleEditor, owner); err != nil {
		t.Fatal(err)
	}
	scoped, err := tokens.IssueAgent(agent, docID)
	if err != nil {
		t.Fatal(err)
	}
	status, proposal := doBearer(t, ts, http.MethodPost, "/v1/agent/proposals", scoped, map[string]any{
		"documentId": docID, "baseRevision": 1,
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusCreated {
		t.Fatalf("proposal: %d %v", status, proposal)
	}
	pid := proposal["proposalId"].(string)
	status, review := doBearer(t, ts, http.MethodPost, "/v1/agent/proposals/"+pid+"/review", token, map[string]any{"approve": true})
	if status != http.StatusOK || review["status"] != "applied" || review["revision"].(float64) != 2 {
		t.Fatalf("approve: %d %v", status, review)
	}
	anchored := expectAnnotationEvent(t, conn, func(e annotationEvent) bool {
		return e.Action == "anchored" && e.Thread != nil && e.Thread.Anchor != nil && e.Thread.Anchor.From == 1
	})
	if anchored.Thread.Anchor.To != 4 {
		t.Fatalf("proposal anchored anchor = %+v; want [1,4)", anchored.Thread.Anchor)
	}

	status, proposal2 := doBearer(t, ts, http.MethodPost, "/v1/agent/proposals", scoped, map[string]any{
		"documentId": docID, "baseRevision": 2,
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "Z"},
	})
	if status != http.StatusCreated {
		t.Fatalf("second proposal: %d %v", status, proposal2)
	}
	before := annotationEvents(t, st, docID)
	status, rejected := doBearer(t, ts, http.MethodPost, "/v1/agent/proposals/"+proposal2["proposalId"].(string)+"/review", token, map[string]any{"approve": false})
	if status != http.StatusOK || rejected["status"] != "rejected" {
		t.Fatalf("reject: %d %v", status, rejected)
	}
	if after := annotationEvents(t, st, docID); len(after) != len(before) {
		t.Fatalf("rejection queued %d events, want %d", len(after), len(before))
	}
}

// GROVE-189: annotation mutation routes apply the command endpoint's document
// write credential rules to agent and service principals; human bearers keep
// using their document roles.
func TestAnnotationMutationCredentialRules(t *testing.T) {
	ts, st, docID, owner, tokens := setupAnnotationSync(t)
	agent, err := st.CreatePrincipal("agent", "agent")
	if err != nil {
		t.Fatal(err)
	}
	servicePrincipal, err := st.CreatePrincipal("service", "service")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{agent, servicePrincipal} {
		if err := st.GrantPermission(docID, id, roleEditor, owner); err != nil {
			t.Fatal(err)
		}
	}
	unit, err := st.GetUnit(docID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := New(st).CreateDocument(unit.TenantID, owner, "document", "Other", nil, document.NewEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	issue := func(principal string) string { return syncToken(t, tokens, principal) }
	issueScoped := func(principal, doc string) string {
		token, err := tokens.IssueAgent(principal, doc)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	base := "/v1/documents/" + docID
	var scopedThreadID string
	for _, tc := range []struct {
		name    string
		token   string
		status  int
		message string
	}{
		{"unscoped agent", issue(agent), http.StatusForbidden, "agent writes require a document-scoped credential"},
		{"unscoped service", issue(servicePrincipal), http.StatusForbidden, "agent writes require a document-scoped credential"},
		{"wrong-document agent", issueScoped(agent, other.ID), http.StatusForbidden, "credential is scoped to another document"},
		{"human with agent scope", issueScoped(owner, docID), http.StatusForbidden, "an agent credential requires an enabled agent principal"},
		{"scoped agent", issueScoped(agent, docID), http.StatusCreated, ""},
		{"human bearer", issue(owner), http.StatusCreated, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"body": "note"}
			if tc.name == "scoped agent" {
				body["idempotencyKey"] = "credential-test"
			}
			status, out := doBearer(t, ts, http.MethodPost, base+"/comments", tc.token, body)
			if status != tc.status {
				t.Fatalf("status = %d, want %d (%v)", status, tc.status, out)
			}
			if tc.message != "" {
				e, _ := out["error"].(map[string]any)
				if e == nil || e["code"] != "permission_denied" || e["message"] != tc.message {
					t.Fatalf("error = %v, want permission_denied %q", out["error"], tc.message)
				}
			} else if id, ok := out["id"].(string); ok && scopedThreadID == "" && tc.name == "scoped agent" {
				scopedThreadID = id
			}
		})
	}
	// The guard spans the other mutation routes, not just creation.
	if scopedThreadID == "" {
		t.Fatal("scoped agent did not create a thread")
	}
	status, out := doBearer(t, ts, http.MethodPost, base+"/comments/"+scopedThreadID+"/resolve", issue(agent), map[string]any{"baseVersion": 1})
	if status != http.StatusForbidden {
		t.Fatalf("unscoped resolve = %d %v, want 403", status, out)
	}
	if e, _ := out["error"].(map[string]any); e == nil || e["message"] != "agent writes require a document-scoped credential" {
		t.Fatalf("unscoped resolve error = %v", out["error"])
	}
}

// GROVE-192: empty comment and suggestion lists serialize as [] (including
// status-filtered reads), and the 201 creates carry application/json.
func TestAnnotationWireShapes(t *testing.T) {
	ts, _, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	base := "/v1/documents/" + docID
	raw := func(method, path string, body any) (int, string, http.Header) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequest(method, ts.URL+path, &buf)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(data), resp.Header
	}
	for _, path := range []string{base + "/comments", base + "/comments?status=resolved", base + "/suggestions", base + "/suggestions?status=open"} {
		status, body, _ := raw(http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("list %s: %d %s", path, status, body)
		}
		if !strings.Contains(body, `"threads":[]`) && !strings.Contains(body, `"suggestions":[]`) {
			t.Fatalf("list %s = %s, want an empty array", path, body)
		}
	}
	status, body, header := raw(http.MethodPost, base+"/comments", map[string]any{"body": "note", "idempotencyKey": "ck"})
	if status != http.StatusCreated || header.Get("Content-Type") != "application/json" {
		t.Fatalf("create comment: %d content-type %q", status, header.Get("Content-Type"))
	}
	var thread map[string]any
	if err := json.Unmarshal([]byte(body), &thread); err != nil {
		t.Fatal(err)
	}
	status, _, header = raw(http.MethodPost, base+"/comments/"+thread["id"].(string)+"/messages", map[string]any{"body": "reply"})
	if status != http.StatusCreated || header.Get("Content-Type") != "application/json" {
		t.Fatalf("reply: %d content-type %q", status, header.Get("Content-Type"))
	}
	status, _, header = raw(http.MethodPost, base+"/suggestions", map[string]any{
		"baseRevision": 1,
		"command":      map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 1, "to": 1}, "text": "Y"},
	})
	if status != http.StatusCreated || header.Get("Content-Type") != "application/json" {
		t.Fatalf("propose: %d content-type %q", status, header.Get("Content-Type"))
	}
}

// GROVE-190/191: exact content-submit replays (HTTP human, HTTP agent, and
// socket) acknowledge the original outcome without queuing another anchored
// event.
func TestContentSubmitReplaySuppressesAnchored(t *testing.T) {
	ts, st, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	conn := dialSync(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/v1/documents/"+docID+"/sync", &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + token},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	base := "/v1/documents/" + docID
	status, thread := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, thread)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool { return e.Action == "created" })
	command := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}
	status, sub := doBearer(t, ts, http.MethodPost, base+"/commands", token, map[string]any{"baseRevision": 1, "idempotencyKey": "e1", "command": command})
	if status != http.StatusOK || sub["revision"].(float64) != 2 {
		t.Fatalf("submit: %d %v", status, sub)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool { return e.Action == "anchored" })
	before := annotationEvents(t, st, docID)

	status, replay := doBearer(t, ts, http.MethodPost, base+"/commands", token, map[string]any{"baseRevision": 1, "idempotencyKey": "e1", "command": command})
	if status != http.StatusOK || replay["replayed"] != true {
		t.Fatalf("http replay: %d %v", status, replay)
	}
	if after := annotationEvents(t, st, docID); len(after) != len(before) {
		t.Fatalf("http replay queued %d events, want %d", len(after), len(before))
	}

	// Socket collaboration keys live in their own namespace: submit once through
	// the socket, then retry the same socket key.
	sockCmd := &document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 0, To: 0}, Text: "Y"}
	writeSyncRequest(t, conn, syncRequest{Type: "submit", BaseRevision: 2, Key: "sock-e1", Command: sockCmd})
	ack := expectSyncEvent(t, conn, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "sock-e1" })
	if ack.Replayed || ack.Revision != 3 {
		t.Fatalf("socket submit ack = %+v", ack)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool { return e.Action == "anchored" })
	mid := annotationEvents(t, st, docID)
	writeSyncRequest(t, conn, syncRequest{Type: "submit", BaseRevision: 2, Key: "sock-e1", Command: sockCmd})
	ack = expectSyncEvent(t, conn, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "sock-e1" })
	if !ack.Replayed || ack.Revision != 3 {
		t.Fatalf("socket replay ack = %+v", ack)
	}
	if after := annotationEvents(t, st, docID); len(after) != len(mid) {
		t.Fatalf("socket replay queued %d events, want %d", len(after), len(mid))
	}

	agent, err := st.CreatePrincipal("agent", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(docID, agent, roleEditor, owner); err != nil {
		t.Fatal(err)
	}
	scoped, err := tokens.IssueAgent(agent, docID)
	if err != nil {
		t.Fatal(err)
	}
	agentCommand := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "Z"}
	status, agentSub := doBearer(t, ts, http.MethodPost, base+"/commands", scoped, map[string]any{"baseRevision": 3, "idempotencyKey": "ak", "command": agentCommand})
	if status != http.StatusOK || agentSub["revision"].(float64) != 4 {
		t.Fatalf("agent submit: %d %v", status, agentSub)
	}
	expectAnnotationEvent(t, conn, func(e annotationEvent) bool { return e.Action == "anchored" })
	mid = annotationEvents(t, st, docID)
	status, agentReplay := doBearer(t, ts, http.MethodPost, base+"/commands", scoped, map[string]any{"baseRevision": 3, "idempotencyKey": "ak", "command": agentCommand})
	if status != http.StatusOK || agentReplay["replayed"] != true {
		t.Fatalf("agent replay: %d %v", status, agentReplay)
	}
	if after := annotationEvents(t, st, docID); len(after) != len(mid) {
		t.Fatalf("agent replay queued %d events, want %d", len(after), len(mid))
	}
}

// A connecting socket starts at the current outbox cursor: events committed
// before it joined are not replayed to it, while new events still arrive.
func TestConnectingSocketStartsAtCurrentCursor(t *testing.T) {
	ts, _, docID, owner, tokens := setupAnnotationSync(t)
	token := syncToken(t, tokens, owner)
	base := "/v1/documents/" + docID
	status, thread := doBearer(t, ts, http.MethodPost, base+"/comments", token, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 3}, "body": "note", "idempotencyKey": "ck",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, thread)
	}
	conn := dialSync(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/v1/documents/"+docID+"/sync", &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAnnotationsProtocol, syncAuthPrefix + token},
	})
	expectSyncSnapshot(t, conn, 1, "abcdef")
	status, sub := doBearer(t, ts, http.MethodPost, base+"/commands", token, map[string]any{
		"baseRevision": 1, "idempotencyKey": "e1",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusOK || sub["revision"].(float64) != 2 {
		t.Fatalf("submit: %d %v", status, sub)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		var ev annotationEvent
		if err := wsjson.Read(ctx, conn, &ev); err != nil {
			t.Fatalf("read event: %v", err)
		}
		if ev.Type != "annotation" {
			continue
		}
		if ev.Action == "created" {
			t.Fatal("event committed before connect was replayed to the new socket")
		}
		if ev.Action == "anchored" {
			break
		}
	}
}

func TestAnnotationAnchorOutboxStoresOnlyChangedReferences(t *testing.T) {
	_, st, docID, owner, tokens := setupAnnotationSync(t)
	svc := New(st)
	svc.Tokens = tokens
	body := strings.Repeat("x", 4096)
	thread, err := svc.CreateComment(docID, owner, &annotation.Anchor{NodeID: "p1", From: 0, To: 3}, body, "ck", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 31; i++ {
		if _, err := svc.ReplyComment(docID, thread.ID, owner, body, ""); err != nil {
			t.Fatal(err)
		}
	}
	before := len(annotationEvents(t, st, docID))
	if _, err := svc.Submit(docID, owner, 1, "unchanged", document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 6, To: 6}, Text: "Y",
	}); err != nil {
		t.Fatal(err)
	}
	if rows := annotationEvents(t, st, docID); len(rows) != before {
		t.Fatalf("edit outside the anchor added %d events", len(rows)-before)
	}
	res, err := svc.Submit(docID, owner, 2, "changed", document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 0, To: 0}, Text: "X",
	})
	if err != nil || res.Revision != 3 {
		t.Fatalf("submit with no listeners: %+v %v", res, err)
	}
	rows := annotationEvents(t, st, docID)
	if len(rows) != before+1 {
		t.Fatalf("edit that moved the anchor added %d events", len(rows)-before)
	}
	row := rows[before]
	if row.Action != "anchored" || row.Revision != 3 || row.EntityID != thread.ID || string(row.Payload) != "{}" {
		t.Fatalf("want compact anchor reference, got %+v", row)
	}
	ev, err := st.ResolveAnnotationEvent(docID, row)
	if err != nil || ev == nil || ev.Thread == nil || ev.Thread.Anchor == nil {
		t.Fatalf("resolve anchor: %+v, %v", ev, err)
	}
	if ev.Thread.Anchor.From != 1 || ev.Thread.Anchor.To != 4 || len(ev.Thread.Messages) != 32 {
		t.Fatalf("resolved anchor = %+v with %d messages", ev.Thread.Anchor, len(ev.Thread.Messages))
	}
	if _, err := svc.EditComment(docID, thread.ID, thread.Messages[0].ID, owner, "edited", 1); err != nil {
		t.Fatal(err)
	}
	if superseded, err := st.ResolveAnnotationEvent(docID, row); err != nil || superseded != nil {
		t.Fatalf("newer lifecycle frame should supersede the older reference: %+v, %v", superseded, err)
	}
	later := annotationEvents(t, st, docID)[before+1]
	ev, err = st.ResolveAnnotationEvent(docID, later)
	if err != nil || ev == nil || ev.Action != "edited" || ev.Thread.Anchor.From != 1 || ev.Thread.Messages[0].Body != "edited" {
		t.Fatalf("successor did not carry the moved anchor and edit: %+v, %v", ev, err)
	}
}
