package service

import (
	"strconv"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/document"
)

// GROVE-208: scoped agent and service callers must present a valid retry key on
// create comment, reply, and propose suggestion — the same rules as agent
// apply. An invalid key is 400 invalid_command without creating a row or
// consuming a rate token. Human clients keep optional keys.
func TestAgentAnnotationReviewKeys(t *testing.T) {
	f := setupAgent(t)
	f.service.Limiter = NewRateLimiter(0, 1)
	base := "/v1/documents/" + f.document
	status, thread := callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"body": "owner note"})
	if status != 201 {
		t.Fatalf("owner create: %d %v", status, thread)
	}
	tid := thread["id"].(string)
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}

	badKeys := []struct {
		name string
		key  string
		omit bool
	}{
		{name: "omitted", omit: true},
		{name: "empty", key: ""},
		{name: "whitespace", key: " \t\n "},
		{name: "nul", key: "a\x00b"},
		{name: "overlong", key: strings.Repeat("é", 129)},
	}
	for _, bad := range badKeys {
		t.Run(bad.name, func(t *testing.T) {
			create := map[string]any{"body": "note"}
			reply := map[string]any{"body": "again"}
			propose := map[string]any{"baseRevision": 1, "command": insert}
			if !bad.omit {
				create["idempotencyKey"] = bad.key
				reply["idempotencyKey"] = bad.key
				propose["idempotencyKey"] = bad.key
			}
			status, out := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, create)
			expectErrorCode(t, status, out, 400, "invalid_command")
			status, out = callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/messages", f.agentToken, reply)
			expectErrorCode(t, status, out, 400, "invalid_command")
			status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
			expectErrorCode(t, status, out, 400, "invalid_command")
		})
	}

	// No row was created by any invalid attempt.
	status, list := callJSON(t, f.handler, "GET", base+"/comments?status=all", f.ownerToken, nil)
	threads := list["threads"].([]any)
	if status != 200 || len(threads) != 1 || len(threads[0].(map[string]any)["messages"].([]any)) != 1 {
		t.Fatalf("invalid keys created rows: %d %v", status, list)
	}
	status, list = callJSON(t, f.handler, "GET", base+"/suggestions?status=all", f.ownerToken, nil)
	if status != 200 || len(list["suggestions"].([]any)) != 0 {
		t.Fatalf("invalid keys created suggestions: %d %v", status, list)
	}

	// The single rate token survived every invalid attempt: one fresh agent
	// write succeeds, the next is limited.
	status, out := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": "valid", "idempotencyKey": "ok"})
	if status != 201 {
		t.Fatalf("invalid keys consumed the rate token: %d %v", status, out)
	}
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": "second", "idempotencyKey": "ok2"})
	expectErrorCode(t, status, out, 429, "rate_limited")

	// Human clients keep optional keys on all three routes.
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"body": "human"})
	if status != 201 {
		t.Fatalf("human keyless create: %d %v", status, out)
	}
	status, out = callJSON(t, f.handler, "POST", base+"/comments/"+tid+"/messages", f.ownerToken, map[string]any{"body": "human reply"})
	if status != 201 {
		t.Fatalf("human keyless reply: %d %v", status, out)
	}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.ownerToken, map[string]any{"baseRevision": 1, "command": insert})
	if status != 201 {
		t.Fatalf("human keyless propose: %d %v", status, out)
	}
}

func TestAgentAnnotationReplaysKeysCommittedBeforeValidation(t *testing.T) {
	for name, key := range map[string]string{
		"overlong": strings.Repeat("é", 129),
		"NUL":      "legacy\x00key",
	} {
		t.Run(name, func(t *testing.T) {
			f := setupAgent(t)
			st := f.service.Store
			base := "/v1/documents/" + f.document
			// The store methods seed outcomes as older agent routes did, before
			// the service required fresh requests to validate their keys.
			thread, err := st.CreateThread(f.document, f.agent, nil, "note", key, true, 0)
			if err != nil {
				t.Fatal(err)
			}
			reply, err := st.Reply(f.document, thread.ID, f.agent, "again", key, true)
			if err != nil {
				t.Fatal(err)
			}
			insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "X"}
			suggestion, err := st.ProposeSuggestion(f.document, f.agent, insert, 1, key, true)
			if err != nil {
				t.Fatal(err)
			}

			f.service.Limiter = NewRateLimiter(0, 0)
			for _, tc := range []struct {
				path         string
				body         map[string]any
				id           string
				messageCount int
			}{
				{base + "/comments", map[string]any{"body": "note", "idempotencyKey": key}, thread.ID, 1},
				{base + "/comments/" + thread.ID + "/messages", map[string]any{"body": "again", "idempotencyKey": key}, reply.ID, 2},
				{base + "/suggestions", map[string]any{"baseRevision": 1, "command": insert, "idempotencyKey": key}, suggestion.ID, 0},
			} {
				status, out := callJSON(t, f.handler, "POST", tc.path, f.agentToken, tc.body)
				if status != 201 || out["id"] != tc.id {
					t.Fatalf("legacy replay at %s: %d %v, want 201 for %s", tc.path, status, out, tc.id)
				}
				if tc.messageCount > 0 && len(out["messages"].([]any)) != tc.messageCount {
					t.Fatalf("legacy replay at %s returned the wrong messages: %v", tc.path, out)
				}
			}
		})
	}
}

// GROVE-209: an anchored agent comment must carry the revision the selection
// was inspected at, so a peer edit between inspection and submission cannot
// retarget it. Document-level comments may omit the revision; human requests
// and previously committed keyed replays keep the legacy behavior.
func TestAgentAnnotationReviewAnchorRevision(t *testing.T) {
	f := setupAgent(t)
	base := "/v1/documents/" + f.document
	agentBase := "/v1/agent/documents/" + f.document

	// The agent inspects [2,3) at revision 1 and sees "b" in a🌱bc.
	status, insp := callJSON(t, f.handler, "GET", agentBase+"/inspect?nodeId=p1&revision=1&from=2&to=3", f.agentToken, nil)
	if status != 200 || insp["text"] != "b" {
		t.Fatalf("inspect: %d %v", status, insp)
	}
	// A peer prepends X, advancing the head to revision 2.
	status, peer := callJSON(t, f.handler, "POST", base+"/commands", f.ownerToken, map[string]any{
		"baseRevision": 1, "idempotencyKey": "peer",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"},
	})
	if status != 200 || peer["revision"].(float64) != 2 {
		t.Fatalf("peer edit: %d %v", status, peer)
	}

	anchor := map[string]any{"nodeId": "p1", "from": 2, "to": 3}
	for _, req := range []map[string]any{
		{"anchor": anchor, "body": "on b", "idempotencyKey": "a1"},
		{"anchor": anchor, "baseRevision": 0, "body": "on b", "idempotencyKey": "a2"},
	} {
		status, out := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, req)
		expectErrorCode(t, status, out, 400, "invalid_command")
	}
	status, created := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{
		"anchor": anchor, "baseRevision": 1, "body": "on b", "idempotencyKey": "a3",
	})
	if status != 201 {
		t.Fatalf("anchored create with reviewed revision: %d %v", status, created)
	}
	got := created["anchor"].(map[string]any)
	if got["nodeId"] != "p1" || got["from"].(float64) != 3 || got["to"].(float64) != 4 || created["orphaned"] != false {
		t.Fatalf("anchor = %v orphaned=%v, want [3,4) on the shifted b", got, created["orphaned"])
	}
	status, head := callJSON(t, f.handler, "GET", agentBase+"/inspect?nodeId=p1&from=3&to=4", f.agentToken, nil)
	if status != 200 || head["text"] != "b" {
		t.Fatalf("anchored text = %v, want b", head["text"])
	}

	// Document-level agent comments may omit the revision.
	status, out := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": "document level", "idempotencyKey": "d1"})
	if status != 201 || out["anchor"] != nil {
		t.Fatalf("document-level create: %d %v", status, out)
	}
	// Human anchored requests keep the legacy head-bound behavior.
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.ownerToken, map[string]any{"anchor": anchor, "body": "human legacy"})
	if status != 201 {
		t.Fatalf("human legacy anchored create: %d %v", status, out)
	}
	// A previously committed keyed replay (legacy zero base) still replays for
	// the agent: the requirement runs after replay resolution. Seed the row via
	// the policy-free store path, exactly as a pre-fix agent submission would
	// have committed it; the fingerprint binds the author, so the replay must
	// come from the same principal.
	first, err := f.service.Store.CreateThread(f.document, f.agent, &annotation.Anchor{NodeID: "p1", From: 0, To: 1}, "legacy", "legacy", true, 0)
	if err != nil {
		t.Fatalf("legacy keyed create: %v", err)
	}
	legacy := map[string]any{"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 1}, "body": "legacy", "idempotencyKey": "legacy"}
	status, replay := callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, legacy)
	if status != 201 || replay["id"] != first.ID {
		t.Fatalf("committed legacy replay: %d %v", status, replay)
	}

	// The tool schema requires a positive baseRevision whenever an anchor object
	// is supplied, and leaves document-level omission allowed.
	status, tools := callJSON(t, f.handler, "GET", "/v1/agent/tools", "", nil)
	if status != 200 {
		t.Fatalf("tools: %d", status)
	}
	var schema map[string]any
	for _, raw := range tools["tools"].([]any) {
		tool := raw.(map[string]any)
		if tool["name"] == "create_comment" {
			schema = tool["inputSchema"].(map[string]any)
		}
	}
	conditionals, _ := schema["allOf"].([]any)
	if len(conditionals) == 0 {
		t.Fatalf("create_comment schema lacks the anchor/baseRevision conditional: %v", schema)
	}
	cond := conditionals[0].(map[string]any)
	ifPart := cond["if"].(map[string]any)
	if ifPart["properties"].(map[string]any)["anchor"].(map[string]any)["type"] != "object" {
		t.Fatalf("conditional if = %v, want anchor type object", ifPart)
	}
	then := cond["then"].(map[string]any)
	if !containsString(then["required"].([]any), "baseRevision") {
		t.Fatalf("conditional then must require baseRevision: %v", then)
	}
	if then["properties"].(map[string]any)["baseRevision"].(map[string]any)["minimum"].(float64) != 1 {
		t.Fatalf("conditional baseRevision must be positive: %v", then)
	}
	if containsString(schema["required"].([]any), "baseRevision") {
		t.Fatalf("baseRevision must stay optional for document-level comments: %v", schema["required"])
	}
}

// GROVE-210: a terminal keyed agent annotation conflict is persisted and
// replayed before any rate token is charged, even after the head advances. A
// changed payload under the key mismatches; a transient rate limit stays
// retryable; a fresh attempt after conflict uses a new key.
func TestAgentAnnotationReviewConflictReplay(t *testing.T) {
	f := setupAgent(t)
	base := "/v1/documents/" + f.document
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}
	propose := map[string]any{"baseRevision": 2, "command": insert, "idempotencyKey": "ck"}

	// Head is at revision 1: proposing against revision 2 conflicts.
	status, out := callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
	expectErrorCode(t, status, out, 409, "conflict")

	// Exhaust the bucket with a successful write.
	f.service.Limiter = NewRateLimiter(0, 1)
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{"body": "spend", "idempotencyKey": "spend"})
	if status != 201 {
		t.Fatalf("token spend: %d %v", status, out)
	}
	// The exact retry replays the conflict without a rate token.
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
	expectErrorCode(t, status, out, 409, "conflict")

	// A peer advances the head to revision 2; the retry still replays the
	// original conflict instead of opening a suggestion.
	status, peer := callJSON(t, f.handler, "POST", base+"/commands", f.ownerToken, map[string]any{
		"baseRevision": 1, "idempotencyKey": "peer", "command": insert,
	})
	if status != 200 || peer["revision"].(float64) != 2 {
		t.Fatalf("peer edit: %d %v", status, peer)
	}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, propose)
	expectErrorCode(t, status, out, 409, "conflict")
	status, list := callJSON(t, f.handler, "GET", base+"/suggestions?status=all", f.ownerToken, nil)
	if status != 200 || len(list["suggestions"].([]any)) != 0 {
		t.Fatalf("conflict replay created a suggestion: %d %v", status, list)
	}
	// A changed payload under the same key mismatches.
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, map[string]any{
		"baseRevision": 2, "idempotencyKey": "ck",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "Z"},
	})
	expectErrorCode(t, status, out, 409, "idempotency_mismatch")
	// A fresh attempt after conflict uses a new key: it is a new submission, so
	// it needs a rate token (the bucket is empty) and succeeds once granted.
	fresh := map[string]any{"baseRevision": 2, "command": insert, "idempotencyKey": "fresh"}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, fresh)
	expectErrorCode(t, status, out, 429, "rate_limited")
	f.service.Limiter = NewRateLimiter(0, 1)
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, fresh)
	if status != 201 {
		t.Fatalf("fresh key after conflict: %d %v", status, out)
	}

	// A transient rate limit is not terminal: the same key retries later.
	f.service.Limiter = NewRateLimiter(0, 0)
	transient := map[string]any{"baseRevision": 2, "command": insert, "idempotencyKey": "transient"}
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, transient)
	expectErrorCode(t, status, out, 429, "rate_limited")
	f.service.Limiter = NewRateLimiter(0, 5)
	status, out = callJSON(t, f.handler, "POST", base+"/suggestions", f.agentToken, transient)
	if status != 201 {
		t.Fatalf("retry after transient 429: %d %v", status, out)
	}

	// Anchored comment creates replay terminal conflicts the same way.
	anchored := map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 1}, "baseRevision": 9,
		"body": "ahead", "idempotencyKey": "ac",
	}
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, anchored)
	expectErrorCode(t, status, out, 409, "conflict")
	status, peer2 := callJSON(t, f.handler, "POST", base+"/commands", f.ownerToken, map[string]any{
		"baseRevision": 2, "idempotencyKey": "peer2", "command": insert,
	})
	if status != 200 || peer2["revision"].(float64) != 3 {
		t.Fatalf("second peer edit: %d %v", status, peer2)
	}
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, anchored)
	expectErrorCode(t, status, out, 409, "conflict")
	status, out = callJSON(t, f.handler, "POST", base+"/comments", f.agentToken, map[string]any{
		"anchor": map[string]any{"nodeId": "p1", "from": 0, "to": 1}, "baseRevision": 9,
		"body": "different", "idempotencyKey": "ac",
	})
	expectErrorCode(t, status, out, 409, "idempotency_mismatch")
}

// GROVE-211: the revision created by suggestion acceptance records its source
// from the accepting principal — agent and service acceptors report agent,
// humans report editor — while the acceptor stays the revision author and the
// suggestion keeps its author, hash, and snapshot.
func TestAgentAnnotationReviewAcceptSource(t *testing.T) {
	f := setupAgent(t)
	base := "/v1/documents/" + f.document
	insert := map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p1", "from": 0, "to": 0}, "text": "X"}

	servicePrincipal, err := f.service.Store.CreatePrincipal("service", "svc")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Store.GrantPermission(f.document, servicePrincipal, roleEditor, f.owner); err != nil {
		t.Fatal(err)
	}
	serviceToken, err := f.service.Tokens.IssueAgent(servicePrincipal, f.document)
	if err != nil {
		t.Fatal(err)
	}

	accept := func(proposerToken, acceptorToken, acceptor string, baseRevision int64, wantSource string) {
		t.Helper()
		status, sg := callJSON(t, f.handler, "POST", base+"/suggestions", proposerToken, map[string]any{"baseRevision": baseRevision, "command": insert, "idempotencyKey": "src-" + acceptor})
		if status != 201 {
			t.Fatalf("propose by %s: %d %v", acceptor, status, sg)
		}
		status, res := callJSON(t, f.handler, "POST", base+"/suggestions/"+sg["id"].(string)+"/accept", acceptorToken, map[string]any{"baseVersion": 1})
		if status != 200 {
			t.Fatalf("accept by %s: %d %v", acceptor, status, res)
		}
		revision := int64(res["revision"].(float64))
		status, v := callJSON(t, f.handler, "GET", "/v1/agent/documents/"+f.document+"/versions/"+strconv.FormatInt(revision, 10), f.agentToken, nil)
		if status != 200 || v["source"] != wantSource {
			t.Fatalf("revision %d source = %v, want %s", revision, v["source"], wantSource)
		}
		if v["hash"] != res["hash"] {
			t.Fatalf("version hash diverged from the accept result: %v vs %v", v["hash"], res["hash"])
		}
		accepted := res["suggestion"].(map[string]any)
		if accepted["authorId"] != f.agent || accepted["decidedBy"] != acceptor {
			t.Fatalf("suggestion attribution = %v, want author %s decidedBy %s", accepted, f.agent, acceptor)
		}
		summaries, err := f.service.Store.ListVersionSummaries(f.document, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range summaries {
			if s.Revision == revision && s.AuthorID != acceptor {
				t.Fatalf("revision %d author = %s, want acceptor %s", revision, s.AuthorID, acceptor)
			}
		}
	}

	// The agent proposes; agent, service, and human acceptors each decide one.
	accept(f.agentToken, f.agentToken, f.agent, 1, "agent")
	accept(f.agentToken, serviceToken, servicePrincipal, 2, "agent")
	accept(f.agentToken, f.ownerToken, f.owner, 3, "editor")
}

// GROVE-212: propose_suggestion advertises only content-edit commands; the
// apply_command schema keeps document.read.
func TestAgentAnnotationReviewProposeSchema(t *testing.T) {
	f := setupAgent(t)
	status, out := callJSON(t, f.handler, "GET", "/v1/agent/tools", "", nil)
	if status != 200 {
		t.Fatalf("tools: %d %v", status, out)
	}
	enums := map[string][]any{}
	for _, raw := range out["tools"].([]any) {
		tool := raw.(map[string]any)
		if tool["name"] == "apply_command" || tool["name"] == "propose_suggestion" {
			schema := tool["inputSchema"].(map[string]any)
			command := schema["properties"].(map[string]any)["command"].(map[string]any)
			enums[tool["name"].(string)] = command["properties"].(map[string]any)["type"].(map[string]any)["enum"].([]any)
		}
	}
	apply, propose := enums["apply_command"], enums["propose_suggestion"]
	if !containsString(apply, document.CmdRead) {
		t.Fatalf("apply_command lost document.read: %v", apply)
	}
	if containsString(propose, document.CmdRead) {
		t.Fatalf("propose_suggestion advertises document.read: %v", propose)
	}
	// The proposal enum is exactly the apply enum minus read.
	want := make([]any, 0, len(apply))
	for _, v := range apply {
		if v != document.CmdRead {
			want = append(want, v)
		}
	}
	if len(propose) != len(want) {
		t.Fatalf("propose enum has %d types, want %d", len(propose), len(want))
	}
	for _, v := range want {
		if !containsString(propose, v.(string)) {
			t.Fatalf("propose enum missing %v", v)
		}
	}
}
