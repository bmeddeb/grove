package service

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/importexport"
	"github.com/bmeddeb/grove/core/workbook"
)

func TestWorkbookXLSXImportAndExport(t *testing.T) {
	f := setupAgent(t)
	book := workbook.NewEnvelope()
	book.Content.Sheets[0].Name = "Inputs"
	book.Content.Sheets[0].Cells = []*workbook.Cell{{Value: "001"}, {Col: 1, Value: false}}
	second := workbook.NewSheet("totals", "Totals")
	second.Cells = []*workbook.Cell{{Row: 1, Value: 8}}
	book.Content.Sheets = append(book.Content.Sheets, second)
	data, err := importexport.ExportXLSX(book)
	if err != nil {
		t.Fatal(err)
	}
	status, record := callJSON(t, f.handler, "POST", "/v1/workbooks/import", f.ownerToken, map[string]any{
		"tenantId": f.tenant, "title": "Budget", "format": "xlsx", "dataBase64": base64.StdEncoding.EncodeToString(data),
	})
	id, _ := record["ID"].(string)
	if status != http.StatusCreated || id == "" || record["Kind"] != workbook.Kind || record["Title"] != "Budget" || record["HeadRevision"] != float64(1) {
		t.Fatalf("created XLSX: %d %v", status, record)
	}
	initial, err := f.service.Store.GetVersion(id, 1)
	if err != nil || initial.Source != "import" {
		t.Fatalf("initial import revision: %+v %v", initial, err)
	}
	role, err := f.service.Store.PermissionRole(id, f.owner)
	if err != nil || role != roleOwner {
		t.Fatalf("import owner role: %q %v", role, err)
	}
	viewer := syncToken(t, f.service.Tokens, f.viewer)
	path := "/v1/workbooks/" + id + "/export"
	status, xlsx := callJSON(t, f.handler, "GET", path, viewer, nil)
	if status != http.StatusOK || xlsx["format"] != "xlsx" || xlsx["revision"] != float64(1) {
		t.Fatalf("export XLSX: %d %v", status, xlsx)
	}
	archive, err := base64.StdEncoding.DecodeString(xlsx["dataBase64"].(string))
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := importexport.ImportXLSX(archive)
	if err != nil {
		t.Fatal(err)
	}
	sheets := reopened.Content.Sheets
	if len(sheets) != 2 || sheets[0].Name != "Inputs" || sheets[1].Name != "Totals" ||
		sheets[0].Cells[0].Value != "001" || sheets[0].Cells[1].Value != false ||
		sheets[1].Cells[0].Row != 1 || sheets[1].Cells[0].Value != float64(8) {
		t.Fatalf("exported tab order or scalar values changed: %d tabs", len(sheets))
	}
	status, csv := callJSON(t, f.handler, "GET", path+"?format=csv&sheetId=s2", viewer, nil)
	if status != http.StatusOK || csv["format"] != "csv" || csv["revision"] != float64(1) || csv["content"] != "\"\"\n8\n" {
		t.Fatalf("selected-sheet CSV: %d %v", status, csv)
	}
	if after, err := f.service.Store.GetVersion(id, 1); err != nil || after.ContentHash != initial.ContentHash {
		t.Fatalf("export changed stored revision: %+v %v", after, err)
	}
	status, body := callJSON(t, f.handler, "GET", path+"?format=csv&sheetId=missing", viewer, nil)
	expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
	status, body = callJSON(t, f.handler, "GET", path+"?sheetId=s2", viewer, nil)
	expectErrorCode(t, status, body, http.StatusBadRequest, "invalid_command")
	status, body = callJSON(t, f.handler, "GET", path+"?format=csv&format=xlsx", viewer, nil)
	expectErrorCode(t, status, body, http.StatusBadRequest, "invalid_format")
	status, body = callJSON(t, f.handler, "GET", path, f.outsideToken, nil)
	expectErrorCode(t, status, body, http.StatusForbidden, "permission_denied")
	status, body = callJSON(t, f.handler, "GET", "/v1/workbooks/"+f.document+"/export", f.ownerToken, nil)
	expectErrorCode(t, status, body, http.StatusNotFound, "not_found")
}

func TestWorkbookImportRejectsInvalidFilesAndWriters(t *testing.T) {
	f := setupAgent(t)
	path := "/v1/workbooks/import"
	viewer := syncToken(t, f.service.Tokens, f.viewer)
	agent := syncToken(t, f.service.Tokens, f.agent)
	valid := map[string]any{"tenantId": f.tenant, "format": "csv", "data": ""}
	status, body := callJSON(t, f.handler, "POST", path, "", valid)
	expectErrorCode(t, status, body, http.StatusUnauthorized, "unauthenticated")
	for _, token := range []string{viewer, agent, f.outsideToken, f.agentToken} {
		status, body := callJSON(t, f.handler, "POST", path, token, valid)
		expectErrorCode(t, status, body, http.StatusForbidden, "permission_denied")
	}
	for _, tc := range []struct {
		name   string
		fields map[string]any
		status int
		code   string
	}{
		{"unsupported format", map[string]any{"format": "ods", "data": ""}, http.StatusBadRequest, "invalid_format"},
		{"missing CSV data", map[string]any{"format": "csv"}, http.StatusBadRequest, "invalid_command"},
		{"ambiguous CSV data", map[string]any{"format": "csv", "data": "x", "dataBase64": nil}, http.StatusBadRequest, "invalid_command"},
		{"malformed CSV", map[string]any{"format": "csv", "data": `a,"`}, http.StatusBadRequest, "invalid_schema"},
		{"bad base64", map[string]any{"format": "xlsx", "dataBase64": "bad!"}, http.StatusBadRequest, "invalid_command"},
		{"bad archive", map[string]any{"format": "xlsx", "dataBase64": "bm90IGEgemlw"}, http.StatusBadRequest, "invalid_schema"},
		{"oversized CSV", map[string]any{"format": "csv", "data": strings.Repeat("x", importexport.MaxCSVBytes+1)}, http.StatusRequestEntityTooLarge, "payload_too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.fields["tenantId"] = f.tenant
			status, body := callJSON(t, f.handler, "POST", path, f.ownerToken, tc.fields)
			expectErrorCode(t, status, body, tc.status, tc.code)
		})
	}
	status, body = callJSON(t, f.handler, "POST", path, f.ownerToken, valid)
	if status != http.StatusCreated {
		t.Fatalf("empty CSV import: %d %v", status, body)
	}
	status, body = callJSON(t, f.handler, "GET", "/v1/workbooks/"+body["ID"].(string)+"/export?format=csv", f.ownerToken, nil)
	if status != http.StatusOK || body["content"] != "" {
		t.Fatalf("empty CSV export: %d %v", status, body)
	}
}
