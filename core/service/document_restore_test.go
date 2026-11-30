package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

func TestDocumentRestoreAcrossReplicas(t *testing.T) {
	testDocumentRestoreAcrossReplicas(t, setupSync(t))
}

func TestDocumentRestoreAcrossPostgresReplicas(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testDocumentRestoreAcrossReplicas(t, setupSyncStores(t, func() (*store.Store, error) { return store.OpenPostgres(dsn) }))
}

func testDocumentRestoreAcrossReplicas(t *testing.T, f syncFixture) {
	t.Helper()
	writer, peer := connectDocumentAcceptancePeers(t, f)
	url, _, _ := strings.Cut(f.urls[1], "/v1/")
	ts := &httptest.Server{URL: strings.Replace(url, "ws", "http", 1)}
	token := syncToken(t, f.tokens, f.editor)
	path := "/v1/documents/" + f.docID
	first := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "X"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "first", 1, first), peer, 2, "Xabcdef", "")
	second := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 7, To: 7}, Text: "Y"}
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, peer, "second", 2, second), writer, 3, "XabcdefY", "")
	prior, err := f.stores[0].ListVersions(f.docID, 0, 10)
	if err != nil || len(prior) != 3 {
		t.Fatalf("pre-restore history = %+v, %v", prior, err)
	}
	stale := map[string]any{"baseRevision": 2, "idempotencyKey": "stale-restore"}
	status, result := doBearer(t, ts, http.MethodPost, path+"/versions/1/restore", token, stale)
	if status != http.StatusConflict || result["revision"] != float64(3) || result["error"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("stale restore = %d %v", status, result)
	}
	assertSyncText(t, restoreResponseSnapshot(t, result), "XabcdefY")
	confirmed := map[string]any{"baseRevision": 3, "idempotencyKey": "confirmed-restore"}
	status, result = doBearer(t, ts, http.MethodPost, path+"/versions/1/restore", token, confirmed)
	if status != http.StatusOK || result["revision"] != float64(4) || result["hash"] != prior[0].ContentHash || result["replayed"] != false {
		t.Fatalf("restore = %d %v", status, result)
	}
	assertSyncText(t, restoreResponseSnapshot(t, result), "abcdef")
	expectSyncSnapshot(t, writer, 4, "abcdef")
	expectSyncSnapshot(t, peer, 4, "abcdef")
	oldDraft := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 1, To: 1}, Text: "local draft"}
	expectDocumentSyncConflict(t, writer, "pending-before-restore", 3, oldDraft, syncEvent{Revision: 4, Hash: prior[0].ContentHash})
	assertDocumentSyncPair(t, submitDocumentAcceptanceEdit(t, writer, "fresh-after-restore", 4, first), peer, 5, "Xabcdef", "")

	status, result = doBearer(t, ts, http.MethodPost, path+"/versions/1/restore", token, confirmed)
	if status != http.StatusOK || result["revision"] != float64(4) || result["hash"] != prior[0].ContentHash || result["replayed"] != true {
		t.Fatalf("restore replay = %d %v", status, result)
	}
	assertSyncText(t, restoreResponseSnapshot(t, result), "abcdef")
	status, result = doBearer(t, ts, http.MethodPost, path+"/versions/2/restore", token, confirmed)
	if status != http.StatusConflict || result["error"].(map[string]any)["code"] != "idempotency_mismatch" {
		t.Fatalf("changed-key restore replay = %d %v", status, result)
	}
	after, err := f.stores[1].ListVersions(f.docID, 0, 10)
	if err != nil || len(after) != 5 {
		t.Fatalf("post-restore history = %+v, %v", after, err)
	}
	for index, before := range prior {
		version := after[index]
		if version.ID != before.ID || version.Revision != before.Revision || version.AuthorID != before.AuthorID ||
			version.Source != before.Source || version.ContentHash != before.ContentHash || !bytes.Equal(version.Snapshot, before.Snapshot) {
			t.Fatalf("historical revision %d changed", before.Revision)
		}
	}
	if after[3].AuthorID != f.editor || after[3].Source != "restore" {
		t.Fatalf("restore revision provenance = %+v", after[3])
	}
	status, result = doBearer(t, ts, http.MethodGet, path+"/operations", token, nil)
	operations := result["operations"].([]any)
	if status != http.StatusOK || len(operations) != 4 {
		t.Fatalf("restore audit = %d %v", status, result)
	}
	var restores int
	for _, row := range operations {
		operation := row.(map[string]any)
		if operation["OperationType"] == "document.restoreVersion" {
			restores++
			if operation["ActorID"] != f.editor || operation["restoredFromRevision"] != float64(1) || operation["ResultingVersionID"] != after[3].ID {
				t.Fatalf("restore audit provenance = %v", operation)
			}
		}
	}
	if restores != 1 {
		t.Fatalf("restore audit count = %d, want 1", restores)
	}
}

func TestDocumentRestoreRequiresHumanEditorAndValidRequest(t *testing.T) {
	ts, st, tenant, owner, ownerToken := setup3(t)
	doc, err := New(st).CreateDocument(tenant, owner, "document", "Restore ACL", nil, document.NewEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewTokenService("test-secret", time.Hour)
	viewer, err := st.CreatePrincipal("human", "Viewer")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(doc.ID, viewer, roleViewer, owner); err != nil {
		t.Fatal(err)
	}
	agent, err := st.CreatePrincipal("agent", "Agent editor")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(doc.ID, agent, roleEditor, owner); err != nil {
		t.Fatal(err)
	}
	agentToken, err := tokens.IssueAgent(agent, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/documents/" + doc.ID + "/versions/1/restore"
	validBody := map[string]any{"baseRevision": 1, "idempotencyKey": "restore"}
	for _, tc := range []struct {
		name, token string
		status      int
	}{
		{name: "unauthenticated", status: http.StatusUnauthorized},
		{name: "viewer", token: syncToken(t, tokens, viewer), status: http.StatusForbidden},
		{name: "agent", token: agentToken, status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doBearer(t, ts, http.MethodPost, path, tc.token, validBody)
			if status != tc.status {
				t.Fatalf("restore authorization = %d %v, want %d", status, body, tc.status)
			}
		})
	}
	status, body := doBearer(t, ts, http.MethodPost, path, ownerToken, map[string]any{"baseRevision": 1, "idempotencyKey": "  "})
	if status != http.StatusBadRequest || body["error"].(map[string]any)["code"] != document.CodeInvalidCommand {
		t.Fatalf("blank-key restore = %d %v", status, body)
	}
	status, body = doBearer(t, ts, http.MethodPost, strings.Replace(path, "/1/restore", "/99/restore", 1), ownerToken, validBody)
	if status != http.StatusNotFound {
		t.Fatalf("missing restore source = %d %v", status, body)
	}
	versions, err := st.ListVersions(doc.ID, 0, 10)
	if err != nil || len(versions) != 1 {
		t.Fatalf("rejected restores wrote versions: %+v, %v", versions, err)
	}
}

func restoreResponseSnapshot(t *testing.T, response map[string]any) *document.Envelope {
	t.Helper()
	payload, err := json.Marshal(response["snapshot"])
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := document.DecodeSnapshot(payload)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}
