package service

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/bmeddeb/grove/core/document"
	"github.com/coder/websocket"
)

func TestPageSetupAcrossSyncReplicas(t *testing.T) {
	f := setupSync(t)
	original, err := f.stores[0].GetVersion(f.docID, 1)
	if err != nil {
		t.Fatal(err)
	}
	writer := dialSync(t, f.urls[0], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.owner)},
	})
	peer := dialSync(t, f.urls[1], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.editor)},
	})
	expectSyncSnapshot(t, writer, 1, "abcdef")
	expectSyncSnapshot(t, peer, 1, "abcdef")

	page := document.DefaultPageSetup()
	page.WidthTwips, page.HeightTwips = page.HeightTwips, page.WidthTwips
	page.Header, page.Footer = "Release notes\r\nNovember", "Internal"
	update := document.Command{Type: document.CmdSetPageSetup, PageSetup: &page}
	writeSyncRequest(t, writer, syncRequest{Type: "submit", Key: "layout", BaseRevision: 1, Command: &update})
	ack := expectSyncEvent(t, writer, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "layout" })
	if ack.Revision != 2 {
		t.Fatalf("page setup acknowledgement revision = %d", ack.Revision)
	}
	page.Header = "Release notes\nNovember"
	assertSetup := func(snapshot *document.Envelope) {
		t.Helper()
		if snapshot == nil || snapshot.SchemaVersion != document.PageSetupSchemaVersion || snapshot.PageSetup == nil || *snapshot.PageSetup != page {
			t.Fatalf("unexpected page setup: %+v", snapshot)
		}
	}
	assertSetup(ack.Snapshot)
	assertSetup(expectSyncEvent(t, peer, func(e syncEvent) bool { return e.Type == "snapshot" && e.Revision == 2 }).Snapshot)

	// A body edit opened before the layout change can still follow the same text block.
	text := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 6, To: 6}, Text: "!"}
	writeSyncRequest(t, peer, syncRequest{Type: "submit", Key: "body", BaseRevision: 1, Command: &text})
	accepted := expectSyncEvent(t, peer, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "body" })
	assertSetup(accepted.Snapshot)
	assertSyncText(t, accepted.Snapshot, "abcdef!")
	expectSyncSnapshot(t, writer, 3, "abcdef!")

	clear := document.Command{Type: document.CmdSetPageSetup}
	writeSyncRequest(t, writer, syncRequest{Type: "submit", Key: "stale-clear", BaseRevision: 2, Command: &clear})
	rejected := expectSyncEvent(t, writer, func(e syncEvent) bool { return e.Type == "error" && e.Key == "stale-clear" })
	if rejected.Code != "conflict" {
		t.Fatalf("stale page setup change returned %q", rejected.Code)
	}
	writeSyncRequest(t, writer, syncRequest{Type: "submit", Key: "clear", BaseRevision: 3, Command: &clear})
	cleared := expectSyncEvent(t, writer, func(e syncEvent) bool { return e.Type == "ack" && e.Key == "clear" })
	if cleared.Revision != 4 || cleared.Snapshot.PageSetup != nil || cleared.Snapshot.SchemaVersion != document.PageSetupSchemaVersion {
		t.Fatalf("cleared page setup: %+v", cleared)
	}
	retained, err := f.stores[1].GetVersion(f.docID, 1)
	if err != nil || retained.ContentHash != original.ContentHash || !bytes.Equal(retained.Snapshot, original.Snapshot) {
		t.Fatalf("initial revision changed: %+v %v", retained, err)
	}
}

func TestPageSetupThroughDocumentFileAPI(t *testing.T) {
	f := setupAgent(t)
	page := document.DefaultPageSetup()
	page.MarginBottomTwips = 1080
	page.Header, page.Footer = "Release <notes>\nNovember", "Grove"
	path := "/v1/documents/" + f.document
	status, revision := callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, map[string]any{
		"baseRevision": 1, "idempotencyKey": "layout", "command": document.Command{Type: document.CmdSetPageSetup, PageSetup: &page},
	})
	if status != http.StatusOK || revision["revision"] != float64(2) {
		t.Fatalf("page setup command: %d %v", status, revision)
	}
	status, exported := callJSON(t, f.handler, "GET", path+"/export?format=docx", f.ownerToken, nil)
	data, _ := exported["dataBase64"].(string)
	if status != http.StatusOK || data == "" {
		t.Fatalf("DOCX export: %d %v", status, exported)
	}
	status, imported := callJSON(t, f.handler, "POST", "/v1/import", f.ownerToken, map[string]any{
		"tenantId": f.tenant, "title": "Imported release", "format": "docx", "dataBase64": data,
	})
	if status != http.StatusCreated {
		t.Fatalf("DOCX import: %d %v", status, imported)
	}
	id, _ := imported["ID"].(string)
	actual, rev, err := f.service.Store.HeadSnapshot(id)
	if err != nil || rev != 1 || actual.SchemaVersion != document.PageSetupSchemaVersion || actual.PageSetup == nil || *actual.PageSetup != page {
		t.Fatalf("imported revision %d page setup: %+v %v", rev, actual, err)
	}
}
