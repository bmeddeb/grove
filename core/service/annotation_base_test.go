package service

import (
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

// GROVE-203: the comment REST route accepts the reviewed revision and binds the
// anchor to it, so a peer write between selection and commit cannot retarget the
// comment onto different text.
func TestCreateCommentBaseRevisionRoute(t *testing.T) {
	ts, s, tenant, owner := setup(t)
	env := document.NewEnvelope()
	p := document.NewParagraph("p")
	p.Content = []*document.Node{document.NewText("abcdef")}
	env.Content.Content = []*document.Node{p}
	doc, err := s.CreateDocument(tenant, owner, "document", "Base", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	ins := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "X"}
	if _, err := s.SubmitCommand(doc.ID, owner, 1, "ins", ins); err != nil {
		t.Fatal(err)
	}
	status, body := do(t, ts, "POST", "/v1/documents/"+doc.ID+"/comments", owner, map[string]any{
		"anchor":       map[string]any{"nodeId": "p", "from": 1, "to": 2},
		"body":         "on b",
		"baseRevision": 1,
	})
	if status != 201 {
		t.Fatalf("status = %d body = %v", status, body)
	}
	anchor, ok := body["anchor"].(map[string]any)
	if !ok || anchor["nodeId"] != "p" || anchor["from"] != float64(2) || anchor["to"] != float64(3) {
		t.Fatalf("anchor = %v, want the shifted b at [2,3)", body["anchor"])
	}
	if body["orphaned"] != false {
		t.Fatalf("orphaned = %v", body["orphaned"])
	}
}