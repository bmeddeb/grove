package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/bmeddeb/grove/core/store"
)

func setup(t *testing.T) (*httptest.Server, *store.Store, string, string) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tenant, _ := s.CreateTenant("t")
	owner, _ := s.CreatePrincipal("human", "owner")
	if err := s.AddMembership(tenant, owner, "editor"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(s).Handler())
	t.Cleanup(ts.Close)
	return ts, s, tenant, owner
}

func do(t *testing.T, ts *httptest.Server, method, path, principal string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, ts.URL+path, &buf)
	req.Header.Set("X-Grove-Principal", principal)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestDocumentLifecycleAndCommands(t *testing.T) {
	ts, _, tenant, owner := setup(t)

	status, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{
		"tenantId": tenant, "kind": "document", "title": "Doc",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, doc)
	}
	id := doc["ID"].(string)

	status, got := do(t, ts, "GET", "/v1/documents/"+id, owner, nil)
	if status != 200 || got["revision"].(float64) != 1 {
		t.Fatalf("get: %d %v", status, got)
	}

	status, sub := do(t, ts, "POST", "/v1/documents/"+id+"/commands", owner, map[string]any{
		"baseRevision": 1, "idempotencyKey": "k1",
		"command": map[string]any{"type": "document.read"},
	})
	if status != 200 || sub["revision"].(float64) != 2 {
		t.Fatalf("submit read: %d %v", status, sub)
	}

	// idempotent replay
	status, replay := do(t, ts, "POST", "/v1/documents/"+id+"/commands", owner, map[string]any{
		"baseRevision": 1, "idempotencyKey": "k1",
		"command": map[string]any{"type": "document.read"},
	})
	if status != 200 || replay["replayed"] != true || replay["revision"].(float64) != 2 {
		t.Fatalf("replay: %d %v", status, replay)
	}

	// stale revision -> conflict
	status, conf := do(t, ts, "POST", "/v1/documents/"+id+"/commands", owner, map[string]any{
		"baseRevision": 1, "idempotencyKey": "k2",
		"command": map[string]any{"type": "document.read"},
	})
	if status != http.StatusConflict || conf["error"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("conflict: %d %v", status, conf)
	}

	status, vers := do(t, ts, "GET", "/v1/documents/"+id+"/versions", owner, nil)
	if status != 200 || len(vers["versions"].([]any)) != 2 {
		t.Fatalf("versions: %d %v", status, vers)
	}
	status, ops := do(t, ts, "GET", "/v1/documents/"+id+"/operations", owner, nil)
	if status != 200 || len(ops["operations"].([]any)) < 1 {
		t.Fatalf("operations: %d %v", status, ops)
	}

	status, _ = do(t, ts, "PATCH", "/v1/documents/"+id, owner, map[string]any{"title": "Renamed", "status": "active"})
	if status != 200 {
		t.Fatalf("patch: %d", status)
	}

	status, _ = do(t, ts, "DELETE", "/v1/documents/"+id, owner, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	status, _ = do(t, ts, "GET", "/v1/documents/"+id, owner, nil)
	if status != http.StatusNotFound {
		t.Fatalf("get after delete: %d", status)
	}
}

func TestAuthorizationDeniesOutsider(t *testing.T) {
	ts, s, tenant, owner := setup(t)
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)
	outsider, _ := s.CreatePrincipal("human", "outsider2")
	status, out := do(t, ts, "GET", "/v1/documents/"+id, outsider, nil)
	if status != http.StatusForbidden || out["error"].(map[string]any)["code"] != "permission_denied" {
		t.Fatalf("outsider: %d %v", status, out)
	}
}

func TestSubmitValidatesSchema(t *testing.T) {
	ts, _, tenant, owner := setup(t)
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)
	status, out := do(t, ts, "POST", "/v1/documents/"+id+"/commands", owner, map[string]any{
		"baseRevision": 1,
		"command":      map[string]any{"type": "document.insertText", "target": map[string]any{"nodeId": "missing", "from": 0, "to": 0}, "text": "x"},
	})
	if status != http.StatusBadRequest || out["error"].(map[string]any)["code"] != "node_not_found" {
		t.Fatalf("schema: %d %v", status, out)
	}
}