package service

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/store"
)

func setupAgent(t *testing.T) (*httptest.Server, *Service, string, string) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tenant, _ := s.CreateTenant("t")
	owner, _ := s.CreatePrincipal("agent", "agent1")
	_ = s.AddMembership(tenant, owner, "editor")
	svc := New(s)
	svc.Tokens = auth.NewTokenService("secret", time.Hour)
	ts := httptest.NewServer(svc.Handler())
	t.Cleanup(ts.Close)
	return ts, svc, tenant, owner
}

func TestAgentApplyAuditsRun(t *testing.T) {
	ts, _, tenant, owner := setupAgent(t)
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)
	status, res := do(t, ts, "POST", "/v1/agent/apply", owner, map[string]any{
		"documentId": id, "baseRevision": 1, "idempotencyKey": "a1", "toolsetVersion": "v1",
		"command": map[string]any{"type": "document.read"},
	})
	if status != 200 || res["runId"] == nil {
		t.Fatalf("apply: %d %v", status, res)
	}
	status, run := do(t, ts, "GET", "/v1/agent/runs/"+res["runId"].(string), owner, nil)
	if status != 200 || run["Status"] != "completed" || run["ResultRevision"].(float64) != 2 {
		t.Fatalf("run: %d %v", status, run)
	}
}

func TestAgentRateLimit(t *testing.T) {
	ts, svc, tenant, owner := setupAgent(t)
	svc.Limiter = NewRateLimiter(0.0001, 1)
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)
	body := map[string]any{"documentId": id, "baseRevision": 1, "command": map[string]any{"type": "document.read"}}
	status, _ := do(t, ts, "POST", "/v1/agent/apply", owner, body)
	if status != 200 {
		t.Fatalf("first: %d", status)
	}
	status, out := do(t, ts, "POST", "/v1/agent/apply", owner, body)
	if status != http.StatusTooManyRequests || out["error"].(map[string]any)["code"] != "rate_limited" {
		t.Fatalf("rate: %d %v", status, out)
	}
}

func TestAgentUnsafeLinkRejected(t *testing.T) {
	ts, _, tenant, owner := setupAgent(t)
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)
	status, out := do(t, ts, "POST", "/v1/agent/apply", owner, map[string]any{
		"documentId": id, "baseRevision": 1,
		"command": map[string]any{"type": "document.setLink", "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "href": "javascript:alert(1)"},
	})
	if status != http.StatusBadRequest || out["error"].(map[string]any)["code"] != "unsafe_content" {
		t.Fatalf("unsafe: %d %v", status, out)
	}
}

func TestAgentToolsServed(t *testing.T) {
	ts, _, _, _ := setupAgent(t)
	status, out := do(t, ts, "GET", "/v1/agent/tools", "", nil)
	if status != 200 || len(out["tools"].([]any)) != 3 {
		t.Fatalf("tools: %d %v", status, out)
	}
}

func TestProposalReviewWorkflow(t *testing.T) {
	ts, _, tenant, owner := setupAgent(t)
	_, doc := do(t, ts, "POST", "/v1/documents", owner, map[string]any{"tenantId": tenant, "kind": "document", "title": "Doc"})
	id := doc["ID"].(string)
	status, prop := do(t, ts, "POST", "/v1/agent/proposals", owner, map[string]any{
		"documentId": id, "baseRevision": 1,
		"command": map[string]any{"type": "document.read"},
	})
	if status != http.StatusCreated {
		t.Fatalf("proposal: %d %v", status, prop)
	}
	pid := prop["proposalId"].(string)
	status, rev := do(t, ts, "POST", "/v1/agent/proposals/"+pid+"/review", owner, map[string]any{"Approve": true})
	if status != 200 || rev["status"] != "applied" || rev["revision"].(float64) != 2 {
		t.Fatalf("review: %d %v", status, rev)
	}
	status, _ = do(t, ts, "POST", "/v1/agent/proposals/"+pid+"/review", owner, map[string]any{"Approve": true})
	if status != http.StatusBadRequest {
		t.Fatalf("re-review: %d", status)
	}
}