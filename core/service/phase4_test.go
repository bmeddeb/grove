package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

type agentFixture struct {
	service      *Service
	handler      http.Handler
	tenant       string
	document     string
	otherDoc     string
	agent        string
	owner        string
	viewer       string
	agentToken   string
	ownerToken   string
	outsideToken string
}

func setupAgent(t *testing.T) agentFixture {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "agent.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tenant, err := s.CreateTenant("Grove")
	if err != nil {
		t.Fatal(err)
	}
	principal := func(kind, role string) string {
		t.Helper()
		id, err := s.CreatePrincipal(kind, kind)
		if err != nil {
			t.Fatal(err)
		}
		if role != "" {
			if err := s.AddMembership(tenant, id, role); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	agent, owner := principal("agent", "editor"), principal("human", "owner")
	viewer, outside := principal("human", "viewer"), principal("human", "")
	svc := New(s)
	svc.Tokens = auth.NewTokenService("test-only", time.Hour)
	env := document.NewEnvelope()
	p := document.NewParagraph("p1")
	p.Content = []*document.Node{document.NewText("a🌱bc")}
	env.Content.Content = []*document.Node{p}
	doc, err := svc.CreateDocument(tenant, owner, "document", "Doc", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.CreateDocument(tenant, owner, "document", "Other", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := svc.Tokens.IssueAgent(agent, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	return agentFixture{
		service: svc, handler: svc.Handler(), tenant: tenant, document: doc.ID, otherDoc: other.ID,
		agent: agent, owner: owner, viewer: viewer, agentToken: scoped,
		ownerToken: syncToken(t, svc.Tokens, owner), outsideToken: syncToken(t, svc.Tokens, outside),
	}
}

func callJSON(t *testing.T, handler http.Handler, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var response map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatalf("%s %s returned invalid JSON: %v", method, path, err)
		}
	}
	return rec.Code, response
}

func expectErrorCode(t *testing.T, status int, body map[string]any, wantStatus int, wantCode string) {
	t.Helper()
	err, _ := body["error"].(map[string]any)
	if status != wantStatus || err["code"] != wantCode {
		t.Fatalf("got %d %v, want %d %s", status, body, wantStatus, wantCode)
	}
}

func agentReadRequest(docID, key string) map[string]any {
	return map[string]any{"documentId": docID, "baseRevision": 1, "idempotencyKey": key, "toolsetVersion": "v1",
		"command": map[string]any{"type": document.CmdRead}}
}

func TestAgentApplyAuditReplayAndReadAuthorization(t *testing.T) {
	f := setupAgent(t)
	request := agentReadRequest(f.document, "r1")
	status, first := callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, request)
	if status != 200 || first["runId"] == nil {
		t.Fatalf("apply: %d %v", status, first)
	}
	status, replay := callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, request)
	if status != 200 || replay["runId"] != first["runId"] || replay["revision"] != first["revision"] || replay["replayed"] != true {
		t.Fatalf("replay: %d %v, original %v", status, replay, first)
	}
	path := "/v1/agent/runs/" + first["runId"].(string)
	status, run := callJSON(t, f.handler, "GET", path, f.ownerToken, nil)
	if status != 200 || run["Status"] != "completed" || run["ResultRevision"] != float64(2) {
		t.Fatalf("run: %d %v", status, run)
	}
	status, body := callJSON(t, f.handler, "GET", path, f.outsideToken, nil)
	expectErrorCode(t, status, body, 403, "permission_denied")
	status, body = callJSON(t, f.handler, "GET", path, "", nil)
	expectErrorCode(t, status, body, 401, "unauthenticated")
}

func TestAgentCredentialsAndScope(t *testing.T) {
	f := setupAgent(t)
	req := httptest.NewRequest("POST", "/v1/agent/apply", strings.NewReader("{}"))
	req.Header.Set("X-Grove-Principal", f.agent)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("request lacked a bearer credential: %d", rec.Code)
	}
	plain := syncToken(t, f.service.Tokens, f.agent)
	status, body := callJSON(t, f.handler, "POST", "/v1/agent/apply", plain, agentReadRequest(f.document, "key"))
	expectErrorCode(t, status, body, 403, "permission_denied")
	status, body = callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, agentReadRequest(f.otherDoc, "key"))
	expectErrorCode(t, status, body, 403, "permission_denied")
	status, body = callJSON(t, f.handler, "GET", "/v1/documents/"+f.otherDoc, f.agentToken, nil)
	expectErrorCode(t, status, body, 403, "permission_denied")
	status, body = callJSON(t, f.handler, "POST", "/v1/documents/"+f.document+"/commands", plain,
		map[string]any{"baseRevision": 1, "idempotencyKey": "key", "command": map[string]any{"type": document.CmdRead}})
	expectErrorCode(t, status, body, 403, "permission_denied")
}

func TestAgentWritePolicyOnApplyAndDocumentCommand(t *testing.T) {
	f := setupAgent(t)
	f.service.Limiter = NewRateLimiter(0, 1)
	link := map[string]any{"type": document.CmdSetLink, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 1}, "href": "ftp://example.com"}
	status, body := callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, map[string]any{
		"documentId": f.document, "baseRevision": 1, "idempotencyKey": "link", "command": link,
	})
	expectErrorCode(t, status, body, 400, "unsafe_content")
	path := "/v1/documents/" + f.document + "/commands"
	status, body = callJSON(t, f.handler, "POST", path, f.agentToken,
		map[string]any{"baseRevision": 1, "idempotencyKey": "link-2", "command": link})
	expectErrorCode(t, status, body, 400, "unsafe_content")
	key := strings.Repeat("é", 128)
	status, body = callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, agentReadRequest(f.document, key+"é"))
	expectErrorCode(t, status, body, 400, "invalid_command")
	status, first := callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, agentReadRequest(f.document, key))
	if status != 200 {
		t.Fatalf("first: %d %v", status, first)
	}
	status, body = callJSON(t, f.handler, "POST", path, f.agentToken,
		map[string]any{"baseRevision": 2, "idempotencyKey": "request-2", "command": map[string]any{"type": document.CmdRead}})
	expectErrorCode(t, status, body, 429, "rate_limited")
	status, replay := callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, agentReadRequest(f.document, key))
	if status != 200 || replay["runId"] != first["runId"] || replay["replayed"] != true {
		t.Fatalf("replay needed a rate token: %d %v", status, replay)
	}
}

func TestDocumentLinkPolicyAcrossCommandCallers(t *testing.T) {
	f := setupAgent(t)
	link := document.Command{
		Type:   document.CmdSetLink,
		Target: document.Target{NodeID: "p1", To: 1},
		Href:   "https://example.test/line\nbreak",
	}
	path := "/v1/documents/" + f.document + "/commands"
	request := map[string]any{
		"documentId": f.document, "baseRevision": 1, "idempotencyKey": "link", "command": &link,
	}
	status, body := callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, request)
	expectErrorCode(t, status, body, 400, "unsafe_content")

	status, body = callJSON(t, f.handler, "POST", "/v1/agent/proposals", f.agentToken, map[string]any{
		"documentId": f.document, "baseRevision": 1, "command": &link,
	})
	expectErrorCode(t, status, body, 400, "unsafe_content")

	status, body = callJSON(t, f.handler, "POST", path, f.ownerToken, map[string]any{
		"baseRevision": 1, "idempotencyKey": "human-link", "command": &link,
	})
	expectErrorCode(t, status, body, 400, "invalid_command")

	link.Href = "HTTPS://example.test/?a=1&b=2"
	request["idempotencyKey"] = "safe-link"
	status, body = callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, request)
	if status != 200 || body["revision"] != float64(2) {
		t.Fatalf("safe agent link was rejected or revision advanced on rejection: %d %v", status, body)
	}
}

func TestProposalReviewRequiresExplicitHumanDecision(t *testing.T) {
	f := setupAgent(t)
	request := map[string]any{"documentId": f.document, "baseRevision": 1, "command": map[string]any{"type": document.CmdRead}}
	status, proposal := callJSON(t, f.handler, "POST", "/v1/agent/proposals", f.agentToken, request)
	if status != 201 || proposal["proposalId"] == nil {
		t.Fatalf("proposal: %d %v", status, proposal)
	}
	path := "/v1/agent/proposals/" + proposal["proposalId"].(string) + "/review"
	approve := map[string]any{"approve": true}
	status, body := callJSON(t, f.handler, "POST", path, f.agentToken, approve)
	expectErrorCode(t, status, body, 403, "permission_denied")
	for _, invalid := range []any{nil, map[string]any{}, map[string]any{"approve": nil}, map[string]any{"approve": "false"}} {
		status, body = callJSON(t, f.handler, "POST", path, f.ownerToken, invalid)
		expectErrorCode(t, status, body, 400, "invalid_command")
	}
	status, body = callJSON(t, f.handler, "POST", path, f.ownerToken, approve)
	if status != 200 || body["revision"] != float64(2) || body["status"] != "applied" {
		t.Fatalf("approve: %d %v", status, body)
	}
	status, body = callJSON(t, f.handler, "POST", path, f.ownerToken, approve)
	expectErrorCode(t, status, body, 409, "proposal_not_pending")
}

func TestAgentToolsInspectAndReadSpecificRevision(t *testing.T) {
	f := setupAgent(t)
	status, out := callJSON(t, f.handler, "GET", "/v1/agent/tools", "", nil)
	if status != 200 || len(out["tools"].([]any)) != 12 {
		t.Fatalf("tools: %d %v", status, out)
	}
	var apply map[string]any
	for _, raw := range out["tools"].([]any) {
		tool := raw.(map[string]any)
		if tool["name"] == "apply_command" {
			apply = tool
		}
	}
	required := apply["inputSchema"].(map[string]any)["required"].([]any)
	if !slices.Contains(required, any("idempotencyKey")) {
		t.Fatalf("apply schema required %v", required)
	}
	status, _ = callJSON(t, f.handler, "POST", "/v1/agent/apply", f.agentToken, agentReadRequest(f.document, "v2"))
	if status != 200 {
		t.Fatalf("apply revision 2: %d", status)
	}
	base := "/v1/agent/documents/" + f.document
	status, v := callJSON(t, f.handler, "GET", base+"/versions/1", f.agentToken, nil)
	if status != 200 || v["revision"] != float64(1) || v["snapshot"] == nil {
		t.Fatalf("version 1: %d %v", status, v)
	}
	status, v = callJSON(t, f.handler, "GET", base+"/versions/2", f.agentToken, nil)
	if status != 200 || v["source"] != "agent" {
		t.Fatalf("version attribution: %d %v", status, v)
	}
	status, out = callJSON(t, f.handler, "GET", base+"/inspect?nodeId=p1&revision=1&from=1&to=2", f.agentToken, nil)
	if status != 200 || out["text"] != "🌱" || out["revision"] != float64(1) || out["length"] != float64(4) {
		t.Fatalf("inspect: %d %v", status, out)
	}
	status, out = callJSON(t, f.handler, "GET", base+"/inspect?nodeId=p1&from=1", f.agentToken, nil)
	expectErrorCode(t, status, out, 400, "invalid_offset")
}
