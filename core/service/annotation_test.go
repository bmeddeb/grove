package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

// annotationSetup creates a document whose paragraph "p" reads "hello world"
// (revision 1) and returns the server, store, document ID, and owner principal.
func annotationSetup(t *testing.T) (*httptest.Server, *store.Store, string, string) {
	t.Helper()
	ts, s, tenant, owner := setup(t)
	base := document.NewEnvelope()
	p := document.NewParagraph("p")
	p.Content = append(p.Content, document.NewText("hello world"))
	base.Content.Content = append(base.Content.Content, p)
	status, doc := do(t, ts, http.MethodPost, "/v1/documents", owner, map[string]any{
		"tenantId": tenant, "kind": "document", "title": "Doc", "envelope": base,
	})
	if status != http.StatusCreated {
		t.Fatalf("create doc: %d %v", status, doc)
	}
	return ts, s, doc["ID"].(string), owner
}

func grantRole(t *testing.T, s *store.Store, docID, name, role, by string) string {
	t.Helper()
	p, err := s.CreatePrincipal("human", name)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.GrantPermission(docID, p, role, by); err != nil {
		t.Fatal(err)
	}
	return p
}

func errCode(out map[string]any) string {
	if e, ok := out["error"].(map[string]any); ok {
		if c, ok := e["code"].(string); ok {
			return c
		}
	}
	return ""
}

func TestCanCommentRoleMatrix(t *testing.T) {
	cases := []struct {
		role                 string
		read, comment, write bool
	}{
		{roleOwner, true, true, true},
		{roleEditor, true, true, true},
		{roleCommenter, true, true, false},
		{roleViewer, true, false, false},
		{"", false, false, false},
		{"outsider", false, false, false},
	}
	for _, c := range cases {
		if canRead(c.role) != c.read || canComment(c.role) != c.comment || canWrite(c.role) != c.write {
			t.Fatalf("role %q: read=%v comment=%v write=%v; want %v/%v/%v",
				c.role, canRead(c.role), canComment(c.role), canWrite(c.role), c.read, c.comment, c.write)
		}
	}
}

// A commenter may create and reply but not propose or accept; a viewer is
// read-only across the annotation surface.
func TestCommentAuthzMatrix(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	commenter := grantRole(t, s, id, "commenter", roleCommenter, owner)
	viewer := grantRole(t, s, id, "viewer", roleViewer, owner)
	base := "/v1/documents/" + id

	status, thread := do(t, ts, http.MethodPost, base+"/comments", commenter, map[string]any{"body": "hi"})
	if status != http.StatusCreated || thread["id"] == nil {
		t.Fatalf("commenter create: %d %v", status, thread)
	}
	tid := thread["id"].(string)
	status, replied := do(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", commenter, map[string]any{"body": "again"})
	if status != http.StatusCreated || len(replied["messages"].([]any)) != 2 {
		t.Fatalf("commenter reply: %d %v", status, replied)
	}
	// Commenter cannot propose or accept a suggestion (needs write).
	status, out := do(t, ts, http.MethodPost, base+"/suggestions", commenter, map[string]any{
		"baseRevision": 1, "command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("commenter propose: %d %v", status, out)
	}
	// Viewer reads but cannot create.
	status, list := do(t, ts, http.MethodGet, base+"/comments?status=open", viewer, nil)
	if status != http.StatusOK || len(list["threads"].([]any)) != 1 {
		t.Fatalf("viewer list: %d %v", status, list)
	}
	status, out = do(t, ts, http.MethodPost, base+"/comments", viewer, map[string]any{"body": "no"})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("viewer create: %d %v", status, out)
	}
	status, out = do(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", viewer, map[string]any{"body": "no"})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("viewer reply: %d %v", status, out)
	}
}

// Only the message author may edit or delete it, even among fellow commenters.
func TestCommentAuthorOnlyEditDelete(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	author := grantRole(t, s, id, "author", roleCommenter, owner)
	other := grantRole(t, s, id, "other", roleCommenter, owner)
	base := "/v1/documents/" + id
	_, thread := do(t, ts, http.MethodPost, base+"/comments", author, map[string]any{"body": "mine"})
	tid := thread["id"].(string)
	mid := thread["messages"].([]any)[0].(map[string]any)["id"].(string)
	msgPath := base + "/comments/" + tid + "/messages/" + mid

	status, out := do(t, ts, http.MethodPatch, msgPath, other, map[string]any{"body": "hijack", "baseVersion": 1})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("other edit: %d %v", status, out)
	}
	status, out = do(t, ts, http.MethodDelete, msgPath, other, map[string]any{"baseVersion": 1})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("other delete: %d %v", status, out)
	}
	status, edited := do(t, ts, http.MethodPatch, msgPath, author, map[string]any{"body": "edited", "baseVersion": 1})
	if status != http.StatusOK || edited["messages"].([]any)[0].(map[string]any)["body"] != "edited" {
		t.Fatalf("author edit: %d %v", status, edited)
	}
	status, deleted := do(t, ts, http.MethodDelete, msgPath, author, map[string]any{"baseVersion": 2})
	if status != http.StatusOK || deleted["messages"].([]any)[0].(map[string]any)["deleted"] != true {
		t.Fatalf("author delete: %d %v", status, deleted)
	}
}

func TestCommentEditTimestamp(t *testing.T) {
	ts, _, id, owner := annotationSetup(t)
	path := "/v1/documents/" + id + "/comments"
	status, thread := do(t, ts, http.MethodPost, path, owner, map[string]any{"body": "first"})
	if status != http.StatusCreated {
		t.Fatalf("create comment: %d %v", status, thread)
	}
	path += "/" + thread["id"].(string) + "/messages"
	first := thread["messages"].([]any)[0].(map[string]any)
	if _, exists := first["editedAt"]; exists {
		t.Fatalf("new comment has editedAt: %v", first)
	}

	status, replied := do(t, ts, http.MethodPost, path, owner, map[string]any{"body": "second", "idempotencyKey": "reply"})
	if status != http.StatusCreated {
		t.Fatalf("reply: %d %v", status, replied)
	}
	reply := replied["messages"].([]any)[1].(map[string]any)
	if _, exists := reply["editedAt"]; exists {
		t.Fatalf("new reply has editedAt: %v", reply)
	}

	status, edited := do(t, ts, http.MethodPatch, path+"/"+reply["id"].(string), owner, map[string]any{
		"body": "updated reply", "baseVersion": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("edit reply: %d %v", status, edited)
	}
	reply = edited["messages"].([]any)[1].(map[string]any)
	timestamp, _ := reply["editedAt"].(string)
	if at, err := time.Parse(time.RFC3339Nano, timestamp); err != nil || at.IsZero() {
		t.Fatalf("edited reply has invalid editedAt: %v", reply)
	}

	status, replayed := do(t, ts, http.MethodPost, path, owner, map[string]any{"body": "second", "idempotencyKey": "reply"})
	if status != http.StatusCreated {
		t.Fatalf("replay reply: %d %v", status, replayed)
	}
	reply = replayed["messages"].([]any)[1].(map[string]any)
	if _, exists := reply["editedAt"]; exists || reply["body"] != "second" {
		t.Fatalf("reply replay did not preserve the creation response: %v", reply)
	}
}

// Resolve/reopen is allowed for the thread author (even a commenter) or an
// editor+, but not for a different commenter.
func TestThreadResolveAuthorization(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	author := grantRole(t, s, id, "author", roleCommenter, owner)
	other := grantRole(t, s, id, "other", roleCommenter, owner)
	editor := grantRole(t, s, id, "editor", roleEditor, owner)
	base := "/v1/documents/" + id
	_, thread := do(t, ts, http.MethodPost, base+"/comments", author, map[string]any{"body": "topic"})
	tid := thread["id"].(string)

	status, out := do(t, ts, http.MethodPost, base+"/comments/"+tid+"/resolve", other, map[string]any{"baseVersion": 1})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("other commenter resolve: %d %v", status, out)
	}
	status, resolved := do(t, ts, http.MethodPost, base+"/comments/"+tid+"/resolve", author, map[string]any{"baseVersion": 1})
	if status != http.StatusOK || resolved["resolved"] != true || resolved["version"].(float64) != 2 {
		t.Fatalf("author resolve: %d %v", status, resolved)
	}
	status, reopened := do(t, ts, http.MethodPost, base+"/comments/"+tid+"/reopen", editor, map[string]any{"baseVersion": 2})
	if status != http.StatusOK || reopened["resolved"] != false {
		t.Fatalf("editor reopen: %d %v", status, reopened)
	}
}

// Withdraw is the author's own action and also requires write access.
func TestSuggestionWithdrawAuthorization(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	author := grantRole(t, s, id, "author", roleEditor, owner)
	other := grantRole(t, s, id, "other", roleEditor, owner)
	commenter := grantRole(t, s, id, "commenter", roleCommenter, owner)
	base := "/v1/documents/" + id
	propose := func(principal string) map[string]any {
		t.Helper()
		status, sg := do(t, ts, http.MethodPost, base+"/suggestions", principal, map[string]any{
			"baseRevision": 1, "command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 0, "to": 0}, "text": "X"},
		})
		if status != http.StatusCreated {
			t.Fatalf("propose: %d %v", status, sg)
		}
		return sg
	}
	sg := propose(author)
	sid := sg["id"].(string)
	status, out := do(t, ts, http.MethodPost, base+"/suggestions/"+sid+"/withdraw", other, map[string]any{"baseVersion": 1})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("non-author withdraw: %d %v", status, out)
	}
	status, out = do(t, ts, http.MethodPost, base+"/suggestions/"+sid+"/withdraw", commenter, map[string]any{"baseVersion": 1})
	if status != http.StatusForbidden || errCode(out) != "permission_denied" {
		t.Fatalf("commenter withdraw: %d %v", status, out)
	}
	status, withdrawn := do(t, ts, http.MethodPost, base+"/suggestions/"+sid+"/withdraw", author, map[string]any{"baseVersion": 1})
	if status != http.StatusOK || withdrawn["status"] != "withdrawn" {
		t.Fatalf("author withdraw: %d %v", status, withdrawn)
	}
}

// Accept runs the held command through the ordinary command path: the operation
// records the acceptor while the row keeps the author.
func TestSuggestionAcceptRecordsAcceptorAndAuthor(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	author := grantRole(t, s, id, "author", roleEditor, owner)
	acceptor := grantRole(t, s, id, "acceptor", roleEditor, owner)
	base := "/v1/documents/" + id
	status, sg := do(t, ts, http.MethodPost, base+"/suggestions", author, map[string]any{
		"baseRevision": 1, "idempotencyKey": "sk",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusCreated {
		t.Fatalf("propose: %d %v", status, sg)
	}
	sid := sg["id"].(string)
	status, accepted := do(t, ts, http.MethodPost, base+"/suggestions/"+sid+"/accept", acceptor, map[string]any{"baseVersion": 1})
	if status != http.StatusOK || accepted["revision"].(float64) != 2 {
		t.Fatalf("accept: %d %v", status, accepted)
	}
	row := accepted["suggestion"].(map[string]any)
	if row["status"] != "accepted" || row["authorId"] != author || row["decidedBy"] != acceptor || row["resultRevision"].(float64) != 2 {
		t.Fatalf("accepted row: %v", row)
	}
	stored, err := s.GetSuggestion(id, sid)
	if err != nil || stored.AuthorID != author || stored.DecidedBy != acceptor {
		t.Fatalf("stored suggestion author/acceptor: %+v %v", stored, err)
	}
	ops, err := s.ListOperations(id, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, op := range ops {
		if op.Outcome == "accepted" && op.ActorID == acceptor {
			found = true
		}
	}
	if !found {
		t.Fatalf("no accepted operation recorded the acceptor as actor: %+v", ops)
	}
}

// An unresolvable accept conflict leaves the suggestion open and returns the
// current document head so the reviewer can rebase or reject.
func TestSuggestionAcceptConflictStaysOpen(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	editor := grantRole(t, s, id, "editor", roleEditor, owner)
	base := "/v1/documents/" + id
	status, sg := do(t, ts, http.MethodPost, base+"/suggestions", editor, map[string]any{
		"baseRevision": 1, "idempotencyKey": "sk",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 0, "to": 0}, "text": "X"},
	})
	if status != http.StatusCreated {
		t.Fatalf("propose: %d %v", status, sg)
	}
	sid := sg["id"].(string)
	// Advance the head, then restore: an intervening restore defeats rebase.
	if status, out := do(t, ts, http.MethodPost, base+"/commands", owner, map[string]any{
		"baseRevision": 1, "idempotencyKey": "e1",
		"command": map[string]any{"type": document.CmdInsertText, "target": map[string]any{"nodeId": "p", "from": 11, "to": 11}, "text": "!"},
	}); status != http.StatusOK {
		t.Fatalf("advance: %d %v", status, out)
	}
	if status, out := do(t, ts, http.MethodPost, base+"/versions/1/restore", owner, map[string]any{"baseRevision": 2, "idempotencyKey": "r1"}); status != http.StatusOK {
		t.Fatalf("restore: %d %v", status, out)
	}
	status, conf := do(t, ts, http.MethodPost, base+"/suggestions/"+sid+"/accept", editor, map[string]any{"baseVersion": 1})
	if status != http.StatusConflict || errCode(conf) != "conflict" {
		t.Fatalf("accept conflict: %d %v", status, conf)
	}
	if conf["revision"].(float64) != 3 {
		t.Fatalf("conflict must carry current head: %v", conf)
	}
	if conf["suggestion"].(map[string]any)["status"] != "open" {
		t.Fatalf("suggestion must stay open: %v", conf)
	}
	stored, err := s.GetSuggestion(id, sid)
	if err != nil || stored.Status != "open" {
		t.Fatalf("stored suggestion not open: %+v %v", stored, err)
	}
}

// A stale baseVersion on a comment mutation returns conflict with the current
// thread so the client can refetch.
func TestCommentMutationConflictReturnsEntity(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	commenter := grantRole(t, s, id, "commenter", roleCommenter, owner)
	base := "/v1/documents/" + id
	_, thread := do(t, ts, http.MethodPost, base+"/comments", commenter, map[string]any{"body": "v1"})
	tid := thread["id"].(string)
	mid := thread["messages"].([]any)[0].(map[string]any)["id"].(string)
	msgPath := base + "/comments/" + tid + "/messages/" + mid
	if status, out := do(t, ts, http.MethodPatch, msgPath, commenter, map[string]any{"body": "v2", "baseVersion": 1}); status != http.StatusOK {
		t.Fatalf("first edit: %d %v", status, out)
	}
	status, conf := do(t, ts, http.MethodPatch, msgPath, commenter, map[string]any{"body": "stale", "baseVersion": 1})
	if status != http.StatusConflict || errCode(conf) != "conflict" {
		t.Fatalf("stale edit: %d %v", status, conf)
	}
	current := conf["thread"].(map[string]any)
	if current["messages"].([]any)[0].(map[string]any)["body"] != "v2" || current["messages"].([]any)[0].(map[string]any)["version"].(float64) != 2 {
		t.Fatalf("conflict must carry current thread: %v", current)
	}
}

// Keyed creates and replies replay their original outcome over HTTP.
func TestCommentKeyedReplay(t *testing.T) {
	ts, s, id, owner := annotationSetup(t)
	commenter := grantRole(t, s, id, "commenter", roleCommenter, owner)
	base := "/v1/documents/" + id
	status, first := do(t, ts, http.MethodPost, base+"/comments", commenter, map[string]any{"body": "root", "idempotencyKey": "ck"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, first)
	}
	tid := first["id"].(string)
	status, replay := do(t, ts, http.MethodPost, base+"/comments", commenter, map[string]any{"body": "root", "idempotencyKey": "ck"})
	if status != http.StatusCreated || replay["id"] != tid {
		t.Fatalf("create replay: %d %v", status, replay)
	}
	status, out := do(t, ts, http.MethodPost, base+"/comments", commenter, map[string]any{"body": "different", "idempotencyKey": "ck"})
	if status != http.StatusConflict || errCode(out) != "idempotency_mismatch" {
		t.Fatalf("create mismatch: %d %v", status, out)
	}
	status, replied := do(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", commenter, map[string]any{"body": "reply", "idempotencyKey": "rk"})
	if status != http.StatusCreated {
		t.Fatalf("reply: %d %v", status, replied)
	}
	status, replayed := do(t, ts, http.MethodPost, base+"/comments/"+tid+"/messages", commenter, map[string]any{"body": "reply", "idempotencyKey": "rk"})
	if status != http.StatusCreated || len(replayed["messages"].([]any)) != 2 || replayed["messages"].([]any)[1].(map[string]any)["body"] != "reply" {
		t.Fatalf("reply replay: %d %v", status, replayed)
	}
}
