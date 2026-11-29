package service

import (
	"context"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/store"
	"github.com/bmeddeb/grove/core/workbook"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func setupWorkbookSync(t *testing.T, f syncFixture) (*store.Document, [2]string) {
	t.Helper()
	doc, err := f.stores[0].GetDocument(f.docID)
	if err != nil {
		t.Fatal(err)
	}
	book, err := f.stores[0].CreateWorkbook(doc.TenantID, f.owner, "Workbook sync", nil, workbook.NewEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	urls := f.urls
	for i := range urls {
		urls[i] = strings.Replace(urls[i], "/v1/documents/"+f.docID, "/v1/workbooks/"+book.ID, 1)
	}
	return book, urls
}

func expectWorkbookSyncEvent(t *testing.T, conn *websocket.Conn, match func(workbookSyncEvent) bool) workbookSyncEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		var event workbookSyncEvent
		if err := wsjson.Read(ctx, conn, &event); err != nil {
			t.Fatalf("read workbook collaboration event: %v", err)
		}
		if match(event) {
			return event
		}
		if event.Type == "error" {
			t.Fatalf("unexpected workbook collaboration error %s: %s", event.Code, event.Message)
		}
	}
}

func writeWorkbookSync(t *testing.T, conn *websocket.Conn, message any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, conn, message); err != nil {
		t.Fatalf("write workbook collaboration request: %v", err)
	}
}

func expectWorkbookRevision(t *testing.T, conn *websocket.Conn, revision int64) workbookSyncEvent {
	t.Helper()
	return expectWorkbookSyncEvent(t, conn, func(e workbookSyncEvent) bool {
		return e.Type == "snapshot" && e.Revision == revision
	})
}

func assertWorkbookSyncCells(t *testing.T, env *workbook.Envelope, want map[[2]int]string) {
	t.Helper()
	if env == nil || env.Schema != workbook.SchemaName || env.SchemaVersion != workbook.SchemaVersion {
		t.Fatalf("missing or invalid workbook snapshot: %+v", env)
	}
	sheet := env.FindSheet("s1")
	if sheet == nil {
		t.Fatal("default sheet is missing")
	}
	got := make(map[[2]int]string, len(sheet.Cells))
	for _, cell := range sheet.Cells {
		value, ok := cell.Value.(string)
		if !ok {
			t.Fatalf("unexpected value at (%d,%d): %#v", cell.Row, cell.Col, cell.Value)
		}
		got[[2]int{cell.Row, cell.Col}] = value
	}
	if !maps.Equal(got, want) {
		t.Fatalf("workbook cells = %v, want %v", got, want)
	}
}

func workbookSyncSet(key string, base int64, col int, value string) workbookSyncRequest {
	return workbookSyncRequest{
		Type: "submit", Key: key, BaseRevision: base,
		Command: &workbook.Command{
			Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Col: col}, Value: value,
		},
	}
}

func TestWorkbookSyncPersistsRebasesAndReplaysAcrossReplicas(t *testing.T) {
	testWorkbookSyncConvergence(t, setupSync(t))
}

func TestWorkbookSyncPersistsRebasesAndReplaysAcrossPostgresReplicas(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	f := setupSyncStores(t, func() (*store.Store, error) { return store.OpenPostgres(dsn) })
	testWorkbookSyncConvergence(t, f)
}

func testWorkbookSyncConvergence(t *testing.T, f syncFixture) {
	t.Helper()
	book, urls := setupWorkbookSync(t, f)
	a := dialSync(t, urls[0], &websocket.DialOptions{
		Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.owner)},
		HTTPHeader:   http.Header{"Origin": {"https://app.grove.test"}},
	})
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, a, 1).Snapshot, nil)
	bOptions := &websocket.DialOptions{
		Subprotocols: []string{syncProtocol},
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + syncToken(t, f.tokens, f.editor)}},
	}
	b := dialSync(t, urls[1], bOptions)
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, b, 1).Snapshot, nil)

	selection := store.WorkbookSelection{SheetID: "s1"}
	writeWorkbookSync(t, b, workbookSyncRequest{Type: "presence", Selection: &selection})
	expectWorkbookSyncEvent(t, a, func(e workbookSyncEvent) bool {
		return e.Type == "presence" && e.Peers != nil && len(*e.Peers) == 1 &&
			(*e.Peers)[0].PrincipalID == f.editor && (*e.Peers)[0].Selection != nil &&
			*(*e.Peers)[0].Selection == selection
	})
	writeWorkbookSync(t, b, workbookSyncRequest{Type: "presence"})
	expectWorkbookSyncEvent(t, a, func(e workbookSyncEvent) bool {
		return e.Type == "presence" && e.Peers != nil && len(*e.Peers) == 1 && (*e.Peers)[0].Selection == nil
	})

	first := workbookSyncSet("edit-a", 1, 0, "First")
	writeWorkbookSync(t, a, first)
	ack := expectWorkbookSyncEvent(t, a, func(e workbookSyncEvent) bool { return e.Type == "ack" })
	if ack.Key != first.Key || ack.Revision != 2 || ack.Hash == "" || ack.Replayed {
		t.Fatalf("first acknowledgement = %+v", ack)
	}
	firstCell := map[[2]int]string{{0, 0}: "First"}
	assertWorkbookSyncCells(t, ack.Snapshot, firstCell)
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, b, 2).Snapshot, firstCell)

	writeWorkbookSync(t, b, workbookSyncSet("overlap", 1, 0, "Overlapping"))
	conflict := expectWorkbookSyncEvent(t, b, func(e workbookSyncEvent) bool { return e.Type == "error" })
	if conflict.Key != "overlap" || conflict.Code != "conflict" || conflict.Revision != 2 {
		t.Fatalf("overlapping command = %+v", conflict)
	}
	assertWorkbookSyncCells(t, conflict.Snapshot, firstCell)

	second := workbookSyncSet("edit-b", 1, 1, "Second")
	writeWorkbookSync(t, b, second)
	ack = expectWorkbookSyncEvent(t, b, func(e workbookSyncEvent) bool { return e.Type == "ack" })
	if ack.Key != second.Key || ack.Revision != 3 || ack.Hash == "" || ack.Replayed {
		t.Fatalf("rebased acknowledgement = %+v", ack)
	}
	bothCells := map[[2]int]string{{0, 0}: "First", {0, 1}: "Second"}
	assertWorkbookSyncCells(t, ack.Snapshot, bothCells)
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, a, 3).Snapshot, bothCells)
	if err := b.CloseNow(); err != nil {
		t.Fatal(err)
	}
	expectWorkbookSyncEvent(t, a, func(e workbookSyncEvent) bool {
		return e.Type == "presence" && e.Peers != nil && len(*e.Peers) == 0
	})

	reconnected := dialSync(t, urls[0], bOptions)
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, reconnected, 3).Snapshot, bothCells)
	writeWorkbookSync(t, reconnected, second)
	replay := expectWorkbookSyncEvent(t, reconnected, func(e workbookSyncEvent) bool { return e.Type == "ack" })
	if replay.Key != second.Key || replay.Revision != 3 || replay.Hash != ack.Hash || !replay.Replayed {
		t.Fatalf("replayed acknowledgement = %+v", replay)
	}
	writeWorkbookSync(t, reconnected, workbookSyncSet(second.Key, 1, 1, "Different request"))
	mismatch := expectWorkbookSyncEvent(t, reconnected, func(e workbookSyncEvent) bool { return e.Type == "error" })
	if mismatch.Key != second.Key || mismatch.Code != "idempotency_mismatch" {
		t.Fatalf("changed retry = %+v", mismatch)
	}
	env, revision, err := f.stores[1].WorkbookHead(book.ID, 0)
	if err != nil || revision != 3 {
		t.Fatalf("durable workbook revision = %d, err = %v", revision, err)
	}
	assertWorkbookSyncCells(t, env, bothCells)
}

func TestWorkbookSyncChecksSchemaAndCurrentPermissions(t *testing.T) {
	f := setupSync(t)
	book, urls := setupWorkbookSync(t, f)
	ownerOpts := &websocket.DialOptions{Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, f.owner)}}
	for _, url := range []string{
		strings.Replace(urls[0], "/v1/workbooks/"+book.ID, "/v1/documents/"+book.ID, 1),
		strings.Replace(f.urls[0], "/v1/documents/"+f.docID, "/v1/workbooks/"+f.docID, 1),
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		conn, response, err := websocket.Dial(ctx, url, ownerOpts)
		cancel()
		if conn != nil {
			_ = conn.CloseNow()
		}
		if err == nil || response == nil || response.StatusCode != http.StatusNotFound {
			t.Fatalf("wrong-schema upgrade: err = %v, response = %v", err, response)
		}
	}

	agent, err := f.stores[0].CreatePrincipal("agent", "workbook agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.stores[0].AddMembership(book.TenantID, agent, roleEditor); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{f.viewer, f.editor, agent} {
		conn := dialSync(t, urls[1], &websocket.DialOptions{
			Subprotocols: []string{syncProtocol, syncAuthPrefix + syncToken(t, f.tokens, actor)},
		})
		assertWorkbookSyncCells(t, expectWorkbookRevision(t, conn, 1).Snapshot, nil)
		if actor == f.editor {
			if err := f.stores[0].GrantPermission(book.ID, f.editor, roleViewer, f.owner); err != nil {
				t.Fatal(err)
			}
		}
		writeWorkbookSync(t, conn, workbookSyncSet("unauthorized-write", 1, 0, "Denied"))
		denied := expectWorkbookSyncEvent(t, conn, func(e workbookSyncEvent) bool { return e.Type == "error" })
		if denied.Key != "unauthorized-write" || denied.Code != "permission_denied" {
			t.Fatalf("unauthorized workbook write = %+v", denied)
		}
	}
	owner := dialSync(t, urls[0], ownerOpts)
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, owner, 1).Snapshot, nil)
	writeWorkbookSync(t, owner, map[string]any{
		"type": "submit", "key": "unknown-target", "baseRevision": 1,
		"command": map[string]any{"type": "workbook.setCell", "target": map[string]any{"sheetId": "s1", "column": 1}, "value": "Wrong column"},
	})
	if event := expectWorkbookSyncEvent(t, owner, func(e workbookSyncEvent) bool { return e.Type == "error" || e.Type == "ack" }); event.Code != "invalid_command" {
		t.Fatalf("unknown command field = %+v", event)
	}
	writeWorkbookSync(t, owner, map[string]any{
		"type": "presence", "selection": map[string]any{"sheetId": "s1", "row": 0, "col": 0},
	})
	malformed := expectWorkbookSyncEvent(t, owner, func(e workbookSyncEvent) bool { return e.Type == "error" })
	if malformed.Code != "invalid_command" {
		t.Fatalf("incomplete presence rectangle = %+v", malformed)
	}
}
