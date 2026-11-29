package service

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/importexport"
)

type bodyProbe struct {
	read bool
}

func (b *bodyProbe) Read([]byte) (int, error) {
	b.read = true
	return 0, http.ErrBodyReadAfterClose
}

func TestImportAuthenticatesBeforeReadingOrConverting(t *testing.T) {
	f := setupAgent(t)
	body := &bodyProbe{}
	req := httptest.NewRequest("POST", "/v1/import", body)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || body.read {
		t.Fatalf("unauthenticated import: code=%d, body read=%v", rec.Code, body.read)
	}
	viewer := syncToken(t, f.service.Tokens, f.viewer)
	for _, token := range []string{f.outsideToken, viewer} {
		status, out := callJSON(t, f.handler, "POST", "/v1/import", token, map[string]any{
			"tenantId": f.tenant, "format": "docx", "dataBase64": "invalid for DOCX",
		})
		expectErrorCode(t, status, out, 403, "permission_denied")
	}
}

func TestConversionRejectsInvalidFormatsAndPayloads(t *testing.T) {
	f := setupAgent(t)
	exportPath := "/v1/documents/" + f.document + "/export"
	for _, query := range []string{"?format=unknown", "?format=", "?format=html&format=text", "?format=%XX"} {
		status, out := callJSON(t, f.handler, "GET", exportPath+query, f.ownerToken, nil)
		expectErrorCode(t, status, out, 400, "invalid_format")
	}
	status, out := callJSON(t, f.handler, "GET", exportPath, f.ownerToken, nil)
	if status != 200 || out["format"] != "html" {
		t.Fatalf("default export: %d %v", status, out)
	}
	for _, format := range []any{"unknown", "text", "", nil} {
		status, out := callJSON(t, f.handler, "POST", "/v1/import", f.ownerToken, map[string]any{
			"tenantId": f.tenant, "format": format, "dataBase64": "YWJj",
		})
		expectErrorCode(t, status, out, 400, "invalid_format")
	}
	for _, fields := range []map[string]any{
		{"format": "html", "dataBase64": "YWJj"},
		{"format": "html", "data": "abc", "dataBase64": nil},
		{"format": "docx", "dataBase64": "YWJj", "data": "abc"},
		{"format": "docx", "dataBase64": "!"},
	} {
		fields["tenantId"] = f.tenant
		status, out := callJSON(t, f.handler, "POST", "/v1/import", f.ownerToken, fields)
		expectErrorCode(t, status, out, 400, "invalid_command")
	}
}

func TestImportRejectsOversizedHTML(t *testing.T) {
	f := setupAgent(t)
	status, out := callJSON(t, f.handler, "POST", "/v1/import", f.ownerToken, map[string]any{
		"tenantId": f.tenant, "data": strings.Repeat("a", maxHTMLImportBytes+1),
	})
	expectErrorCode(t, status, out, 413, "payload_too_large")
}

func TestImportRecordsSourceAndOwnership(t *testing.T) {
	f := setupAgent(t)
	html := "<h2>Imported heading</h2><p>Visible text</p>"
	env, err := importexport.ImportHTML(html)
	if err != nil {
		t.Fatal(err)
	}
	docx, err := importexport.ExportDOCX(env)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []map[string]any{
		{"data": html},
		{"format": "docx", "dataBase64": base64.StdEncoding.EncodeToString(docx)},
	} {
		request["tenantId"] = f.tenant
		request["title"] = "Imported"
		status, out := callJSON(t, f.handler, "POST", "/v1/import", f.ownerToken, request)
		if status != 201 || out["ID"] == nil {
			t.Fatalf("import: %d %v", status, out)
		}
		id := out["ID"].(string)
		version, err := f.service.Store.GetVersion(id, 1)
		if err != nil || version.Source != "import" || version.AuthorID != f.owner {
			t.Fatalf("import source: %+v %v", version, err)
		}
		if role, err := f.service.Store.PermissionRole(id, f.owner); err != nil || role != "owner" {
			t.Fatalf("owner grant: %q %v", role, err)
		}
		status, out = callJSON(t, f.handler, "GET", "/v1/documents/"+id+"/export?format=text", f.ownerToken, nil)
		if status != 200 || out["content"] != "Imported heading\nVisible text" {
			t.Fatalf("export imported content: %d %v", status, out)
		}
	}
	version, err := f.service.Store.GetVersion(f.document, 1)
	if err != nil || version.Source != "system" {
		t.Fatalf("ordinary document source: %+v %v", version, err)
	}
}

func TestDocumentTableImportAndExport(t *testing.T) {
	f := setupAgent(t)
	status, out := callJSON(t, f.handler, "POST", "/v1/import", f.ownerToken, map[string]any{
		"tenantId": f.tenant, "data": "<table><tr><th>Name</th><td>Grove</td></tr></table>",
	})
	if status != http.StatusCreated || out["ID"] == nil {
		t.Fatalf("import table: %d %v", status, out)
	}
	id := out["ID"].(string)
	head, revision, err := f.service.Store.HeadSnapshot(id)
	if err != nil || revision != 1 || head.SchemaVersion != 2 || head.Content.Content[0].Type != "table" {
		t.Fatalf("imported head = %+v at %d, %v", head, revision, err)
	}
	status, out = callJSON(t, f.handler, "GET", "/v1/documents/"+id+"/export?format=html", f.ownerToken, nil)
	want := "<table><tbody><tr><th><p>Name</p></th><td><p>Grove</p></td></tr></tbody></table>"
	if status != http.StatusOK || out["content"] != want {
		t.Fatalf("export table: %d %v; want %s", status, out, want)
	}
}

func TestConversionOpenAPIRoutes(t *testing.T) {
	f := setupAgent(t)
	status, out := callJSON(t, f.handler, "GET", "/v1/openapi.json", "", nil)
	if status != 200 {
		t.Fatalf("OpenAPI: %d", status)
	}
	paths := out["paths"].(map[string]any)
	post := paths["/v1/import"].(map[string]any)["post"].(map[string]any)
	get := paths["/v1/documents/{id}/export"].(map[string]any)["get"].(map[string]any)
	if post["requestBody"] == nil || post["responses"].(map[string]any)["413"] == nil || get["parameters"] == nil {
		t.Fatalf("missing conversion contract: import %v, export %v", post, get)
	}
}

func TestImportJSONLimitIncludesTrailingInput(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/import", strings.NewReader("{}"+strings.Repeat(" ", 16)))
	w := httptest.NewRecorder()
	err := readJSONBody(w, r, &struct{}{}, 16)
	if typed, ok := err.(*Error); !ok || typed.Code != "payload_too_large" {
		t.Fatalf("read near the body limit: %v", err)
	}
}
