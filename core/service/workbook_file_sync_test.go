package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/store"
	"github.com/coder/websocket"
)

func TestWorkbookFileRoundTripAcrossSyncReplicas(t *testing.T) {
	f := setupSync(t)
	doc, err := f.stores[0].GetUnit(f.docID)
	if err != nil {
		t.Fatal(err)
	}
	var serverURLs [2]string
	for i, wsURL := range f.urls {
		serverURLs[i] = "http" + strings.TrimPrefix(strings.TrimSuffix(wsURL, "/v1/documents/"+f.docID+"/sync"), "ws")
	}
	editor := syncToken(t, f.tokens, f.editor)
	owner := syncToken(t, f.tokens, f.owner)
	viewer := syncToken(t, f.tokens, f.viewer)
	request := func(method, url, token string, body io.Reader, wantStatus int, out any) http.Header {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, method, url, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != wantStatus {
			data, _ := io.ReadAll(res.Body)
			t.Fatalf("%s %s returned %d, want %d: %s", method, url, res.StatusCode, wantStatus, data)
		}
		if out != nil {
			if err := json.NewDecoder(res.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
		return res.Header
	}

	input, err := json.Marshal(map[string]string{
		"tenantId": doc.TenantID, "title": "Inventory", "format": "csv", "data": "item,quantity,unit price,total\nTea,2,3,\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	importURL := serverURLs[0] + "/v1/workbooks/import"
	request(http.MethodPost, importURL, viewer, bytes.NewReader(input), http.StatusForbidden, nil)
	var imported store.Unit
	headers := request(http.MethodPost, importURL, editor, bytes.NewReader(input), http.StatusCreated, &imported)
	path := "/v1/workbooks/" + imported.ID
	if imported.ID == "" || imported.HeadRevision != 1 || imported.Title != "Inventory" || headers.Get("Location") != path {
		t.Fatalf("imported workbook = %+v, Location = %q", imported, headers.Get("Location"))
	}

	dial := func(i int, token string) *websocket.Conn {
		t.Helper()
		url := "ws" + strings.TrimPrefix(serverURLs[i], "http") + path + "/sync"
		return dialSync(t, url, &websocket.DialOptions{Subprotocols: []string{syncProtocol, syncAuthPrefix + token}})
	}
	first := dial(1, editor)
	second := dial(0, owner)
	initial := map[[2]int]string{
		{0, 0}: "item", {0, 1}: "quantity", {0, 2}: "unit price", {0, 3}: "total",
		{1, 0}: "Tea", {1, 1}: "2", {1, 2}: "3",
	}
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, first, 1).Snapshot, initial)
	assertWorkbookSyncCells(t, expectWorkbookRevision(t, second, 1).Snapshot, initial)

	formula := workbookSyncSet("formula", 1, 3, "=B2*C2")
	formula.Command.Target.Row = 1
	writeWorkbookSync(t, first, formula)
	ack := expectWorkbookSyncEvent(t, first, func(e workbookSyncEvent) bool { return e.Type == "ack" })
	if ack.Key != formula.Key || ack.Revision != 2 {
		t.Fatalf("formula acknowledgement = %+v", ack)
	}
	peerHead := expectWorkbookRevision(t, second, 2)
	var foundFormula bool
	for _, cell := range peerHead.Snapshot.FindSheet("s1").Cells {
		if cell.Row == 1 && cell.Col == 3 {
			foundFormula = cell.Formula == "=B2*C2" && cell.Value == float64(6)
		}
	}
	if !foundFormula {
		t.Fatalf("peer revision 2 did not include the calculated formula: %+v", peerHead.Snapshot.FindSheet("s1"))
	}
	text := workbookSyncSet("rename-item", 2, 0, "Jasmine tea")
	text.Command.Target.Row = 1
	writeWorkbookSync(t, second, text)
	ack = expectWorkbookSyncEvent(t, second, func(e workbookSyncEvent) bool { return e.Type == "ack" })
	if ack.Key != text.Key || ack.Revision != 3 {
		t.Fatalf("text acknowledgement = %+v", ack)
	}
	expectWorkbookRevision(t, first, 3)

	var exported struct {
		Format   string `json:"format"`
		Revision int64  `json:"revision"`
		Content  string `json:"content"`
	}
	request(http.MethodGet, serverURLs[1]+path+"/export?format=csv", viewer, nil, http.StatusOK, &exported)
	const want = "item,quantity,unit price,total\nJasmine tea,2,3,6\n"
	if exported.Format != "csv" || exported.Revision != 3 || exported.Content != want {
		t.Fatalf("exported workbook = %+v, want revision 3 CSV %q", exported, want)
	}
}
