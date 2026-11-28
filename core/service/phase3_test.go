package service

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/store"
)

func setup3(t *testing.T) (*httptest.Server, *store.Store, string, string) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tenant, _ := s.CreateTenant("t")
	owner, _ := s.CreatePrincipal("human", "owner")
	_ = s.AddMembership(tenant, owner, "editor")
	svc := New(s)
	svc.Tokens = auth.NewTokenService("test-secret", time.Hour)
	svc.Objects = DirObjectStore{Dir: t.TempDir()}
	ts := httptest.NewServer(svc.Handler())
	t.Cleanup(ts.Close)
	return ts, s, tenant, owner
}

func TestTokenIssueVerifyExpiry(t *testing.T) {
	ts := auth.NewTokenService("secret", time.Hour)
	tok, err := ts.Issue("p1")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := ts.Verify(tok)
	if err != nil || pid != "p1" {
		t.Fatalf("verify: %v %q", err, pid)
	}
	if _, err := ts.Verify(tok + "x"); err == nil {
		t.Fatal("tampered token accepted")
	}
	exp := auth.NewTokenService("secret", -time.Minute)
	etok, _ := exp.Issue("p1")
	if _, err := exp.Verify(etok); err != auth.ErrExpiredToken {
		t.Fatalf("expired: %v", err)
	}
}

func TestExchangeAndBearerAuth(t *testing.T) {
	ts, s, tenant, owner := setup3(t)
	if err := s.MapExternalIdentity("idp", "sub1", owner); err != nil {
		t.Fatal(err)
	}
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)

	status, ex := do(t, ts, "POST", "/v1/auth/exchange", "", map[string]any{"Issuer": "idp", "Subject": "sub1"})
	if status != 200 || ex["token"] == nil {
		t.Fatalf("exchange: %d %v", status, ex)
	}
	token := ex["token"].(string)

	req, _ := http.NewRequest("GET", ts.URL+"/v1/documents/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("bearer get: %d", resp.StatusCode)
	}

	status, _ = do(t, ts, "POST", "/v1/auth/exchange", "", map[string]any{"Issuer": "idp", "Subject": "unknown"})
	if status != http.StatusBadRequest {
		t.Fatalf("unknown identity: %d", status)
	}
}

func TestAssetUploadReferenceRetention(t *testing.T) {
	ts, _, tenant, owner := setup3(t)
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)

	status, asset := do(t, ts, "POST", "/v1/assets", owner, map[string]any{
		"tenantId": tenant, "mediaType": "image/png", "dataBase64": base64.StdEncoding.EncodeToString([]byte("pngbytes")),
	})
	if status != http.StatusCreated {
		t.Fatalf("upload: %d %v", status, asset)
	}
	aid := asset["ID"].(string)

	status, _ = do(t, ts, "POST", "/v1/documents/"+id+"/assets/"+aid+"/reference", owner, map[string]any{"NodeID": "n1", "Usage": "image"})
	if status != http.StatusCreated {
		t.Fatalf("reference: %d", status)
	}

	// referenced asset cannot be deleted
	status, out := do(t, ts, "DELETE", "/v1/assets/"+aid, owner, nil)
	if status != http.StatusBadRequest || out["error"].(map[string]any)["code"] != "asset_referenced" {
		t.Fatalf("retention: %d %v", status, out)
	}

	// unreferenced asset can be deleted
	status, asset2 := do(t, ts, "POST", "/v1/assets", owner, map[string]any{
		"tenantId": tenant, "mediaType": "image/png", "dataBase64": base64.StdEncoding.EncodeToString([]byte("other")),
	})
	if status != http.StatusCreated {
		t.Fatalf("upload2: %d", status)
	}
	status, _ = do(t, ts, "DELETE", "/v1/assets/"+asset2["ID"].(string), owner, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete unreferenced: %d", status)
	}
}

func TestOpenAPIServed(t *testing.T) {
	ts, _, _, _ := setup3(t)
	status, out := do(t, ts, "GET", "/v1/openapi.json", "", nil)
	if status != 200 || out["openapi"] == nil {
		t.Fatalf("openapi: %d %v", status, out)
	}
}