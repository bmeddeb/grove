package service

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

// GROVE-155 (S7): the agent toolset advertises the annotation tools over the
// document annotation REST routes. Creates require a stable retry key exactly
// like apply_command; decisions carry the entity baseVersion.
func TestAgentAnnotationToolsAdvertised(t *testing.T) {
	f := setupAgent(t)
	status, out := callJSON(t, f.handler, "GET", "/v1/agent/tools", "", nil)
	if status != 200 {
		t.Fatalf("tools: %d %v", status, out)
	}
	tools := map[string]map[string]any{}
	for _, raw := range out["tools"].([]any) {
		tool := raw.(map[string]any)
		tools[tool["name"].(string)] = tool
	}
	want := map[string][2]string{
		"list_comments":      {"GET", "/v1/documents/{documentId}/comments"},
		"create_comment":     {"POST", "/v1/documents/{documentId}/comments"},
		"reply_comment":      {"POST", "/v1/documents/{documentId}/comments/{threadId}/messages"},
		"resolve_comment":    {"POST", "/v1/documents/{documentId}/comments/{threadId}/resolve"},
		"list_suggestions":   {"GET", "/v1/documents/{documentId}/suggestions"},
		"propose_suggestion": {"POST", "/v1/documents/{documentId}/suggestions"},
		"accept_suggestion":  {"POST", "/v1/documents/{documentId}/suggestions/{suggestionId}/accept"},
		"reject_suggestion":  {"POST", "/v1/documents/{documentId}/suggestions/{suggestionId}/reject"},
	}
	for name, mp := range want {
		tool, ok := tools[name]
		if !ok {
			t.Fatalf("tool %q missing from the toolset", name)
		}
		if tool["method"] != mp[0] || tool["path"] != mp[1] {
			t.Fatalf("tool %q = %v %v, want %v %v", name, tool["method"], tool["path"], mp[0], mp[1])
		}
	}
	for _, name := range []string{"create_comment", "reply_comment", "propose_suggestion"} {
		required := tools[name]["inputSchema"].(map[string]any)["required"].([]any)
		if !containsString(required, "idempotencyKey") {
			t.Fatalf("tool %q must require idempotencyKey: %v", name, required)
		}
	}
	for _, name := range []string{"resolve_comment", "accept_suggestion", "reject_suggestion"} {
		required := tools[name]["inputSchema"].(map[string]any)["required"].([]any)
		if !containsString(required, "baseVersion") {
			t.Fatalf("tool %q must require baseVersion: %v", name, required)
		}
	}
}

func containsString(list []any, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// scopedAgent issues a document-scoped credential for a fresh agent principal
// holding the given document role.
func scopedAgent(t *testing.T, f agentFixture, name, role string) (string, string) {
	t.Helper()
	p, err := f.service.Store.CreatePrincipal("agent", name)
	if err != nil {
		t.Fatal(err)
	}
	if role != "" {
		if err := f.service.Store.GrantPermission(f.document, p, role, f.owner); err != nil {
			t.Fatal(err)
		}
	}
	token, err := f.service.Tokens.IssueAgent(p, f.document)
	if err != nil {
		t.Fatal(err)
	}
	return p, token
}

// GROVE-155: annotation tools enforce the same document scope and role checks
// as the editor surface. A commenter agent annotates but cannot propose or
// decide; a viewer agent reads only; unscoped and wrong-document credentials
// are rejected on every mutation.
func TestAgentAnnotationRoleMatrix(t *testing.T) {
	f := setupAgent(t)
	base := "/v1/documents/" + f.document
	_, commenterToken := scopedAgent(t, f, "commenter-agent", roleCommenter)
	_, viewerToken := scopedAgent(t, f, "viewer-agent", roleViewer)

	// Owner opens a thread the agents can interact with.
	status, thread := callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"body": "owner note"})
	if status != 201 {
		t.Fatalf("owner create: %d %v", status, thread)
	}
	tid := thread["id"].(string)

	// Viewer reads but cannot create.
	status, list := callJSON(t, f.handler, "GET", base+"/comments?status=open", viewerToken, nil)
	if status != 200 || len(list["threads"].([]any)) != 1 {
		t.Fatalf("viewer list: %d %v", status, list)
	}
	status, out := callJSON(t, f.handler, "POST", base+"/comments", viewerToken, map[string]any{"body": "no", "idempotencyKey": "v1"})
	expectErrorCode(t, status, out, 403, "permission_denied")

	// Commenter creates and replies, and resolves its own thread.
	status, own := callJSON(t, f.handler, "POST", base+"/comments", commenterToken, map[string]any{"body": "mine", "idempotencyKey": "c1"})
	if status != 201 {
		t.Fatalf("commenter create: %d %v", status, own)
	}
	ownID := own["id"].(string)
	status, replied := callJSON(t, f.handler, "POST", base+"/comments/"+ownID+"/messages", commenterToken, map[string]any{"body": "again", "idempotencyKey": "r1"})
	if status != 201 || len(replied["messages"].([]any)) != 2 {
		t.Fatalf("commenter reply: %d %v", status, replied)
	}
	status, resolved := callJSON(t, f.handler, "POST", base+"/comments/"+ownID+"/resolve", commenterToken, map[string]any{"baseVersion": 1})
	if status != 200 || resolved["resolved"] != true {
		t.Fatalf("author resolve: %d %v", status, resolved)
	}
	// Commenter cannot resolve someone else's thread, propose, or accept.
	status, out = callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/resolve", commenterToken, map[string]any{"baseVersion": 1})
	expectErrorCode(t, status, out, 403, "permission_denied")
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", commenterToken, map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "s1"})
	expectErrorCode(t, status, out, 403, "permission_denied")

	// Editor agent proposes and accepts; the commenter agent cannot accept.
	status, sg := callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "s2"})
	if status != 201 {
		t.Fatalf("editor propose: %d %v", status, sg)
	}
	sid := sg["id"].(string)
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions/"+sid+"/accept", commenterToken, map[string]any{"baseVersion": 1})
	expectErrorCode(t, status, out, 403, "permission_denied")
	status, accepted := callJSON(t, f.handler, "POST", base+"/suggestions/"+sid+"/accept", f.agentToken, map[string]any{"baseVersion": 1})
	if status != 200 || accepted["revision"].(float64) != 2 {
		t.Fatalf("editor accept: %d %v", status, accepted)
	}

	// Credential scope rules span the annotation mutations.
	plain := syncToken(t, f.service.Tokens, f.agent)
	status, out = callJSON(t, f.handler, "POST", base+"/comments", plain, map[string]any{"body": "no"})
	expectErrorCode(t, status, out, 403, "permission_denied")
	wrong, err := f.service.Tokens.IssueAgent(f.agent, f.otherDoc)
	if err != nil {
		t.Fatal(err)
	}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", wrong, map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "s3"})
	expectErrorCode(t, status, out, 403, "permission_denied")
	status, out = callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/resolve", wrong, map[string]any{"baseVersion": 1})
	expectErrorCode(t, status, out, 403, "permission_denied")
}

// GROVE-155: keyed agent creates, replies, and proposes replay the stored
// outcome exactly; a reused key with a different request mismatches.
func TestAgentAnnotationIdempotentReplay(t *testing.T) {
	f := setupAgent(t)
	base := "/v1/documents/" + f.document
	create := map[string]any{"body": "note", "idempotencyKey": "ck"}
	status, first := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, create)
	if status != 201 {
		t.Fatalf("create: %d %v", status, first)
	}
	status, replay := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, create)
	if status != 201 || replay["id"] != first["id"] || len(replay["messages"].([]any)) != 1 {
		t.Fatalf("create replay: %d %v (first %v)", status, replay, first)
	}
	tid := first["id"].(string)
	reply := map[string]any{"body": "again", "idempotencyKey": "rk"}
	status, replied := callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/messages", f.agentToken, reply)
	if status != 201 || len(replied["messages"].([]any)) != 2 {
		t.Fatalf("reply: %d %v", status, replied)
	}
	status, replyReplay := callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/messages", f.agentToken, reply)
	if status != 201 || replyReplay["id"] != tid || len(replyReplay["messages"].([]any)) != 2 {
		t.Fatalf("reply replay: %d %v", status, replyReplay)
	}
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}
	propose := map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "sk"}
	status, proposed := callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
	if status != 201 {
		t.Fatalf("propose: %d %v", status, proposed)
	}
	status, proposeReplay := callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
	if status != 201 || proposeReplay["id"] != proposed["id"] || proposeReplay["version"].(float64) != 1 || proposeReplay["status"] != "open" {
		t.Fatalf("propose replay: %d %v", status, proposeReplay)
	}
	// Reused keys with a different request mismatch rather than replay.
	status, out := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": "different", "idempotencyKey": "ck"})
	expectErrorCode(t, status, out, 409, "idempotency_mismatch")
	other := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "Z"}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, map[string]any{"baseRevision": 1, "command": other, "idempotencyKey": "sk"})
	expectErrorCode(t, status, out, 409, "idempotency_mismatch")
	// An anchored create binds the reviewed revision into the key fingerprint.
	anchored := map[string]any{"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 2}, "baseRevision": 1, "body": "on ab", "idempotencyKey": "ak"}
	status, a1 := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, anchored)
	if status != 201 {
		t.Fatalf("anchored create: %d %v", status, a1)
	}
	status, a2 := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, anchored)
	if status != 201 || a2["id"] != a1["id"] {
		t.Fatalf("anchored replay: %d %v", status, a2)
	}
}

// GROVE-155: agent annotation mutations share the content-write rate limit,
// but an exact keyed replay never needs a rate token (mirrors agent apply).
// Human annotation writes are not rate limited.
func TestAgentAnnotationReplaySkipsRateLimit(t *testing.T) {
	f := setupAgent(t)
	f.service.Limiter = NewRateLimiter(0, 3)
	base := "/v1/documents/" + f.document
	create := map[string]any{"body": "note", "idempotencyKey": "c1"}
	status, first := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, create)
	if status != 201 {
		t.Fatalf("create: %d %v", status, first)
	}
	tid := first["id"].(string)
	reply := map[string]any{"body": "again", "idempotencyKey": "r1"}
	status, _ = callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/messages", f.agentToken, reply)
	if status != 201 {
		t.Fatalf("reply: %d", status)
	}
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}
	propose := map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "s1"}
	status, _ = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
	if status != 201 {
		t.Fatalf("propose: %d", status)
	}
	// Bucket exhausted: exact replays still succeed without a token.
	status, replay := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, create)
	if status != 201 || replay["id"] != first["id"] {
		t.Fatalf("create replay needed a rate token: %d %v", status, replay)
	}
	status, replyReplay := callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/messages", f.agentToken, reply)
	if status != 201 || len(replyReplay["messages"].([]any)) != 2 {
		t.Fatalf("reply replay needed a rate token: %d %v", status, replyReplay)
	}
	status, proposeReplay := callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
	if status != 201 {
		t.Fatalf("propose replay needed a rate token: %d %v", status, proposeReplay)
	}
	// Fresh agent writes are limited; humans are not.
	status, out := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": "fresh", "idempotencyKey": "c2"})
	expectErrorCode(t, status, out, 429, "rate_limited")
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"body": "human"})
	if status != 201 {
		t.Fatalf("human create was rate limited: %d %v", status, out)
	}
}

// GROVE-155: CAS annotation decisions consume agent rate tokens up front
// (they have no keyed replay); a stale or limited attempt never mutates.
func TestAgentAnnotationRateLimitCAS(t *testing.T) {
	f := setupAgent(t)
	f.service.Limiter = NewRateLimiter(0, 1)
	base := "/v1/documents/" + f.document
	status, thread := callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"body": "owner note"})
	if status != 201 {
		t.Fatalf("owner create: %d %v", status, thread)
	}
	tid := thread["id"].(string)
	status, resolved := callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/resolve", f.agentToken, map[string]any{"baseVersion": 1})
	if status != 200 || resolved["resolved"] != true {
		t.Fatalf("agent resolve: %d %v", status, resolved)
	}
	status, out := callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/reopen", f.agentToken, map[string]any{"baseVersion": 2})
	expectErrorCode(t, status, out, 429, "rate_limited")
	status, reopened := callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/reopen", f.ownerToken, map[string]any{"baseVersion": 2})
	if status != 200 || reopened["resolved"] != false {
		t.Fatalf("human reopen was rate limited: %d %v", status, reopened)
	}

	// Accept is limited the same way; the suggestion stays open on 429.
	g := setupAgent(t)
	g.service.Limiter = NewRateLimiter(0, 1)
	gbase := "/v1/documents/" + g.document
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}
	status, sg := callJSON(t, g.handler, "POST", gbase+"/suggestions", g.agentToken, map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "s1"})
	if status != 201 {
		t.Fatalf("propose: %d %v", status, sg)
	}
	sid := sg["id"].(string)
	status, out = callJSON(t, g.handler, "POST", gbase+"/suggestions/"+sid+"/accept", g.agentToken, map[string]any{"baseVersion": 1})
	expectErrorCode(t, status, out, 429, "rate_limited")
	status, listed := callJSON(t, g.handler, "GET", gbase+"/suggestions?status=open", g.ownerToken, nil)
	if status != 200 || len(listed["suggestions"].([]any)) != 1 {
		t.Fatalf("limited accept mutated the suggestion: %d %v", status, listed)
	}
	status, accepted := callJSON(t, g.handler, "POST", gbase+"/suggestions/"+sid+"/accept", g.ownerToken, map[string]any{"baseVersion": 1})
	if status != 200 || accepted["revision"].(float64) != 2 {
		t.Fatalf("human accept: %d %v", status, accepted)
	}
}

// GROVE-155: agent annotation payloads carry the agent submission size cap and
// strict field decoding; human bodies keep the legacy decode and validation.
func TestAgentAnnotationPayloadCap(t *testing.T) {
	f := setupAgent(t)
	base := "/v1/documents/" + f.document
	huge := strings.Repeat("x", 300<<10)
	status, out := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": huge, "idempotencyKey": "big"})
	expectErrorCode(t, status, out, 413, "payload_too_large")
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"body": huge})
	expectErrorCode(t, status, out, 400, "invalid_command")
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": huge}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "bigs"})
	expectErrorCode(t, status, out, 413, "payload_too_large")
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": "hi", "extra": true, "idempotencyKey": "strict"})
	expectErrorCode(t, status, out, 400, "invalid_command")
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"body": "hi", "extra": true})
	if status != 201 {
		t.Fatalf("human decode changed: %d %v", status, out)
	}
}

// GROVE-155: an agent suggestion passes the same link allowlist as agent
// apply; an unsafe held command is rejected with unsafe_content at propose.
func TestAgentSuggestionLinkPolicy(t *testing.T) {
	f := setupAgent(t)
	base := "/v1/documents/" + f.document
	unsafe := map[string]any{"type": document.CmdSetLink, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 1}, "href": "ftp://example.com"}
	status, out := callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, map[string]any{"baseRevision": 1, "command": unsafe, "idempotencyKey": "bad"})
	expectErrorCode(t, status, out, 400, "unsafe_content")
	safe := map[string]any{"type": document.CmdSetLink, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 1}, "href": "https://example.test/"}
	status, sg := callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, map[string]any{"baseRevision": 1, "command": safe, "idempotencyKey": "good"})
	if status != 201 {
		t.Fatalf("safe link propose: %d %v", status, sg)
	}
	status, accepted := callJSON(t, f.handler, "POST", base+"/suggestions/"+sg["id"].(string)+"/accept", f.agentToken, map[string]any{"baseVersion": 1})
	if status != 200 || accepted["revision"].(float64) != 2 {
		t.Fatalf("safe link accept: %d %v", status, accepted)
	}
}

// GROVE-155 acceptance: headless propose→accept produces the same revision
// outcome as the editor path, and a stale accept conflicts with the current
// head while the suggestion stays open for a rebased retry.
func TestHeadlessProposeAcceptMatchesEditorPath(t *testing.T) {
	f := setupAgent(t)
	env := document.NewEnvelope()
	p := document.NewParagraph("p")
	p.Content = []*document.Node{document.NewText("hello world")}
	env.Content.Content = []*document.Node{p}
	docA, err := f.service.CreateDocument(f.tenant, f.owner, "document", "Editor", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	docB, err := f.service.CreateDocument(f.tenant, f.owner, "document", "Agent", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	agentB, err := f.service.Tokens.IssueAgent(f.agent, docB.ID)
	if err != nil {
		t.Fatal(err)
	}
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 0, "to": 0}, "text": "X"}

	// Editor path: human propose and accept over REST.
	status, sgA := callJSON(t, f.handler, "POST", "/v1/documents/"+docA.ID+"/suggestions", f.ownerToken, map[string]any{"baseRevision": 1, "command": insert})
	if status != 201 {
		t.Fatalf("editor propose: %d %v", status, sgA)
	}
	status, resA := callJSON(t, f.handler, "POST", "/v1/documents/"+docA.ID+"/suggestions/"+sgA["id"].(string)+"/accept", f.ownerToken, map[string]any{"baseVersion": 1})
	if status != 200 {
		t.Fatalf("editor accept: %d %v", status, resA)
	}

	// Headless agent path: scoped propose with a retry key and accept.
	status, sgB := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/suggestions", agentB, map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": "hk"})
	if status != 201 {
		t.Fatalf("agent propose: %d %v", status, sgB)
	}
	if sgB["authorId"] != f.agent {
		t.Fatalf("agent suggestion author = %v, want %v", sgB["authorId"], f.agent)
	}
	status, resB := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/suggestions/"+sgB["id"].(string)+"/accept", agentB, map[string]any{"baseVersion": 1})
	if status != 200 {
		t.Fatalf("agent accept: %d %v", status, resB)
	}
	if resA["revision"] != resB["revision"] || resA["hash"] != resB["hash"] || !reflect.DeepEqual(resA["snapshot"], resB["snapshot"]) {
		t.Fatalf("headless outcome differs from the editor path:\neditor %v\nagent  %v", resA, resB)
	}
	accepted := resB["suggestion"].(map[string]any)
	if accepted["status"] != "accepted" || accepted["decidedBy"] != f.agent || accepted["authorId"] != f.agent || accepted["resultRevision"].(float64) != 2 {
		t.Fatalf("accept attribution = %v", accepted)
	}

	// A peer edit after propose leaves the held command stale. When the rebase
	// is clean the accept applies it (same as the editor path); the insert at 0
	// rebases over the peer's tail insert.
	status, sgC := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/suggestions", agentB, map[string]any{
		"baseRevision": 2, "idempotencyKey": "hk2",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 0, "to": 0}, "text": "Z"},
	})
	if status != 201 {
		t.Fatalf("second propose: %d %v", status, sgC)
	}
	status, peer := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/commands", f.ownerToken, map[string]any{
		"baseRevision": 2, "idempotencyKey": "peer",
		"command":      map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 12, "to": 12}, "text": "Y"},
	})
	if status != 200 || peer["revision"].(float64) != 3 {
		t.Fatalf("peer edit: %d %v", status, peer)
	}
	sidC := sgC["id"].(string)
	status, resC := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/suggestions/"+sidC+"/accept", agentB, map[string]any{"baseVersion": 1})
	if status != 200 || resC["revision"].(float64) != 4 {
		t.Fatalf("rebased accept: %d %v", status, resC)
	}
	status, head := callJSON(t, f.handler, "GET", "/v1/agent/documents/"+docB.ID+"/inspect?nodeId=p", agentB, nil)
	if status != 200 || head["text"] != "ZXhello worldY" {
		t.Fatalf("final text = %v, want ZXhello worldY", head["text"])
	}

	// An unresolvable rebase conflicts: the pending cursor lands inside text the
	// peer replaced. The suggestion stays open at its current version and the
	// conflict carries the head; a decision still works afterwards.
	status, sgD := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/suggestions", agentB, map[string]any{
		"baseRevision": 4, "idempotencyKey": "hk3",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 2, "to": 2}, "text": "W"},
	})
	if status != 201 {
		t.Fatalf("third propose: %d %v", status, sgD)
	}
	status, peer2 := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/commands", f.ownerToken, map[string]any{
		"baseRevision": 4, "idempotencyKey": "peer2",
		"command":      map[string]any{"type": document.CmdReplaceText, "target": map[string]any{"nodeId": "p", "from": 1, "to": 3}, "text": "Q"},
	})
	if status != 200 || peer2["revision"].(float64) != 5 {
		t.Fatalf("peer replace: %d %v", status, peer2)
	}
	sidD := sgD["id"].(string)
	status, conflict := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/suggestions/"+sidD+"/accept", agentB, map[string]any{"baseVersion": 1})
	if status != 409 {
		t.Fatalf("stale accept = %d %v, want 409", status, conflict)
	}
	if conflict["revision"].(float64) != 5 || conflict["suggestion"].(map[string]any)["status"] != "open" || conflict["suggestion"].(map[string]any)["version"].(float64) != 1 {
		t.Fatalf("conflict payload = %v", conflict)
	}
	status, rejected := callJSON(t, f.handler, "POST", "/v1/documents/"+docB.ID+"/suggestions/"+sidD+"/reject", agentB, map[string]any{"baseVersion": 1})
	if status != 200 || rejected["status"] != "rejected" {
		t.Fatalf("reject after conflict: %d %v", status, rejected)
	}
}