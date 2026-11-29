package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/workbook"
)

func createHTTPWorkbook(t *testing.T, f agentFixture) string {
	t.Helper()
	status, body := callJSON(t, f.handler, "POST", "/v1/workbooks", f.ownerToken, map[string]any{
		"tenantId": f.tenant, "title": "Budget", "metadata": map[string]any{"owner": "finance"},
	})
	id, _ := body["ID"].(string)
	if status != http.StatusCreated || id == "" || body["Kind"] != workbook.Kind || body["HeadRevision"] != float64(1) {
		t.Fatalf("create workbook: %d %v", status, body)
	}
	return id
}

func httpWorkbookIntent(base int64, key string, col int, value any) map[string]any {
	return map[string]any{
		"baseRevision": base, "idempotencyKey": key,
		"command": workbook.Command{Type: workbook.CmdSetCell, Target: workbook.Target{SheetID: "s1", Col: col}, Value: value},
	}
}

func TestWorkbookHTTPLifecycleAndRetry(t *testing.T) {
	f := setupAgent(t)
	id := createHTTPWorkbook(t, f)
	path := "/v1/workbooks/" + id
	status, body := callJSON(t, f.handler, "GET", path, f.ownerToken, nil)
	record, _ := body["workbook"].(map[string]any)
	if status != http.StatusOK || record["Kind"] != workbook.Kind ||
		body["revision"] != float64(1) || body["envelope"].(map[string]any)["schema"] != workbook.SchemaName {
		t.Fatalf("workbook head: %d %v", status, body)
	}

	first := httpWorkbookIntent(1, "first", 0, 7)
	status, accepted := callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, first)
	if status != http.StatusOK || accepted["revision"] != float64(2) || accepted["hash"] == "" || accepted["replayed"] != false {
		t.Fatalf("submit: %d %v", status, accepted)
	}
	status, body = callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, httpWorkbookIntent(1, "second", 1, 8))
	if status != http.StatusOK || body["revision"] != float64(3) {
		t.Fatalf("disjoint rebase: %d %v", status, body)
	}
	status, replay := callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, first)
	if status != http.StatusOK || replay["revision"] != float64(2) || replay["hash"] != accepted["hash"] || replay["replayed"] != true {
		t.Fatalf("retry after a later revision: %d %v", status, replay)
	}
	status, body = callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, httpWorkbookIntent(3, "first", 0, 10))
	expectErrorCode(t, status, body, http.StatusConflict, "idempotency_mismatch")
	status, body = callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, httpWorkbookIntent(1, "third", 0, 10))
	expectErrorCode(t, status, body, http.StatusConflict, "conflict")
	status, body = callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, httpWorkbookIntent(3, "invalid", 2, "=1+"))
	expectErrorCode(t, status, body, http.StatusBadRequest, "invalid_command")
	status, body = callJSON(t, f.handler, "POST", path+"/commands", f.ownerToken, httpWorkbookIntent(3, "invalid-value", 2, []int{1}))
	expectErrorCode(t, status, body, http.StatusBadRequest, "invalid_value")

	status, history := callJSON(t, f.handler, "GET", path+"/versions?after=1&limit=2", f.ownerToken, nil)
	if status != http.StatusOK {
		t.Fatalf("history: %d %v", status, history)
	}
	versions := history["versions"].([]any)
	if len(versions) != 2 || versions[0].(map[string]any)["ContentHash"] != accepted["hash"] || versions[1].(map[string]any)["Revision"] != float64(3) {
		t.Fatalf("unexpected versions: %v", versions)
	}
}

func TestWorkbookHTTPRoleAndSchemaIsolation(t *testing.T) {
	f := setupAgent(t)
	id := createHTTPWorkbook(t, f)
	path := "/v1/workbooks/" + id
	viewer := syncToken(t, f.service.Tokens, f.viewer)
	agent := syncToken(t, f.service.Tokens, f.agent)
	scoped, err := f.service.Tokens.IssueAgent(f.agent, id)
	if err != nil {
		t.Fatal(err)
	}
	request := httpWorkbookIntent(1, "edit", 0, 1)

	status, body := callJSON(t, f.handler, "GET", path, "", nil)
	expectErrorCode(t, status, body, http.StatusUnauthorized, "unauthenticated")
	for _, token := range []string{f.outsideToken, scoped} {
		status, body = callJSON(t, f.handler, "GET", path, token, nil)
		expectErrorCode(t, status, body, http.StatusForbidden, "permission_denied")
	}
	status, body = callJSON(t, f.handler, "GET", path, viewer, nil)
	if status != http.StatusOK {
		t.Fatalf("viewer read: %d %v", status, body)
	}
	for _, token := range []string{viewer, agent, scoped} {
		status, body = callJSON(t, f.handler, "POST", path+"/commands", token, request)
		expectErrorCode(t, status, body, http.StatusForbidden, "permission_denied")
		status, body = callJSON(t, f.handler, "POST", "/v1/workbooks", token, map[string]any{"tenantId": f.tenant})
		expectErrorCode(t, status, body, http.StatusForbidden, "permission_denied")
	}

	docPath := "/v1/documents/" + id
	for _, suffix := range []string{"", "/versions", "/operations", "/export"} {
		status, body = callJSON(t, f.handler, "GET", docPath+suffix, f.ownerToken, nil)
		expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
	}
	status, body = callJSON(t, f.handler, "POST", docPath+"/commands", f.ownerToken, map[string]any{
		"baseRevision": 1, "idempotencyKey": "cross", "command": document.Command{Type: document.CmdRead},
	})
	expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
	status, body = callJSON(t, f.handler, "PATCH", docPath, f.ownerToken, map[string]any{"title": "Cross schema"})
	expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
	status, body = callJSON(t, f.handler, "DELETE", docPath, f.ownerToken, nil)
	expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
	status, body = callJSON(t, f.handler, "POST", "/v1/agent/apply", scoped, agentReadRequest(id, "cross-agent"))
	expectErrorCode(t, status, body, http.StatusNotFound, "not_found")

	for _, label := range []string{"spreadsheet", workbook.Kind} {
		status, body = callJSON(t, f.handler, "POST", "/v1/documents", f.ownerToken, map[string]any{
			"tenantId": f.tenant, "kind": label, "title": "Document with a product label",
		})
		docID, _ := body["ID"].(string)
		if status != http.StatusCreated || docID == "" || body["Kind"] != label {
			t.Fatalf("create document with label %q: %d %v", label, status, body)
		}
		status, body = callJSON(t, f.handler, "GET", "/v1/workbooks/"+docID, f.ownerToken, nil)
		expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
		status, body = callJSON(t, f.handler, "POST", "/v1/workbooks/"+docID+"/commands", f.ownerToken, request)
		expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
		status, body = callJSON(t, f.handler, "GET", "/v1/documents/"+docID, f.ownerToken, nil)
		doc, _ := body["document"].(map[string]any)
		if status != http.StatusOK || body["revision"] != float64(1) || doc["Kind"] != label ||
			body["envelope"].(map[string]any)["schema"] != document.SchemaName {
			t.Fatalf("document with label %q: %d %v", label, status, body)
		}
	}
	status, body = callJSON(t, f.handler, "GET", path, f.ownerToken, nil)
	if status != http.StatusOK || body["revision"] != float64(1) || body["workbook"].(map[string]any)["Title"] != "Budget" {
		t.Fatalf("cross-route requests changed workbook: %d %v", status, body)
	}
}

func TestWorkbookRoutesInOpenAPI(t *testing.T) {
	f := setupAgent(t)
	status, body := callJSON(t, f.handler, "GET", "/v1/openapi.json", "", nil)
	if status != http.StatusOK {
		t.Fatalf("OpenAPI: %d %v", status, body)
	}
	paths := body["paths"].(map[string]any)
	for path, method := range map[string]string{
		"/v1/workbooks": "post", "/v1/workbooks/{id}": "get", "/v1/workbooks/{id}/versions": "get",
		"/v1/workbooks/{id}/commands": "post", "/v1/workbooks/{id}/sync": "get",
		"/v1/workbooks/import": "post", "/v1/workbooks/{id}/export": "get",
	} {
		operations, _ := paths[path].(map[string]any)
		if operations[method] == nil {
			t.Errorf("missing OpenAPI operation %s %s", method, path)
		}
	}
}

type workbookBodyOnRead struct {
	io.Reader
	onRead func()
}

func (body *workbookBodyOnRead) Read(p []byte) (int, error) {
	if body.onRead != nil {
		body.onRead()
		body.onRead = nil
	}
	return body.Reader.Read(p)
}

func TestWorkbookHTTPRechecksWritePermissionAfterReadingBody(t *testing.T) {
	f := setupAgent(t)
	id := createHTTPWorkbook(t, f)
	payload, err := json.Marshal(httpWorkbookIntent(1, "edit", 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/workbooks/"+id+"/commands", &workbookBodyOnRead{
		Reader: bytes.NewReader(payload),
		onRead: func() {
			if err := f.service.Store.GrantPermission(id, f.owner, roleViewer, f.owner); err != nil {
				t.Fatal(err)
			}
		},
	})
	req.Header.Set("Authorization", "Bearer "+f.ownerToken)
	response := httptest.NewRecorder()
	f.handler.ServeHTTP(response, req)
	if response.Code != http.StatusForbidden {
		t.Fatalf("write after role downgrade: %d %s", response.Code, response.Body.Bytes())
	}
	_, revision, err := f.service.Store.WorkbookHead(id, 0)
	if err != nil || revision != 1 {
		t.Fatalf("submission after downgrade changed head: %d %v", revision, err)
	}
}
